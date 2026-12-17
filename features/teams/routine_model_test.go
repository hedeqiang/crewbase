package teams_test

import (
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/features/router"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
)

// Exercise the HTTP editor, on-disk definition and the actual model request.
func TestRoutineModelOverride(t *testing.T) {
	root := t.TempDir()
	e := astart(t, root)
	code, view := e.do(t, tok, "POST", "/api/agents", map[string]any{"name": "Otto"})
	if code != 200 {
		t.Fatal(code, view)
	}
	id := view["id"].(string)
	// a routine's model must be one its provider lists
	mockAd, _ := kernel.Use[*llm.Registry](e.h.Root(), llm.ServiceKey).Get("mock")
	for _, m := range []string{"first", "vendor/second@500k"} {
		mockAd.(*mock.Adapter).AddModel(llm.ModelInfo{ID: m, Enabled: true})
	}
	create := map[string]any{"name": "Status", "agent": id, "prompt": "Check", "schedule": "every 24h", "model": "mock/first@low"}
	code, rt := e.do(t, tok, "POST", "/api/routines", create)
	if code != 200 || rt["model"] != create["model"] {
		t.Fatal(code, rt)
	}
	path := "/api/routines/" + rt["id"].(string)
	patch := func(body map[string]any, want string) {
		t.Helper()
		code, out := e.do(t, tok, "PATCH", path, body)
		model, _ := out["model"].(string)
		if code != 200 || model != want || out["nextRun"] != rt["nextRun"] {
			t.Fatalf("patch %v: got %d %v", body, code, out)
		}
	}
	patch(map[string]any{"name": "Renamed"}, "mock/first@low")
	const choice = "mock/vendor/second@500k@high"
	patch(map[string]any{"model": choice}, choice)
	for _, invalid := range []string{"bad", "mock/", "mock/gpt-image-2", "missing/default"} {
		if code, out := e.do(t, tok, "PATCH", path, map[string]string{"model": invalid}); code != 400 {
			t.Fatalf("invalid model %s: %d %v", invalid, code, out)
		}
	}
	e.h.Close()
	e = astart(t, root)
	code, list := e.do(t, tok, "GET", "/api/routines", nil)
	if code != 200 || names(list, "routines", "model") != choice {
		t.Fatal(code, list)
	}
	c := e.h.Root()
	a, ok := kernel.Use[*agent.Registry](c, agent.ServiceKey).Get(id)
	if !ok {
		t.Fatal("agent not restored")
	}
	reg := kernel.Use[*llm.Registry](c, llm.ServiceKey)
	ad, _ := reg.Get("mock")
	m := ad.(*mock.Adapter)
	kernel.Use[*router.Router](c, agentloop.RouterKey).SetRoutes([]router.Route{{Task: router.TaskRoutine, Model: "mock/auto"}})
	run := func() {
		t.Helper()
		if code, out := e.do(t, tok, "POST", path+"/run", nil); code != 200 {
			t.Fatal(code, out)
		}
	}
	wait := func(count int, model, effort string) {
		t.Helper()
		if !agentloop.WaitIdle(a, 3*time.Second) {
			t.Fatal("routine still running")
		}
		got := m.Requests()
		if len(got) != count || got[count-1].Model != model || got[count-1].Effort != effort {
			t.Fatalf("wanted %d requests ending with %s@%s, got %+v", count, model, effort, got)
		}
	}
	run()
	wait(1, "vendor/second@500k", "high")
	a.Pause()
	run()
	patch(map[string]any{"model": ""}, "")
	a.Resume()
	wait(1, "vendor/second@500k", "high") // old queued run was invalidated
	run()
	wait(2, "auto", "")
	if ms := a.Spec().Models; len(ms) != 1 || ms[0].Full() != "mock/default" {
		t.Fatalf("agent model changed: %v", ms)
	}

	// A queued override cannot bypass a later switch to local-only models.
	m.AddModel(llm.ModelInfo{ID: "third", Enabled: true})
	patch(map[string]any{"model": "mock/third"}, "mock/third")
	a.Pause()
	run()
	local := mock.New("local", 0)
	local.SetKind("local")
	if err := reg.Register(c, local); err != nil {
		t.Fatal(err)
	}
	if err := a.Update(func(sp *agent.Spec) { sp.Models = []llm.ModelRef{{Provider: "local", Model: "default"}} }); err != nil {
		t.Fatal(err)
	}
	a.Resume()
	wait(2, "auto", "")
	if code, out := e.do(t, tok, "PATCH", path, map[string]string{"model": "mock/first"}); code != 400 {
		t.Fatal(code, out)
	}
}

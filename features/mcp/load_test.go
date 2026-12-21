package mcp_test

import (
	"testing"

	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/mcp"
)

func TestToolsDeferredUnlessAlwaysLoad(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	if _, err := e.svc.Add(stdioServer("lazy", nil)); err != nil {
		t.Fatal(err)
	}
	eager := stdioServer("eager", nil)
	eager.AlwaysLoad = true
	if _, err := e.svc.Add(eager); err != nil {
		t.Fatal(err)
	}
	e.waitState(t, "lazy", mcp.StateReady)
	e.waitState(t, "eager", mcp.StateReady)
	if tl, ok := e.tools.Get("", "lazy__wipe"); !ok || tl.Load != tools.LoadDeferred || tools.GroupOf(tl) != "lazy" {
		t.Fatalf("lazy: %+v", tl)
	}
	if tl, ok := e.tools.Get("", "eager__wipe"); !ok || tl.Load != tools.LoadCore || tl.Group != "eager" {
		t.Fatalf("eager: %+v", tl)
	}
}

func TestIdleServerWakesAndRechecksTools(t *testing.T) {
	e := newEnv(t, nil)
	srv := stdioServer("lazy", nil)
	srv.IdleSeconds = 1
	srv.TrustAnnotations = true
	srv.Tools = &mcp.ToolFilter{Include: []string{"echo"}}
	if _, err := e.svc.Add(srv); err != nil {
		t.Fatal(err)
	}
	e.waitState(t, "lazy", mcp.StateReady)
	e.waitState(t, "lazy", mcp.StateSleeping)
	if _, ok := e.tools.Get("", "lazy__wipe"); ok {
		t.Fatal("hidden tool registered")
	}
	e.h.Close()
	r := newEnv(t, map[string]any{"dir": e.dir})
	st := r.waitState(t, "lazy", mcp.StateSleeping)
	if st.PID != 0 || st.Tools != 1 {
		t.Fatalf("unexpected cached state %+v", st)
	}
	done := make(chan tools.Execution, 4)
	for range 4 {
		go func() { done <- r.call("", "lazy__echo", `{"text":"awake"}`) }()
	}
	for range 4 {
		if x := <-done; x.Result.IsError || x.Result.Content != "awake" {
			t.Fatalf("wake failed %+v", x)
		}
	}
	r.waitState(t, "lazy", mcp.StateReady)
	r.waitState(t, "lazy", mcp.StateSleeping)
	if _, err := r.svc.SetEnabled("lazy", false); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.tools.Get("", "lazy__echo"); ok {
		t.Fatal("disabled tool is visible")
	}
}

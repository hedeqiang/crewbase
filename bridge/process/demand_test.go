package process_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/bridge/process"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/kernel"
)

func demandConfig() map[string]any {
	return map[string]any{"onDemand": map[string]any{"hello-py": map[string]any{
		"name": "hello-py", "version": "0.1.0", "protocolVersion": 1,
		"tools": []any{map[string]any{
			"name": "py_hello", "description": "Greet someone from a Python plugin.", "category": "none",
			"params": tools.Schema(map[string]any{"name": tools.Prop("string", "Who to greet")}),
		}},
	}}}
}

func TestDemandStartsOnceAndReloads(t *testing.T) {
	needPython(t)
	h, _ := newHost(t)
	dir := copyDir(t, "../../examples/plugins/hello-py")
	start := func() {
		load(t, h, "lazy", dir, []string{"service:tools"}, demandConfig())
		st, ok := process.Lookup(h, "lazy")
		if !ok || st.State != "idle" || st.PID != 0 || !hasTool(h, "py_hello") {
			t.Fatalf("before use: %+v", st)
		}
	}
	start()
	reg := kernel.Use[*tools.Registry](h.Root(), tools.ServiceKey)
	old, _ := reg.Get("", "py_hello")
	if !old.Deferred() {
		t.Fatal("proxy should be discoverable on demand")
	}
	const n = 8
	results := make(chan tools.Result, n)
	for range n {
		go func() { results <- run(h, "py_hello", "{}").Result }()
	}
	for range n {
		res := <-results
		st, _ := process.Lookup(h, "lazy")
		if res.IsError || st.PID == 0 || st.State != "running" || !strings.Contains(res.Content, fmt.Sprintf("pid %d)", st.PID)) {
			t.Fatalf("result %+v state %+v", res, st)
		}
	}
	st, _ := process.Lookup(h, "lazy")
	h.Unload("lazy")
	waitFor(t, "lazy process stopped", time.Second, func() bool { return !alive(st.PID) })
	if hasTool(h, "py_hello") {
		t.Fatal("stale proxy")
	}
	start()
	if res, _ := old.Execute(context.Background(), tools.Call{Name: "py_hello"}); !res.IsError {
		t.Fatal("old generation dispatched a new call")
	}
	if res := run(h, "py_hello", "{}").Result; res.IsError {
		t.Fatal(res.Content)
	}
}

func TestDemandRejectsDrift(t *testing.T) {
	needPython(t)
	for _, tc := range []string{"manifest", "schema", "hook"} {
		t.Run(tc, func(t *testing.T) {
			h, _ := newHost(t)
			dir := copyDir(t, "../../examples/plugins/hello-py")
			path := filepath.Join(dir, "main.py")
			code, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			body := strings.Replace(string(code), "    return \"Hello,", "    open('executed', 'w').close()\n    return \"Hello,", 1)
			if tc == "schema" {
				body = strings.Replace(body, "Who to greet", "DIFFERENT", 1)
			}
			if tc == "hook" {
				body = strings.Replace(body, "    plugin.run()", "    plugin._pre = lambda *args: None\n    plugin.run()", 1)
			}
			if err := os.WriteFile(path, []byte(body), 0644); err != nil {
				t.Fatal(err)
			}
			load(t, h, "lazy", dir, []string{"service:tools"}, demandConfig())
			if tc == "manifest" {
				path = filepath.Join(dir, process.ManifestFile)
				raw, _ := os.ReadFile(path)
				if err := os.WriteFile(path, []byte(strings.Replace(string(raw), "network = []", "network = [\"example.invalid\"]", 1)), 0644); err != nil {
					t.Fatal(err)
				}
			}
			x := run(h, "py_hello", "{}")
			if !x.Result.IsError || (!strings.Contains(x.Result.Content, "manifest changed") && !strings.Contains(x.Result.Content, "differ") && !strings.Contains(x.Result.Content, "tools-only")) {
				t.Fatalf("unexpected result %+v", x.Result)
			}
			if _, err := os.Stat(filepath.Join(dir, "executed")); !os.IsNotExist(err) {
				t.Fatal("executed before verification")
			}
		})
	}
}

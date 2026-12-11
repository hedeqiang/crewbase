package shell_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/sandbox"
	"github.com/hedeqiang/crewbase/capabilities/shell"
	"github.com/hedeqiang/crewbase/kernel"
)

// fakeShell is a minimal provider following the documented contract.
type fakeShell struct{ got []shell.ExecRequest }

func (f *fakeShell) Exec(_ context.Context, req shell.ExecRequest) (shell.RunResult, error) {
	if len(req.Argv) == 0 && req.Command == "" {
		return shell.RunResult{}, shell.ErrEmpty
	}
	f.got = append(f.got, req)
	if req.Output != nil {
		req.Output("stdout", []byte("hi"))
	}
	return shell.RunResult{Stdout: "hi", ExitCode: 0, Enforcement: "full"}, nil
}

func TestServiceLookupAndContract(t *testing.T) {
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	f := &fakeShell{}
	if err := h.Root().Provide(shell.ServiceKey, shell.Shell(f)); err != nil {
		t.Fatal(err)
	}
	sh, ok := kernel.Lookup[shell.Shell](h.Root(), shell.ServiceKey)
	if !ok {
		t.Fatal("shell service not found under ServiceKey")
	}

	_, err := sh.Exec(context.Background(), shell.ExecRequest{Cwd: "/tmp"})
	if !errors.Is(err, shell.ErrEmpty) {
		t.Fatalf("empty request: want ErrEmpty, got %v", err)
	}
	// providers may wrap it; callers test with errors.Is
	if wrapped := fmt.Errorf("local: %w", shell.ErrEmpty); !errors.Is(wrapped, shell.ErrEmpty) {
		t.Fatal("wrapped ErrEmpty not recognised")
	}

	var streamed []string
	res, err := sh.Exec(context.Background(), shell.ExecRequest{
		Command: "echo hi",
		Output:  func(stream string, p []byte) { streamed = append(streamed, stream+":"+string(p)) },
	})
	if err != nil || res.Stdout != "hi" {
		t.Fatalf("exec: %+v %v", res, err)
	}
	if !reflect.DeepEqual(streamed, []string{"stdout:hi"}) {
		t.Fatalf("streamed %v", streamed)
	}
}

func TestExecRequestJSON(t *testing.T) {
	req := shell.ExecRequest{
		Argv:    []string{"ls", "-l"},
		Cwd:     "/work",
		Timeout: 2 * time.Second,
		Policy:  sandbox.Policy{Mode: "read-only", Network: "none"},
		Output:  func(string, []byte) {},
	}
	b, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err) // a func field without json:"-" would fail here
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"argv", "cwd", "timeout", "policy"} {
		if _, ok := m[k]; !ok {
			t.Errorf("missing %q in %s", k, b)
		}
	}
	for _, k := range []string{"command", "env", "maxOutput", "Output", "output"} {
		if _, ok := m[k]; ok {
			t.Errorf("unexpected %q in %s", k, b)
		}
	}

	var back shell.ExecRequest
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back.Argv, req.Argv) || back.Cwd != req.Cwd || back.Timeout != req.Timeout || back.Policy.Mode != "read-only" {
		t.Fatalf("round trip: %+v", back)
	}
}

func TestRunResultJSON(t *testing.T) {
	b, err := json.Marshal(shell.RunResult{ExitCode: -1, Enforcement: "none"})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	// always present
	for _, k := range []string{"stdout", "stderr", "exitCode", "enforcement", "duration"} {
		if _, ok := m[k]; !ok {
			t.Errorf("missing %q in %s", k, b)
		}
	}
	// flags are omitted when false
	for _, k := range []string{"timedOut", "cancelled", "truncated", "blocked", "limits"} {
		if _, ok := m[k]; ok {
			t.Errorf("unexpected %q in %s", k, b)
		}
	}
	if m["exitCode"].(float64) != -1 {
		t.Fatalf("exitCode %v", m["exitCode"])
	}

	full := shell.RunResult{Stdout: "o", Stderr: "e", ExitCode: 2, TimedOut: true, Cancelled: true, Truncated: true,
		Blocked: true, Enforcement: "partial", Limits: []string{"no network"}, Duration: time.Second}
	b, _ = json.Marshal(full)
	var back shell.RunResult
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, full) {
		t.Fatalf("round trip:\n got %+v\nwant %+v", back, full)
	}
}

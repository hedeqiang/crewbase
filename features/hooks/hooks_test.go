package hooks

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/kernel"
)

func strPtr(s string) *string { return &s }
func boolPtr(b bool) *bool    { return &b }
func intPtr(n int) *int       { return &n }

func setupHost(t *testing.T) (*kernel.Host, *Service, *tools.Registry, string) {
	t.Helper()
	dir := t.TempDir()
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	if _, err := h.Load(tools.Plugin, kernel.LoadOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Load(Plugin, kernel.LoadOptions{Config: map[string]any{"dir": dir}}); err != nil {
		t.Fatal(err)
	}

	svc, ok := kernel.Lookup[*Service](h.Root(), ServiceKey)
	if !ok {
		t.Fatal("hooks service missing")
	}
	reg, ok := kernel.Lookup[*tools.Registry](h.Root(), tools.ServiceKey)
	if !ok {
		t.Fatal("tools registry missing")
	}
	return h, svc, reg, dir
}

func TestCRUDAndPersistence(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, FileName)
	svc, err := NewService(nil, p, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Invalid matcher regex is rejected
	_, err = svc.Save("", HookInput{
		Name:    strPtr("bad"),
		Event:   strPtr(EventPreToolUse),
		Matcher: strPtr("[unclosed"),
		Command: strPtr("echo hi"),
	})
	if err == nil {
		t.Fatal("expected invalid regex error")
	}

	// Valid create
	hk, err := svc.Save("", HookInput{
		Name:        strPtr("Format Go"),
		Description: strPtr("Run gofmt after edits"),
		Event:       strPtr(EventPostToolUse),
		Matcher:     strPtr("edit_file, write_file"),
		Command:     strPtr("echo ok"),
		TimeoutSec:  intPtr(10),
		Enabled:     boolPtr(true),
	})
	if err != nil {
		t.Fatal(err)
	}
	if hk.ID == "" || !hk.Enabled || hk.TimeoutSec != 10 {
		t.Fatalf("unexpected hook: %+v", hk)
	}

	// Reload from disk
	svc2, err := NewService(nil, p, nil)
	if err != nil {
		t.Fatal(err)
	}
	list := svc2.List()
	if len(list) != 1 || list[0].Name != "Format Go" {
		t.Fatalf("expected persisted hook, got %+v", list)
	}

	// Update
	upd, err := svc2.Save(hk.ID, HookInput{Enabled: boolPtr(false)})
	if err != nil {
		t.Fatal(err)
	}
	if upd.Enabled {
		t.Fatal("expected disabled")
	}

	// Delete
	if err := svc2.Delete(hk.ID); err != nil {
		t.Fatal(err)
	}
	if len(svc2.List()) != 0 {
		t.Fatal("expected empty list after delete")
	}
}

func TestPreToolUseBlockAndAllow(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell test uses sh syntax")
	}
	h, svc, reg, dir := setupHost(t)

	executed := 0
	reg.Register(h.Root(), &tools.Tool{
		Name:     "write_file",
		Category: tools.CategoryWrite,
		Params:   tools.Schema(map[string]any{"path": tools.Prop("string", "path")}),
		Execute: func(_ context.Context, _ tools.Call) (tools.Result, error) {
			executed++
			return tools.Text("written"), nil
		},
	})

	// Block any write to .env
	_, err := svc.Save("", HookInput{
		Name:    strPtr("Protect secrets"),
		Event:   strPtr(EventPreToolUse),
		Matcher: strPtr("^(write_file|edit_file)$"),
		Command: strPtr(`case "$CREWBASE_FILE_PATH" in *.env*) echo "refusing to edit .env file" >&2; exit 2;; esac`),
		Enabled: boolPtr(true),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Blocked call
	argsEnv, _ := json.Marshal(map[string]any{"path": ".env"})
	exe := reg.Run(context.Background(), h.Root(), tools.Call{
		ID:        "c1",
		Name:      "write_file",
		Args:      argsEnv,
		Agent:     "dev",
		Workspace: dir,
	})
	if !exe.Denied || executed != 0 {
		t.Fatalf("expected denied call with 0 executions, got denied=%v executed=%d res=%+v", exe.Denied, executed, exe.Result)
	}
	if !strings.Contains(exe.Result.Content, "refusing to edit .env file") {
		t.Fatalf("expected hook feedback in result, got %q", exe.Result.Content)
	}

	// Allowed call
	argsNormal, _ := json.Marshal(map[string]any{"path": "main.go"})
	exe2 := reg.Run(context.Background(), h.Root(), tools.Call{
		ID:        "c2",
		Name:      "write_file",
		Args:      argsNormal,
		Agent:     "dev",
		Workspace: dir,
	})
	if exe2.Denied || executed != 1 || exe2.Result.Content != "written" {
		t.Fatalf("expected allowed call, got denied=%v executed=%d res=%+v", exe2.Denied, executed, exe2.Result)
	}
}

func TestPostToolUseSideEffectAndFeedback(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell test uses sh syntax")
	}
	h, svc, reg, dir := setupHost(t)

	marker := filepath.Join(dir, "formatted.txt")
	reg.Register(h.Root(), &tools.Tool{
		Name:     "edit_file",
		Category: tools.CategoryWrite,
		Params:   tools.Schema(map[string]any{"path": tools.Prop("string", "path")}),
		Execute: func(_ context.Context, _ tools.Call) (tools.Result, error) {
			return tools.Text("edited ok"), nil
		},
	})

	// Exit 0 hook: silent side effect, does not alter tool output
	_, err := svc.Save("", HookInput{
		Name:    strPtr("Touch marker"),
		Event:   strPtr(EventPostToolUse),
		Matcher: strPtr("edit_file, write_file"),
		Command: strPtr(`printf "%s" "$CREWBASE_FILE_PATH" > "` + marker + `"`),
		Enabled: boolPtr(true),
	})
	if err != nil {
		t.Fatal(err)
	}

	args, _ := json.Marshal(map[string]any{"path": "app.go"})
	exe := reg.Run(context.Background(), h.Root(), tools.Call{
		ID:        "c3",
		Name:      "edit_file",
		Args:      args,
		Agent:     "dev",
		Workspace: dir,
	})
	if exe.Result.Content != "edited ok" {
		t.Fatalf("expected clean output for exit-0 PostToolUse, got %q", exe.Result.Content)
	}
	got, err := os.ReadFile(marker)
	if err != nil || string(got) != filepath.Join(dir, "app.go") {
		t.Fatalf("expected marker with file path, got %q err=%v", string(got), err)
	}

	// Exit 2 hook: appends feedback to tool result
	_, err = svc.Save("", HookInput{
		Name:    strPtr("Lint check"),
		Event:   strPtr(EventPostToolUse),
		Matcher: strPtr("edit_file"),
		Command: strPtr(`echo "lint: unused variable foo" >&2; exit 2`),
		Enabled: boolPtr(true),
	})
	if err != nil {
		t.Fatal(err)
	}

	exe2 := reg.Run(context.Background(), h.Root(), tools.Call{
		ID:        "c4",
		Name:      "edit_file",
		Args:      args,
		Agent:     "dev",
		Workspace: dir,
	})
	if !strings.Contains(exe2.Result.Content, "[hook: Lint check]") || !strings.Contains(exe2.Result.Content, "unused variable foo") {
		t.Fatalf("expected PostToolUse feedback appended, got %q", exe2.Result.Content)
	}
}

func TestStopHookAndManualTest(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell test uses sh syntax")
	}
	h, svc, _, dir := setupHost(t)
	outFile := filepath.Join(dir, "stop.txt")

	hk, err := svc.Save("", HookInput{
		Name:    strPtr("On stop"),
		Event:   strPtr(EventStop),
		Agent:   strPtr("nova"),
		Command: strPtr(`printf "%s:%s" "$CREWBASE_HOOK_EVENT" "$CREWBASE_AGENT" > "` + outFile + `"`),
		Enabled: boolPtr(true),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Non-matching agent should not trigger
	agentloop.TurnEnded.Emit(h.Root(), agentloop.TurnEndEvent{Agent: "other", Session: "s1"})
	time.Sleep(80 * time.Millisecond)
	if _, err := os.Stat(outFile); !os.IsNotExist(err) {
		t.Fatal("expected stop hook not to fire for non-matching agent")
	}

	// Matching agent triggers async
	agentloop.TurnEnded.Emit(h.Root(), agentloop.TurnEndEvent{Agent: "nova", Session: "s2"})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(outFile); err == nil && string(b) == "Stop:nova" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	b, err := os.ReadFile(outFile)
	if err != nil || string(b) != "Stop:nova" {
		t.Fatalf("expected Stop:nova, got %q err=%v", string(b), err)
	}

	// Manual test API
	res, err := svc.Test(context.Background(), hk.ID, TestInput{Agent: "nova"})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("expected exit 0 on manual test, got %+v", res)
	}
}

func TestStopHookRespectsPluginShutdown(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell test uses sh syntax")
	}
	prevGrace := stopShutdownGrace
	stopShutdownGrace = 150 * time.Millisecond
	t.Cleanup(func() { stopShutdownGrace = prevGrace })

	dir := t.TempDir()
	h := kernel.NewHost(nil)
	if _, err := h.Load(tools.Plugin, kernel.LoadOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Load(Plugin, kernel.LoadOptions{Config: map[string]any{"dir": dir}}); err != nil {
		t.Fatal(err)
	}
	svc := kernel.Use[*Service](h.Root(), ServiceKey)

	started := filepath.Join(dir, "started.txt")
	hk, err := svc.Save("", HookInput{
		Name:       strPtr("Slow stop hook"),
		Event:      strPtr(EventStop),
		Agent:      strPtr("nova"),
		Command:    strPtr(`touch "` + started + `"; exec sleep 30`),
		TimeoutSec: intPtr(60),
		Enabled:    boolPtr(true),
	})
	if err != nil {
		t.Fatal(err)
	}

	agentloop.TurnEnded.Emit(h.Root(), agentloop.TurnEndEvent{Agent: "nova", Session: "s-shutdown"})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(started); err == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if _, err := os.Stat(started); err != nil {
		t.Fatal("stop hook never started")
	}

	startClose := time.Now()
	h.Close()
	if took := time.Since(startClose); took > 2*time.Second {
		t.Fatalf("h.Close() waited %v for slow Stop hook, want bounded shutdown", took)
	}
	if got, ok := svc.Get(hk.ID); ok && got.LastRun != nil {
		t.Fatalf("shutdown-interrupted stop hook unexpectedly recorded LastRun: %+v", got.LastRun)
	}
}

func TestHookTimeoutReportsDeadlineExceededAndSaveRollback(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell test uses sh syntax")
	}
	_, svc, _, dir := setupHost(t)
	hk, err := svc.Save("", HookInput{
		Name:       strPtr("Timeout hook"),
		Event:      strPtr(EventPostToolUse),
		Command:    strPtr("sleep 10"),
		TimeoutSec: intPtr(1),
		Enabled:    boolPtr(true),
	})
	if err != nil {
		t.Fatal(err)
	}
	res := svc.execHook(context.Background(), hk, hookPayload{Event: EventPostToolUse}, dir, 150*time.Millisecond)
	if !strings.Contains(res.Error, "timed out") || res.ExitCode != -1 {
		t.Fatalf("expected timeout error (not raw ExitError), got %+v", res)
	}

	// Simulate write failure (point path at a directory) and confirm in-memory rollback.
	badDir := filepath.Join(t.TempDir(), "not-a-file")
	if err := os.MkdirAll(badDir, 0o755); err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	origPath := svc.path
	svc.path = badDir
	svc.mu.Unlock()
	t.Cleanup(func() {
		svc.mu.Lock()
		svc.path = origPath
		svc.mu.Unlock()
	})

	beforeCount := len(svc.List())
	if _, err := svc.Save("", HookInput{
		Name:    strPtr("Should rollback"),
		Event:   strPtr(EventPostToolUse),
		Command: strPtr("true"),
	}); err == nil {
		t.Fatal("expected save failure on directory path")
	}
	if len(svc.List()) != beforeCount {
		t.Fatalf("Save did not roll back in-memory hooks on disk failure: %d vs %d", len(svc.List()), beforeCount)
	}
	if err := svc.Delete(hk.ID); err == nil {
		t.Fatal("expected delete failure on directory path")
	}
	if _, ok := svc.Get(hk.ID); !ok {
		t.Fatal("Delete did not roll back in-memory hook on disk failure")
	}
}

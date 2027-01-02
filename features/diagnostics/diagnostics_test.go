package diagnostics

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/kernel"
)

func TestParsers(t *testing.T) {
	ws := "/repo"
	tsOut := "src/app.ts(14,7): error TS2304: Cannot find name 'missingVar'.\nsrc/app.ts(22,3): warning TS6133: 'unused' is declared.\n"
	tsItems := parseTSOutput(tsOut, ws, ws)
	if len(tsItems) != 2 || tsItems[0].File != "src/app.ts" || tsItems[0].Line != 14 || tsItems[0].Col != 7 || tsItems[0].Severity != "error" {
		t.Fatalf("unexpected ts items: %+v", tsItems)
	}

	ruffOut := "app/main.py:8:1: F401 `os` imported but unused\nFound 1 error.\n"
	ruffItems := parseColonOutput(ruffOut, ws, ws, "ruff")
	if len(ruffItems) != 1 || ruffItems[0].File != "app/main.py" || ruffItems[0].Line != 8 {
		t.Fatalf("unexpected ruff items: %+v", ruffItems)
	}

	goOut := "# example\n./hello.go:10:12: undefined: missingSym\n"
	goItems := parseGoOutput(goOut, ws, ws)
	if len(goItems) != 1 || goItems[0].File != "hello.go" || goItems[0].Line != 10 || !strings.Contains(goItems[0].Message, "missingSym") {
		t.Fatalf("unexpected go items: %+v", goItems)
	}
}

func TestGoDiagnosticsAndPostEditHook(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go binary not available")
	}

	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "go.mod"), []byte("module diagtest\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	goodSrc := "package main\n\nimport \"fmt\"\n\nfunc main() { fmt.Println(\"ok\") }\n"
	badSrc := "package main\n\nfunc main() { _ = undefinedSymbol }\n"

	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	if _, err := h.Load(tools.Plugin, kernel.LoadOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Load(Plugin, kernel.LoadOptions{}); err != nil {
		t.Fatal(err)
	}
	reg := kernel.Use[*tools.Registry](h.Root(), tools.ServiceKey)

	// Register stub write_file tool that actually writes to ws
	reg.Register(h.Root(), &tools.Tool{
		Name:     "write_file",
		Category: tools.CategoryWrite,
		Params:   tools.Schema(map[string]any{"path": tools.Prop("string", "path"), "content": tools.Prop("string", "content")}),
		Execute: func(_ context.Context, call tools.Call) (tools.Result, error) {
			p := filepath.Join(call.Workspace, call.String("path"))
			if err := os.WriteFile(p, []byte(call.String("content")), 0o644); err != nil {
				return tools.Errorf("%v", err), nil
			}
			return tools.Text("wrote " + call.String("path")), nil
		},
	})

	// 1. Clean Go file -> post-edit output has NO diagnostics noise
	goodArgs, _ := json.Marshal(map[string]any{"path": "main.go", "content": goodSrc})
	exeGood := reg.Run(context.Background(), h.Root(), tools.Call{
		ID: "w1", Name: "write_file", Args: goodArgs, Agent: "dev", Workspace: ws,
	})
	if exeGood.Result.Content != "wrote main.go" {
		t.Fatalf("expected clean output for valid Go file, got %q", exeGood.Result.Content)
	}

	// 2. Broken Go file -> post-edit automatically appends inline diagnostics!
	badArgs, _ := json.Marshal(map[string]any{"path": "main.go", "content": badSrc})
	exeBad := reg.Run(context.Background(), h.Root(), tools.Call{
		ID: "w2", Name: "write_file", Args: badArgs, Agent: "dev", Workspace: ws,
	})
	if !strings.Contains(exeBad.Result.Content, "[diagnostics (go vet)") || !strings.Contains(exeBad.Result.Content, "undefinedSymbol") {
		t.Fatalf("expected post-edit diagnostics feedback, got %q", exeBad.Result.Content)
	}

	// 3. Explicit `diagnostics` tool call returns structured error
	if tl, ok := reg.Get("dev", "diagnostics"); !ok || tl.Load != tools.LoadDeferred || tl.Group != "diagnostics" {
		t.Fatalf("diagnostics tool: %+v, want deferred/diagnostics", tl)
	}
	diagArgs, _ := json.Marshal(map[string]any{"path": "main.go"})
	exeDiag := reg.Run(context.Background(), h.Root(), tools.Call{
		ID: "d1", Name: "diagnostics", Args: diagArgs, Agent: "dev", Workspace: ws,
	})
	if exeDiag.Result.IsError || !strings.Contains(exeDiag.Result.Content, "undefinedSymbol") {
		t.Fatalf("expected diagnostics tool to report error, got %+v", exeDiag.Result)
	}
}

func TestDiagnosticsTimeoutReportsErrorAndWindowsDriveRegex(t *testing.T) {
	// Cancelled/timed-out context must produce an explicit Error (never "No diagnostics reported").
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "go.mod"), []byte("module example.com/t\n\ngo 1.24\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "main.go"), []byte("package main\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	rep := Check(ctx, ws, "main.go", false)
	if rep.Error == "" {
		t.Fatalf("expected explicit Error on expired deadline, got %+v", rep)
	}
	summary := FormatSummary(rep)
	if strings.Contains(summary, "No diagnostics reported") || !strings.Contains(summary, "Diagnostics error") {
		t.Fatalf("unexpected timeout summary: %q", summary)
	}

	// Windows drive-letter diagnostic paths parse cleanly.
	items := parseGoOutput(`C:\repo\pkg\main.go:12:5: undefined: foo`, `C:\repo`, `C:\repo`)
	if len(items) != 1 || items[0].Line != 12 || items[0].Col != 5 || items[0].Message != "undefined: foo" {
		t.Fatalf("failed to parse Windows drive-letter diagnostic: %+v", items)
	}
}

//go:build live

package live

import (
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	capsub "github.com/hedeqiang/crewbase/capabilities/subagent"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/subagent"
	"github.com/hedeqiang/crewbase/features/taskboard"
	"github.com/hedeqiang/crewbase/features/usage"
	"github.com/hedeqiang/crewbase/kernel"
)

// Check generated Go using the parser and type checker. Model output never
// executes on the host, and no network access or third-party package is needed.
func TestLocalCode(t *testing.T) {
	e, parent, _ := localAgent(t)
	for _, s := range []kernel.Spec{usage.Plugin, capsub.Plugin, subagent.RunnerPlugin, subagent.LocalPlugin, subagent.DelegatePlugin, taskboard.Plugin} {
		if _, err := e.Host.Load(s, kernel.LoadOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	child, err := e.Agents.Create(agent.Spec{Name: "Dev", Models: parent.Spec().Models, Mode: agent.ModeReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	ss, _ := parent.Session()
	e.Tools.Restrict(child.Ctx(), func(string) bool { return false })
	title := "Implement a Go helper"
	board := kernel.Use[*taskboard.Service](e.Host.Root(), taskboard.ServiceKey)
	item, err := board.Add(ss.ID(), taskboard.Actor{Agent: parent.ID()}, taskboard.Change{Title: &title})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	args, _ := json.Marshal(subagent.DelegateArgs{TaskID: item.ID, Agent: child.ID(), Task: "/no_think Write a single Go function named Double that takes an int x and returns x multiplied by 2 as an int. Output only the function, without package, comments or examples."})
	call := tools.Call{ID: "local-code", Name: "delegate", Args: args, Agent: parent.ID(), Session: ss, Mode: agent.ModeReadOnly}
	ch := make(chan tools.Execution, 1)
	go func() { ch <- e.Tools.Run(ctx, e.Host.Root(), call) }()
	if req := e.WaitPending(1)[0]; req.CallID != call.ID || !e.Inbox.Decide(call.ID, approval.Decision{Outcome: approval.OutcomeAllowedOnce}) {
		t.Fatal(req)
	}
	result := (<-ch).Result
	res, ok := result.Data.(capsub.Result)
	if result.IsError || !ok || res.StopReason != capsub.StopCompleted {
		t.Fatal(result)
	}
	started, ok := ss.Last(capsub.TypeSpawned)
	var spawn capsub.SpawnedData
	if !ok || started.Decode(&spawn) != nil || spawn.CallID != call.ID || spawn.TaskID != item.ID || spawn.BoardRoot != ss.ID() || spawn.ChildSession != res.ChildSession {
		t.Fatal(spawn)
	}
	code := strings.TrimSpace(res.Output)
	if _, body, ok := strings.Cut(code, "```go"); ok {
		code, _, _ = strings.Cut(body, "```")
	}
	fs := token.NewFileSet()
	f, err := parser.ParseFile(fs, "answer.go", "package sample\n"+code, 0)
	if err != nil {
		t.Fatal(code, err)
	}
	if _, err := new(types.Config).Check("sample", fs, []*ast.File{f}, nil); err != nil {
		t.Fatal(err)
	}
	if len(f.Decls) != 1 {
		t.Fatal(code)
	}
	fn, ok := f.Decls[0].(*ast.FuncDecl)
	if !ok || fn.Name.Name != "Double" || len(fn.Body.List) != 1 || len(fn.Type.Params.List) != 1 || len(fn.Type.Params.List[0].Names) != 1 || !ast.IsExported(fn.Name.Name) {
		t.Fatal(code)
	}
	ret, ok := fn.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		t.Fatal(code)
	}
	product, ok := ret.Results[0].(*ast.BinaryExpr)
	if !ok || product.Op != token.MUL {
		t.Fatal(code)
	}
	isTwo := func(x ast.Expr) bool { v, ok := x.(*ast.BasicLit); return ok && v.Value == "2" }
	isArg := func(x ast.Expr) bool {
		v, ok := x.(*ast.Ident)
		return ok && v.Name == fn.Type.Params.List[0].Names[0].Name
	}
	if !(isArg(product.X) && isTwo(product.Y) || isArg(product.Y) && isTwo(product.X)) {
		t.Fatal(code)
	}
	ev, ok := ss.Last(capsub.TypeFinished)
	var record capsub.FinishedData
	wantUnpriced := 0
	if os.Getenv("CREWBASE_TEST_MAGPIE") == "1" {
		// localAgent registers the gateway model without a price. The one
		// unpriced call must be distinguished from truly free local use.
		wantUnpriced = 1
	}
	if !ok || ev.Decode(&record) != nil || record.ChildSession != res.ChildSession || record.Receipt == nil || record.Receipt.Calls != 1 || record.Receipt.Tokens < 1 || record.Receipt.Unpriced != wantUnpriced || record.Receipt.USD != 0 {
		t.Fatalf("bad local receipt %+v", record.Receipt)
	}
	t.Logf("%s generated %s, receipt %+v", child.Spec().Models[0].Model, code, record.Receipt)
}

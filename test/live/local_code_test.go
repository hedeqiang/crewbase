//go:build live

package live

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"strings"
	"testing"
	"time"

	capsub "github.com/hedeqiang/crewbase/capabilities/subagent"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/features/subagent"
	"github.com/hedeqiang/crewbase/features/usage"
	"github.com/hedeqiang/crewbase/kernel"
)

// Check generated Go using the parser and type checker. Model output never
// executes on the host, and no network access or third-party package is needed.
func TestLocalCode(t *testing.T) {
	e, parent, _ := localAgent(t)
	for _, s := range []kernel.Spec{usage.Plugin, capsub.Plugin, subagent.RunnerPlugin, subagent.LocalPlugin} {
		if _, err := e.Host.Load(s, kernel.LoadOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	child, err := e.Agents.Create(agent.Spec{Name: "Dev", Models: parent.Spec().Models, Mode: agent.ModeReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	ss, _ := parent.Session()
	svc := kernel.Use[*capsub.Service](e.Host.Root(), capsub.ServiceKey)
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	res, err := svc.Spawn(ctx, "local", capsub.Request{Parent: parent.ID(), ParentSession: ss.ID(), Agent: child.ID(), Task: "/no_think Write a single Go function named Double that takes an int x and returns x multiplied by 2 as an int. Output only the function, without package, comments or examples."})
	if err != nil || res.StopReason != capsub.StopCompleted {
		t.Fatal(res, err)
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
	if !ok || ev.Decode(&record) != nil || record.ChildSession != res.ChildSession || record.Receipt == nil || record.Receipt.Calls != 1 || record.Receipt.Tokens < 1 || record.Receipt.Unpriced != 0 || record.Receipt.USD != 0 {
		t.Fatalf("bad local receipt %+v", record.Receipt)
	}
	t.Logf("%s generated %s, receipt %+v", child.Spec().Models[0].Model, code, record.Receipt)
}

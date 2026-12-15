package gateway

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"math/rand"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// oldMatch is the matcher the route index replaced, kept as the oracle.
func oldMatch(pattern, escapedPath string) (map[string]string, bool) {
	ps := strings.Split(strings.Trim(pattern, "/"), "/")
	xs := strings.Split(strings.Trim(escapedPath, "/"), "/")
	if len(ps) != len(xs) {
		return nil, false
	}
	params := map[string]string{}
	for i := range ps {
		seg, err := url.PathUnescape(xs[i])
		if err != nil {
			return nil, false
		}
		if strings.HasPrefix(ps[i], "{") && strings.HasSuffix(ps[i], "}") {
			if seg == "" {
				return nil, false
			}
			params[ps[i][1:len(ps[i])-1]] = seg
		} else if ps[i] != seg {
			return nil, false
		}
	}
	return params, true
}

// oldLookup is ServeHTTP's former linear scan.
func oldLookup(routes []*Route, method, escapedPath string) (*Route, map[string]string, bool) {
	methodSeen := false
	for _, rt := range routes {
		if p, ok := oldMatch(rt.Path, escapedPath); ok {
			methodSeen = true
			if rt.Method == method {
				return rt, p, true
			}
		}
	}
	return nil, nil, methodSeen
}

func oldPublic(routes []*Route, method, escapedPath string) bool {
	for _, rt := range routes {
		if rt.Public && rt.Method == method {
			if _, ok := oldMatch(rt.Path, escapedPath); ok {
				return true
			}
		}
	}
	return false
}

// registeredRoutes finds every gateway.Route literal in the repository
// with a literal Method and Path, in source order.
func registeredRoutes(t testing.TB) []*Route {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	var out []*Route
	fset := token.NewFileSet()
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", ".claude", "node_modules", "web", "testdata", "vendor":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(p)
		if err != nil || !strings.Contains(string(src), "Route{") {
			return err
		}
		f, err := parser.ParseFile(fset, p, src, 0)
		if err != nil {
			return nil
		}
		ast.Inspect(f, func(n ast.Node) bool {
			cl, ok := n.(*ast.CompositeLit)
			if !ok {
				return true
			}
			name := ""
			switch x := cl.Type.(type) {
			case *ast.SelectorExpr:
				name = x.Sel.Name
			case *ast.Ident:
				name = x.Name
			}
			if name != "Route" {
				return true
			}
			rt := &Route{}
			for _, e := range cl.Elts {
				kv, ok := e.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				k, _ := kv.Key.(*ast.Ident)
				if k == nil {
					continue
				}
				switch k.Name {
				case "Method", "Path":
					lit, ok := kv.Value.(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						continue
					}
					v, _ := strconv.Unquote(lit.Value)
					if k.Name == "Method" {
						rt.Method = v
					} else {
						rt.Path = v
					}
				case "Public":
					if id, ok := kv.Value.(*ast.Ident); ok && id.Name == "true" {
						rt.Public = true
					}
				}
			}
			if rt.Method != "" && strings.HasPrefix(rt.Path, "/") {
				out = append(out, rt)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// requestPaths derives request paths from a pattern: params filled with
// plain, escaped, slash-carrying, empty and invalid values, plus slash and
// case variants.
func requestPaths(pattern string) []string {
	segs := strings.Split(strings.Trim(pattern, "/"), "/")
	values := []string{"x1", "a%2Fb", "acp%2Fs%2Ftool", "", "%zz", "h%C3%A9", "%7Bid%7D", "a+b", "agents"}
	var out []string
	build := func(f func(i int, s string) string) string {
		xs := make([]string, len(segs))
		for i, s := range segs {
			xs[i] = f(i, s)
		}
		return "/" + strings.Join(xs, "/")
	}
	isParam := func(s string) bool { return strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}") }
	for _, v := range values {
		out = append(out, build(func(_ int, s string) string {
			if isParam(s) {
				return v
			}
			return s
		}))
	}
	// the pattern itself (a literal "{id}"), escaped statics, a changed
	// static, extra and missing segments, trailing and doubled slashes
	out = append(out, pattern, pattern+"/", "//"+strings.TrimPrefix(pattern, "/"), pattern+"/extra", strings.ToUpper(pattern))
	out = append(out, build(func(_ int, s string) string { return url.PathEscape(s) }))
	out = append(out, build(func(i int, s string) string {
		if i == len(segs)-1 && !isParam(s) && s != "" {
			return "%" + strconv.FormatInt(int64(s[0]), 16) + s[1:]
		}
		if isParam(s) {
			return "p"
		}
		return s
	}))
	if i := strings.LastIndex(pattern, "/"); i > 0 {
		out = append(out, pattern[:i])
	}
	out = append(out, build(func(i int, s string) string {
		if i == len(segs)-1 {
			return s + "x"
		}
		if isParam(s) {
			return "q"
		}
		return s
	}))
	return out
}

func TestRouteIndexMatchesLinearScan(t *testing.T) {
	routes := registeredRoutes(t)
	if len(routes) < 200 {
		t.Fatalf("found only %d routes", len(routes))
	}
	t.Logf("%d registered routes", len(routes))
	// overlapping patterns registered in both orders, a root route, odd
	// segments and duplicates
	extra := []*Route{
		{Method: "GET", Path: "/api/x/{id}"}, {Method: "GET", Path: "/api/x/static"},
		{Method: "POST", Path: "/api/x/static"}, {Method: "GET", Path: "/api/x/{other}"},
		{Method: "GET", Path: "/api/y/static"}, {Method: "GET", Path: "/api/y/{id}"},
		{Method: "GET", Path: "/{any}/y/z"}, {Method: "GET", Path: "/"}, {Method: "GET", Path: "/api/{}"},
		{Method: "GET", Path: "/api/{a}/{a}"}, {Method: "GET", Path: "/api/{x"}, {Method: "PUT", Path: "api/noslash/"},
		{Method: "GET", Path: "/api/x/static", Public: true},
		{Method: "GET", Path: "/api/a/b/c/d/e/f/g/h/{id}", Public: true},
	}
	all := append(append([]*Route{}, routes...), extra...)
	var paths []string
	seen := map[string]bool{}
	for _, rt := range all {
		for _, p := range requestPaths(rt.Path) {
			if !seen[p] {
				seen[p] = true
				paths = append(paths, p)
			}
		}
	}
	paths = append(paths, "/", "", "//", "/api", "/api/", "/%", "/api/%2", "/nope/x/y")
	methods := []string{"GET", "POST", "PATCH", "HEAD"}
	rng := rand.New(rand.NewSource(1))
	orders := [][]*Route{all}
	for i := 0; i < 1; i++ {
		o := append([]*Route{}, all...)
		rng.Shuffle(len(o), func(i, j int) { o[i], o[j] = o[j], o[i] })
		orders = append(orders, o)
	}
	checks := 0
	for _, order := range orders {
		ix := buildIndex(order)
		for _, p := range paths {
			for _, m := range methods {
				wr, wp, ws := oldLookup(order, m, p)
				gr, gp, gs := ix.lookup(m, p)
				if wr != gr || ws != gs || !reflect.DeepEqual(wp, gp) {
					t.Fatalf("%s %q: index (%v %v %v) != linear (%v %v %v)", m, p, gr, gp, gs, wr, wp, ws)
				}
				if oldPublic(order, m, p) != ix.public(m, p) {
					t.Fatalf("public %s %q differs", m, p)
				}
				checks++
			}
		}
	}
	t.Logf("%d lookups compared", checks)
}

func TestRouteIndexFollowsHandleAndUndo(t *testing.T) {
	g := &Gateway{tokens: map[string]string{}, hub: NewHub()}
	add := func(rt Route) func() {
		rp := &rt
		g.mu.Lock()
		g.routes = append(g.routes, rp)
		g.idx = nil
		g.mu.Unlock()
		return func() {
			g.mu.Lock()
			for i, x := range g.routes {
				if x == rp {
					g.routes = append(g.routes[:i:i], g.routes[i+1:]...)
					g.idx = nil
				}
			}
			g.mu.Unlock()
		}
	}
	undo := add(Route{Method: "GET", Path: "/api/a/{id}"})
	if rt, _, _ := g.index().lookup("GET", "/api/a/1"); rt == nil {
		t.Fatal("not found")
	}
	undo()
	if rt, _, seen := g.index().lookup("GET", "/api/a/1"); rt != nil || seen {
		t.Fatal("removed route still matches")
	}
}

func BenchmarkRouteLookup(b *testing.B) {
	routes := registeredRoutes(b)
	paths := []string{"/api/agents/a1/messages", "/api/approvals/acp%2Fs%2Ftool", "/api/teams/t1", "/api/nope/x"}
	for _, r := range routes[len(routes)-5:] {
		paths = append(paths, strings.NewReplacer("{", "", "}", "").Replace(r.Path))
	}
	b.Run(fmt.Sprintf("linear/routes=%d", len(routes)), func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			p := paths[i%len(paths)]
			oldLookup(routes, "GET", p)
		}
	})
	b.Run(fmt.Sprintf("index/routes=%d", len(routes)), func(b *testing.B) {
		ix := buildIndex(routes)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			p := paths[i%len(paths)]
			ix.lookup("GET", p)
		}
	})
}

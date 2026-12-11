package gateway

import (
	"net/url"
	"strings"
)

// Route lookup. A request path matches a pattern segment by segment on its
// escaped form, so a parameter may contain an encoded "/" (%2F), as
// approval call ids do ("acp/<session>/<tool>", "<run>/<step>"). Each
// escaped segment is unescaped, then compared with a static pattern
// segment, or bound to a {param} segment (never to an empty one). A path
// with an invalid escape matches nothing. Leading and trailing slashes do
// not count.
//
// The first registered route that matches path and method wins; when none
// does, a route matching only the path makes the answer 405. The index
// below keeps that order: it only skips routes that cannot match (other
// segment count, other static segment at the indexed position), and the
// candidates it returns are in registration order.

type compiledRoute struct {
	rt    *Route
	order int
	segs  []string // static value, or the param name when param[i]
	param []bool
}

// routeBucket holds the routes of one segment count, indexed by the
// segment at pos (1 when there are at least two segments: the first is
// "api" for nearly every route).
type routeBucket struct {
	pos    int
	static map[string][]*compiledRoute // routes with a static segment at pos
	wild   []*compiledRoute            // routes with a param at pos
}

// routeIndex is immutable once built; Handle and its undo replace it.
type routeIndex struct {
	byLen map[int]*routeBucket
}

func compileRoute(rt *Route, order int) *compiledRoute {
	ps := strings.Split(strings.Trim(rt.Path, "/"), "/")
	c := &compiledRoute{rt: rt, order: order, segs: ps, param: make([]bool, len(ps))}
	for i, p := range ps {
		if strings.HasPrefix(p, "{") && strings.HasSuffix(p, "}") {
			c.param[i] = true
			c.segs[i] = p[1 : len(p)-1]
		}
	}
	return c
}

func buildIndex(routes []*Route) *routeIndex {
	ix := &routeIndex{byLen: map[int]*routeBucket{}}
	for i, rt := range routes {
		c := compileRoute(rt, i)
		n := len(c.segs)
		b := ix.byLen[n]
		if b == nil {
			b = &routeBucket{static: map[string][]*compiledRoute{}}
			if n > 1 {
				b.pos = 1
			}
			ix.byLen[n] = b
		}
		if c.param[b.pos] {
			b.wild = append(b.wild, c)
		} else {
			b.static[c.segs[b.pos]] = append(b.static[c.segs[b.pos]], c)
		}
	}
	return ix
}

// splitPath splits and unescapes an escaped request path once.
func splitPath(escapedPath string) ([]string, bool) {
	xs := strings.Split(strings.Trim(escapedPath, "/"), "/")
	for i, x := range xs {
		if strings.IndexByte(x, '%') < 0 {
			continue
		}
		s, err := url.PathUnescape(x)
		if err != nil {
			return nil, false
		}
		xs[i] = s
	}
	return xs, true
}

func (c *compiledRoute) matches(xs []string) bool {
	for i, s := range c.segs {
		if c.param[i] {
			if xs[i] == "" {
				return false
			}
		} else if s != xs[i] {
			return false
		}
	}
	return true
}

func (c *compiledRoute) params(xs []string) map[string]string {
	m := map[string]string{}
	for i, s := range c.segs {
		if c.param[i] {
			m[s] = xs[i]
		}
	}
	return m
}

// each calls f with the routes that may match xs, in registration order,
// until f returns false.
func (ix *routeIndex) each(xs []string, f func(c *compiledRoute) bool) {
	b := ix.byLen[len(xs)]
	if b == nil {
		return
	}
	st, wd := b.static[xs[b.pos]], b.wild
	for len(st) > 0 || len(wd) > 0 {
		var c *compiledRoute
		if len(wd) == 0 || (len(st) > 0 && st[0].order < wd[0].order) {
			c, st = st[0], st[1:]
		} else {
			c, wd = wd[0], wd[1:]
		}
		if !f(c) {
			return
		}
	}
}

// lookup finds the route for method and path, and whether any route
// matches the path at all (for 405).
func (ix *routeIndex) lookup(method, escapedPath string) (rt *Route, params map[string]string, pathSeen bool) {
	xs, ok := splitPath(escapedPath)
	if !ok {
		return nil, nil, false
	}
	ix.each(xs, func(c *compiledRoute) bool {
		if !c.matches(xs) {
			return true
		}
		pathSeen = true
		if c.rt.Method == method {
			rt, params = c.rt, c.params(xs)
			return false
		}
		return true
	})
	return rt, params, pathSeen
}

// public reports whether a public route serves method and path.
func (ix *routeIndex) public(method, escapedPath string) bool {
	xs, ok := splitPath(escapedPath)
	if !ok {
		return false
	}
	found := false
	ix.each(xs, func(c *compiledRoute) bool {
		if c.rt.Public && c.rt.Method == method && c.matches(xs) {
			found = true
		}
		return !found
	})
	return found
}

// index returns the current route index, building it after a change.
func (g *Gateway) index() *routeIndex {
	g.mu.RLock()
	ix := g.idx
	g.mu.RUnlock()
	if ix != nil {
		return ix
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.idx == nil {
		g.idx = buildIndex(g.routes)
	}
	return g.idx
}

package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/sandbox"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/internal/netproxy"
	"github.com/hedeqiang/crewbase/internal/textutil"
	"github.com/hedeqiang/crewbase/kernel"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// MaxTools bounds how many tools one server may register.
const MaxTools = 256

// InheritEnv is the host environment passed to stdio servers; everything
// else (API keys, tokens) stays out unless the server's env adds it.
var InheritEnv = []string{"PATH", "HOME", "USER", "LOGNAME", "LANG", "LC_ALL", "LC_CTYPE", "TERM", "TMPDIR", "SHELL", "TZ"}

// conn is one enabled server's supervised connection.
type conn struct {
	s       *Service
	e       *entry
	srv     Server
	ctx     *kernel.Context
	settled chan struct{} // closed after the first connection attempt
	settle  sync.Once
	refresh chan struct{}
	// readOnly: the scoped agent was read-only when this connection
	// started (its sandbox policy is read-only).
	readOnly bool

	wake      chan struct{}
	changed   chan struct{}
	inUse     int
	lastUsed  time.Time
	sleepable bool
	instMu    sync.Mutex // serializes list installation and filter changes
	filter    *ToolFilter

	mu       sync.Mutex
	st       Status
	cur      *session
	infos    []ToolInfo
	toolCtx  *kernel.Context
	bindings map[string]toolBinding
	list     []*sdk.Tool // the last tool list installed (for filter changes)
}

func newConn(s *Service, e *entry, srv Server, ctx *kernel.Context) *conn {
	c := &conn{wake: make(chan struct{}, 1), changed: make(chan struct{}), s: s, e: e, srv: srv, ctx: ctx, settled: make(chan struct{}), refresh: make(chan struct{}, 1), filter: srv.Tools.clone()}
	c.st = Status{State: StateConnecting, Since: time.Now().UTC()}
	ctx.Defer(func() { s.detach(e, c) })
	// Runs after the supervising goroutine returned: drops the tools even
	// if they were installed after Dispose snapshotted the children.
	ctx.Defer(func() {
		c.mu.Lock()
		tc := c.toolCtx
		c.toolCtx, c.infos, c.bindings = nil, nil, nil
		c.mu.Unlock()
		if tc != nil {
			tc.Dispose()
		}
	})
	return c
}

func (c *conn) start() {
	c.s.emit(c.srv.Name)
	// supervised: a panic in the connection loop reconnects after a
	// backoff instead of leaving the server dead until restart
	c.ctx.GoLoop("mcp/"+c.srv.Name, kernel.Supervised(c.run))
}

func (c *conn) status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.st
}

func (c *conn) toolInfos() []ToolInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]ToolInfo{}, c.infos...)
}

func (c *conn) session() *session {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cur
}

func (c *conn) setStatus(fn func(*Status)) {
	c.mu.Lock()
	fn(&c.st)
	c.signalLocked()
	c.mu.Unlock()
	c.s.emit(c.srv.Name)
}

func (c *conn) setError(err error) {
	c.setStatus(func(st *Status) {
		st.State, st.Error, st.PID, st.Tasks, st.Since = StateError, err.Error(), 0, false, time.Now().UTC()
	})
}

func (c *conn) onListChanged() {
	select {
	case c.refresh <- struct{}{}:
	default:
	}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// run supervises the connection: connect, install tools, serve until the
// session ends, then reconnect with exponential backoff.
func (c *conn) run(ctx context.Context) {
	defer func() {
		// a panic mid-session: close the live session so the restarted
		// loop does not leak it, then let GoLoop log and restart
		if p := recover(); p != nil {
			c.mu.Lock()
			cur := c.cur
			c.cur = nil
			c.mu.Unlock()
			if cur != nil {
				cur.close()
			}
			panic(p)
		}
	}()
	if c.restoreCatalog() && !c.waitDemand(ctx) {
		return
	}
	backoff := c.s.t.backoffMin
	grow := func() {
		backoff *= 2
		if backoff > c.s.t.backoffMax {
			backoff = c.s.t.backoffMax
		}
	}
	for ctx.Err() == nil {
		c.setStatus(func(st *Status) { st.State, st.Error = StateConnecting, "" })
		sess, list, err := c.connect(ctx)
		if ctx.Err() != nil {
			if sess != nil {
				sess.close()
			}
			return
		}
		if err != nil {
			c.ctx.Log().Warn("mcp: connect failed", "server", c.srv.Name, "err", err)
			c.setError(err)
			c.settle.Do(func() { close(c.settled) })
			if !sleepCtx(ctx, backoff) {
				return
			}
			grow()
			continue
		}
		c.install(list, sess)
		c.setStatus(func(st *Status) {
			st.State, st.Error, st.RefreshError, st.PID, st.Enforcement, st.Tasks, st.Since = StateReady, "", "", sess.pid, sess.enforcement, sess.tasks, time.Now().UTC()
		})
		c.settle.Do(func() { close(c.settled) })
		up := time.Now()
		slept := c.serve(ctx, sess)
		c.mu.Lock()
		c.cur = nil
		c.mu.Unlock()
		sess.close()
		if ctx.Err() != nil {
			return
		}
		if slept {
			if !c.waitDemand(ctx) {
				return
			}
			continue
		}
		// Tools stay registered (answering "not connected") until the
		// server is back: the model keeps a stable tool list.
		c.setError(fmt.Errorf("connection lost: %s", sess.exitReason()))
		if time.Since(up) > 30*time.Second {
			backoff = c.s.t.backoffMin
		}
		if !sleepCtx(ctx, backoff) {
			return
		}
		grow()
	}
}

func (c *conn) connect(ctx context.Context) (*session, []*sdk.Tool, error) {
	ws, err := c.s.workdir(c.srv)
	if err != nil {
		return nil, nil, err
	}
	timeout := c.s.t.connect
	if c.srv.OAuth != nil {
		timeout = loginTimeout // the person may have to sign in first
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	sess, err := c.s.dialFor(cctx, c, c.srv, ws, c.onListChanged)
	if err != nil {
		return nil, nil, err
	}
	list, err := listTools(cctx, sess.cs)
	if err != nil {
		sess.close()
		return nil, nil, sess.scrubErr(fmt.Errorf("tools/list: %w", err))
	}
	return sess, list, nil
}

func (c *conn) serve(ctx context.Context, sess *session) bool {
	var idle <-chan time.Time
	if c.srv.IdleSeconds > 0 {
		ticker := time.NewTicker(min(time.Minute, time.Duration(c.srv.IdleSeconds)*time.Second))
		defer ticker.Stop()
		idle = ticker.C
	}
	done := make(chan struct{})
	go func() {
		_ = sess.cs.Wait()
		close(done)
	}()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-done:
			return false
		case <-sess.exited:
			return false
		case now := <-idle:
			if c.idle(now) {
				return true
			}
		case <-c.refresh:
			rctx, cancel := context.WithTimeout(ctx, c.s.t.connect)
			list, err := listTools(rctx, sess.cs)
			cancel()
			if err != nil {
				// A failed refresh keeps the previous tool list.
				msg := sess.scrubErr(err).Error()
				c.ctx.Log().Warn("mcp: tools refresh failed; keeping previous tools", "server", c.srv.Name, "err", msg)
				c.setStatus(func(st *Status) { st.RefreshError = msg })
				continue
			}
			c.install(list, sess)
			c.setStatus(func(st *Status) { st.RefreshError = "" })
		}
	}
}

// setFilter applies a new tool filter, re-registering the last list.
func (c *conn) setFilter(f *ToolFilter) {
	// Take the snapshot *after* any wake/refresh published the new list.
	// Otherwise a waiting filter change can reinstall the pre-wake catalog.
	c.instMu.Lock()
	defer c.instMu.Unlock()
	c.filter = f.clone()
	c.mu.Lock()
	list, sess := c.list, c.cur
	c.mu.Unlock()
	if list != nil {
		c.installLocked(list, sess, false)
	}
}

// install replaces the registered tools with list (plus the resource /
// prompt tools when sess advertises them), keeping those the server's
// tool filter lets through.
func (c *conn) install(list []*sdk.Tool, sess *session) {
	c.instMu.Lock()
	defer c.instMu.Unlock()
	c.installLocked(list, sess, sess != nil)
}

// Only a new tools/list response may replace the active session or renew
// the catalog age. A local filter edit must do neither.
func (c *conn) installLocked(list []*sdk.Tool, sess *session, fresh bool) {
	srv := c.srv
	srv.Tools = c.filter
	infos := describe(srv, list)
	bindings := make(map[string]toolBinding, len(infos))
	roots := GrantedRoots(srv)
	// Register the new list first, then drop the old one: the scoped
	// registry lets the newest registration of a name win and disposes in
	// any order, so there is no window without the server's tools.
	tc := c.ctx.Fork("")
	for i, t := range list {
		if i >= len(infos) {
			break
		}
		info := infos[i]
		if !info.Enabled {
			continue
		}
		if info.Large { // logged once per tool, only while it is registered
			if _, seen := c.s.large.LoadOrStore(c.srv.Name+"/"+info.Original, true); !seen {
				c.ctx.Log().Warn("mcp: tool input schema is large; consider turning the tool off", "server", c.srv.Name, "tool", info.Original, "chars", info.SchemaSize)
			}
		}
		params := inputSchema(t.InputSchema)
		desc := t.Description
		if desc == "" {
			desc = t.Title
		}
		id := definitionID(info, t, roots)
		tool := &tools.Tool{
			Name:         info.Name,
			Description:  textutil.TruncateBytes(fmt.Sprintf("[MCP %s] %s", c.srv.Name, desc), 2000),
			Params:       params,
			Category:     info.Category,
			PathArgs:     PathArgs(params),
			AllowedRoots: roots,
			Unconfined:   c.srv.Transport == TransportStdio && c.srv.Trust == TrustHost,
			Teams:        teamsOf(c.srv),
			Source:       c.srv.Name,
			Execute:      c.execute(info.Original, id),
			Load:         loadTier(c.srv),
			Group:        c.srv.Name,
		}
		bindings[info.Name] = toolBinding{tool, id}
		c.s.tools.Register(tc, tool)
	}
	extra := 0
	if sess != nil {
		extra = c.installExtras(tc, sess, srv.Tools)
	}
	version := ""
	if sess != nil {
		if ir := sess.cs.InitializeResult(); ir != nil && ir.ServerInfo != nil {
			version = strings.TrimSpace(ir.ServerInfo.Version)
		}
	}
	sleepable := fresh && c.cacheCatalog(sess, list)
	c.mu.Lock()
	if fresh {
		c.sleepable = sleepable
		if c.cur != sess {
			c.cur, c.lastUsed = sess, time.Now()
		}
	}
	old := c.toolCtx
	c.toolCtx, c.infos, c.list, c.bindings = tc, infos, list, bindings
	c.st.Tools = len(bindings) + extra
	c.st.Version = version
	c.mu.Unlock()
	if old != nil {
		old.Dispose()
	}
}

func (c *conn) execute(original string, expected [32]byte) func(context.Context, tools.Call) (tools.Result, error) {
	return func(ctx context.Context, call tools.Call) (tools.Result, error) {
		sess, err := c.acquire(ctx)
		if err != nil {
			return tools.Errorf("MCP server %q: %v", c.srv.Name, err), nil
		}
		if sess == nil {
			st := c.status()
			return tools.Errorf("MCP server %q is not connected (%s); try again later", c.srv.Name, st.State), nil
		}
		defer c.release()
		args := call.Args
		if len(args) == 0 || string(args) == "null" {
			args = json.RawMessage("{}")
		}
		// the timeout stops while the server asks the person (elicit.go)
		cctx, clock, stop := newCallClock(ctx, c.s.t.call)
		defer stop()
		t, ok := c.authorized(ctx, call, sess, expected)
		if !ok {
			return tools.Errorf("MCP server %q: tool definition or access changed; discover the tool again", c.srv.Name), nil
		}
		a := &activeCall{call: call, clock: clock, started: time.Now(), category: t.Category}
		defer c.s.flight.add(c.srv.Name, a)()
		callCtx := withActive(cctx, a)
		var slot *taskSlot
		if sess.tasks { // the server may answer with a task (tasks.go)
			slot = &taskSlot{}
			callCtx = withTaskSlot(callCtx, slot)
		}
		res, err := sess.cs.CallTool(callCtx, &sdk.CallToolParams{Name: original, Arguments: args})
		if slot != nil {
			slot.close()
		}
		if err != nil {
			if context.Cause(cctx) == errCallTimeout {
				err = errCallTimeout
			}
			return tools.Errorf("MCP %s: %v", call.Name, sess.scrubErr(err)), nil
		}
		if slot != nil {
			t, terr := slot.get()
			if terr != nil {
				return tools.Errorf("MCP %s: %v", call.Name, sess.scrubErr(terr)), nil
			}
			if t != nil {
				return c.awaitTask(cctx, sess, a, t), nil
			}
		}
		if resultIsTask(res) {
			return tools.Errorf("MCP %s: the server answered with a task, which could not be read", call.Name), nil
		}
		return ConvertResult(res), nil
	}
}

// describe names and categorizes a tool list, deduplicating names that
// collide after sanitizing.
func describe(srv Server, list []*sdk.Tool) []ToolInfo {
	server := srv.Name
	seen := map[string]bool{}
	out := make([]ToolInfo, 0, len(list))
	for _, t := range list {
		if len(out) >= MaxTools {
			break
		}
		name := ToolName(server, t.Name)
		for i := 2; seen[name]; i++ {
			name = ToolName(server, fmt.Sprintf("%s_%d", t.Name, i))
		}
		seen[name] = true
		cat := Category(t.Annotations, srv.TrustAnnotations)
		if v, ok := srv.Categories[t.Name]; ok {
			cat = v
		} else if v, ok := srv.Categories[name]; ok {
			cat = v
		}
		size := 0
		if t.InputSchema != nil {
			if b, err := json.Marshal(t.InputSchema); err == nil {
				size = len(b)
			}
		}
		out = append(out, ToolInfo{Name: name, Original: t.Name, Description: t.Description, Category: cat,
			Enabled: srv.Tools.Allows(t.Name, name), SchemaSize: size, Large: size > LargeSchema})
	}
	return out
}

func listTools(ctx context.Context, cs *sdk.ClientSession) ([]*sdk.Tool, error) {
	var out []*sdk.Tool
	var seq iter.Seq2[*sdk.Tool, error] = cs.Tools(ctx, nil)
	for t, err := range seq {
		if err != nil {
			return nil, err
		}
		if t == nil {
			continue
		}
		out = append(out, t)
		if len(out) > MaxTools {
			break
		}
	}
	return out, nil
}

// ---------------------------------------------------------------- dialing

// session is one live MCP client session (and, for stdio, its process).
type session struct {
	cs          *sdk.ClientSession
	pid         int
	enforcement string
	secrets     []string
	stderr      *tailBuf
	exited      chan struct{} // closed when the process exits (never for http)
	waitErr     error
	kill        func()
	once        sync.Once
	policy      sandbox.Policy // the sandbox policy a confined server runs under
	tasks       bool           // the server runs long calls as tasks (tasks.go)
}

func (p *session) scrubErr(err error) error {
	if err == nil {
		return nil
	}
	msg := scrub(err.Error(), p.secrets)
	if msg == err.Error() {
		return err
	}
	return &scrubbedError{msg: msg, err: err}
}

// scrubbedError hides secret values in the message while keeping the
// error chain for errors.Is (e.g. sandbox.ErrUnavailable).
type scrubbedError struct {
	msg string
	err error
}

func (e *scrubbedError) Error() string { return e.msg }
func (e *scrubbedError) Unwrap() error { return e.err }

func (p *session) exitReason() string {
	var b strings.Builder
	select {
	case <-p.exited:
		if p.waitErr != nil {
			b.WriteString("process exited: " + p.waitErr.Error())
		} else {
			b.WriteString("process exited")
		}
	default:
		b.WriteString("session closed")
	}
	if p.stderr != nil {
		if t := strings.TrimSpace(p.stderr.String()); t != "" {
			b.WriteString("; stderr: " + textutil.TruncateBytes(t, 500))
		}
	}
	return scrub(b.String(), p.secrets)
}

// Session teardown timeouts (package vars so tests can shorten them without
// changing production defaults).
var (
	closeGraceWait = 2 * time.Second
	closeKillWait  = time.Second
	closeDoneWait  = 5 * time.Second
)

// close ends the session and kills the whole process tree.
func (p *session) close() {
	p.once.Do(func() {
		done := make(chan struct{})
		go func() {
			if p.cs != nil {
				_ = p.cs.Close()
			}
			close(done)
		}()
		if p.pid > 0 {
			select {
			case <-p.exited:
			case <-time.After(closeGraceWait):
				signalGroup(p.pid, syscall.SIGTERM)
				select {
				case <-p.exited:
				case <-time.After(closeKillWait):
				}
			}
			killGroup(p.pid) // stragglers in the process group
			select {
			case <-p.exited:
			case <-time.After(2 * time.Second):
			}
		}
		if p.kill != nil {
			p.kill()
		}
		select {
		case <-done:
		case <-time.After(closeDoneWait):
		}
	})
}

// workdir returns (and creates) a server's working directory.
func (s *Service) workdir(srv Server) (string, error) {
	if srv.AgentScope() != "" {
		reg := s.agents()
		if reg == nil {
			return "", fmt.Errorf("agents service not loaded (server is scoped to %s)", srv.Scope)
		}
		a, ok := reg.Get(srv.Scope)
		if !ok {
			return "", fmt.Errorf("agent %s not found", srv.Scope)
		}
		return a.Workspace(), nil
	}
	d := s.serverDir(srv.Name)
	if err := os.MkdirAll(d, 0o700); err != nil {
		return "", err
	}
	return d, nil
}

func (s *Service) newClient(server string, onChange func()) *sdk.Client {
	// forms and links the server may ask the person for (elicit.go)
	opts := &sdk.ClientOptions{Capabilities: &sdk.ClientCapabilities{Elicitation: elicitationCaps()},
		ElicitationHandler: s.elicitHandler(server)}
	if onChange != nil {
		opts.ToolListChangedHandler = func(context.Context, *sdk.ToolListChangedRequest) { onChange() }
	}
	s.skillsClientOptions(opts, onChange) // MCP skills (skills.go)
	cl := sdk.NewClient(&sdk.Implementation{Name: "crewbase", Version: "1.0.0"}, opts)
	addSkillMethods(cl)
	addTaskMethods(cl) // MCP tasks (tasks.go)
	return cl
}

// dial connects and initializes a session for srv.
func (s *Service) dial(ctx context.Context, srv Server, ws string, onChange func()) (*session, error) {
	return s.dialFor(ctx, nil, srv, ws, onChange)
}

// dialFor dials for a live connection c (nil for probes, which never sign in).
func (s *Service) dialFor(ctx context.Context, c *conn, srv Server, ws string, onChange func()) (*session, error) {
	switch srv.Transport {
	case TransportStdio:
		return s.dialStdio(ctx, srv, ws, onChange)
	case TransportHTTP:
		return s.dialHTTP(ctx, c, srv, onChange)
	}
	return nil, invalid("unknown transport %q", srv.Transport)
}

func baseEnv() []string {
	keep := map[string]bool{}
	for _, k := range InheritEnv {
		keep[k] = true
	}
	var out []string
	for _, kv := range os.Environ() {
		if k, _, ok := strings.Cut(kv, "="); ok && keep[k] {
			out = append(out, kv)
		}
	}
	// Settings › 网络代理: servers (npx, uvx…) go the same way
	return append(out, netproxy.Env()...)
}

func mergeEnv(base []string, extra map[string]string) []string {
	idx := map[string]int{}
	out := append([]string(nil), base...)
	for i, kv := range out {
		k, _, _ := strings.Cut(kv, "=")
		idx[k] = i
	}
	keys := make([]string, 0, len(extra))
	for k := range extra {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		kv := k + "=" + extra[k]
		if i, ok := idx[k]; ok {
			out[i] = kv
			continue
		}
		idx[k] = len(out)
		out = append(out, kv)
	}
	return out
}

func (s *Service) dialStdio(ctx context.Context, srv Server, ws string, onChange func()) (*session, error) {
	sess := &session{exited: make(chan struct{})}
	env, err := resolveMap(ctx, s.resolver(), srv.Env, &sess.secrets)
	if err != nil {
		return nil, err
	}
	envList := baseEnv()
	var conf sandbox.Confined
	if srv.Trust == TrustSandboxed {
		// Package managers (npx, uvx) need a writable cache, and many
		// servers write under the home folder (browsers keep profiles and
		// downloads in ~/Library, ~/.cache): point both at the server's own
		// directory, which the sandbox lets it write, unless the config
		// says otherwise. The person's real home stays read-only to it.
		cache := filepath.Join(s.serverDir(srv.Name), "cache")
		home := filepath.Join(s.serverDir(srv.Name), "home")
		for _, d := range []string{cache, home} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				return nil, err
			}
		}
		defaults := map[string]string{"HOME": home, "XDG_CACHE_HOME": cache, "npm_config_cache": filepath.Join(cache, "npm"), "UV_CACHE_DIR": filepath.Join(cache, "uv")}
		for k, v := range env {
			defaults[k] = v
		}
		env = defaults
		envList = mergeEnv(envList, env)
		sb := s.sandbox()
		if sb == nil {
			return nil, sandbox.Unavailable("no sandbox provider is loaded; refusing to start MCP server %q unconfined (trust=host opts out)", srv.Name)
		}
		roots := []string{ws}
		if sd := s.serverDir(srv.Name); sd != ws {
			roots = append(roots, sd)
		}
		roots = append(roots, GrantedRoots(srv)...)
		pol := sandbox.Policy{Mode: sandbox.ModeWorkspaceWrite, WritableRoots: roots, Network: sandbox.NetworkOpen}
		if s.agentReadOnly(srv) {
			// The agent may not write: neither may its server.
			pol = sandbox.Policy{Mode: sandbox.ModeReadOnly, Network: sandbox.NetworkOpen}
		}
		pol = pol.Normalize()
		sess.policy = pol
		conf, err = sb.Confine(ctx, srv.Command, ws, envList, pol)
		if err != nil {
			return nil, sess.scrubErr(err)
		}
		if conf.Enforcement == "" || conf.Enforcement == sandbox.EnforcementNone {
			if done := conf.Cleanup(); done != nil {
				done()
			}
			return nil, sandbox.Unavailable("sandbox %s gave no enforcement; refusing to start MCP server %q unconfined", sb.Name(), srv.Name)
		}
	} else {
		envList = mergeEnv(envList, env)
		conf = sandbox.Unconfined(srv.Command, envList)
	}
	sess.enforcement, sess.kill = conf.Enforcement, conf.Cleanup()

	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		return nil, err
	}
	sess.stderr = &tailBuf{max: 4096}
	cmd := exec.Command(conf.Argv[0], conf.Argv[1:]...)
	cmd.Dir, cmd.Env = ws, conf.Env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = inR, outW, sess.stderr
	cmd.WaitDelay = time.Second // don't hang on stderr held by grandchildren
	setGroup(cmd)
	err = cmd.Start()
	if err == nil {
		afterStart(cmd)
	}
	inR.Close()
	outW.Close()
	if err != nil {
		inW.Close()
		outR.Close()
		if sess.kill != nil {
			sess.kill()
		}
		return nil, sess.scrubErr(fmt.Errorf("start %s: %w", srv.Command[0], err))
	}
	sess.pid = cmd.Process.Pid
	go func() {
		sess.waitErr = cmd.Wait()
		close(sess.exited)
	}()
	cs, err := s.newClient(srv.Name, onChange).Connect(ctx, taskTransport{&sdk.IOTransport{Reader: outR, Writer: inW}}, nil)
	if err != nil {
		inW.Close()
		outR.Close()
		sess.close()
		return nil, errors.New(scrub(fmt.Sprintf("initialize: %v (%s)", err, sess.exitReason()), sess.secrets))
	}
	sess.cs = cs
	sess.tasks = declaresTasks(cs)
	return sess, nil
}

// headerTransport adds resolved headers to every request.
type headerTransport struct {
	base    http.RoundTripper
	headers map[string]string
}

func (h *headerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	for k, v := range h.headers {
		r.Header.Set(k, v)
	}
	return h.base.RoundTrip(r)
}

func (s *Service) dialHTTP(ctx context.Context, c *conn, srv Server, onChange func()) (*session, error) {
	sess := &session{exited: make(chan struct{})} // never closed: no process
	cr := s.resolver()
	hdrs, err := resolveMap(ctx, cr, srv.Headers, &sess.secrets)
	if err != nil {
		return nil, err
	}
	u, err := resolveValue(ctx, cr, srv.URL)
	if err != nil {
		return nil, fmt.Errorf("url: %w", err)
	}
	if u != srv.URL {
		sess.secrets = append(sess.secrets, u)
	}
	base := http.DefaultTransport
	hc := &http.Client{}
	if s.HTTPClient != nil {
		*hc = *s.HTTPClient
		if s.HTTPClient.Transport != nil {
			base = s.HTTPClient.Transport
		}
	}
	hc.Transport = &taskHTTP{base: &headerTransport{base: base, headers: hdrs}}
	t := &sdk.StreamableClientTransport{Endpoint: u, HTTPClient: hc}
	if srv.OAuth != nil {
		if c == nil {
			return nil, errors.New("this server signs in with OAuth; save it to sign in")
		}
		h, err := c.oauthHandler(ctx)
		if err != nil {
			return nil, err
		}
		t.OAuthHandler = h
	}
	cs, err := s.newClient(srv.Name, onChange).Connect(ctx, t, nil)
	if err != nil {
		return nil, sess.scrubErr(fmt.Errorf("initialize: %w", err))
	}
	sess.cs = cs
	sess.tasks = declaresTasks(cs)
	return sess, nil
}

// tailBuf keeps the last max bytes written (stderr of a server).
type tailBuf struct {
	mu  sync.Mutex
	max int
	b   []byte
}

func (t *tailBuf) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > t.max {
		t.b = append([]byte(nil), t.b[len(t.b)-t.max:]...)
	}
	return len(p), nil
}

func (t *tailBuf) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.b)
}

// teamsOf limits a team-shared server's tools to that team.
func teamsOf(srv Server) []string {
	if srv.teamScoped() {
		return []string{srv.TeamOfScope()}
	}
	return nil
}

package primary

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/subagent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
)

func TestNodeIdempotentOfflineWork(t *testing.T) {
	s := openTestPrimary(t, t.TempDir())
	m := mock.New("test", 0)
	var calls atomic.Int32
	accept := make(chan struct{})
	started := make(chan struct{}, 1)
	m.Script = func(r llm.Request) (llm.Response, error) {
		calls.Add(1)
		if len(r.Tools)+len(r.NativeTools) != 0 || len(r.Messages) != 1 {
			t.Error("node got unexpected context")
		}
		started <- struct{}{}
		<-accept
		return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "42"), StopReason: "end"}, nil
	}
	if err := kernel.Use[*llm.Registry](s.c, llm.ServiceKey).Register(s.c, m); err != nil {
		t.Fatal(err)
	}
	n := &nodeService{c: s.c, cfg: nodeConfig{Model: "test/default", Daily: 1}, path: filepath.Join(t.TempDir(), "jobs.json"), ledger: nodeLedger{Items: map[string]nodeReceipt{}}, running: map[string]context.CancelFunc{}}
	req := nodeRequest{ID: fingerprint("work"), Op: "submit", Brief: "calculate", Expires: time.Now().Add(time.Hour).Unix()}
	r, err := n.handle(req)
	if err != nil || r.Status != "running" {
		t.Fatal(r, err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		close(accept)
		t.Fatal("node did not start")
	}
	again, err := n.handle(req)
	if err != nil || again.Status != "running" || calls.Load() != 1 {
		t.Error(again, err)
	}
	changed := req
	changed.Brief = "different"
	if _, err := n.handle(changed); err == nil {
		t.Error("changed request reused id")
	}
	limited := req
	limited.ID = fingerprint("other")
	if got, _ := n.handle(limited); got.Status != "limited" {
		t.Error("quota ignored")
	}
	close(accept)
	until := time.Now().Add(4 * time.Second)
	for time.Now().Before(until) {
		result, err := n.handle(nodeRequest{Op: "get", ID: req.ID})
		if err != nil {
			t.Fatal(err)
		}
		if result.Status == "completed" {
			again, _ := n.handle(req)
			if again.Text != "42" || calls.Load() != 1 {
				t.Fatal("receipt replay", again)
			}
			if _, err := remoteResult(result, []string{"answer:43"}); err == nil {
				t.Fatal("accepted wrong result")
			}
			if _, err := remoteResult(result, []string{"answer:42"}); err != nil {
				t.Fatal(err)
			}
			if got, err := n.handle(nodeRequest{Op: "cancel", ID: req.ID}); err != nil || got.Status != "cancelled" || got.Text != "" {
				t.Fatal(got, err)
			}
			if got, _ := n.handle(req); got.Status != "cancelled" {
				t.Fatal("resurrected cancelled task")
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no receipt")
}
func TestNodeScopeAndCredential(t *testing.T) {
	req := httptest.NewRequest("POST", nodePath, nil)
	r := &gateway.Request{HTTP: req}
	n := nodeService{cfg: nodeConfig{Key: fingerprint("not a real key")}}
	req.RemoteAddr = "127.0.0.1:12345"
	if n.validate(r) == nil {
		t.Fatal("accepted missing key")
	}
	req.Header.Set(nodeHeader, n.cfg.Key)
	if n.validate(r) != nil {
		t.Fatal("valid local worker refused")
	}
	req.Header.Set("Origin", "https://example.org")
	if n.validate(r) == nil {
		t.Fatal("accepted a browser origin")
	}
	req.Header.Del("Origin")
	req.RemoteAddr = "192.0.2.1:12345"
	if n.validate(r) == nil {
		t.Fatal("accepted remote connection")
	}
	a := assignment{Task: "only this", contract: contract{Words: []string{"PRIVATE"}}, Checks: []string{"json:ok"}}
	b, err := remoteBrief(a)
	if err != nil || strings.Contains(b, "PRIVATE") {
		t.Fatal(b, err)
	}
	a.Checks = []string{"tool:bash"}
	if _, err := remoteBrief(a); err == nil {
		t.Fatal("remote tool requirement accepted")
	}
	d := t.TempDir()
	if err := os.WriteFile(filepath.Join(d, "primary-peer.json"), []byte(`{"port":80,"key":"short"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadNodeConfig(d, "primary-peer.json"); err == nil {
		t.Fatal("weak key")
	}
}
func TestPeerRefusesRedirect(t *testing.T) {
	var followed atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { followed.Store(true) }))
	defer other.Close()
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	defer local.Close()
	u, _ := url.Parse(local.URL)
	port, _ := strconv.Atoi(u.Port())
	cfg := nodeConfig{Port: port, Key: fingerprint("testing")}
	resp, err := cfg.exchange(t.Context(), nodeRequest{Op: "get", ID: "test"})
	if err != nil || resp.Status != "refused" || followed.Load() {
		t.Fatal(resp, err)
	}
}

func TestRemoteWaitAndRevocation(t *testing.T) {
	var cancelled atomic.Bool
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req nodeRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		if req.Op == "cancel" {
			cancelled.Store(true)
		}
		_ = json.NewEncoder(w).Encode(nodeReply{Status: "running"})
	}))
	defer local.Close()
	u, _ := url.Parse(local.URL)
	port, _ := strconv.Atoi(u.Port())
	s := backgroundEnv(t, t.TempDir(), func(r subagent.Request) subagent.Result {
		t.Error("should not review cancelled work")
		return subagent.Result{}
	})
	s.peer = &nodeConfig{Port: port, Key: fingerprint("peer")}
	setRemote := func(enabled bool) {
		t.Helper()
		_, err := s.update(action{Action: "settings", Settings: Settings{Parallel: 1, Remote: enabled}})
		if err != nil {
			t.Fatal(err)
		}
	}
	setRemote(true)
	ss, _ := s.a.Session()
	res, err := s.coordinate(t.Context(), tools.Call{Agent: s.a.ID(), Session: ss, Args: []byte(`{"background":true,"remote":true,"tasks":[{"id":"x","task":"compute 7 times 6"}]}`)})
	if err != nil || res.IsError {
		t.Fatal(res, err)
	}
	j := s.snapshot().Jobs[0]
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	s.active.Store(j.ID, stop)
	done := make(chan struct{})
	go func() { defer close(done); s.runWork(ctx, j) }()
	for end := time.Now().Add(3 * time.Second); !s.snapshot().Jobs[0].Accepted; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("missing acknowledgement")
		}
	}
	d := s.Overview(true).Jobs[0]
	if d.Peer != "" || d.Scope != "" || d.Ticket != 0 {
		t.Fatal("private state disclosed")
	}
	slotCtx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	if !s.acquire(slotCtx, true) {
		t.Fatal("peer used the only local execution slot")
	}
	s.release(true)
	setRemote(false)
	setRemote(true)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("revoked task still active")
	}
	got := s.snapshot().Jobs[0]
	if !cancelled.Load() || got.Pending || got.Status != "cancelled" || s.allowedWork(j) {
		t.Fatal("revocation did not stick", got)
	}
}

//go:build live

package live

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

func TestPrimaryNodeReconnect(t *testing.T) {
	server, client := t.TempDir(), t.TempDir()
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	key := hex.EncodeToString(raw)
	put := func(root, file string, v any) {
		t.Helper()
		data, _ := json.Marshal(v)
		if err := os.WriteFile(filepath.Join(root, file), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	put(server, "primary-worker.json", map[string]any{"key": key, "model": toolModel, "daily": 2})
	worker, _ := startPrimary(t, server)
	g := kernel.Use[*gateway.Gateway](worker.h.Root(), gateway.ServiceKey)
	endpoint, _ := url.Parse("http://" + g.Addr())
	proxy := httputil.NewSingleHostReverseProxy(endpoint)
	var online atomic.Bool
	var submissions atomic.Int32
	// Model a private tunnel that drops after the first receipt.
	tunnel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		var req struct{ Op, Brief string }
		if err := json.Unmarshal(b, &req); err != nil {
			t.Error(err)
			return
		}
		if req.Op == "submit" {
			submissions.Add(1)
			if strings.Contains(req.Brief, "PRIVATE_MARKER") {
				t.Error("original request forwarded")
			}
		} else if !online.Load() {
			_, _ = w.Write([]byte(`{"status":"busy"}`))
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(b))
		proxy.ServeHTTP(w, r)
	}))
	defer tunnel.Close()
	u, _ := url.Parse(tunnel.URL)
	port, _ := strconv.Atoi(u.Port())
	put(client, "primary-peer.json", map[string]any{"key": key, "port": port})
	e, p := startPrimary(t, client)
	primaryAction(t, e, `{"action":"settings","settings":{"parallel":2,"review":true,"remote":true}}`)
	ownerAsk(t, p.Assistant(), `Explicitly use the remote node to do background work. Call coordinate exactly once with {"background":true,"remote":true,"tasks":[{"id":"a","agent":"temporary","task":"Multiply 31 by 17. Reply with just the number.","checks":["answer:527"]}]}. Just acknowledge queueing. Do not forward this private note: PRIVATE_MARKER`)
	until := func(label string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(65 * time.Second); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
			if ok() {
				return
			}
		}
		t.Fatalf("%s timed out, submissions=%d jobs=%+v", label, submissions.Load(), p.Overview(true).Jobs)
	}
	until("accept", func() bool { v := p.Overview(true); return len(v.Jobs) == 1 && v.Jobs[0].Accepted })
	e.h.Close()
	until("standalone worker receipt", func() bool {
		data, _ := os.ReadFile(filepath.Join(server, "primary-receipts.json"))
		return bytes.Contains(data, []byte(`"status":"completed"`)) && bytes.Contains(data, []byte("527"))
	})
	online.Store(true)
	e, p = startPrimary(t, client)
	until("review and delivery", func() bool {
		v := p.Overview(true)
		if len(v.Jobs) != 1 || !v.Jobs[0].Reviewed || v.Jobs[0].Status != "completed" || v.Jobs[0].Pending || !p.Assistant().Idle() {
			return false
		}
		ss, _ := p.Assistant().Session()
		var in agent.Input
		count := 0
		for _, ev := range ss.Events() {
			if ev.Type == session.TypeInputQueued && ev.Decode(&in) == nil && strings.HasPrefix(in.Tag, "primary-report:") {
				count++
			}
		}
		return count == 1
	})
	if submissions.Load() != 1 {
		t.Fatal("submitted again after restart")
	}
	t.Log("one remote submission, offline receipt, local review and one delivery")
	e.h.Close()
	worker.h.Close()
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	key = hex.EncodeToString(raw)
	put(client, "primary-peer.json", map[string]any{"key": key, "port": port})
	put(server, "primary-worker.json", map[string]any{"key": key, "model": toolModel, "daily": 2})
	_, p = startPrimary(t, client)
	v := p.Overview(true)
	if !v.CanRemote || v.Settings.Remote {
		t.Fatal("new node inherited opt-in")
	}
	startPrimary(t, server)
	data, err := os.ReadFile(filepath.Join(server, "primary-receipts.json"))
	if err != nil || !bytes.Contains(data, []byte(`"items":{}`)) {
		t.Fatal("old receipts still accessible after rotating key", err)
	}
	t.Log("key rotation disabled the prior grant and removed previous receipts")
}

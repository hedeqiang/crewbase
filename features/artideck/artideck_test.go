package artideck

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/internal/npmruntime"
	"github.com/hedeqiang/crewbase/features/openartifact"
	"github.com/hedeqiang/crewbase/kernel"
)

func makeFakeTarball(t *testing.T, pkgName, scriptBody string) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	files := map[string]string{
		"package/package.json":  fmt.Sprintf(`{"name":%q,"version":"1.2.3","bin":{"adeck":"bin/ryugi.cjs"}}`, pkgName),
		"package/bin/ryugi.cjs": scriptBody,
	}
	for name, body := range files {
		hdr := &tar.Header{
			Name: name,
			Mode: 0o755,
			Size: int64(len(body)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	raw := buf.Bytes()
	sum := sha512.Sum512(raw)
	return raw, "sha512-" + base64.StdEncoding.EncodeToString(sum[:])
}

func TestParseEnvelope(t *testing.T) {
	raw := "Preparing local artifact storage\nWaiting for lock\n" +
		`{"schema":"ryugi.cli/v1","command":"start","outcome":"success","data":{"status":"running","localUrl":"http://localhost:27319/document/abc"}}` + "\n"
	env, ok := parseEnvelope(raw)
	if !ok {
		t.Fatal("expected parseEnvelope to find ryugi.cli/v1 line")
	}
	if env.Command != "start" || env.Outcome != "success" {
		t.Fatalf("unexpected envelope: %+v", env)
	}
	var data map[string]any
	if err := json.Unmarshal(env.Data, &data); err != nil || data["localUrl"] != "http://localhost:27319/document/abc" {
		t.Fatalf("unexpected data: %s", string(env.Data))
	}
}

func TestEmbedProxyRewritesCSPAndRedirects(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Sec-Fetch-Site") == "same-site" || r.Header.Get("Sec-Fetch-Dest") == "iframe" {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		if r.URL.Path == "/redirect" {
			w.Header().Set("Location", "http://"+r.Host+"/document/123?tab=review")
			w.WriteHeader(http.StatusFound)
			return
		}
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; style-src 'unsafe-inline'")
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<h1>Artideck OK</h1>"))
	}))
	defer upstream.Close()

	uPort := 0
	if idx := strings.LastIndex(upstream.URL, ":"); idx >= 0 {
		uPort, _ = strconv.Atoi(upstream.URL[idx+1:])
	}
	info := serverInfo{Host: "127.0.0.1", Port: uPort, PID: os.Getpid(), Version: "1.137.0"}
	p, err := startEmbedProxy(func() (serverInfo, bool) { return info, true })
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()

	// Cross-origin non-loopback Origin must be rejected with 403.
	badReq, _ := http.NewRequest(http.MethodGet, p.embedURL("/"), nil)
	badReq.Header.Set("Origin", "https://evil.example")
	badResp, err := http.DefaultClient.Do(badReq)
	if err != nil {
		t.Fatal(err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for non-loopback origin, got %d", badResp.StatusCode)
	}

	// Valid loopback iframe request with Sec-Fetch-Site: same-site & Sec-Fetch-Dest: iframe must succeed!
	req, _ := http.NewRequest(http.MethodGet, p.embedURL("/"), nil)
	req.Header.Set("Origin", "http://127.0.0.1:7788")
	req.Header.Set("Referer", "http://127.0.0.1:7788/")
	req.Header.Set("Sec-Fetch-Site", "same-site")
	req.Header.Set("Sec-Fetch-Dest", "iframe")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), "Artideck OK") {
		t.Fatalf("unexpected response: %d %q", resp.StatusCode, string(body))
	}
	if xfo := resp.Header.Get("X-Frame-Options"); xfo != "" {
		t.Fatalf("expected X-Frame-Options stripped, got %q", xfo)
	}
	csp := resp.Header.Get("Content-Security-Policy")
	if strings.Contains(csp, "frame-ancestors 'none'") || !strings.Contains(csp, "frame-ancestors 'self' http://127.0.0.1:* http://localhost:*") {
		t.Fatalf("unexpected rewritten CSP: %q", csp)
	}

	// Verify Location header stays on proxy origin
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r2, err := client.Get(p.embedURL("/redirect"))
	if err != nil {
		t.Fatal(err)
	}
	r2.Body.Close()
	loc := r2.Header.Get("Location")
	if !strings.HasPrefix(loc, p.addr+"/document/123?tab=review") {
		t.Fatalf("expected proxied redirect location, got %q", loc)
	}
}

func TestCollectFeedbackAndDedup(t *testing.T) {
	rawJSON := `{
		"artifact": "document/auth-spec",
		"sections": {
			"threads": {"items": [
				{"id": "th1", "status": "open", "quote": "JWT expiry", "messages": [
					{"id": "m1", "role": "human", "text": "Use 15 minutes instead of 1 hour"},
					{"id": "m2", "role": "agent", "text": "Agent reply should be ignored"}
				]},
				{"id": "th2", "status": "resolved", "messages": [
					{"id": "m3", "role": "human", "text": "Already resolved"}
				]}
			]},
			"asks": {"items": [
				{"id": "q1", "status": "answered", "choices": ["option-b"], "answer": "Simpler rollout"},
				{"id": "q2", "status": "draft", "answer": "Not submitted yet"}
			]},
			"groups": {"items": [
				{"id": "g1", "kind": "choose", "chosen": ["board-2"]},
				{"id": "g2", "kind": "verify", "verdict": "rejected", "note": "Missing dark mode hover"}
			]},
			"rounds": {"items": [
				{"id": "r1", "status": "submitted", "submitted": true, "summary": "Picked layout B"}
			]}
		}
	}`
	var data commentListData
	if err := json.Unmarshal([]byte(rawJSON), &data); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	updates, keys := collectFeedback("document/auth-spec", data, seen)
	if len(updates) != 5 {
		t.Fatalf("expected 5 feedback updates, got %d: %v", len(updates), updates)
	}
	joined := strings.Join(updates, "\n")
	for _, want := range []string{"th1", "15 minutes", "q1", "option-b", "board-2", "rejected", "r1"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in feedback:\n%s", want, joined)
		}
	}
	for _, unwanted := range []string{"Agent reply", "Already resolved", "Not submitted yet"} {
		if strings.Contains(joined, unwanted) {
			t.Errorf("unexpected %q in feedback:\n%s", unwanted, joined)
		}
	}
	for _, k := range keys {
		seen[k] = true
	}
	updates2, _ := collectFeedback("document/auth-spec", data, seen)
	if len(updates2) != 0 {
		t.Fatalf("expected 0 duplicate updates on second poll, got %v", updates2)
	}
}

func TestInstallDigestCheckToolsSkillsAndCoexistence(t *testing.T) {
	node := (&npmruntime.Runtime{Package: Package, MinNode: MinNode}).Node(t.Context())
	if !node.OK {
		t.Skipf("Node >= 20.12 not available: %s", node.Problem)
	}

	root := t.TempDir()
	serverHome := filepath.Join(root, "artideck-server-home")
	_ = os.MkdirAll(serverHome, 0o755)

	// Fake Artideck HTTP server so Status() & proxy work cleanly
	fakeHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'")
		_, _ = w.Write([]byte("fake artideck"))
	}))
	defer fakeHTTP.Close()
	portStr := fakeHTTP.URL[strings.LastIndex(fakeHTTP.URL, ":")+1:]

	// Fake CLI script that simulates ryugi.cli/v1 responses and writes server-info
	fakeCLI := fmt.Sprintf(`#!/usr/bin/env node
const fs = require("fs");
const path = require("path");
const args = process.argv.slice(2);
const cmd = args[0];
const srvHome = process.env.RYUGI_SERVER_HOME || %q;
fs.mkdirSync(srvHome, { recursive: true });
const port = %s;
if (cmd === "start") {
  fs.writeFileSync(path.join(srvHome, "server-info"), JSON.stringify({
    type: "server-started", url: "http://localhost:" + port + "/", port, boardPort: port + 10,
    version: "1.2.3", pid: process.ppid, host: "127.0.0.1", urlHost: "localhost"
  }));
  const artIdx = args.indexOf("--artifact");
  const art = artIdx >= 0 ? args[artIdx + 1] : "";
  const projIdx = args.indexOf("--project-dir");
  const proj = projIdx >= 0 ? args[projIdx + 1] : process.cwd();
  console.log("Preparing local artifact storage");
  console.log(JSON.stringify({
    schema: "ryugi.cli/v1", command: "start", outcome: "success",
    data: {
      cliVersion: "1.2.3", serverVersion: "1.2.3", status: "running", project: proj,
      artifact: art, write: art ? path.join(proj, ".artideck/artifacts", art, "doc.xml") : "",
      url: "http://localhost:" + port + "/" + art, localUrl: "http://localhost:" + port + (art ? "/document/stable-id" : "/")
    }
  }));
} else if (cmd === "comment" && args[1] === "list") {
  console.log(JSON.stringify({
    schema: "ryugi.cli/v1", command: "comment.list", outcome: "success",
    data: { artifact: "document/demo", sections: { threads: { items: [] } } }
  }));
} else {
  console.log(JSON.stringify({ schema: "ryugi.cli/v1", command: cmd || "unknown", outcome: "success", data: {} }));
}
`, serverHome, portStr)

	tgz, digest := makeFakeTarball(t, Package, fakeCLI)

	var regURL string
	reg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/artideck":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"dist-tags": map[string]string{"latest": "1.2.3"},
				"versions": map[string]any{
					"1.2.3": map[string]any{"dist": map[string]string{"tarball": regURL + "/artideck-1.2.3.tgz", "integrity": digest}},
					"1.2.4": map[string]any{"dist": map[string]string{"tarball": regURL + "/artideck-1.2.4.tgz", "integrity": digest}},
				},
			})
		case "/artideck-1.2.3.tgz":
			_, _ = w.Write(tgz)
		case "/artideck-1.2.4.tgz":
			_, _ = w.Write([]byte("tampered bytes"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer reg.Close()
	regURL = reg.URL

	h := kernel.NewHost(nil)
	defer h.Close()
	for _, x := range []struct {
		spec kernel.Spec
		cfg  map[string]any
	}{
		{session.Plugin, nil},
		{prompt.Plugin, nil},
		{tools.Plugin, nil},
		{agent.Plugin, map[string]any{"root": root}},
		// Load BOTH Open Artifact and Artideck in the same host to verify coexistence!
		{openartifact.Plugin, map[string]any{"dir": root}},
		{Plugin, map[string]any{"dir": root, "registry": regURL, "home": serverHome}},
	} {
		if _, err := h.Load(x.spec, kernel.LoadOptions{Config: x.cfg}); err != nil {
			t.Fatalf("load %s: %v", x.spec.Name, err)
		}
	}
	r := h.Root()
	svc := kernel.Use[*Service](r, ServiceKey)
	pr := kernel.Use[*prompt.Assembler](r, prompt.ServiceKey)
	treg := kernel.Use[*tools.Registry](r, tools.ServiceKey)
	areg := kernel.Use[*agent.Registry](r, agent.ServiceKey)

	// Write a pre-existing user skill to verify syncSkills never overwrites it.
	userSkillDir := filepath.Join(root, "skills", "artideck-interface-craft")
	_ = os.MkdirAll(userSkillDir, 0o755)
	_ = os.WriteFile(filepath.Join(userSkillDir, "SKILL.md"), []byte("---\nname: artideck-interface-craft\ndescription: Custom user skill\n---\nKeep me.\n"), 0o644)

	// 1. Bad sha512 digest must be rejected.
	if _, err := svc.Install(context.Background(), "1.2.4"); err == nil || !strings.Contains(err.Error(), "sha512") {
		t.Fatalf("expected sha512 rejection, got %v", err)
	}

	// 2. Valid install succeeds, enables Full Workflow by default, installs skills, registers tools.
	st, err := svc.Install(context.Background(), "1.2.3")
	if err != nil {
		t.Fatalf("Install 1.2.3: %v", err)
	}
	if !st.Enabled || !st.Workflow || st.Version != "1.2.3" {
		t.Fatalf("unexpected status after install: %+v", st)
	}
	// Verify Full Workflow skills exist & user-authored skill was preserved.
	for _, name := range []string{"artideck", "artideck-brainstorming", "artideck-executing-specs", "artideck-verifying", "artideck-design-system", "artideck-using-git-worktrees"} {
		if _, err := os.Stat(filepath.Join(root, "skills", name, "SKILL.md")); err != nil {
			t.Fatalf("expected managed skill %s: %v", name, err)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(userSkillDir, "SKILL.md")); !strings.Contains(string(b), "Keep me.") {
		t.Fatalf("user-authored skill was overwritten: %q", string(b))
	}
	// Verify Full Workflow routing prompt is injected automatically at session start.
	sysPrompt := pr.Assemble("")
	if !strings.Contains(sysPrompt, "Artideck Full Workflow") || !strings.Contains(sysPrompt, "artideck-brainstorming") {
		t.Fatalf("expected Full Workflow routing prompt, got:\n%s", sysPrompt)
	}

	// 3. Test Artideck tool execution: workspace confinement + card + preview event.
	ag, err := areg.Create(agent.Spec{Name: "Builder"})
	if err != nil {
		t.Fatal(err)
	}
	ss, err := ag.Session()
	if err != nil {
		t.Fatal(err)
	}
	// Outside workspace must be rejected in non-host mode.
	outsideArgs, _ := json.Marshal(map[string]any{"action": "start", "artifact": "document/escape", "project_dir": "/tmp"})
	res := treg.Run(context.Background(), r, tools.Call{ID: "c1", Name: "Artideck", Args: outsideArgs, Agent: ag.ID(), Session: ss, Workspace: ag.Workspace()})
	if !res.Result.IsError || !strings.Contains(res.Result.Content, "outside your workspace") {
		t.Fatalf("expected confinement error, got: %+v", res.Result)
	}
	// Inside workspace succeeds and writes server-info, card event, and preview event.
	wsArgs, _ := json.Marshal(map[string]any{"action": "start", "artifact": "document/auth-spec", "purpose": "design", "discipline": "backend", "title": "Auth Spec"})
	res = treg.Run(context.Background(), r, tools.Call{ID: "c2", Name: "Artideck", Args: wsArgs, Agent: ag.ID(), Session: ss, Workspace: ag.Workspace()})
	if res.Result.IsError {
		t.Fatalf("Artideck start failed: %s", res.Result.Content)
	}
	card, ok := res.Result.Data.(*Card)
	if !ok || card.URL != "artideck://document/auth-spec" || card.Source != "artideck" || card.Type != "document" {
		t.Fatalf("unexpected card: %#v", res.Result.Data)
	}
	if !strings.HasPrefix(card.ViewURL, "http://127.0.0.1:") || !strings.Contains(card.ExternalURL, "/document/stable-id") {
		t.Fatalf("expected proxy viewUrl and direct externalUrl, got %+v", card)
	}
	// Check session events contain both artideck/artifact and preview/opened.
	evs := ss.Events()
	var sawCard, sawPreview bool
	for _, ev := range evs {
		if ev.Type == EventArtifact {
			sawCard = true
		}
		if ev.Type == EventPreviewOpened {
			sawPreview = true
		}
	}
	if !sawCard || !sawPreview {
		t.Fatalf("expected both %s and %s events (sawCard=%v, sawPreview=%v)", EventArtifact, EventPreviewOpened, sawCard, sawPreview)
	}

	// A real check response has no URL or title. It must keep the viewer
	// ID returned by start, which can differ from the project-local slug.
	res = treg.Run(t.Context(), r, tools.Call{ID: "c3", Name: "Artideck", Args: json.RawMessage(`{"action":"check","artifact":"document/auth-spec"}`), Agent: ag.ID(), Session: ss, Workspace: ag.Workspace()})
	checked, ok := res.Result.Data.(*Card)
	if !ok || checked.Title != card.Title || checked.Root != card.Root || checked.ViewURL != card.ViewURL || checked.ExternalURL != card.ExternalURL {
		t.Fatalf("check lost the original card: %+v (start %+v)", res.Result, card)
	}

	// 4. Toggle Full Workflow OFF → removes 6 workflow skills, keeps core /artideck skill, updates prompt.
	if err := svc.SetWorkflow(false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "skills", "artideck", "SKILL.md")); err != nil {
		t.Fatal("core artideck skill should remain when workflow is off")
	}
	if _, err := os.Stat(filepath.Join(root, "skills", "artideck-brainstorming", "SKILL.md")); !os.IsNotExist(err) {
		t.Fatal("workflow skill should be removed when workflow is off")
	}
	if p2 := pr.Assemble(""); strings.Contains(p2, "Artideck Full Workflow") || !strings.Contains(p2, "## Artideck") {
		t.Fatalf("expected compact Artideck prompt when workflow is off, got:\n%s", p2)
	}

	// 5. Disable Artideck → removes core managed skill, drops tools, clears prompt.
	if err := svc.SetEnabled(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(root, "skills", "artideck", "SKILL.md")); !os.IsNotExist(err) {
		t.Fatal("core artideck skill should be removed when disabled")
	}
	if p3 := pr.Assemble(""); strings.Contains(p3, "Artideck") {
		t.Fatalf("expected no Artideck prompt when disabled, got:\n%s", p3)
	}
}

func TestCanceledStartDoesNotRunWhileHubIsStarting(t *testing.T) {
	s := &Service{startGate: make(chan struct{}, 1)}
	s.startGate <- struct{}{}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := s.runCLI(ctx, t.TempDir(), "start", "--background"); err != context.Canceled {
		t.Fatalf("queued start returned %v", err)
	}
}

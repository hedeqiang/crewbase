package lark_test

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/imconfig"
	"github.com/hedeqiang/crewbase/features/lark"
	"github.com/hedeqiang/crewbase/kernel"
)

func TestClassifyArgs(t *testing.T) {
	cases := []struct {
		args    []string
		wantCat string
		blocked bool
	}{
		{[]string{"auth", "status"}, tools.CategoryRead, false},
		{[]string{"whoami"}, tools.CategoryRead, false},
		{[]string{"skills", "list"}, tools.CategoryRead, false},
		{[]string{"schema", "im.messages.create"}, tools.CategoryRead, false},
		{[]string{"calendar", "+agenda"}, tools.CategoryRead, false},
		{[]string{"doc", "+fetch", "--doc", "dox123"}, tools.CategoryRead, false},
		{[]string{"im", "+messages-search", "--query", "hello"}, tools.CategoryRead, false},
		{[]string{"im", "+messages-send", "--chat-id", "oc_1", "--text", "hi", "--dry-run"}, tools.CategoryRead, false},
		{[]string{"im", "+messages-send", "--chat-id", "oc_1", "--text", "hi"}, tools.CategoryWrite, false},
		{[]string{"calendar", "+create", "--summary", "sync"}, tools.CategoryWrite, false},
		{[]string{"doc", "+delete", "--doc", "dox123"}, tools.CategoryDelete, false},
		{[]string{"api", "GET", "/open-apis/calendar/v4/calendars"}, tools.CategoryRead, false},
		{[]string{"api", "POST", "/open-apis/im/v1/messages"}, tools.CategoryWrite, false},
		{[]string{"api", "DELETE", "/open-apis/im/v1/messages/om_1"}, tools.CategoryDelete, false},
		{[]string{"config", "init", "--new"}, tools.CategoryWrite, true},
		{[]string{"auth", "logout"}, tools.CategoryWrite, true},
		{[]string{"auth", "login"}, tools.CategoryWrite, true},
		{[]string{"update"}, tools.CategoryWrite, true},
	}
	for _, tc := range cases {
		cat, blocked := lark.ClassifyArgs(tc.args)
		if cat != tc.wantCat || (blocked != "") != tc.blocked {
			t.Errorf("ClassifyArgs(%v) = (%q, %q), want (%q, blocked=%v)", tc.args, cat, blocked, tc.wantCat, tc.blocked)
		}
	}
}

func makeTestArchive(t *testing.T, ver string, payload []byte) (name string, archive []byte, sum string) {
	t.Helper()
	bin := "lark-cli"
	ext := ".tar.gz"
	if runtime.GOOS == "windows" {
		bin = "lark-cli.exe"
		ext = ".zip"
	}
	name = fmt.Sprintf("lark-cli-%s-%s-%s%s", ver, runtime.GOOS, runtime.GOARCH, ext)
	var buf bytes.Buffer
	if ext == ".zip" {
		zw := zip.NewWriter(&buf)
		w, err := zw.Create(bin)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write(payload)
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
	} else {
		gw := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gw)
		hdr := &tar.Header{Name: bin, Mode: 0o755, Size: int64(len(payload))}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write(payload)
		_ = tw.Close()
		_ = gw.Close()
	}
	archive = buf.Bytes()
	h := sha256.Sum256(archive)
	return name, archive, hex.EncodeToString(h[:])
}

func TestInstallChecksumAndManagedSkill(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell mock script test runs on unix")
	}
	script := []byte("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 'lark-cli version 1.0.99'; exit 0; fi\nif [ \"$1\" = \"skills\" ] && [ \"$2\" = \"list\" ]; then echo '{\"ok\":true,\"count\":25,\"skills\":[]}'; exit 0; fi\nif [ \"$1\" = \"auth\" ] && [ \"$2\" = \"status\" ]; then echo '{\"brand\":\"feishu\",\"appId\":\"cli_test\",\"identity\":\"bot\"}'; exit 0; fi\necho '{\"ok\":true}'\n")
	arcName, arcBytes, goodSum := makeTestArchive(t, "1.0.99", script)
	corrupt := false

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/larksuite/cli/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]string{"tag_name": "v1.0.99"})
		case "/releases/v1.0.99/checksums.txt":
			sum := goodSum
			if corrupt {
				sum = strings.Repeat("0", 64)
			}
			_, _ = fmt.Fprintf(w, "%s  %s\n", sum, arcName)
		case "/releases/v1.0.99/" + arcName:
			_, _ = w.Write(arcBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	for _, x := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{prompt.Plugin, nil},
		{tools.Plugin, nil},
		{lark.Plugin, map[string]any{
			"dir":        dir,
			"githubApi":  srv.URL,
			"releaseUrl": srv.URL + "/releases",
			"mirrorUrl":  srv.URL + "/mirror-404",
		}},
	} {
		if _, err := h.Load(x.s, kernel.LoadOptions{Config: x.cfg}); err != nil {
			t.Fatal(err)
		}
	}

	svc := kernel.Use[*lark.Service](h.Root(), lark.ServiceKey)
	pr := kernel.Use[*prompt.Assembler](h.Root(), prompt.ServiceKey)
	tr := kernel.Use[*tools.Registry](h.Root(), tools.ServiceKey)

	// Corrupt checksum must be rejected.
	corrupt = true
	if _, err := svc.Install(context.Background(), ""); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("expected checksum mismatch, got %v", err)
	}

	// Valid checksum installs binary, mounts tools, syncs /lark skill, and registers prompt fragment.
	corrupt = false
	st, err := svc.Install(context.Background(), "")
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if !st.Installed || !st.Enabled || st.Version != "1.0.99" || st.SkillsCount != 25 {
		t.Fatalf("unexpected status: %+v", st)
	}
	if _, ok := tr.Get("", "lark_cli"); !ok {
		t.Fatal("lark_cli tool not registered")
	}
	if _, ok := tr.Get("", "lark_skill"); !ok {
		t.Fatal("lark_skill tool not registered")
	}
	if _, err := os.Stat(filepath.Join(dir, "skills", "lark", "SKILL.md")); err != nil {
		t.Fatalf("managed /lark skill missing: %v", err)
	}
	sys := pr.Assemble("coder")
	if !strings.Contains(sys, "lark_cli") || !strings.Contains(sys, "Feishu") {
		t.Fatalf("prompt fragment missing lark guidance:\n%s", sys)
	}

	// Disabling unmounts tools and removes managed skill.
	if err := svc.SetEnabled(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if _, ok := tr.Get("", "lark_cli"); ok {
		t.Fatal("lark_cli tool should be unmounted when disabled")
	}
	if _, err := os.Stat(filepath.Join(dir, "skills", "lark", "SKILL.md")); !os.IsNotExist(err) {
		t.Fatalf("managed /lark skill should be removed when disabled")
	}
}

func TestFakeCLIToolsExit10AndIMReuse(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell mock script test runs on unix")
	}
	dir := t.TempDir()
	logFile := filepath.Join(dir, "invocations.log")
	stateFile := filepath.Join(dir, "auth-state.json")
	binPath := filepath.Join(dir, "fake-lark-cli")

	fakeScript := fmt.Sprintf(`#!/bin/sh
echo "ARGS:$*" >> %q
if [ "$1" = "--version" ]; then echo "lark-cli version 1.0.100"; exit 0; fi
if [ "$1" = "skills" ] && [ "$2" = "list" ]; then echo '{"ok":true,"count":2,"skills":[{"name":"lark-shared"},{"name":"lark-calendar"}]}'; exit 0; fi
if [ "$1" = "skills" ] && [ "$2" = "read" ]; then echo "# Skill $3"; exit 0; fi
if [ "$1" = "config" ] && [ "$2" = "init" ]; then
  read SECRET
  echo "SECRET:$SECRET" >> %q
  printf '{"brand":"lark","appId":"cli_reused","identity":"bot"}' > %q
  echo '{"ok":true}'
  exit 0
fi
if [ "$1" = "auth" ] && [ "$2" = "status" ]; then
  if [ -f %q ]; then cat %q; else echo '{"identity":"none"}'; fi
  exit 0
fi
if [ "$1" = "auth" ] && [ "$2" = "login" ]; then
  case "$*" in
    *--no-wait*)
      echo '{"ok":true,"verification_url":"https://accounts.larksuite.com/verify","device_code":"dev_123","user_code":"ABCD-1234"}'
      exit 0
      ;;
    *--device-code*)
      printf '{"brand":"lark","appId":"cli_reused","identity":"user","userName":"Alice","scopes":["calendar:calendar","im:message"]}' > %q
      echo '{"ok":true}'
      exit 0
      ;;
  esac
fi
if [ "$1" = "auth" ] && [ "$2" = "logout" ]; then
  printf '{"brand":"lark","appId":"cli_reused","identity":"bot"}' > %q
  echo '{"ok":true}'
  exit 0
fi
if [ "$1" = "calendar" ] && [ "$2" = "+agenda" ]; then
  echo '{"ok":true,"identity":"user","data":{"items":[{"summary":"Standup"}]}}'
  exit 0
fi
if [ "$1" = "im" ] && [ "$2" = "+messages-send" ]; then
  echo '{"ok":false,"error":{"type":"confirmation_required","risk":"high-risk-write","hint":"re-run with --confirm-send"}}' >&2
  exit 10
fi
echo '{"ok":true}'
`, logFile, logFile, stateFile, stateFile, stateFile, stateFile, stateFile)

	if err := os.WriteFile(binPath, []byte(fakeScript), 0o755); err != nil {
		t.Fatal(err)
	}

	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	for _, x := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{credentials.Plugin, nil},
		{gateway.Plugin, map[string]any{"addr": "127.0.0.1:0"}},
		{prompt.Plugin, nil},
		{tools.Plugin, nil},
		{imconfig.Plugin, map[string]any{"dir": dir}},
		{lark.Plugin, map[string]any{"dir": dir, "binary": binPath}},
		{lark.APIPlugin, nil},
	} {
		if _, err := h.Load(x.s, kernel.LoadOptions{Config: x.cfg}); err != nil {
			t.Fatal(err)
		}
	}

	// Pre-populate a Feishu/Lark IM gateway in Vault to test 1-click reuse.
	cs := kernel.Use[*credentials.Service](h.Root(), credentials.ServiceKey)
	mb := credentials.NewMemory()
	cs.SetBackend("vault", mb)
	cs.SetBackend("keychain", mb)
	imSvc := kernel.Use[*imconfig.Service](h.Root(), imconfig.ServiceKey)
	off := false
	if _, err := imSvc.Save("lark", imconfig.Input{Platform: "feishu", Region: "intl", AppID: "cli_reused", BotToken: "sec_super_secret", Channel: "oc_1", Enabled: &off}); err != nil {
		t.Fatalf("imSvc.Save: %v", err)
	}

	svc := kernel.Use[*lark.Service](h.Root(), lark.ServiceKey)
	tr := kernel.Use[*tools.Registry](h.Root(), tools.ServiceKey)
	if err := svc.SetEnabled(context.Background(), true); err != nil {
		t.Fatal(err)
	}

	// 1. Test 1-click ConfigureFromIM (pipes secret over stdin, never in argv).
	st, err := svc.ConfigureFromIM(context.Background(), "lark")
	if err != nil {
		t.Fatalf("ConfigureFromIM: %v", err)
	}
	if !st.Auth.Configured || st.Auth.Brand != "lark" || st.Auth.AppID != "cli_reused" {
		t.Fatalf("unexpected auth after ConfigureFromIM: %+v", st.Auth)
	}
	invBytes, _ := os.ReadFile(logFile)
	invLog := string(invBytes)
	if !strings.Contains(invLog, "SECRET:sec_super_secret") || strings.Contains(invLog, "ARGS:config init --app-id cli_reused --app-secret-stdin --brand lark --force-init sec_super_secret") {
		t.Fatalf("secret should be piped via stdin only, log:\n%s", invLog)
	}

	// 2. Test StartLogin device flow + background completion poll.
	st, err = svc.StartLogin(context.Background(), nil)
	if err != nil {
		t.Fatalf("StartLogin: %v", err)
	}
	if st.PendingFlow == nil || st.PendingFlow.VerificationURL != "https://accounts.larksuite.com/verify" || st.PendingFlow.UserCode != "ABCD-1234" {
		t.Fatalf("unexpected pending flow: %+v", st.PendingFlow)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cur := svc.Status(context.Background())
		if cur.Auth.LoggedIn && cur.Auth.UserName == "Alice" && cur.Auth.ScopesCount == 2 {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if cur := svc.Status(context.Background()); !cur.Auth.LoggedIn || cur.Auth.UserName != "Alice" {
		t.Fatalf("background login poll did not complete: %+v", cur.Auth)
	}

	// 3. Test lark_cli read call (auto-injects --format json).
	res := tr.Run(context.Background(), h.Root(), tools.Call{
		ID: "c1", Name: "lark_cli", Workspace: dir,
		Args: json.RawMessage(`{"args":["calendar","+agenda"]}`),
	})
	if res.Result.IsError || res.Category != tools.CategoryRead || !strings.Contains(res.Result.Content, "Standup") {
		t.Fatalf("lark_cli agenda: cat=%q err=%v content=%s", res.Category, res.Result.IsError, res.Result.Content)
	}

	// 4. Test lark_cli exit code 10 (high-risk confirmation gate).
	res10 := tr.Run(context.Background(), h.Root(), tools.Call{
		ID: "c2", Name: "lark_cli", Workspace: dir,
		Args: json.RawMessage(`{"args":["im","+messages-send","--chat-id","oc_1","--text","hi"]}`),
	})
	if res10.Category != tools.CategoryWrite || res10.Result.IsError || !strings.Contains(res10.Result.Content, "High-risk confirmation required (exit code 10)") {
		t.Fatalf("lark_cli exit 10: cat=%q err=%v content=%s", res10.Category, res10.Result.IsError, res10.Result.Content)
	}

	// 5. Test lark_cli refuses config tampering.
	resBlock := tr.Run(context.Background(), h.Root(), tools.Call{
		ID: "c3", Name: "lark_cli", Workspace: dir,
		Args: json.RawMessage(`{"args":["auth","logout"]}`),
	})
	if !resBlock.Result.IsError || !strings.Contains(resBlock.Result.Content, "Settings > Lark CLI") {
		t.Fatalf("expected auth logout blocked: %+v", resBlock.Result)
	}

	// 6. Test lark_skill list, read, and traversal block.
	resSk := tr.Run(context.Background(), h.Root(), tools.Call{
		ID: "c4", Name: "lark_skill", Workspace: dir,
		Args: json.RawMessage(`{"name":"lark-calendar"}`),
	})
	if resSk.Result.IsError || !strings.Contains(resSk.Result.Content, "# Skill lark-calendar") {
		t.Fatalf("lark_skill read: %+v", resSk.Result)
	}
	resBadSk := tr.Run(context.Background(), h.Root(), tools.Call{
		ID: "c5", Name: "lark_skill", Workspace: dir,
		Args: json.RawMessage(`{"name":"../secret"}`),
	})
	if !resBadSk.Result.IsError {
		t.Fatalf("expected path traversal blocked: %+v", resBadSk.Result)
	}

	// 7. Test Logout.
	stOut, err := svc.Logout(context.Background())
	if err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if stOut.Auth.LoggedIn {
		t.Fatalf("expected logged out: %+v", stOut.Auth)
	}
}

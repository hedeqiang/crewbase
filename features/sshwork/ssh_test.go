package sshwork

import (
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/pkg/sftp"
)

func TestOpenSSH(t *testing.T) {
	target := Target{Address: "dev@build-box"}
	args, err := target.args()
	if err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{"BatchMode=yes", "StrictHostKeyChecking=yes", "ForwardAgent=no", "ClearAllForwardings=yes"} {
		if !slices.Contains(args, flag) {
			t.Fatal(args)
		}
	}
	if slices.Contains(args, "-L") || slices.Contains(args, "-p") {
		t.Fatal(args)
	}
	target.Port = 2222
	if a, err := target.args(); err != nil || !slices.Contains(a, "2222") {
		t.Fatal(a, err)
	}
	for _, address := range []string{"", "-V", "a@-p", "dev@one@two", "a b", "a\nb", "name:password@host", "a/b", "host;echo x"} {
		if _, err := (Target{Address: address}).args(); err == nil {
			t.Errorf("accepted %q", address)
		}
	}
	if quote("a'b") != "'a'\\''b'" {
		t.Fatal("bad quoting")
	}
}

func TestSessionBinding(t *testing.T) {
	s := Service{work: map[string]*workspace{"s": {Target: Target{ID: "token", Address: "dev", Dir: "/src"}, agent: "agent"}}}
	if _, _, ok := s.Target("agent", "s", "token"); !ok {
		t.Fatal("missing binding")
	}
	for _, input := range [][3]string{{"other", "s", "token"}, {"agent", "s", "stale"}, {"agent", "other", "token"}} {
		if _, _, ok := s.Target(input[0], input[1], input[2]); ok {
			t.Fatal("wrong scope")
		}
		s.Disconnect(input[0], input[1], input[2])
	}
	if !s.Active("s") {
		t.Fatal("wrong disconnect")
	}
	s.Disconnect("agent", "s", "token")
	if _, err := s.Do(t.Context(), "agent", "s", "token", Request{Action: "list"}, true); err == nil {
		t.Fatal("accepted stale turn")
	}
}

func TestSFTPWorkspace(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX server fixture")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a, b := net.Pipe()
	server, err := sftp.NewServer(a)
	if err != nil {
		t.Fatal(err)
	}
	go server.Serve()
	defer server.Close()
	c, err := sftp.NewClientPipe(b, b)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	w := workspace{Target: Target{Dir: root}, reads: map[string]string{}}
	op := func(r Request, agent bool, success bool) Response {
		t.Helper()
		var out Response
		err := w.file(c, r, agent, &out)
		if (err == nil) != success {
			t.Fatalf("%s %s: %v", r.Action, r.Path, err)
		}
		return out
	}
	p := "src/config.js"
	create := Request{Action: "write", Path: p, Content: "value = 41\n"}
	op(create, false, true)
	listing := op(Request{Action: "list"}, true, true)
	if len(listing.Entries) != 1 || !listing.Entries[0].Dir {
		t.Fatal(listing)
	}
	read := Request{Action: "read", Path: p}
	first := op(read, false, true)
	edit := Request{Action: "edit", Path: p, old: "41", replacement: "42"}
	op(edit, true, false) // A user preview isn't an agent read.
	op(read, true, true)
	op(edit, true, true)
	create.Version = first.Version
	op(create, false, false) // stale editor
	if got := op(read, false, true).Content; got != "value = 42\n" {
		t.Fatal(got)
	}
	if err := os.WriteFile(filepath.Join(root, p), []byte("value = 43\n"), 0600); err != nil {
		t.Fatal(err)
	}
	op(Request{Action: "write", Path: p, Content: "stale"}, true, false)
	if err := os.Symlink(filepath.Dir(root), filepath.Join(root, "outside")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"../escape", root + "2/file", "outside/escape", "outside"} {
		op(Request{Action: "write", Path: p, Content: "no"}, true, false)
	}
	op(Request{Action: "write", Path: "binary", Content: "\x00"}, false, false)
	op(Request{Action: "write", Path: "large", Content: strings.Repeat("x", maxText+1)}, false, false)
}

func TestEditorDraftIsolation(t *testing.T) {
	const tab = "1234567890abcdef"
	w := &workspace{Target: Target{ID: "binding", Dir: "/code"}, agent: "agent"}
	s := Service{work: map[string]*workspace{"chat": w}}
	save := func(d *Draft) error {
		_, err := s.EditorDraft("agent", "chat", "binding", tab, true, d)
		return err
	}
	d := Draft{Path: "sub/file.txt", Version: "abc", Content: "original", Text: "edited"}
	if err := save(&d); err != nil {
		t.Fatal(err)
	}
	for _, keys := range [][4]string{{"other", "chat", "binding", tab}, {"agent", "other", "binding", tab}, {"agent", "chat", "new", tab}, {"agent", "chat", "binding", "short"}, {"agent", "chat", "binding", "0123456789abcdef"}} {
		if got, _ := s.EditorDraft(keys[0], keys[1], keys[2], keys[3], false, nil); got != nil {
			t.Fatal("draft visible outside owner tab")
		}
	}
	for _, bad := range []Draft{{Path: "../elsewhere"}, {Path: "/code/absolute"}, {Path: "file", Text: strings.Repeat("x", maxText+1)}} {
		if save(&bad) == nil {
			t.Fatal("invalid draft accepted")
		}
	}
	if got, err := s.EditorDraft("agent", "chat", "binding", tab, false, nil); err != nil || got == nil || *got != d {
		t.Fatal("lost valid draft", err)
	}
	if err := save(nil); err != nil {
		t.Fatal(err)
	}
	if got, err := s.EditorDraft("agent", "chat", "binding", tab, false, nil); err != nil || got != nil {
		t.Fatal("discarded draft recovered", err)
	}
}

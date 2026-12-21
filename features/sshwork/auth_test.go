package sshwork

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
)

func fixtureKey(t *testing.T) (ssh.Signer, ed25519.PrivateKey) {
	t.Helper()
	_, raw, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(raw)
	if err != nil {
		t.Fatal(err)
	}
	return signer, raw
}

func TestSSHIdentities(t *testing.T) {
	key, raw := fixtureKey(t)
	ca, _ := fixtureKey(t)
	encrypted, err := ssh.MarshalPrivateKeyWithPassphrase(raw, "test", []byte("key phrase"))
	if err != nil {
		t.Fatal(err)
	}
	userCert := func(pub ssh.PublicKey, end uint64) string {
		cert := &ssh.Certificate{Key: pub, CertType: ssh.UserCert, ValidPrincipals: []string{"demo"}, ValidBefore: end}
		if err := cert.SignCert(rand.Reader, ca); err != nil {
			t.Fatal(err)
		}
		return string(ssh.MarshalAuthorizedKey(cert))
	}
	creds := Credentials{PrivateKey: string(pem.EncodeToMemory(encrypted))}
	if _, err := creds.method("key"); err == nil {
		t.Fatal("accepted locked key")
	}
	creds.Passphrase = "wrong"
	if _, err := creds.method("key"); err == nil || strings.Contains(err.Error(), creds.Passphrase) {
		t.Fatal("bad passphrase handling")
	}
	creds.Passphrase = "key phrase"
	if _, err := creds.method("key"); err != nil {
		t.Fatal(err)
	}
	unlocked, err := ssh.MarshalPrivateKey(raw, "test")
	if err != nil {
		t.Fatal(err)
	}
	creds = Credentials{PrivateKey: string(pem.EncodeToMemory(unlocked))}
	for _, bad := range []string{"", string(ssh.MarshalAuthorizedKey(key.PublicKey())), userCert(ca.PublicKey(), ssh.CertTimeInfinity), userCert(key.PublicKey(), uint64(time.Now().Unix()-1))} {
		creds.Certificate = bad
		if _, err := creds.method("certificate"); err == nil {
			t.Fatal("accepted invalid user certificate")
		}
	}
	creds.Certificate = userCert(key.PublicKey(), ssh.CertTimeInfinity)
	if _, err := creds.method("certificate"); err != nil {
		t.Fatal(err)
	}
	if _, err := creds.method("unknown"); err == nil {
		t.Fatal("unsupported method")
	}
}

// A real SSH handshake with a loopback server. No system account, external
// sshd, shell or real user credentials are needed.
func TestPasswordWorkspace(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	host, _ := fixtureKey(t)
	var attempts atomic.Int32
	const password = "session-only"
	config := &ssh.ServerConfig{PasswordCallback: func(m ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
		attempts.Add(1)
		if m.User() == "demo" && string(p) == password {
			return nil, nil
		}
		return nil, os.ErrPermission
	}}
	config.AddHostKey(host)
	files := sftp.InMemHandler()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			raw, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer raw.Close()
				server, chans, reqs, err := ssh.NewServerConn(raw, config)
				if err != nil {
					return
				}
				defer server.Close()
				go ssh.DiscardRequests(reqs)
				for channel := range chans {
					go func() {
						ch, requests, err := channel.Accept()
						if err != nil {
							return
						}
						defer ch.Close()
						req := <-requests
						if req != nil && req.Type == "exec" {
							// Simulate a tmux installation with no active sessions.
							var command struct{ Command string }
							if ssh.Unmarshal(req.Payload, &command) != nil || !strings.HasPrefix(command.Command, "tmux -V ") {
								return
							}
							_ = req.Reply(true, nil)
							_, _ = ch.Write([]byte("ready\nboot:0f095713-c97b-4fed-b322-737cf46b884f\n"))
							_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Code uint32 }{0}))
							return
						}
						if req == nil || req.Type != "subsystem" {
							return
						}
						_ = req.Reply(true, nil)
						server := sftp.NewRequestServer(ch, files)
						defer server.Close()
						_ = server.Serve()
					}()
				}
			}()
		}
	}()
	s := new(Service)
	defer s.CloseMatching("", "")
	target := Target{Address: "demo@127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port, Auth: "password", Dir: "/"}
	connect := func(pass string) (Target, error) {
		return s.Connect(t.Context(), "agent", "session", target, Credentials{Password: pass})
	}
	_, err = connect(password)
	var challenge *UnverifiedHost
	if !errors.As(err, &challenge) || challenge.Fingerprint != ssh.FingerprintSHA256(host.PublicKey()) {
		t.Fatalf("missing verification: %v", err)
	}
	target.Fingerprint = "SHA256:changed"
	if _, err := connect(password); err == nil || errors.As(err, &challenge) {
		t.Fatal("accepted changed host key")
	}
	if attempts.Load() != 0 {
		t.Fatal("password sent before host verification")
	}
	target.Fingerprint = ssh.FingerprintSHA256(host.PublicKey())
	if _, err := connect("not-valid"); err == nil || strings.Contains(err.Error(), "not-valid") {
		t.Fatal("wrong password accepted or echoed")
	}
	target.ResolveHome = true
	target.Home = "/not-the-servers-home"
	bound, err := connect(password)
	if err != nil {
		t.Fatal(err)
	}
	if bound.Home != "/" || bound.ResolveHome {
		t.Fatalf("expected the SFTP starting directory, got %q", bound.Home)
	}
	target.ResolveHome = false
	target.Home = ""
	next, err := s.ChangeRoot(t.Context(), "agent", "session", bound.ID, "/")
	if err != nil || next.ID == bound.ID || next.Auth != "password" || next.Home != "" {
		t.Fatal(next, err)
	}
	if attempts.Load() != 2 {
		t.Fatal("unexpected reauthentication")
	}
	if _, err := s.ChangeRoot(t.Context(), "agent", "session", bound.ID, "/"); err == nil {
		t.Fatal("stale root change accepted")
	}
	if _, err := s.Do(t.Context(), "agent", "session", next.ID, Request{Action: "list"}, true); err != nil {
		t.Fatal(err)
	}
	t.Run("verify remote deliverables", func(t *testing.T) {
		if _, err := s.Do(t.Context(), "agent", "session", next.ID, Request{Action: "write", Path: "report", Content: "ok"}, false); err != nil {
			t.Fatal(err)
		}
		if !s.RegularFile(t.Context(), "agent", "session", next.ID, "report") {
			t.Fatal("missing remote file")
		}
		for _, tc := range [][2]string{{bound.ID, "report"}, {next.ID, "."}, {next.ID, "missing"}, {next.ID, "/report"}, {next.ID, "../report"}} {
			if s.RegularFile(t.Context(), "agent", "session", tc[0], tc[1]) {
				t.Errorf("accepted stale binding or invalid file: %v", tc)
			}
		}
		if _, err := s.Do(t.Context(), "agent", "session", next.ID, Request{Action: "write", Path: "report", Content: "new"}, true); err == nil {
			t.Fatal("a metadata check incorrectly replaced an agent read")
		}
	})
	c := s.lookup("agent", "session", next.ID).client
	_ = c.Close()
	select {
	case <-c.done:
	case <-time.After(2 * time.Second):
		t.Fatal("client did not close")
	}
	if s.Current("agent", "session").ID != "" || !s.Active("session") {
		t.Fatal("lost connection must stay remote but require reconnection")
	}
	s.Disconnect("agent", "session", next.ID)
	if s.Active("session") {
		t.Fatal("binding survived disconnect")
	}

	dir := filepath.Join(home, ".ssh")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	known := bytes.Join([][]byte{[]byte("[127.0.0.1]:" + strings.Split(l.Addr().String(), ":")[1]), ssh.MarshalAuthorizedKey(host.PublicKey())}, []byte(" "))
	if err := os.WriteFile(filepath.Join(dir, "known_hosts"), known, 0600); err != nil {
		t.Fatal(err)
	}
	target.Fingerprint = ""
	if _, err := connect(password); err != nil {
		t.Fatal("known host refused", err)
	}
	s.Logins = NewLogins(home, memoryKeychain{})
	saved, err := s.Connect(t.Context(), "agent", "session", target, Credentials{Password: password, Remember: true})
	if err != nil || saved.Login == "" || saved.Fingerprint == "" {
		t.Fatal("failed to remember verified login", err)
	}
	if _, err := s.Connect(t.Context(), "agent", "session", saved, Credentials{ExpectedDir: "/other"}); err == nil || s.Current("agent", "session").ID != saved.ID {
		t.Fatal("reconnect target changed underneath an unsaved draft")
	}
	before := attempts.Load()
	original := s.lookup("agent", "session", saved.ID)
	_ = original.client.Close()
	<-original.client.done
	if status := s.Current("agent", "session"); status.State != "reconnecting" {
		t.Fatal("missing retry state")
	}
	if _, _, ok := s.Target("agent", "session", saved.ID); !ok {
		t.Fatal("lost target while reconnecting")
	}
	const tab = "1234567890abcdef"
	draft := Draft{Path: "file.txt", Text: "edited offline"}
	if _, err := s.EditorDraft("agent", "session", saved.ID, tab, true, &draft); err != nil {
		t.Fatal(err)
	}
	store, err := session.NewStore(nil, "")
	if err != nil {
		t.Fatal(err)
	}
	ss, err := store.Create(session.Meta{ID: "session", Kind: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	list, err := s.Execute(ctx, tools.Call{Agent: "agent", Session: ss, Remote: saved.ID, Name: "list_dir"})
	if err != nil || list.IsError {
		t.Fatal("agent failed to wait for the restored SSH workspace", list.Content, err)
	}
	if got, err := s.EditorDraft("agent", "session", saved.ID, tab, false, nil); err != nil || got == nil || *got != draft {
		t.Fatal("lost draft while restoring connection", err)
	}
	current := s.Current("agent", "session")
	if current.Revision != 1 || current.ID != saved.ID || current.State != "" || attempts.Load() != before+1 {
		t.Fatal("failed to restore the exact binding")
	}
	if _, err := s.Do(t.Context(), "agent", "session", saved.ID, Request{Action: "list"}, true); err != nil {
		t.Fatal(err)
	}
	t.Run("persistent binding after restart", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
		defer cancel()
		l := s.Logins
		if _, err := os.Stat(l.bindingPath("agent", "session")); !os.IsNotExist(err) {
			t.Fatal("plain SSH binding was persisted")
		}
		first := &Service{Logins: l}
		target := saved
		target.Persistent = true
		binding, err := first.Connect(ctx, "agent", "persistent", target, Credentials{})
		if err != nil {
			t.Fatal(err)
		}
		marker := first.BootMarker("agent", "persistent", binding.ID)
		if len(marker) != 24 || first.BootMarker("wrong", "persistent", binding.ID) != "" {
			t.Fatal("invalid scoped boot marker")
		}
		first.CloseMatching("", "")
		file := l.bindingPath("agent", "persistent")
		data, err := os.ReadFile(file)
		if err != nil || bytes.Contains(data, []byte(password)) {
			t.Fatal("missing or sensitive resume metadata", err)
		}
		second := &Service{Logins: l}
		defer second.CloseMatching("", "")
		before := attempts.Load()
		for _, in := range [][3]string{{"wrong", "persistent", binding.ID}, {"agent", "other", binding.ID}, {"agent", "persistent", saved.ID}} {
			if second.ResumeWorkspace(ctx, in[0], in[1], in[2]) == nil {
				t.Fatal("restored a different binding")
			}
		}
		if attempts.Load() != before || second.Active("persistent") {
			t.Fatal("unrelated input triggered a login")
		}
		if err := second.ResumeWorkspace(ctx, "agent", "persistent", binding.ID); err != nil {
			t.Fatal(err)
		}
		if second.BootMarker("agent", "persistent", binding.ID) != marker {
			t.Fatal("reconnect changed boot marker")
		}
		if got := second.Current("agent", "persistent"); got.ID != binding.ID || got.Dir != binding.Dir || got.Revision < 1 || got.State != "" {
			t.Fatal("failed to restore original target")
		}
		if err := second.ResumeWorkspace(ctx, "agent", "persistent", binding.ID); err != nil || attempts.Load() != before+1 {
			t.Fatal("redundant dial", err)
		}
		second.Disconnect("agent", "persistent", binding.ID)
		if err := second.ResumeWorkspace(ctx, "agent", "persistent", binding.ID); err == nil {
			t.Fatal("explicit disconnect did not revoke binding")
		}
	})
	if err := s.Forget(saved); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Connect(t.Context(), "agent", "session", saved, Credentials{}); !errors.Is(err, errLoad) {
		t.Fatal("used forgotten login")
	}
	if s.Current("agent", "session").Login != "" {
		t.Fatal("forgotten login still active")
	}
}

func TestPersistentReconnectCancellationAndRevocation(t *testing.T) {
	const agentID, sessionID, id = "agent", "chat", "binding"
	logins := NewLogins(t.TempDir(), memoryKeychain{})
	target := Target{ID: id, Address: "demo@host", Auth: "password", Dir: "/project", Persistent: true, Fingerprint: "pin"}
	if err := logins.recordBinding(agentID, sessionID, target); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(logins.bindingPath(agentID, sessionID)); !os.IsNotExist(err) {
		t.Fatal("session-only login left a resume record")
	}
	login, err := logins.save(target, Credentials{Password: "test"})
	if err != nil {
		t.Fatal(err)
	}
	target.Login = login
	if err := logins.recordBinding(agentID, sessionID, target); err != nil {
		t.Fatal(err)
	}
	pending, stop := context.WithCancel(t.Context())
	defer stop()
	w := &workspace{agent: agentID, Target: target, cancel: stop, reconnectDone: pending.Done()}
	s := Service{Logins: logins, work: map[string]*workspace{sessionID: w}}
	defer s.CloseMatching("", "")
	if s.lookup(agentID, sessionID, id) != nil || s.Current(agentID, sessionID).State != "reconnecting" {
		t.Fatal("pending login treated as a live shell")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Millisecond)
	defer cancel()
	if err := s.ResumeWorkspace(ctx, agentID, sessionID, id); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("cancelled wait did not return", err)
	}
	if err := s.Forget(target); err != nil {
		t.Fatal(err)
	}
	if _, ok := logins.savedBinding(agentID, sessionID, id); ok || pending.Err() == nil {
		t.Fatal("forgotten credentials still allow unattended reconnect")
	}
}

func TestSSHRebootGuards(t *testing.T) {
	store, err := session.NewStore(nil, "")
	if err != nil {
		t.Fatal(err)
	}
	ss, err := store.Create(session.Meta{ID: "session", Kind: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	w := &workspace{Target: Target{ID: "binding", Dir: "/project"}, agent: "owner", boot: "new"}
	s := Service{work: map[string]*workspace{"session": w}}
	for _, tc := range []struct{ boot, name, args, want string }{
		{"new", "edit_file", `{"path":"x"}`, "Inspect committed"},
		{"old", "write_file", `{"path":"x","content":"stale"}`, "NOT sent"},
		{"old", "bash", `{"command":"job start","terminal":"line"}`, "NOT sent"},
		{"new", "bash", `{"command":"job start"}`, "Blocked replay"},
		{"new", "bash", `{"command":" job start\r","terminal":"input"}`, "Blocked replay"},
		{"new", "bash", `{"command":"job resume","terminal":"line"}`, "Inspect committed"},
		{"new", "bash", `{"command":"job resume","background":true}`, "Inspect committed"},
	} {
		call := tools.Call{Agent: "owner", Session: ss, Remote: "binding", Name: tc.name, Args: []byte(tc.args),
			SSHStep: tools.SSHStep{Boot: tc.boot, LastLine: "job start", NeedsInspection: true}}
		result, err := s.Execute(t.Context(), call)
		if err != nil || !result.IsError || !strings.Contains(result.Content, tc.want) {
			t.Fatalf("%s: %+v %v", tc.args, result, err)
		}
	}
}

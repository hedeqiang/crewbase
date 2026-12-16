package sshwork

import (
	"bytes"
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
						if req == nil || req.Type != "subsystem" {
							return
						}
						_ = req.Reply(true, nil)
						server := sftp.NewRequestServer(ch, sftp.InMemHandler())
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
	bound, err := connect(password)
	if err != nil {
		t.Fatal(err)
	}
	next, err := s.ChangeRoot(t.Context(), "agent", "session", bound.ID, "/")
	if err != nil || next.ID == bound.ID || next.Auth != "password" {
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
}

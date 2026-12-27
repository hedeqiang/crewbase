package agentdocs

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func archive(t *testing.T, dir string, body []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for name, b := range map[string][]byte{dir + "/open-agent-artifacts": body, dir + "/README.md": []byte("x"), "../evil": []byte("no")} {
		_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(b)), Typeflag: tar.TypeReg})
		_, _ = tw.Write(b)
	}
	tw.Close()
	zw.Close()
	return buf.Bytes()
}

func TestInstallChecksLatestRelease(t *testing.T) {
	if !LocalSupported() {
		t.Skip("no upstream build for this platform")
	}
	asset := "open-agent-artifacts-v0.6.0-" + releaseTriples[platform()]
	good := archive(t, asset, []byte("#!/bin/sh\necho hi\n"))
	sum := sha256.Sum256(good)
	served := good
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			fmt.Fprintf(w, `{"tag_name":"v0.6.0","body":"notes","assets":[{"name":"SHA256SUMS","browser_download_url":"%[1]s/sums"},{"name":"%[2]s.tar.gz","browser_download_url":"%[1]s/a"}]}`, "http://"+r.Host, asset)
		case "/sums":
			fmt.Fprintf(w, "%s  %s.tar.gz\n", hex.EncodeToString(sum[:]), asset)
		case "/a":
			_, _ = w.Write(served)
		}
	}))
	defer srv.Close()
	old := releaseAPI
	releaseAPI = srv.URL + "/latest"
	defer func() { releaseAPI = old }()

	s := &Service{dir: t.TempDir()}
	ctx := context.Background()
	rel, err := s.latest(ctx, true)
	if err != nil || rel.Tag != "v0.6.0" || rel.Notes != "notes" {
		t.Fatalf("%+v %v", rel, err)
	}
	// a tampered download is refused, nothing installed
	served = archive(t, asset, []byte("tampered"))
	if _, err := s.install(ctx, rel); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("tampered: %v", err)
	}
	if _, err := os.Stat(s.binPath("v0.6.0")); err == nil {
		t.Fatal("installed anyway")
	}
	served = good
	bin, err := s.install(ctx, rel)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(bin); !bytes.Contains(b, []byte("echo hi")) {
		t.Fatalf("binary %q", b)
	}
	if _, err := os.Stat(s.appDir() + "/../evil"); err == nil {
		t.Fatal("unpacked outside")
	}
}

func TestTaskTextSuggestionNotification(t *testing.T) {
	var n Note
	n.ID = 42
	n.Type = "suggestion"
	n.Page.ID = "pg_123"
	n.Page.Title = "Architecture RFC"
	n.Page.URL = "http://127.0.0.1:8848/p/pg_123"
	n.Prompt = "Your suggestion was accepted."
	got := TaskText(n, "docs-abc")
	if !strings.Contains(got, "suggestion") || !strings.Contains(got, "Architecture RFC") || !strings.Contains(got, "pg_123") {
		t.Fatalf("unexpected suggestion TaskText:\n%s", got)
	}
	if strings.Contains(got, "thread ") {
		t.Fatalf("suggestion notification without thread_id must not ask to reply to empty thread:\n%s", got)
	}
}

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"v0.3.0", "v0.2.0", true}, {"v0.2.0", "v0.2.0", false}, {"v0.10.0", "v0.9.1", true}, {"v1.0.0", "v1.0.0-rc1", false}, {"v0.2.1", "v0.3.0", false}} {
		if got := newer(c.a, c.b); got != c.want {
			t.Errorf("%s > %s: %v", c.a, c.b, got)
		}
	}
}

func TestAllowedOrigins(t *testing.T) {
	const custom = "https://docs.example.org"
	for _, tc := range []struct{ existing, addr, want string }{
		{"", "127.0.0.1:39215", "http://127.0.0.1:39215"},
		{custom, "[::1]:7788", custom + ",http://[::1]:7788"},
		{"http://127.0.0.1:7788", "127.0.0.1:7788", "http://127.0.0.1:7788"},
		{custom, "", custom},
		{custom, "127.0.0.1:0", custom},
		{custom, "0.0.0.0:7788", custom},
		{custom, "192.168.0.10:7788", custom},
	} {
		if got := allowedOrigins(tc.existing, tc.addr); got != tc.want {
			t.Errorf("allowedOrigins(%q, %q) = %q, want %q", tc.existing, tc.addr, got, tc.want)
		}
	}
}

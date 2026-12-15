package npmruntime

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testRuntime(dir string) *Runtime {
	return &Runtime{Package: "@openartifactsai/cli", Entry: "scripts/open-artifacts.mjs", MinNode: [3]int{22, 18}, Dir: dir}
}

type entry struct {
	name, body string
	typ        byte
	link       string
}

func tgz(t *testing.T, es []entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range es {
		h := &tar.Header{Name: e.name, Mode: 0o644, Size: int64(len(e.body)), Typeflag: e.typ, Linkname: e.link}
		if e.typ == 0 {
			h.Typeflag = tar.TypeReg
		}
		if h.Typeflag != tar.TypeReg {
			h.Size = 0
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			tw.Write([]byte(e.body))
		}
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

var goodPkg = []entry{
	{name: "package/package.json", body: `{"name":"@openartifactsai/cli","version":"9.9.9"}`},
	{name: "package/scripts/open-artifacts.mjs", body: "// runtime\n"},
	{name: "package/link", typ: tar.TypeSymlink, link: "/etc/passwd"},
}

func TestUntarRefusesEscapes(t *testing.T) {
	for _, bad := range []string{"../evil", "package/../../evil", "/abs/evil", `package\..\evil`} {
		dir := t.TempDir()
		f := filepath.Join(t.TempDir(), "x.tgz")
		os.WriteFile(f, tgz(t, []entry{{name: bad, body: "x"}}), 0o644)
		if err := untar(f, dir); err == nil {
			t.Errorf("%s: unpacked", bad)
		}
	}
	dir := t.TempDir()
	f := filepath.Join(t.TempDir(), "x.tgz")
	os.WriteFile(f, tgz(t, goodPkg), 0o644)
	if err := untar(f, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "package", "link")); !os.IsNotExist(err) {
		t.Errorf("a link was unpacked: %v", err)
	}
	if _, err := testRuntime(dir).resolve(filepath.Join(dir, "package"), "9.9.9"); err != nil {
		t.Fatal(err)
	}
}

// registry serves a packument for 9.9.9 with the given integrity.
func registry(t *testing.T, body []byte, integrity string) *httptest.Server {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, ".tgz"):
			w.Write(body)
		case strings.Contains(r.URL.Path, "openartifactsai"):
			json.NewEncoder(w).Encode(map[string]any{
				"dist-tags": map[string]string{"latest": "9.9.9"},
				"versions": map[string]any{"9.9.9": map[string]any{"dist": map[string]string{
					"tarball": srv.URL + "/cli-9.9.9.tgz", "integrity": integrity}}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestInstallChecksIntegrity(t *testing.T) {
	body := tgz(t, goodPkg)
	sum := sha512.Sum512(body)
	good := "sha512-" + base64.StdEncoding.EncodeToString(sum[:])
	ctx := context.Background()

	apps := t.TempDir()
	r := testRuntime(apps)
	srv := registry(t, body, "sha512-"+base64.StdEncoding.EncodeToString(make([]byte, 64)))
	r.Registry = srv.URL
	rel, err := r.lookup(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.install(ctx, rel); err == nil || !strings.Contains(err.Error(), "sha512") {
		t.Fatalf("a mismatching download: %v", err)
	}
	if v := r.Installed(); len(v) != 0 {
		t.Fatalf("installed after a mismatch: %v", v)
	}
	if ents, _ := os.ReadDir(apps); len(ents) != 0 {
		t.Fatalf("left behind: %v", ents)
	}

	srv = registry(t, body, "sha1-abc")
	r.Registry = srv.URL
	if _, err := r.lookup(ctx, ""); err == nil {
		t.Fatal("a version without sha512 was accepted")
	}

	srv = registry(t, body, good)
	r.Registry = srv.URL
	rel, err = r.lookup(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	mismatched := rel
	mismatched.Version = "9.9.8"
	if err := r.install(ctx, mismatched); err == nil || !strings.Contains(err.Error(), "package.json declares") {
		t.Fatalf("archive version mismatch: %v", err)
	}
	if err := r.install(ctx, rel); err != nil {
		t.Fatal(err)
	}
	if v := r.Installed(); len(v) != 1 || v[0] != "9.9.9" {
		t.Fatalf("installed %v", v)
	}
	if _, err := r.lookup(ctx, "../1.0.0"); err == nil {
		t.Fatal("an odd version was accepted")
	}
}

func TestVersions(t *testing.T) {
	r := testRuntime(t.TempDir())
	if !newer("0.14.10", "0.14.9") || newer("0.14.1", "0.14.1") || !newer("1.0.0", "0.99.99") {
		t.Fatal("newer")
	}
	dir := t.TempDir()
	for v, ok := range map[string]bool{"20.11.0": false, "22.17.9": false, "22.18.0": true, "24.1.0": true, "26.13.1": true} {
		node := filepath.Join(dir, "node-"+v)
		os.WriteFile(node, []byte("#!/bin/sh\necho v"+v+"\n"), 0o755)
		if n := r.checkNode(context.Background(), node); n.OK != ok || n.Version != v {
			t.Errorf("%s: %+v", v, n)
		}
	}
	if n := r.checkNode(context.Background(), filepath.Join(dir, "missing")); n.OK {
		t.Error("a missing node is fine")
	}
	// a node that does not start (a broken Homebrew node@22) is passed over
	broken := filepath.Join(dir, "broken")
	os.WriteFile(broken, []byte("#!/bin/sh\necho 'dyld: Library not loaded: libicui18n.74.dylib' >&2\nexit 134\n"), 0o755)
	old := filepath.Join(dir, "node-20.11.0")
	good := filepath.Join(dir, "node-26.13.1")
	if n := r.searchNode(context.Background(), []string{broken, old, good}); !n.OK || n.Path != good {
		t.Fatalf("search: %+v", n)
	}
	n := r.searchNode(context.Background(), []string{broken})
	if n.OK || !strings.Contains(n.Problem, "Library not loaded") {
		t.Fatalf("the reason is not shown: %+v", n)
	}
	if verIn("/opt/homebrew/opt/node@22/bin/node") != "22.0.0" || verIn("/u/.nvm/versions/node/v24.1.0/bin/node") != "24.1.0" {
		t.Fatal("verIn")
	}
}

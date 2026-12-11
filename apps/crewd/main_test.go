package main

import (
	"bytes"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	// a test must not start the person's login shell to read its PATH
	fixPath = func() {}
	os.Exit(m.Run())
}

func TestParseFlagsDefaults(t *testing.T) {
	cfg, err := parseFlags("crewd", nil, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.dump || cfg.opts.Profile != "desktop" || cfg.opts.Root != "" || cfg.opts.Addr != "" || len(cfg.opts.Patches) != 0 {
		t.Fatalf("defaults: %+v", cfg)
	}
}

func TestParseFlagsAll(t *testing.T) {
	cfg, err := parseFlags("crewd", []string{
		"-dump-config", "-profile", "server", "-root", "/data", "-addr", "0.0.0.0:7788",
		"-patch", "a.yml", "-patch", "b.yml",
	}, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	o := cfg.opts
	if !cfg.dump || o.Profile != "server" || o.Root != "/data" || o.Addr != "0.0.0.0:7788" || !slices.Equal(o.Patches, []string{"a.yml", "b.yml"}) {
		t.Fatalf("parsed: %+v", cfg)
	}
}

func TestParseFlagsErrors(t *testing.T) {
	var stderr bytes.Buffer
	_, err := parseFlags("crewd", []string{"-bogus"}, &stderr)
	var ue usageError
	if !errors.As(err, &ue) {
		t.Fatalf("unknown flag: %v", err)
	}
	if !strings.Contains(stderr.String(), "-bogus") || !strings.Contains(stderr.String(), "Usage of crewd") {
		t.Fatalf("stderr: %q", stderr.String())
	}
	if _, err := parseFlags("crewd", []string{"-h"}, &bytes.Buffer{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("-h: %v", err)
	}
	// run reports it the same way, without resolving anything
	if err := run([]string{"crewd", "-root"}, &bytes.Buffer{}, &bytes.Buffer{}); !errors.As(err, &ue) {
		t.Fatalf("run with a flag missing its value: %v", err)
	}
}

// dump runs crewd -dump-config with args and returns what it printed.
func dump(t *testing.T, args ...string) (string, error) {
	t.Helper()
	t.Setenv("CREWBASE_PATCH", "")
	var stdout, stderr bytes.Buffer
	err := run(append([]string{"crewd", "-dump-config"}, args...), &stdout, &stderr)
	return stdout.String(), err
}

func TestDumpConfigUsesRoot(t *testing.T) {
	root := t.TempDir()
	out, err := dump(t, "-root", root)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "- id: ") {
		t.Fatalf("not a YAML list of entries:\n%s", out)
	}
	if !strings.Contains(out, "dir: "+filepath.Join(root, "sessions")) {
		t.Fatalf("sessions are not kept under -root:\n%s", out)
	}
	if !strings.Contains(out, "id: gateway") {
		t.Fatalf("no gateway entry:\n%s", out)
	}
}

func TestDumpConfigAddr(t *testing.T) {
	out, err := dump(t, "-root", t.TempDir(), "-addr", "127.0.0.1:9911")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "addr: 127.0.0.1:9911") {
		t.Fatalf("-addr not in the gateway's config:\n%s", out)
	}
}

func TestDumpConfigProfiles(t *testing.T) {
	root := t.TempDir()
	desktop, err := dump(t, "-root", root)
	if err != nil {
		t.Fatal(err)
	}
	server, err := dump(t, "-root", root, "-profile", "server")
	if err != nil {
		t.Fatal(err)
	}
	if desktop == server {
		t.Fatal("desktop and server profiles resolve to the same tree")
	}
	if _, err := dump(t, "-root", root, "-profile", "nope"); err == nil || !strings.Contains(err.Error(), `unknown profile "nope"`) {
		t.Fatalf("unknown profile: %v", err)
	}
}

// entry is the YAML block of the entry with id in a dump.
func entry(out, id string) string {
	i := strings.Index(out, "- id: "+id+"\n")
	if i < 0 {
		return ""
	}
	rest := out[i+1:]
	if j := strings.Index(rest, "\n- id: "); j >= 0 {
		rest = rest[:j]
	}
	return rest
}

func TestDumpConfigPatches(t *testing.T) {
	root := t.TempDir()
	write := func(p, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	base, err := dump(t, "-root", root)
	if err != nil {
		t.Fatal(err)
	}
	if e := entry(base, "redact"); e == "" || strings.Contains(e, "disabled: true") {
		t.Fatalf("redact before any patch: %q", e)
	}

	// the root's patch applies to every profile
	write(filepath.Join(root, "crewbase.patch.yml"), "- id: redact\n  disabled: true\n")
	out, err := dump(t, "-root", root)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(entry(out, "redact"), "disabled: true") {
		t.Fatalf("root patch not applied:\n%s", entry(out, "redact"))
	}

	// a profile's own patch applies to that profile only
	write(filepath.Join(root, "profiles", "server", "crewbase.patch.yml"), "- id: prompt\n  disabled: true\n")
	if out, _ := dump(t, "-root", root); strings.Contains(entry(out, "prompt"), "disabled: true") {
		t.Fatal("the server profile's patch reached the desktop profile")
	}
	if out, _ := dump(t, "-root", root, "-profile", "server"); !strings.Contains(entry(out, "prompt"), "disabled: true") {
		t.Fatalf("server profile patch not applied:\n%s", entry(out, "prompt"))
	}

	// -patch adds a file after them
	extra := filepath.Join(t.TempDir(), "extra.yml")
	write(extra, "- id: redact\n  disabled: false\n")
	out, err = dump(t, "-root", root, "-patch", extra)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(entry(out, "redact"), "disabled: true") {
		t.Fatalf("-patch did not override the root patch:\n%s", entry(out, "redact"))
	}

	// a patch that is not YAML is an error, not ignored
	bad := filepath.Join(t.TempDir(), "bad.yml")
	write(bad, "- id: [unclosed\n")
	if _, err := dump(t, "-root", root, "-patch", bad); err == nil {
		t.Fatal("a broken patch file was accepted")
	}
}

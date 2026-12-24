package ltx

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/providers/llm/comfy"
)

func TestOnlyLocalOwnerControlsInstallation(t *testing.T) {
	r := httptest.NewRequest("POST", "/api/video/local", nil)
	r.RemoteAddr = "127.0.0.1:11000"
	req := &gateway.Request{HTTP: r, Device: "desktop"}
	if err := owner(req); err != nil {
		t.Fatal(err)
	}
	req.DeviceID = "paired"
	if owner(req) == nil {
		t.Fatal("paired device accepted")
	}
	req.DeviceID = ""
	r.Header.Set("X-Forwarded-For", "192.0.2.8")
	if owner(req) == nil {
		t.Fatal("forwarded request accepted")
	}
}

func TestModelStorageDuringInstallAndAfterStop(t *testing.T) {
	// Suppress the live port probe while exercising the disk snapshot.
	m := &manager{dir: t.TempDir(), phase: "idle", cancel: func() {}}
	put := func(path, contents string) {
		p := filepath.Join(m.dir, path)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	put("models/checkpoints/"+comfy.Checkpoint, "model")
	put("downloads/"+comfy.TextEncoder+"/0", "ab")
	put("downloads/"+comfy.TextEncoder+"/2", "cd")
	if n := m.snapshot(context.Background()).Downloaded; n != 9 {
		t.Fatalf("partial size = %d", n)
	}
	put("models/text_encoders/"+comfy.TextEncoder, "encoder")
	m.python = filepath.Join(m.dir, "python")
	put("python", "")
	put(engine+"/main.py", "")
	put(engine+"/.ready", "")
	if s := m.snapshot(context.Background()); !s.Installed || s.Downloaded != 12 || s.TotalBytes != comfy.ModelBytes {
		t.Fatalf("installed status = %+v", s)
	}
}

func TestManagerValidatesActionsAndStopsOnlyOwnedProcess(t *testing.T) {
	m := &manager{dir: t.TempDir(), phase: "idle"}
	if m.control("install", "https://example.org") == nil || m.control("start", "") == nil || m.control("exec", "") == nil {
		t.Fatal("invalid action accepted")
	}
	if err := m.control("stop", ""); err != nil || m.phase != "idle" {
		t.Fatal("stop without a child should be a no-op")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.cancel = cancel
	if m.control("install", "modelscope") == nil {
		t.Fatal("duplicate installation accepted")
	}
	if err := m.control("stop", ""); err != nil || ctx.Err() == nil || m.phase != "stopping" {
		t.Fatal("did not stop child")
	}
}

package ltx

import (
	"context"
	"github.com/hedeqiang/crewbase/features/gateway"
	"net/http/httptest"
	"testing"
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

// Package ltx manages an optional, owner-started ComfyUI child. Passive
// discovery (including user-managed instances) lives in providers/llm/local.
package ltx

import (
	"context"
	_ "embed"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/comfy"
	"github.com/hedeqiang/crewbase/providers/llm/local"
)

//go:embed setup.py
var setup string

const engine = "ComfyUI-0.50.0"
const addr = "127.0.0.1:8188"

type manager struct {
	c               *kernel.Context
	dir, uv, python string
	mu              sync.Mutex
	phase, failed   string
	cancel          context.CancelFunc
}

type status struct {
	Endpoint   string `json:"endpoint"`
	Model      string `json:"model"`
	ModelName  string `json:"modelName"`
	TotalBytes int64  `json:"totalBytes"`
	Phase      string `json:"phase"`
	Failed     string `json:"failed,omitempty"`
	Installed  bool   `json:"installed"`
	UV         bool   `json:"uv"`
	Downloaded int64  `json:"downloaded"`
}

func findUV() string {
	home, _ := os.UserHomeDir()
	name := "uv"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	for _, candidate := range []string{name, filepath.Join(home, ".local", "bin", name), "/opt/homebrew/bin/uv", "/usr/local/bin/uv"} {
		if p, err := exec.LookPath(candidate); err == nil && filepath.IsAbs(p) {
			return p
		}
	}
	return ""
}

func owner(r *gateway.Request) error {
	if !r.LocalOwner() {
		return &gateway.Error{Status: 403, Code: "LOCAL_VIDEO_OWNER_ONLY", Message: "only the local desktop owner can manage local video"}
	}
	return nil
}

func Register(c *kernel.Context, g *gateway.Gateway) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return
	}
	dir := filepath.Join(cache, "Crewbase", "LocalVideo")
	py := filepath.Join(dir, ".venv", "bin", "python")
	if runtime.GOOS == "windows" {
		py = filepath.Join(dir, ".venv", "Scripts", "python.exe")
	}
	m := &manager{c: c, dir: dir, python: py, uv: findUV(), phase: "idle"}
	const path = "/api/video/local"
	g.Handle(c, gateway.Route{Method: "GET", Path: path, Validate: owner, Handle: func(ctx context.Context, _ *gateway.Request) (any, error) {
		return m.snapshot(ctx), nil
	}})
	g.Handle(c, gateway.Route{Method: "POST", Path: path, Validate: owner, Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
		var b struct{ Action, Source string }
		if err := r.Decode(&b); err != nil {
			return nil, err
		}
		if err := m.control(b.Action, b.Source); err != nil {
			return nil, gateway.BadRequest("%v", err)
		}
		return m.snapshot(ctx), nil
	}})
}

func exists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.Mode().IsRegular()
}

func (m *manager) installed() bool {
	return exists(m.python) && exists(filepath.Join(m.dir, engine, "main.py")) && exists(filepath.Join(m.dir, engine, ".ready")) && exists(filepath.Join(m.dir, "models", "checkpoints", comfy.Checkpoint)) && exists(filepath.Join(m.dir, "models", "text_encoders", comfy.TextEncoder))
}

func occupied() bool {
	conn, err := net.DialTimeout("tcp", addr, 300*time.Millisecond)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

func ready(ctx context.Context) bool {
	ad, _ := comfy.New("comfyui", "http://"+addr)
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	return ad.Probe(ctx) == nil
}

func (m *manager) snapshot(ctx context.Context) status {
	m.mu.Lock()
	s := status{
		Endpoint: "http://" + addr, Model: comfy.Model, ModelName: comfy.ModelName, TotalBytes: comfy.ModelBytes,
		Phase: m.phase, Failed: m.failed, Installed: m.installed(), UV: m.uv != "",
	}
	active := m.cancel != nil
	m.mu.Unlock()
	if !active && occupied() {
		s.Phase = "busy"
		if ready(ctx) {
			s.Phase = "external"
		}
	}
	s.Downloaded = m.weightBytes("checkpoints", comfy.Checkpoint) + m.weightBytes("text_encoders", comfy.TextEncoder)
	return s
}

// A verified weight can coexist briefly with its download parts during
// installation. Count it once, including while the engine is stopped.
func (m *manager) weightBytes(folder, name string) int64 {
	if info, err := os.Stat(filepath.Join(m.dir, "models", folder, name)); err == nil && info.Mode().IsRegular() {
		return info.Size()
	}
	parts, _ := os.ReadDir(filepath.Join(m.dir, "downloads", name))
	var n int64
	for _, part := range parts {
		if info, err := part.Info(); err == nil && info.Mode().IsRegular() {
			n += info.Size()
		}
	}
	return n
}

func (m *manager) control(action, source string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if action == "stop" {
		if m.cancel != nil {
			m.phase = "stopping"
			m.cancel()
		}
		return nil
	}
	if m.cancel != nil {
		return fmt.Errorf("local video is already active")
	}
	switch action {
	case "install":
		if source != "modelscope" && source != "huggingface" {
			return fmt.Errorf("invalid model source")
		}
		m.uv = findUV()
		if m.uv == "" {
			return fmt.Errorf("install uv first")
		}
	case "start":
		if !m.installed() {
			return fmt.Errorf("install local video first")
		}
	default:
		return fmt.Errorf("unknown local video action")
	}
	if occupied() {
		return fmt.Errorf("port 8188 is already in use")
	}
	ctx, cancel := context.WithCancel(m.c.Context())
	m.phase, m.failed, m.cancel = "starting", "", cancel
	if action == "install" {
		m.phase = "engine"
	}
	m.c.Go(func(_ context.Context) {
		defer cancel()
		err := m.run(ctx, action == "install", source)
		if d, ok := kernel.Lookup[*local.Discovery](m.c, local.ServiceKey); ok && m.c.Context().Err() == nil {
			d.ComfyStopped("http://" + addr)
		}
		m.mu.Lock()
		if ctx.Err() == nil {
			m.failed = m.phase
			m.c.Log().Warn("local video exited", "stage", m.phase, "error", err)
		}
		m.phase, m.cancel = "idle", nil
		m.mu.Unlock()
	})
	return nil
}

func (m *manager) rescan(ctx context.Context) {
	if d, ok := kernel.Lookup[*local.Discovery](m.c, local.ServiceKey); ok && ctx.Err() == nil {
		d.Rescan(ctx)
	}
}

func (m *manager) stage(ctx context.Context, p string) {
	m.mu.Lock()
	if ctx.Err() == nil {
		m.phase = p
	}
	m.mu.Unlock()
}

func (m *manager) run(ctx context.Context, install bool, source string) error {
	if err := os.MkdirAll(m.dir, 0700); err != nil {
		return err
	}
	log, err := os.OpenFile(filepath.Join(m.dir, "engine.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	defer log.Close()
	run := func(cmdCtx context.Context, bin string, args ...string) error {
		cmd := exec.CommandContext(cmdCtx, bin, args...)
		cmd.Dir, cmd.Stdout, cmd.Stderr = m.dir, log, log
		cmd.Env = append(os.Environ(), "UV_HTTP_TIMEOUT=180", "PYTORCH_ENABLE_MPS_FALLBACK=1")
		return cmd.Run()
	}
	if install {
		if !exists(m.python) {
			if err := run(ctx, m.uv, "--no-config", "venv", "--python", "3.12", ".venv"); err != nil {
				return err
			}
		}
		if err := run(ctx, m.python, "-I", "-c", setup, "engine"); err != nil {
			return err
		}
		m.stage(ctx, "deps")
		if err := run(ctx, m.uv, "--no-config", "pip", "install", "--python", m.python, "-r", "requirements.txt"); err != nil {
			return err
		}
		m.stage(ctx, "weights")
		if err := run(ctx, m.python, "-I", "-c", setup, source); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(m.dir, engine, ".ready"), nil, 0600); err != nil {
			return err
		}
		m.stage(ctx, "starting")
		if occupied() {
			return fmt.Errorf("port 8188 is already in use")
		}
	}
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	m.c.Go(func(_ context.Context) {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		limit := time.NewTimer(3 * time.Minute)
		defer limit.Stop()
		for {
			select {
			case <-child.Done():
				return
			case <-limit.C:
				cancel()
				return
			case <-tick.C:
				if ready(child) {
					m.rescan(child)
					m.stage(child, "running")
					return
				}
			}
		}
	})
	return run(child, m.python, "-E", "-s", "-u", filepath.Join(engine, "main.py"), "--base-directory", m.dir, "--listen", "127.0.0.1", "--port", "8188", "--offline", "--disable-all-custom-nodes", "--disable-metadata", "--disable-auto-launch", "--disable-assets")
}

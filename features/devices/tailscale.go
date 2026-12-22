package devices

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

// Tailscale owns login, certificates and the network. We only manage an HTTPS
// Serve mapping to this gateway. Never return raw CLI output (account, peer
// identities and login URLs) or accept a proxy target from the browser.
type tailStatus struct {
	State      string `json:"state"`
	URL        string `json:"url,omitempty"`
	CanDisable bool   `json:"canDisable,omitempty"`
	port       string
	target     string
}

type tailNode struct {
	BackendState string
	Self         struct{ DNSName string }
	CertDomains  []string
}

type serveConfig struct {
	TCP map[string]struct{ HTTPS bool }
	Web map[string]struct {
		Handlers map[string]struct{ Proxy string }
	}
	AllowFunnel map[string]bool
	Foreground  map[string]*serveConfig
}

type tailCLI func(context.Context, ...string) ([]byte, error)

func tailscaleCLI(ctx context.Context, args ...string) ([]byte, error) {
	path, err := exec.LookPath("tailscale")
	if err != nil {
		switch runtime.GOOS {
		case "darwin":
			path = "/Applications/Tailscale.app/Contents/MacOS/Tailscale"
		case "windows":
			path = `C:\Program Files\Tailscale\tailscale.exe`
		default:
			return nil, exec.ErrNotFound
		}
		if _, err := exec.LookPath(path); err != nil {
			return nil, exec.ErrNotFound
		}
	}
	if !filepath.IsAbs(path) {
		return nil, exec.ErrNotFound
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.WaitDelay = time.Second
	return cmd.Output()
}

func tailHost(name string) string {
	name = strings.ToLower(strings.TrimSuffix(name, "."))
	if len(name) > 253 || !strings.HasSuffix(name, ".ts.net") {
		return ""
	}
	for label := range strings.SplitSeq(name, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return ""
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return ""
			}
		}
	}
	return name
}

func (c *serveConfig) occupied(port string) bool {
	if _, ok := c.TCP[port]; ok {
		return true
	}
	for hp := range c.Web {
		if strings.HasSuffix(hp, ":"+port) {
			return true
		}
	}
	for hp, enabled := range c.AllowFunnel {
		if enabled && strings.HasSuffix(hp, ":"+port) {
			return true
		}
	}
	for _, fg := range c.Foreground {
		if fg != nil && fg.occupied(port) {
			return true
		}
	}
	return false
}

func (c *serveConfig) inspect(name, target string) tailStatus {
	// A Funnel on the same port would make the URL public. A foreground
	// listener, unrelated hostname or additional path must survive any edit.
	public := map[string]bool{}
	busy := map[string]bool{}
	for hp, enabled := range c.AllowFunnel {
		if _, port, err := net.SplitHostPort(hp); err == nil && enabled {
			public[port] = true
		}
	}
	for hp := range c.Web {
		if host, port, err := net.SplitHostPort(hp); err == nil && host != name {
			busy[port] = true
		}
	}
	var found tailStatus
	for hp, web := range c.Web {
		host, port, err := net.SplitHostPort(hp)
		n, e := strconv.ParseUint(port, 10, 16)
		if err != nil || e != nil || n == 0 || host != name {
			continue
		}
		for path, handler := range web.Handlers {
			proxy := strings.TrimSuffix(handler.Proxy, "/")
			if proxy != target && proxy != strings.Replace(target, "127.0.0.1", "localhost", 1) {
				continue
			}
			if public[port] {
				return tailStatus{State: "public"}
			}
			if path != "/" || !c.TCP[port].HTTPS {
				continue
			}
			// Prefer the standard endpoint when several mappings exist.
			if found.port != "" && (found.port == "443" || port != "443" && port >= found.port) {
				continue
			}
			canDisable := len(web.Handlers) == 1 && !busy[port]
			for _, fg := range c.Foreground {
				if fg != nil && fg.occupied(port) {
					canDisable = false
				}
			}
			found = tailStatus{State: "ready", URL: tailURL(name, port), CanDisable: canDisable, port: port, target: proxy}
		}
	}
	if found.State != "" {
		return found
	}
	for _, port := range []string{"443", "8443"} {
		if !c.occupied(port) {
			return tailStatus{State: "available", URL: tailURL(name, port), port: port, target: target}
		}
	}
	return tailStatus{State: "conflict"}
}

func tailURL(host, port string) string {
	if port == "443" {
		return "https://" + host
	}
	return "https://" + net.JoinHostPort(host, port)
}

func (run tailCLI) status(ctx context.Context, addr string) tailStatus {
	raw, err := run(ctx, "status", "--json", "--peers=false")
	if errors.Is(err, exec.ErrNotFound) {
		return tailStatus{State: "missing"}
	}
	var node tailNode
	if err != nil || json.Unmarshal(raw, &node) != nil {
		return tailStatus{State: "unavailable"}
	}
	switch node.BackendState {
	case "Running":
	case "Stopped":
		return tailStatus{State: "stopped"}
	case "NeedsLogin", "NeedsMachineAuth", "NoState":
		return tailStatus{State: "login"}
	default:
		return tailStatus{State: "unavailable"}
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil || host != "127.0.0.1" {
		return tailStatus{State: "unsupported"}
	}
	name := tailHost(node.Self.DNSName)
	if name == "" {
		return tailStatus{State: "dns"}
	}
	raw, err = run(ctx, "serve", "status", "--json")
	var cfg *serveConfig
	if err != nil || json.Unmarshal(raw, &cfg) != nil || cfg == nil {
		return tailStatus{State: "unavailable"}
	}
	state := cfg.inspect(name, "http://127.0.0.1:"+port)
	if state.State == "available" && !slices.ContainsFunc(node.CertDomains, func(s string) bool { return tailHost(s) == name }) {
		return tailStatus{State: "https"}
	}
	return state
}

func (run tailCLI) change(ctx context.Context, addr, action, expected string) (tailStatus, error) {
	before := run.status(ctx, addr)
	if before.URL == "" || before.URL != expected ||
		!(action == "enable" && before.State == "available" || action == "disable" && before.CanDisable) {
		return tailStatus{}, &gateway.Error{Status: 409, Code: "tailscale_changed", Message: "Tailscale configuration changed. Check again."}
	}
	args := []string{"serve", "--bg", "--https=" + before.port, before.target}
	if action == "disable" {
		args = append(args, "off")
	}
	_, err := run(ctx, args...)
	after := run.status(ctx, addr)
	verified := after.State == "ready" && after.URL == expected
	if action == "disable" {
		verified = after.State == "available" || after.State == "conflict" || (after.State == "ready" && after.URL != expected)
	}
	if err != nil || !verified {
		return tailStatus{}, &gateway.Error{Status: 502, Code: "tailscale_serve", Message: "Could not verify Tailscale Serve. Check its permissions and status."}
	}
	return after, nil
}

func registerTailscale(c *kernel.Context, g *gateway.Gateway, run tailCLI) {
	var mu sync.Mutex
	handle := func(ctx context.Context, r *gateway.Request) (any, error) {
		host := (&url.URL{Host: r.HTTP.Host}).Hostname()
		if !r.LocalOwner() || !(host == "localhost" || net.ParseIP(host).IsLoopback()) {
			return nil, gateway.NotFound()
		}
		mu.Lock()
		defer mu.Unlock()
		if r.HTTP.Method == "GET" {
			return run.status(ctx, g.Addr()), nil
		}
		var b struct{ Action, URL string }
		if err := r.Decode(&b); err != nil {
			return nil, err
		}
		if (b.Action != "enable" && b.Action != "disable") || b.URL == "" {
			return nil, gateway.BadRequest("expected enable or disable and the displayed URL")
		}
		return run.change(ctx, g.Addr(), b.Action, b.URL)
	}
	for _, method := range []string{"GET", "POST"} {
		g.Handle(c, gateway.Route{Method: method, Path: "/api/tailscale", MaxBody: 1024, Handle: handle})
	}
}

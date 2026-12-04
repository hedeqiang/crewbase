// Package netguard keeps outbound HTTP requests Crewbase makes on someone
// else's say-so (link previews, webhook deliveries) away from this machine,
// its network and cloud metadata services: names are resolved first, every
// address is checked, and the connection goes to the very address that was
// checked (no second lookup an attacker could answer differently).
package netguard

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/internal/netproxy"
)

// ErrBlocked: the address is not a public one (and not allowed).
var ErrBlocked = errors.New("address is not public")

// nonPublic: ranges beyond what netip already knows. 198.18.0.0/15 is
// left out on purpose: proxies in fake-IP / TUN mode (Clash, Surge…)
// answer every name with an address there and resolve the name themselves.
var nonPublic = func() []netip.Prefix {
	var out []netip.Prefix
	for _, p := range []string{
		"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16",
		"172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24", "192.168.0.0/16",
		"198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4",
		"::/128", "::1/128", "64:ff9b::/96", "64:ff9b:1::/48", "100::/64", "2001:db8::/32",
		"fc00::/7", "fe80::/10", "fec0::/10", "ff00::/8",
	} {
		out = append(out, netip.MustParsePrefix(p))
	}
	return out
}()

// Blocked reports whether ip is loopback, private, link-local (cloud
// metadata lives there), multicast, unspecified or otherwise not a public
// unicast address.
func Blocked(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	for _, p := range nonPublic {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// LocalName reports names that mean this machine or the LAN, refused
// before any lookup.
func LocalName(h string) bool {
	h = strings.TrimSuffix(strings.ToLower(h), ".")
	if h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".internal") {
		return true
	}
	if ip, err := netip.ParseAddr(strings.Trim(h, "[]")); err == nil {
		return Blocked(ip)
	}
	return false
}

// Guard resolves and checks addresses. Allow lets chosen ranges through
// (an admin's private network); loopback and link-local are never allowed
// unless listed exactly.
type Guard struct {
	Allow  []netip.Prefix
	Lookup func(ctx context.Context, host string) ([]netip.Addr, error)
}

func (g *Guard) allowed(ip netip.Addr) bool {
	ip = ip.Unmap()
	for _, p := range g.Allow {
		if p.Contains(ip) {
			return true
		}
	}
	return !Blocked(ip)
}

// Resolve returns host's addresses, refusing them all when any one is not
// allowed (a name with a public and a private address is refused).
func (g *Guard) Resolve(ctx context.Context, host string) ([]netip.Addr, error) {
	h := strings.Trim(host, "[]")
	var ips []netip.Addr
	if ip, err := netip.ParseAddr(h); err == nil {
		ips = []netip.Addr{ip}
	} else {
		lower := strings.TrimSuffix(strings.ToLower(h), ".")
		if lower == "localhost" || strings.HasSuffix(lower, ".localhost") {
			return nil, fmt.Errorf("%s: %w", host, ErrBlocked)
		}
		look := g.Lookup
		if look == nil {
			look = func(ctx context.Context, host string) ([]netip.Addr, error) {
				return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			}
		}
		ips, err = look(ctx, h)
		if err != nil {
			return nil, err
		}
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("no address for %s", host)
	}
	for _, ip := range ips {
		if !g.allowed(ip) {
			return nil, fmt.Errorf("%s (%s): %w", host, ip, ErrBlocked)
		}
	}
	return ips, nil
}

type proxyAuthKey struct{}

type proxyAuth struct {
	mu   sync.Mutex
	addr string
}

func (p *proxyAuth) allow(u *url.URL) {
	if u == nil {
		return
	}
	addr := u.Host
	if _, _, err := net.SplitHostPort(addr); err != nil {
		switch u.Scheme {
		case "https":
			addr = net.JoinHostPort(u.Hostname(), "443")
		case "socks5", "socks5h":
			addr = net.JoinHostPort(u.Hostname(), "1080")
		default:
			addr = net.JoinHostPort(u.Hostname(), "80")
		}
	}
	p.mu.Lock()
	p.addr = addr
	p.mu.Unlock()
}

func (p *proxyAuth) allowed(addr string) bool {
	p.mu.Lock()
	want := p.addr
	p.mu.Unlock()
	return want != "" && addr == want
}

type proxyAuthTransport struct {
	base *http.Transport
}

func (t *proxyAuthTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	pa := &proxyAuth{}
	return t.base.RoundTrip(req.WithContext(context.WithValue(req.Context(), proxyAuthKey{}, pa)))
}

func (t *proxyAuthTransport) CloseIdleConnections() {
	t.base.CloseIdleConnections()
}

// Client is an HTTP client whose connections only reach allowed addresses.
// With a proxy set (Settings › 网络代理) the site is checked before the
// request goes to the proxy (whose own address is not the site's), and a
// site at an allowed private address is reached directly.
func (g *Guard) Client(timeout time.Duration, maxRedirects int) *http.Client {
	dialer := &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}
	tr := &http.Transport{
		Proxy: func(req *http.Request) (*url.URL, error) {
			p, err := g.Proxy(req)
			if err != nil || p == nil {
				return nil, err
			}
			if pa, ok := req.Context().Value(proxyAuthKey{}).(*proxyAuth); ok {
				pa.allow(p)
			}
			return p, nil
		},
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if pa, ok := ctx.Value(proxyAuthKey{}).(*proxyAuth); ok && pa.allowed(addr) {
				return dialer.DialContext(ctx, network, addr)
			}
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips, err := g.Resolve(ctx, host)
			if err != nil {
				return nil, err
			}
			var last error
			for _, ip := range ips {
				c, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
				if err == nil {
					return c, nil
				}
				last = err
			}
			return nil, last
		},
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
		MaxIdleConns:          20,
		IdleConnTimeout:       60 * time.Second,
		ForceAttemptHTTP2:     true,
	}
	return &http.Client{
		Transport: &proxyAuthTransport{base: tr},
		Timeout:   timeout * 2,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > maxRedirects {
				return fmt.Errorf("more than %d redirects", maxRedirects)
			}
			if req.URL.Scheme != "https" && req.URL.Scheme != "http" {
				return fmt.Errorf("redirect to %s", req.URL.Scheme)
			}
			return nil
		},
	}
}

// Proxy is the transport's Proxy: the proxy set in Crewbase (never the
// environment's), once the site checks out. An allowed private site is not
// sent to the proxy, which may not reach it.
//
// The proxy resolves the name again itself; a name answering it with a
// private address it can reach is the one thing this cannot see.
func (g *Guard) Proxy(req *http.Request) (*url.URL, error) {
	p, err := netproxy.Configured(req)
	if err != nil || p == nil {
		return nil, err
	}
	ips, err := g.Resolve(req.Context(), req.URL.Hostname())
	if err != nil {
		return nil, err
	}
	for _, ip := range ips {
		if Blocked(ip) {
			return nil, nil
		}
	}
	return p, nil
}

// ParsePrefixes reads "10.0.0.0/8, 192.168.1.5" (a bare address is /32 or /128).
func ParsePrefixes(xs []string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, x := range xs {
		x = strings.TrimSpace(x)
		if x == "" {
			continue
		}
		if !strings.Contains(x, "/") {
			ip, err := netip.ParseAddr(x)
			if err != nil {
				return nil, fmt.Errorf("%q is not an address or range", x)
			}
			out = append(out, netip.PrefixFrom(ip, ip.BitLen()))
			continue
		}
		p, err := netip.ParsePrefix(x)
		if err != nil {
			return nil, fmt.Errorf("%q is not an address or range", x)
		}
		out = append(out, p.Masked())
	}
	return out, nil
}

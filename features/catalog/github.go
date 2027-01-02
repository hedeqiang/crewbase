package catalog

// GitHub sign-in for the github preset: the OAuth device flow of a
// Crewbase-registered GitHub App (works the same for a classic OAuth App),
// so no client secret ships in the binary.
//
//  1. POST {github}/login/device/code (client_id[, scope]) → device_code,
//     user_code, verification_uri, expires_in, interval.
//  2. The person enters user_code at verification_uri (the dialog shows it).
//  3. We poll POST {github}/login/oauth/access_token (client_id,
//     device_code, grant_type=urn:ietf:params:oauth:grant-type:device_code)
//     no faster than interval: authorization_pending → keep polling;
//     slow_down → interval += 5s (or the interval the answer gives);
//     expired_token / access_denied end the flow.
//
// The access token is stored like a pasted token (mcp.SecretRef(server,
// "token"), the server's Authorization header references it). GitHub App
// user tokens may expire (8 h) with a refresh token (6 months); tokens made
// with the device flow refresh without the client secret
// (docs.github.com › Refreshing user access tokens), so the refresh token
// and expiry are kept under mcp.SignInRef(server) and refreshLoop renews
// the token before it expires and reconnects the server. When refreshing
// fails the server answers 401 and the UI offers to sign in again.
//
// Scopes: a GitHub App's access comes from its permissions and where it is
// installed, and GitHub ignores scope (except offline_access) for App
// client ids ("Iv…"). For a classic OAuth App client id we ask for
// githubScope, what the GitHub MCP server's tools need: repo (repositories,
// issues, pull requests, Actions, code security alerts) and read:org
// (organisations and teams).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"
	ghoauth "golang.org/x/oauth2/github"

	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/features/mcp"
)

// GitHubClientID is the built-in client id of Crewbase's GitHub App. Set
// at build time with
//
//	-ldflags "-X github.com/hedeqiang/crewbase/features/catalog.GitHubClientID=…"
//
// and overridden by the plugin config githubClientId and the environment
// variable CREWBASE_GITHUB_CLIENT_ID. Empty = no sign-in; the github
// preset then asks for a personal access token.
var GitHubClientID = "Iv23li29Z9IsHKCUbKuE"

// GitHubAppSlug is the App's URL name (github.com/apps/<slug>), used to
// link to its installation page when the signed-in person has not
// installed it anywhere. Config githubAppSlug, env CREWBASE_GITHUB_APP_SLUG.
var GitHubAppSlug = ""

// githubScope is asked of classic OAuth Apps (GitHub Apps ignore scope).
const githubScope = "repo read:org"

// Config of the catalog plugin.
type Config struct {
	GitHubClientID string `json:"githubClientId"`
	GitHubAppSlug  string `json:"githubAppSlug"`
	// GitHubURL / GitHubAPIURL default to https://github.com and
	// https://api.github.com (tests and GitHub Enterprise point elsewhere).
	GitHubURL    string `json:"githubUrl"`
	GitHubAPIURL string `json:"githubApiUrl"`
}

// ErrNoSignIn: the preset has no built-in sign-in configured.
var ErrNoSignIn = errors.New("sign-in is not available for this item")

type githubSignIn struct {
	s                   *Service
	clientID, slug      string
	base, api           string
	client              *http.Client
	tick, refreshBefore time.Duration

	mu      sync.Mutex
	tokenMu sync.Mutex             // serializes credential updates between store and refreshDue
	flows   map[string]*deviceFlow // by preset id
}

func newGitHubSignIn(s *Service, cfg Config) *githubSignIn {
	pick := func(env, cfg, def string) string {
		if v := strings.TrimSpace(os.Getenv(env)); v != "" {
			return v
		}
		if v := strings.TrimSpace(cfg); v != "" {
			return v
		}
		return def
	}
	trim := func(u, def string) string {
		if u = strings.TrimRight(strings.TrimSpace(u), "/"); u == "" {
			return def
		}
		return u
	}
	return &githubSignIn{s: s,
		clientID: pick("CREWBASE_GITHUB_CLIENT_ID", cfg.GitHubClientID, GitHubClientID),
		slug:     pick("CREWBASE_GITHUB_APP_SLUG", cfg.GitHubAppSlug, GitHubAppSlug),
		base:     trim(cfg.GitHubURL, "https://github.com"),
		api:      trim(cfg.GitHubAPIURL, "https://api.github.com"),
		client:   &http.Client{Timeout: 30 * time.Second},
		tick:     time.Minute, refreshBefore: 10 * time.Minute,
		flows: map[string]*deviceFlow{},
	}
}

// signInReady reports whether a preset's SignIn can run.
func (s *Service) signInReady(kind string) bool {
	return kind == "github" && s.gh != nil && s.gh.clientID != ""
}

func (g *githubSignIn) app() bool { return strings.HasPrefix(g.clientID, "Iv") }

// oauthConfig builds the golang.org/x/oauth2 configuration for GitHub or GHE.
func (g *githubSignIn) oauthConfig(clientID string, includeScopes bool) *oauth2.Config {
	ep := ghoauth.Endpoint
	if g.base != "https://github.com" {
		ep.AuthURL = g.base + "/login/oauth/authorize"
		ep.TokenURL = g.base + "/login/oauth/access_token"
		ep.DeviceAuthURL = g.base + "/login/device/code"
	}
	ep.AuthStyle = oauth2.AuthStyleInParams
	cfg := &oauth2.Config{
		ClientID: clientID,
		Endpoint: ep,
	}
	if includeScopes && !strings.HasPrefix(clientID, "Iv") {
		cfg.Scopes = strings.Fields(githubScope)
	}
	return cfg
}

// githubOAuthTransport ensures GitHub's OAuth endpoints answer JSON and
// normalizes GitHub's HTTP 200 {"error": ...} responses on /login/device/code
// to HTTP 400 so oauth2.Config.DeviceAuth returns a typed *oauth2.RetrieveError.
type githubOAuthTransport struct {
	base http.RoundTripper
}

func (t githubOAuthTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	r := req.Clone(req.Context())
	if r.Header.Get("Accept") == "" {
		r.Header.Set("Accept", "application/json")
	}
	resp, err := base.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 && strings.HasSuffix(r.URL.Path, "/login/device/code") {
		b, rerr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if rerr != nil {
			return nil, rerr
		}
		var probe struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(b, &probe) == nil && probe.Error != "" {
			resp.StatusCode = http.StatusBadRequest
			resp.Status = "400 Bad Request"
		}
		resp.Body = io.NopCloser(bytes.NewReader(b))
		resp.ContentLength = int64(len(b))
	}
	return resp, nil
}

func (g *githubSignIn) oauthContext(ctx context.Context) context.Context {
	cl := *g.client
	cl.Transport = githubOAuthTransport{base: g.client.Transport}
	return context.WithValue(ctx, oauth2.HTTPClient, &cl)
}

func formatOAuthError(err error) error {
	var re *oauth2.RetrieveError
	if errors.As(err, &re) {
		switch {
		case re.ErrorDescription != "" && re.ErrorCode != "":
			return fmt.Errorf("GitHub: %s (%s)", re.ErrorDescription, re.ErrorCode)
		case re.ErrorCode != "":
			return fmt.Errorf("GitHub: %s", re.ErrorCode)
		case re.Response != nil:
			return fmt.Errorf("GitHub answered %s", re.Response.Status)
		}
	}
	return err
}

// SignInView is a device sign-in as the API shows it.
type SignInView struct {
	// State: pending | done | denied | expired | error.
	State           string    `json:"state"`
	UserCode        string    `json:"userCode,omitempty"`
	VerificationURI string    `json:"verificationUri,omitempty"`
	ExpiresAt       time.Time `json:"expiresAt,omitzero"`
	Error           string    `json:"error,omitempty"`
	Server          string    `json:"server,omitempty"`
	// NoInstallation: signed in, but the App is installed on no account,
	// so no repository is visible yet; InstallURL is where to install it
	// (empty when the App's slug is not configured).
	NoInstallation bool   `json:"noInstallation,omitempty"`
	InstallURL     string `json:"installUrl,omitempty"`
}

type deviceFlow struct {
	view   SignInView
	cancel context.CancelFunc
}

// Start begins a device sign-in for preset id (replacing one in progress).
// scope is the MCP scope a newly created server gets.
func (g *githubSignIn) Start(id, scope string) (SignInView, error) {
	p, ok := preset(id)
	if !ok {
		return SignInView{}, ErrUnknown
	}
	if p.SignIn != "github" || g.clientID == "" {
		return SignInView{}, ErrNoSignIn
	}
	cfg := g.oauthConfig(g.clientID, true)
	ctx, cancel := context.WithCancel(g.s.c.Context())
	da, err := cfg.DeviceAuth(g.oauthContext(ctx))
	if err == nil && (da.DeviceCode == "" || da.UserCode == "") {
		err = errors.New("GitHub: no device code in the answer")
	}
	if err != nil {
		cancel()
		return SignInView{}, formatOAuthError(err)
	}
	if da.VerificationURI == "" {
		da.VerificationURI = g.base + "/login/device"
	}
	if da.Expiry.IsZero() {
		da.Expiry = time.Now().Add(15 * time.Minute).UTC()
	}
	f := &deviceFlow{cancel: cancel, view: SignInView{State: "pending", UserCode: da.UserCode, VerificationURI: da.VerificationURI,
		ExpiresAt: da.Expiry.UTC()}}
	view := f.view
	g.mu.Lock()
	if old := g.flows[id]; old != nil {
		old.cancel()
	}
	g.flows[id] = f
	g.mu.Unlock()
	go g.poll(ctx, f, p, scope, cfg, da)
	return view, nil
}

// View returns the sign-in in progress (or finished) for preset id.
func (g *githubSignIn) View(id string) (SignInView, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	f := g.flows[id]
	if f == nil {
		return SignInView{}, false
	}
	return f.view, true
}

// Cancel stops and forgets preset id's sign-in.
func (g *githubSignIn) Cancel(id string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	f := g.flows[id]
	if f == nil {
		return false
	}
	f.cancel()
	delete(g.flows, id)
	return true
}

func (g *githubSignIn) set(f *deviceFlow, fn func(*SignInView)) {
	g.mu.Lock()
	fn(&f.view)
	g.mu.Unlock()
}

func isTransientDevicePollErr(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var re *oauth2.RetrieveError
	if errors.As(err, &re) {
		// Definite OAuth error codes (access_denied, expired_token,
		// incorrect_device_code, etc.) are terminal; HTTP 5xx without an
		// OAuth error code is transient.
		return re.ErrorCode == "" && re.Response != nil && re.Response.StatusCode >= http.StatusInternalServerError
	}
	// Non-RetrieveError (network hiccup, EOF, temporary dial failure) is transient.
	return true
}

func (g *githubSignIn) poll(ctx context.Context, f *deviceFlow, p Preset, scope string, cfg *oauth2.Config, da *oauth2.DeviceAuthResponse) {
	defer f.cancel()
	fail := func(state string, err error) {
		g.set(f, func(v *SignInView) { v.State, v.Error = state, err.Error() })
	}
	var tok *oauth2.Token
	for {
		var err error
		tok, err = cfg.DeviceAccessToken(g.oauthContext(ctx), da)
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, context.DeadlineExceeded) || (!da.Expiry.IsZero() && time.Now().After(da.Expiry)) {
			fail("expired", errors.New("the code expired before it was entered"))
			return
		}
		if isTransientDevicePollErr(err) {
			// Network hiccup or GitHub 5xx: keep polling until da.Expiry;
			// DeviceAccessToken waits da.Interval before the next request.
			continue
		}
		var re *oauth2.RetrieveError
		if errors.As(err, &re) {
			switch re.ErrorCode {
			case "expired_token", "token_expired":
				fail("expired", formatOAuthError(err))
			case "access_denied":
				fail("denied", formatOAuthError(err))
			default:
				fail("error", formatOAuthError(err))
			}
			return
		}
		fail("error", err)
		return
	}
	if tok.AccessToken == "" {
		fail("error", errors.New("GitHub: no access token in the answer"))
		return
	}
	server, err := g.store(p, scope, cfg.ClientID, tok)
	if err != nil {
		fail("error", err)
		return
	}
	// whether the App is installed anywhere is known before "done",
	// so the dialog never shows a finished sign-in without that hint
	none := false
	if g.app() {
		if n, err := g.installations(ctx, tok.AccessToken); err == nil && n == 0 {
			none = true
		}
	}
	g.set(f, func(v *SignInView) {
		v.State, v.Server = "done", server
		if none {
			v.NoInstallation = true
			if g.slug != "" {
				v.InstallURL = g.base + "/apps/" + url.PathEscape(g.slug) + "/installations/new"
			}
		}
	})
}

// refreshState is kept under mcp.SignInRef(server).
type refreshState struct {
	RefreshToken  string    `json:"refreshToken"`
	Expiry        time.Time `json:"expiry"`
	RefreshExpiry time.Time `json:"refreshExpiry,omitzero"`
	ClientID      string    `json:"clientId"`
}

func tokenInput(p Preset) string {
	for _, x := range p.Inputs {
		if x.Secret {
			return x.ID
		}
	}
	return "token"
}

// store keeps the token and creates (or, signing in again, updates and
// reconnects) the preset's server.
func (g *githubSignIn) store(p Preset, scope, clientID string, tok *oauth2.Token) (string, error) {
	g.tokenMu.Lock()
	defer g.tokenMu.Unlock()
	svc, cs := g.s.mcp(), g.s.creds()
	if svc == nil {
		return "", errors.New("the mcp service is not running")
	}
	if cs == nil {
		return "", errors.New("no credential store is available to keep the token")
	}
	in := map[string]string{tokenInput(p): tok.AccessToken}
	if _, ok := svc.Get(p.Server); !ok {
		if _, err := g.s.addServer(svc, p, Request{Inputs: in, Scope: scope}); err != nil {
			return "", err
		}
	} else {
		srv, secrets, err := p.build(in, svc.ServerDir(p.Server))
		if err != nil {
			return "", err
		}
		for ref, v := range secrets {
			if err := cs.Set(ref, v); err != nil {
				return "", fmt.Errorf("store %s: %w", ref, err)
			}
		}
		g.saveRefresh(cs, p.Server, clientID, tok)
		_, err = svc.Update(p.Server, func(x *mcp.Server) {
			if x.Headers == nil {
				x.Headers = map[string]string{}
			}
			for k, v := range srv.Headers {
				x.Headers[k] = v
			}
			x.Enabled = true
		})
		return p.Server, err
	}
	g.saveRefresh(cs, p.Server, clientID, tok)
	return p.Server, nil
}

func (g *githubSignIn) saveRefresh(cs *credentials.Service, server, clientID string, tok *oauth2.Token) {
	ref := mcp.SignInRef(server)
	if tok.RefreshToken == "" || tok.Expiry.IsZero() {
		_ = cs.Delete(ref) // a token that does not expire
		return
	}
	if clientID == "" {
		clientID = g.clientID
	}
	st := refreshState{RefreshToken: tok.RefreshToken, ClientID: clientID, Expiry: tok.Expiry.UTC()}
	if raw := tok.Extra("refresh_token_expires_in"); raw != nil {
		if secs, ok := raw.(float64); ok && secs > 0 {
			st.RefreshExpiry = time.Now().Add(time.Duration(secs) * time.Second).UTC()
		}
	}
	b, _ := json.Marshal(st)
	if err := cs.Set(ref, string(b)); err != nil {
		g.s.c.Log().Warn("catalog: could not keep the GitHub refresh token", "err", err)
	}
}

// installations counts the App installations the token can see.
func (g *githubSignIn) installations(ctx context.Context, token string) (int, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", g.api+"/user/installations?per_page=1", nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	res, err := g.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return 0, fmt.Errorf("GitHub answered %s", res.Status)
	}
	var v struct {
		Total int `json:"total_count"`
	}
	err = json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&v)
	return v.Total, err
}

// refreshLoop renews expiring GitHub tokens (at start, then every tick).
func (g *githubSignIn) refreshLoop(ctx context.Context) {
	for {
		g.refreshDue(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(g.tick):
		}
	}
}

// refreshDue refreshes the token of every signed-in GitHub server that
// expires within refreshBefore, and reconnects it.
// refreshRevoked are the OAuth errors after which a refresh token is no use
// (GitHub's docs, "Refreshing user access tokens"); others are retried.
var refreshRevoked = map[string]bool{
	"bad_refresh_token": true, "incorrect_client_credentials": true,
	"unauthorized_client": true, "invalid_grant": true, "access_denied": true,
}

func (g *githubSignIn) refreshDue(ctx context.Context) {
	svc, cs := g.s.mcp(), g.s.creds()
	if svc == nil || cs == nil {
		return
	}
	for _, p := range builtin.Presets {
		if p.SignIn != "github" {
			continue
		}
		if _, ok := svc.Get(p.Server); !ok {
			continue
		}
		ref := mcp.SignInRef(p.Server)
		g.tokenMu.Lock()
		raw, err := cs.Resolve(ctx, ref)
		g.tokenMu.Unlock()
		if err != nil || raw == "" {
			continue
		}
		var st refreshState
		if json.Unmarshal([]byte(raw), &st) != nil || st.RefreshToken == "" || time.Until(st.Expiry) > g.refreshBefore {
			continue
		}
		origRefresh := st.RefreshToken
		id := st.ClientID
		if id == "" {
			id = g.clientID
		}
		cfg := g.oauthConfig(id, false)
		tok, err := cfg.TokenSource(g.oauthContext(ctx), &oauth2.Token{
			RefreshToken: origRefresh,
			Expiry:       time.Unix(1, 0),
		}).Token()
		g.tokenMu.Lock()
		// Re-check stored refresh token before deleting or overwriting so an
		// in-flight refresh cannot clobber or delete a fresh sign-in from store().
		curRaw, curErr := cs.Resolve(ctx, ref)
		var curSt refreshState
		stillSame := curErr == nil && curRaw != "" && json.Unmarshal([]byte(curRaw), &curSt) == nil && curSt.RefreshToken == origRefresh
		if !stillSame {
			g.tokenMu.Unlock()
			continue
		}
		if err != nil {
			var re *oauth2.RetrieveError
			if errors.As(err, &re) {
				g.s.c.Log().Warn("catalog: GitHub token refresh failed", "server", p.Server, "err", formatOAuthError(err))
				if refreshRevoked[re.ErrorCode] {
					// revoked or expired: the server answers 401 and the person signs in again
					_ = cs.Delete(ref)
				}
			}
			g.tokenMu.Unlock()
			// anything else (offline, rate limit, a 5xx, an empty answer) keeps the
			// refresh token and tries again at the next tick
			continue
		}
		if tok.AccessToken == "" {
			g.tokenMu.Unlock()
			continue
		}
		if err := cs.Set(mcp.SecretRef(p.Server, strings.ToLower(tokenInput(p))), tok.AccessToken); err != nil {
			g.tokenMu.Unlock()
			continue
		}
		if tok.RefreshToken == "" {
			tok.RefreshToken = origRefresh
		}
		g.saveRefresh(cs, p.Server, id, tok)
		g.tokenMu.Unlock()
		if _, err := svc.Update(p.Server, func(*mcp.Server) {}); err != nil { // reconnect with the new token
			g.s.c.Log().Warn("catalog: reconnect after refresh", "server", p.Server, "err", err)
		}
	}
}

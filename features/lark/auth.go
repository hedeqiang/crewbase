package lark

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/features/imconfig"
	"github.com/hedeqiang/crewbase/kernel"
)

var httpsURLRe = regexp.MustCompile(`https://[^\s"'<>()]+`)

// refreshAuth runs `lark-cli auth status --json` (optionally with --verify)
// and caches the parsed AuthInfo.
func (s *Service) refreshAuth(ctx context.Context, verify bool) (AuthInfo, error) {
	if s.resolveBinary() == "" {
		return AuthInfo{}, errors.New("lark-cli is not installed")
	}
	args := []string{"auth", "status", "--json"}
	if verify {
		args = append(args, "--verify")
	}
	tctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	res, err := s.run(tctx, args, "", "")
	if err != nil {
		return AuthInfo{}, err
	}
	info := parseAuthStatus(res.Stdout, res.Stderr)
	s.mu.Lock()
	s.cachedAuth = info
	s.authAt = time.Now()
	s.mu.Unlock()
	return info, nil
}

func parseAuthStatus(stdout, stderr string) AuthInfo {
	var raw map[string]any
	src := strings.TrimSpace(stdout)
	if src == "" {
		src = strings.TrimSpace(stderr)
	}
	if err := json.Unmarshal([]byte(src), &raw); err != nil {
		return AuthInfo{}
	}
	// Some versions wrap fields under "data".
	if data, ok := raw["data"].(map[string]any); ok {
		raw = data
	}
	var info AuthInfo
	info.Brand = strField(raw, "brand")
	info.AppID = strField(raw, "appId", "app_id")
	info.Identity = strField(raw, "identity")
	info.UserName = strField(raw, "userName", "user_name", "name")
	info.OpenID = strField(raw, "openId", "open_id")
	info.VerifyError = strField(raw, "verifyError", "verify_error")
	info.Note = strField(raw, "note")
	if v, ok := raw["verified"].(bool); ok {
		info.Verified = &v
	}
	info.ScopesCount = scopeCount(raw)
	if info.AppID != "" {
		info.Configured = true
	}
	// Check nested identities object (`{user: {available: ...}, bot: {available: ...}}`).
	if ids, ok := raw["identities"].(map[string]any); ok {
		if u, ok := ids["user"].(map[string]any); ok {
			if avail, _ := u["available"].(bool); avail {
				info.LoggedIn = true
				info.Configured = true
			}
			// lark-cli 1.0.101 reports user grants under identities.user.
			// Bot permissions are independent and should not be added.
			if info.ScopesCount == 0 {
				info.ScopesCount = scopeCount(u)
			}
			if info.UserName == "" {
				info.UserName = strField(u, "userName", "user_name", "name")
			}
			if info.OpenID == "" {
				info.OpenID = strField(u, "openId", "open_id")
			}
		}
		if b, ok := ids["bot"].(map[string]any); ok {
			if avail, _ := b["available"].(bool); avail {
				info.Configured = true
			}
		}
	}
	if info.Identity == "user" {
		info.LoggedIn = true
		info.Configured = true
	} else if info.Identity == "bot" {
		info.Configured = true
	}
	if info.Brand == "" && info.Configured {
		info.Brand = "feishu"
	}
	return info
}

func scopeCount(fields map[string]any) int {
	if scopes, ok := fields["scopes"].([]any); ok {
		return len(scopes)
	}
	return len(strings.Fields(strField(fields, "scope", "scopes")))
}

func strField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// Configure sets up lark-cli non-interactively with an App ID, App Secret
// (piped over stdin), and brand ("feishu" or "lark").
func (s *Service) Configure(ctx context.Context, brand, appID, appSecret string) (Status, error) {
	if s.resolveBinary() == "" {
		return s.Status(ctx), errors.New("lark-cli is not installed")
	}
	appID = strings.TrimSpace(appID)
	appSecret = strings.TrimSpace(appSecret)
	brand = strings.ToLower(strings.TrimSpace(brand))
	if brand == "" {
		brand = "feishu"
	}
	if brand != "feishu" && brand != "lark" {
		return s.Status(ctx), fmt.Errorf("invalid brand %q (expected feishu or lark)", brand)
	}
	if appID == "" || appSecret == "" {
		return s.Status(ctx), errors.New("appId and appSecret are required")
	}
	tctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	args := []string{"config", "init", "--app-id", appID, "--app-secret-stdin", "--brand", brand, "--force-init"}
	res, err := s.run(tctx, args, "", appSecret+"\n")
	if err != nil {
		return s.Status(ctx), err
	}
	if res.ExitCode != 0 {
		msg := strings.TrimSpace(res.Stderr)
		if msg == "" {
			msg = strings.TrimSpace(res.Stdout)
		}
		return s.Status(ctx), fmt.Errorf("lark-cli config init failed (exit %d): %s", res.ExitCode, msg)
	}
	s.cancelPendingFlow()
	_, _ = s.refreshAuth(ctx, false)
	return s.Status(ctx), nil
}

// ConfigureFromIM reuses an existing Crewbase Feishu/Lark IM Gateway's App ID
// and Vault-stored App Secret to initialize lark-cli in one click.
func (s *Service) ConfigureFromIM(ctx context.Context, gatewayID string) (Status, error) {
	gatewayID = strings.TrimSpace(gatewayID)
	if gatewayID == "" {
		return s.Status(ctx), errors.New("gatewayId is required")
	}
	imSvc, ok := kernel.Lookup[*imconfig.Service](s.c, imconfig.ServiceKey)
	if !ok || imSvc == nil {
		return s.Status(ctx), errors.New("IM gateway configuration service is unavailable")
	}
	var target *imconfig.View
	for _, gw := range imSvc.List() {
		if gw.ID == gatewayID && gw.Platform == "feishu" {
			cp := gw
			target = &cp
			break
		}
	}
	if target == nil {
		return s.Status(ctx), fmt.Errorf("Feishu/Lark IM gateway %q not found", gatewayID)
	}
	if strings.TrimSpace(target.AppID) == "" {
		return s.Status(ctx), fmt.Errorf("IM gateway %q has no App ID configured", gatewayID)
	}
	cs, ok := s.creds()
	if !ok || cs == nil {
		return s.Status(ctx), errors.New("credentials vault is unavailable")
	}
	secret, err := cs.Resolve(ctx, "vault:crewbase/im-"+target.ID+"-bot")
	if err != nil || strings.TrimSpace(secret) == "" {
		return s.Status(ctx), fmt.Errorf("could not read App Secret for IM gateway %q from vault", gatewayID)
	}
	brand := "feishu"
	if target.Region == "intl" {
		brand = "lark"
	}
	return s.Configure(ctx, brand, target.AppID, secret)
}

func (s *Service) cancelPendingFlow() {
	s.mu.Lock()
	cancel := s.flowCancel
	s.flowCancel = nil
	s.flow = nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// StartNewApp launches `lark-cli config init --new --force-init` in the
// background, waits briefly to capture the browser verification URL, and
// returns the PendingFlow so the Settings UI can open it for the user.
func (s *Service) StartNewApp(ctx context.Context, brand string) (Status, error) {
	bin := s.resolveBinary()
	if bin == "" {
		return s.Status(ctx), errors.New("lark-cli is not installed")
	}
	s.cancelPendingFlow()

	args := []string{"config", "init", "--new", "--force-init"}
	brand = strings.ToLower(strings.TrimSpace(brand))
	if brand == "feishu" || brand == "lark" {
		args = append(args, "--brand", brand)
	}

	flowCtx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	cmd := exec.CommandContext(flowCtx, bin, args...)
	cmd.Env = buildEnv()

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return s.Status(ctx), fmt.Errorf("stdout pipe: %w", err)
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		cancel()
		return s.Status(ctx), fmt.Errorf("stderr pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		cancel()
		return s.Status(ctx), fmt.Errorf("start config init --new: %w", err)
	}

	flow := &PendingFlow{
		Kind:      "init",
		StartedAt: time.Now().Unix(),
	}
	s.mu.Lock()
	s.flow = flow
	s.flowCancel = cancel
	s.mu.Unlock()

	urlCh := make(chan string, 1)
	doneCh := make(chan struct{})
	var linesMu sync.Mutex
	var lines []string

	scanStream := func(r io.Reader) {
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 4096), 256<<10)
		for sc.Scan() {
			line := sc.Text()
			linesMu.Lock()
			lines = append(lines, line)
			linesMu.Unlock()
			if u := extractVerificationURL(line); u != "" {
				s.mu.Lock()
				if s.flow == flow && s.flow.VerificationURL == "" {
					s.flow.VerificationURL = u
				}
				s.mu.Unlock()
				select {
				case urlCh <- u:
				default:
				}
			}
		}
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); scanStream(stdoutPipe) }()
	go func() { defer wg.Done(); scanStream(stderrPipe) }()

	go func() {
		defer close(doneCh)
		defer cancel()
		wg.Wait()
		err := cmd.Wait()
		linesMu.Lock()
		tail := strings.TrimSpace(strings.Join(lastLines(lines, 4), "\n"))
		linesMu.Unlock()
		s.mu.Lock()
		if s.flow == flow {
			if err != nil && flowCtx.Err() == nil {
				if tail != "" {
					s.flow.Error = tail
				} else {
					s.flow.Error = err.Error()
				}
			} else if err == nil {
				s.flow.Done = true
			}
		}
		s.mu.Unlock()
		if err == nil {
			rctx, rcancel := context.WithTimeout(context.Background(), 15*time.Second)
			_, _ = s.refreshAuth(rctx, false)
			rcancel()
		}
	}()

	// Wait briefly for the verification URL (or immediate exit/error).
	wait := time.NewTimer(12 * time.Second)
	defer wait.Stop()
	select {
	case <-urlCh:
	case <-doneCh:
	case <-wait.C:
	case <-ctx.Done():
	}

	return s.Status(ctx), nil
}

// StartLogin initiates OAuth device login (`lark-cli auth login --recommend --no-wait --json`),
// returns the verification URL immediately, and polls completion in the background.
func (s *Service) StartLogin(ctx context.Context, domains []string) (Status, error) {
	bin := s.resolveBinary()
	if bin == "" {
		return s.Status(ctx), errors.New("lark-cli is not installed")
	}
	s.cancelPendingFlow()

	args := []string{"auth", "login", "--no-wait", "--json"}
	if len(domains) > 0 {
		args = append(args, "--domain", strings.Join(domains, ","))
	} else {
		args = append(args, "--recommend")
	}
	tctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res, err := s.run(tctx, args, "", "")
	if err != nil {
		return s.Status(ctx), err
	}
	if res.ExitCode != 0 {
		msg := strings.TrimSpace(res.Stderr)
		if msg == "" {
			msg = strings.TrimSpace(res.Stdout)
		}
		return s.Status(ctx), fmt.Errorf("lark-cli auth login failed (exit %d): %s", res.ExitCode, msg)
	}
	vURL, devCode, userCode := parseLoginInit(res.Stdout, res.Stderr)
	if vURL == "" {
		return s.Status(ctx), fmt.Errorf("could not extract authorization URL from lark-cli output: %s", strings.TrimSpace(res.Stdout+"\n"+res.Stderr))
	}

	flowCtx, flowCancel := context.WithTimeout(context.Background(), 10*time.Minute)
	flow := &PendingFlow{
		Kind:            "login",
		VerificationURL: vURL,
		UserCode:        userCode,
		DeviceCode:      devCode,
		StartedAt:       time.Now().Unix(),
	}
	s.mu.Lock()
	s.flow = flow
	s.flowCancel = flowCancel
	s.mu.Unlock()

	if devCode != "" {
		go func() {
			defer flowCancel()
			pollRes, pollErr := s.execBin(flowCtx, bin, []string{"auth", "login", "--device-code", devCode, "--json"}, "", "")
			s.mu.Lock()
			if s.flow == flow {
				switch {
				case pollErr != nil && flowCtx.Err() == nil:
					s.flow.Error = pollErr.Error()
				case pollRes.ExitCode != 0 && flowCtx.Err() == nil:
					msg := strings.TrimSpace(pollRes.Stderr)
					if msg == "" {
						msg = strings.TrimSpace(pollRes.Stdout)
					}
					s.flow.Error = msg
				case flowCtx.Err() == nil:
					s.flow.Done = true
				}
			}
			s.mu.Unlock()
			if pollErr == nil && pollRes.ExitCode == 0 {
				rctx, rcancel := context.WithTimeout(context.Background(), 15*time.Second)
				_, _ = s.refreshAuth(rctx, false)
				rcancel()
			}
		}()
	}

	return s.Status(ctx), nil
}

// Logout signs out the cached user OAuth token.
func (s *Service) Logout(ctx context.Context) (Status, error) {
	if s.resolveBinary() == "" {
		return s.Status(ctx), errors.New("lark-cli is not installed")
	}
	s.cancelPendingFlow()
	tctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	res, err := s.run(tctx, []string{"auth", "logout"}, "", "")
	if err != nil {
		return s.Status(ctx), err
	}
	if res.ExitCode != 0 {
		msg := strings.TrimSpace(res.Stderr)
		if msg == "" {
			msg = strings.TrimSpace(res.Stdout)
		}
		return s.Status(ctx), fmt.Errorf("lark-cli auth logout failed (exit %d): %s", res.ExitCode, msg)
	}
	_, _ = s.refreshAuth(ctx, false)
	return s.Status(ctx), nil
}

// Verify refreshes auth status with live server verification (`--verify`).
func (s *Service) Verify(ctx context.Context) (Status, error) {
	auth, err := s.refreshAuth(ctx, true)
	if err != nil {
		return s.Status(ctx), err
	}
	st := s.Status(ctx)
	if auth.Configured && auth.AppID != "" && st.Auth.AppID == auth.AppID {
		st.EventChecks = s.checkEvents(ctx)
	}
	return st, nil
}

func parseLoginInit(stdout, stderr string) (verificationURL, deviceCode, userCode string) {
	for _, src := range []string{stdout, stderr} {
		var m map[string]any
		if json.Unmarshal([]byte(strings.TrimSpace(src)), &m) == nil {
			if data, ok := m["data"].(map[string]any); ok {
				m = data
			}
			if u := strField(m, "verification_url", "verification_uri_complete", "verification_uri"); u != "" {
				verificationURL = u
			}
			if dc := strField(m, "device_code"); dc != "" {
				deviceCode = dc
			}
			if uc := strField(m, "user_code"); uc != "" {
				userCode = uc
			}
		}
	}
	if verificationURL == "" {
		verificationURL = extractVerificationURL(stdout + "\n" + stderr)
	}
	return verificationURL, deviceCode, userCode
}

func extractVerificationURL(s string) string {
	for _, u := range httpsURLRe.FindAllString(s, -1) {
		u = strings.TrimRight(u, ".,;:!?)]}")
		if u != "" {
			return u
		}
	}
	return ""
}

func lastLines(lines []string, n int) []string {
	if len(lines) <= n {
		return lines
	}
	return lines[len(lines)-n:]
}

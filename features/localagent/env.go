package localagent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"

	"github.com/hedeqiang/crewbase/bridge/jsonrpc"
	"github.com/hedeqiang/crewbase/features/redact"
)

// allowedEnvKeys lists the minimal OS runtime variables inherited by local CLI
// child processes. Crewbase tokens, vault values and CLI config overrides are
// strictly excluded (ADR-0004).
var allowedEnvKeys = []string{
	"HOME", "USER", "LOGNAME", "SHELL", "PATH",
	"TMPDIR", "TEMP", "TMP",
	"USERPROFILE", "HOMEDRIVE", "HOMEPATH", "APPDATA", "LOCALAPPDATA", "PROGRAMDATA", "SystemRoot", "SYSTEMROOT", "COMSPEC", "PATHEXT",
	"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME", "XDG_RUNTIME_DIR",
	"LANG", "LC_ALL", "LC_CTYPE", "TZ",
	"SSL_CERT_FILE", "SSL_CERT_DIR", "NODE_EXTRA_CA_CERTS",
	"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY",
	"http_proxy", "https_proxy", "no_proxy", "all_proxy",
}

func cleanEnv(extra map[string]string) []string {
	allow := make(map[string]bool, len(allowedEnvKeys))
	for _, k := range allowedEnvKeys {
		allow[strings.ToUpper(k)] = true
	}
	var out []string
	seen := map[string]bool{}
	for _, kv := range os.Environ() {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		uk := strings.ToUpper(k)
		if !allow[uk] || strings.HasPrefix(uk, "CREWBASE_") || seen[k] {
			continue
		}
		if strings.HasSuffix(uk, "_PROXY") && strings.Contains(kv, "@") {
			continue
		}
		seen[k] = true
		out = append(out, kv)
	}
	out = append(out, "TERM=dumb", "NO_COLOR=1")
	for k, v := range extra {
		out = append(out, k+"="+v)
	}
	return out
}

// ringBuffer bounds captured stderr diagnostics from a CLI child process.
type ringBuffer struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func newRingBuffer(max int) *ringBuffer {
	if max <= 0 {
		max = 16 << 10
	}
	return &ringBuffer{max: max}
}

func (r *ringBuffer) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := len(p)
	r.buf = append(r.buf, p...)
	if len(r.buf) > r.max {
		r.buf = append([]byte(nil), r.buf[len(r.buf)-r.max:]...)
	}
	return n, nil
}

func (r *ringBuffer) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.TrimSpace(string(r.buf))
}

var (
	emailRe = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	urlRe   = regexp.MustCompile(`https?://[^\s"'<>]+`)
	tokRe   = regexp.MustCompile(`(?i)\b(?:sk-[A-Za-z0-9_\-]{12,}|AIza[0-9A-Za-z_\-]{20,}|eyJ[A-Za-z0-9_\-]{16,}\.[A-Za-z0-9_\-]{16,}\.[A-Za-z0-9_\-]{10,}|(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{16,}|Bearer\s+[A-Za-z0-9\-._~+/]{8,}=*)`)
)

// Failed CLI tools can include account details and sign-in links in errors.
// Never use these broad diagnostic rules for replies or ordinary tool data.
func scrubToolDiagnostic(s string) string {
	if s == "" {
		return ""
	}
	s = tokRe.ReplaceAllString(s, "[redacted]")
	s = emailRe.ReplaceAllString(s, "[redacted-email]")
	s = urlRe.ReplaceAllStringFunc(s, func(link string) string {
		lower := strings.ToLower(link)
		for _, marker := range []string{"oauth", "/login", "/activate", "/device", "/authorize", "?code=", "&code=", "token=", "auth."} {
			if strings.Contains(lower, marker) {
				return "[redacted-url]"
			}
		}
		return link
	})
	return redact.Redact(s)
}

// AuthRequiredError indicates the local CLI requires interactive login in an
// external terminal. It purposefully omits URLs, device codes and emails.
type AuthRequiredError struct {
	AgentID   string
	AgentName string
	LoginHint string
}

func (e *AuthRequiredError) Error() string {
	hint := e.LoginHint
	if hint == "" {
		hint = e.AgentID
	}
	return fmt.Sprintf("本机 %s 尚未登录（或登录已过期）。请在系统终端运行 `%s` 完成官方登录后重试。", e.AgentName, hint)
}

func isAuthError(infoID string, err error, stderr string) bool {
	var je *jsonrpc.Error
	if errors.As(err, &je) && (je.Code == -32000 && infoID == "antigravity" || je.Code == 401) {
		return true
	}
	combined := strings.ToLower(fmt.Sprint(err) + "\n" + stderr)
	for _, needle := range []string{
		"authentication required",
		"not logged in",
		"please run `claude",
		"please login",
		"please log in",
		"please sign in",
		"run `codex login`",
		"codex login",
		"unauthenticated",
		"invalid api key",
		"oauth token has expired",
		"login required",
	} {
		if strings.Contains(combined, needle) {
			return true
		}
	}
	return false
}

// formatProcessError formats a non-auth CLI failure safely without leaking
// emails, login URLs or long payloads.
func formatProcessError(info AgentInfo, err error, stderr string) error {
	if isAuthError(info.ID, err, stderr) {
		return &AuthRequiredError{AgentID: info.ID, AgentName: info.Name, LoginHint: info.LoginHint}
	}
	// Raw stderr and JSON-RPC error.data may include device codes, account
	// metadata or arbitrary third-party payloads. Only expose typed errors.
	var rpc *jsonrpc.Error
	if errors.As(err, &rpc) {
		return fmt.Errorf("%s 执行失败（协议错误 %d），请检查官方 CLI 版本和权限设置。", info.Name, rpc.Code)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%s 请求超时。", info.Name)
	}
	return fmt.Errorf("%s 执行失败，请在系统终端检查官方 CLI 是否正常。", info.Name)
}

package toolsbasic

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/redact"
)

// DefaultMaxResultBytes is the default inline cap for a tool result shown
// to the model (32 KiB ≈ 8k tokens). Larger outputs are head+tail clipped
// and spilled to a session-scoped temporary file for on-demand inspection.
const DefaultMaxResultBytes = 32 << 10

const (
	clipHeadPercent = 35
	spillRootName   = "crewbase-tool-outputs"
)

// SpillBaseDir returns the base temporary directory under which
// session-scoped spilled tool outputs are stored.
func SpillBaseDir() string {
	return filepath.Join(os.TempDir(), spillRootName)
}

// SpillDir returns the session- or workspace-scoped temporary directory
// for spilled tool outputs, or "" when neither a session nor a workspace is
// associated with the call.
func SpillDir(call tools.Call) string {
	if call.Session != nil && call.Session.ID() != "" {
		return filepath.Join(SpillBaseDir(), "sess-"+sanitizeSpillSegment(call.Session.ID()))
	}
	if call.Workspace != "" {
		sum := sha256.Sum256([]byte(filepath.Clean(call.Workspace)))
		return filepath.Join(SpillBaseDir(), "ws-"+hex.EncodeToString(sum[:8]))
	}
	return ""
}

func sanitizeSpillSegment(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
		if b.Len() >= 64 {
			break
		}
	}
	out := strings.TrimLeft(b.String(), ".")
	if out == "" {
		sum := sha256.Sum256([]byte(s))
		return hex.EncodeToString(sum[:8])
	}
	return out
}

// ClipOutput caps raw to maxBytes using a UTF-8-safe head+tail strategy
// (35% head + 65% tail) so trailing compiler errors, test summaries and
// stack traces are preserved. When truncated and the call has a session or
// workspace scope, the complete raw output (after secret redaction) is
// written to a 0600 temporary file inside that scope and referenced in the
// inline truncation notice.
func ClipOutput(call tools.Call, label, raw string, maxBytes int, extraSecrets ...string) (out, spillPath string, truncated bool) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxResultBytes
	}
	if len(raw) <= maxBytes {
		return raw, "", false
	}
	totalBytes := len(raw)
	totalLines := countLines(raw)

	headBudget := maxBytes * clipHeadPercent / 100
	tailBudget := maxBytes - headBudget
	head := cutHeadUTF8(raw, headBudget)
	tail := cutTailUTF8(raw, tailBudget)
	if len(head)+len(tail) >= len(raw) {
		return raw, "", false
	}

	if dir := SpillDir(call); dir != "" {
		if p, err := writeSpillFile(dir, label, redact.With(redact.Redact(raw), extraSecrets)); err == nil {
			spillPath = p
		}
	}

	omittedBytes := len(raw) - len(head) - len(tail)
	var notice string
	if spillPath != "" {
		notice = fmt.Sprintf("…[output truncated: omitted %d bytes (%d bytes, %d lines total); full output saved to %s — use read_file or grep_search to inspect]\n",
			omittedBytes, totalBytes, totalLines, spillPath)
	} else {
		notice = fmt.Sprintf("…[output truncated: omitted %d bytes (%d bytes, %d lines total)]\n",
			omittedBytes, totalBytes, totalLines)
	}

	var sb strings.Builder
	sb.Grow(len(head) + len(notice) + len(tail) + 2)
	sb.WriteString(head)
	if head != "" && !strings.HasSuffix(head, "\n") {
		sb.WriteByte('\n')
	}
	sb.WriteString(notice)
	sb.WriteString(tail)
	return sb.String(), spillPath, true
}

func countLines(s string) int {
	if s == "" {
		return 0
	}
	n := strings.Count(s, "\n")
	if !strings.HasSuffix(s, "\n") {
		n++
	}
	return n
}

func cutHeadUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if maxBytes >= len(s) {
		return s
	}
	i := maxBytes
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	if i == 0 {
		return ""
	}
	// Prefer breaking on a newline if one is close to the cut point.
	window := max(64, maxBytes/7)
	if nl := strings.LastIndexByte(s[:i], '\n'); nl > 0 && i-nl <= window {
		i = nl + 1
	}
	return s[:i]
}

func cutTailUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if maxBytes >= len(s) {
		return s
	}
	i := len(s) - maxBytes
	for i < len(s) && !utf8.RuneStart(s[i]) {
		i++
	}
	if i >= len(s) {
		return ""
	}
	// Prefer starting on a newline if one is close to the cut point.
	window := max(64, maxBytes/7)
	if nl := strings.IndexByte(s[i:], '\n'); nl >= 0 && nl <= window && i+nl+1 < len(s) {
		i += nl + 1
	}
	return s[i:]
}

func writeSpillFile(dir, label, content string) (string, error) {
	base := SpillBaseDir()
	if err := os.MkdirAll(base, 0o700); err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	// Guard against symlink replacement of the session spill directory.
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
		return "", fmt.Errorf("spill directory %q is not a regular directory", dir)
	}
	prefix := sanitizeSpillSegment(label)
	if prefix == "" {
		prefix = "output"
	}
	f, err := os.CreateTemp(dir, prefix+"-*.txt")
	if err != nil {
		return "", err
	}
	name := f.Name()
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		_ = os.Remove(name)
		return "", err
	}
	if _, err := f.WriteString(content); err != nil {
		f.Close()
		_ = os.Remove(name)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	return name, nil
}

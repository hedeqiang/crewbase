package toolsbasic

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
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

	defaultSpillMaxFiles = 64
	defaultSpillMaxBytes = 64 << 20 // 64 MiB per session
	defaultSpillMaxAge   = 24 * time.Hour
)

var (
	spillMu       sync.Mutex
	spillMaxFiles = defaultSpillMaxFiles
	spillMaxBytes = int64(defaultSpillMaxBytes)
	spillMaxAge   = defaultSpillMaxAge
)

// SpillBaseDir returns the base temporary directory under which
// session-scoped spilled tool outputs are stored (isolated per UID on Unix).
func SpillBaseDir() string {
	if uid := os.Getuid(); uid >= 0 {
		return filepath.Join(os.TempDir(), fmt.Sprintf("%s-%d", spillRootName, uid))
	}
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
// stack traces are preserved. When raw exceeds maxBytes, secret redaction
// runs on the complete text before slicing so credentials or PEM keys
// straddling a cut boundary are never exposed. If the redacted output still
// exceeds maxBytes and the call has a session or workspace scope, the full
// redacted output is written to a 0600 temporary file inside that scope and
// referenced in the inline truncation notice.
func ClipOutput(call tools.Call, label, raw string, maxBytes int, extraSecrets ...string) (out, spillPath string, truncated bool) {
	return ClipOutputContext(context.Background(), call, label, raw, maxBytes, extraSecrets...)
}

// ClipOutputContext is like ClipOutput but honors ctx's tool-redaction policy
// (such as host RedactToolPatterns config and pure-local-model detection) while
// always scrubbing exact known Vault/credential secrets and extraSecrets before
// slicing and spilling to disk.
func ClipOutputContext(ctx context.Context, call tools.Call, label, raw string, maxBytes int, extraSecrets ...string) (out, spillPath string, truncated bool) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxResultBytes
	}
	if len(raw) <= maxBytes {
		if len(extraSecrets) > 0 {
			return redact.ScrubToolOutput(redact.WithToolPatterns(ctx, false), raw, extraSecrets...), "", false
		}
		return raw, "", false
	}
	clean := redact.ScrubToolOutput(ctx, raw, extraSecrets...)
	if len(clean) <= maxBytes {
		return clean, "", false
	}
	totalBytes := len(clean)
	totalLines := countLines(clean)

	headBudget := maxBytes * clipHeadPercent / 100
	tailBudget := maxBytes - headBudget
	head := cutHeadUTF8(clean, headBudget)
	tail := cutTailUTF8(clean, tailBudget)
	if len(head)+len(tail) >= len(clean) {
		return clean, "", false
	}

	if dir := SpillDir(call); dir != "" {
		if p, err := writeSpillFile(dir, label, clean); err == nil {
			spillPath = p
		}
	}

	omittedBytes := len(clean) - len(head) - len(tail)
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

func ensurePrivateDir(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return fmt.Errorf("spill directory %q is not a regular directory", path)
	}
	if err := checkDirOwner(fi, path); err != nil {
		return err
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o700 {
		if err := os.Chmod(path, 0o700); err != nil {
			return err
		}
		fi2, err := os.Lstat(path)
		if err != nil || fi2.Mode()&os.ModeSymlink != 0 || !fi2.IsDir() || fi2.Mode().Perm() != 0o700 {
			return fmt.Errorf("spill directory %q has unsafe permissions", path)
		}
		if err := checkDirOwner(fi2, path); err != nil {
			return err
		}
	}
	return nil
}

func writeSpillFile(dir, label, content string) (string, error) {
	spillMu.Lock()
	defer spillMu.Unlock()

	if spillMaxBytes > 0 && int64(len(content)) > spillMaxBytes {
		return "", fmt.Errorf("spill content (%d bytes) exceeds session quota (%d bytes)", len(content), spillMaxBytes)
	}

	base := SpillBaseDir()
	if err := ensurePrivateDir(base); err != nil {
		return "", err
	}
	if err := ensurePrivateDir(dir); err != nil {
		return "", err
	}
	pruneStaleSpillDirs(base, dir, spillMaxAge)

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
	enforceSessionSpillQuota(dir, name, spillMaxFiles, spillMaxBytes)
	return name, nil
}

type spillEntry struct {
	path    string
	size    int64
	modTime time.Time
}

func enforceSessionSpillQuota(dir, keepPath string, maxFiles int, maxBytes int64) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	keepClean := filepath.Clean(keepPath)
	var others []spillEntry
	var totalFiles int
	var totalBytes int64
	for _, e := range ents {
		if e.Type()&os.ModeSymlink != 0 || e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		p := filepath.Clean(filepath.Join(dir, e.Name()))
		totalFiles++
		totalBytes += info.Size()
		if p == keepClean {
			continue
		}
		others = append(others, spillEntry{path: p, size: info.Size(), modTime: info.ModTime()})
	}
	if (maxFiles <= 0 || totalFiles <= maxFiles) && (maxBytes <= 0 || totalBytes <= maxBytes) {
		return
	}
	sort.Slice(others, func(i, j int) bool {
		if !others[i].modTime.Equal(others[j].modTime) {
			return others[i].modTime.Before(others[j].modTime)
		}
		return others[i].path < others[j].path
	})
	for _, o := range others {
		if (maxFiles <= 0 || totalFiles <= maxFiles) && (maxBytes <= 0 || totalBytes <= maxBytes) {
			break
		}
		if os.Remove(o.path) == nil {
			totalFiles--
			totalBytes -= o.size
		}
	}
}

func pruneStaleSpillDirs(base, currentDir string, maxAge time.Duration) {
	if maxAge <= 0 {
		return
	}
	ents, err := os.ReadDir(base)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-maxAge)
	curClean := filepath.Clean(currentDir)
	for _, e := range ents {
		if e.Type()&os.ModeSymlink != 0 || !e.IsDir() {
			continue
		}
		p := filepath.Clean(filepath.Join(base, e.Name()))
		if p == curClean {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		newest := info.ModTime()
		children, err := os.ReadDir(p)
		if err != nil {
			continue
		}
		for _, ch := range children {
			if ci, err := ch.Info(); err == nil && ci.ModTime().After(newest) {
				newest = ci.ModTime()
			}
		}
		if newest.Before(cutoff) {
			_ = os.RemoveAll(p)
		}
	}
}

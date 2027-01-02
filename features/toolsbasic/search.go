package toolsbasic

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/tools"
)

const (
	defaultGlobLimit  = 200
	maxGlobLimit      = 1000
	defaultGrepLimit  = 100
	maxGrepLimit      = 500
	maxSearchFileSize = 2 << 20 // 2 MiB
	maxSearchLineLen  = 300
)

var defaultSkipDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	"dist":         true,
	"build":        true,
	".next":        true,
	".nuxt":        true,
	"vendor":       true,
	"__pycache__":  true,
	".venv":        true,
	"venv":         true,
	"target":       true,
	".cache":       true,
}

func (b *basic) globTool() *tools.Tool {
	return &tools.Tool{
		Name: "glob_files",
		Description: "Find files matching a glob pattern (supports *, ?, and ** for recursive directories), sorted by most recently modified first. " +
			"Automatically respects .gitignore and skips .git/node_modules/build outputs. Prefer this over shell find.",
		Params: tools.Schema(map[string]any{
			"pattern":         tools.Prop("string", "Glob pattern relative to path, e.g. '**/*.go', 'src/**/*.tsx', '*.md'."),
			"path":            tools.Prop("string", "Base directory relative to the workspace or absolute. Default: workspace."),
			"limit":           tools.Prop("integer", "Maximum files to return (default 200, max 1000)."),
			"include_ignored": tools.Prop("boolean", "Include files normally ignored by .gitignore or default skip lists."),
		}, "pattern"),
		Category:     tools.CategoryRead,
		PathArgs:     []string{"path"},
		AllowedRoots: []string{SpillBaseDir()},
		Classify: func(call tools.Call) (string, string) {
			return tools.CategoryRead, "find files " + call.String("pattern")
		},
		Execute: func(ctx context.Context, call tools.Call) (tools.Result, error) {
			var args struct {
				Pattern        string `json:"pattern"`
				Path           string `json:"path"`
				Limit          int    `json:"limit"`
				IncludeIgnored bool   `json:"include_ignored"`
			}
			if err := call.Decode(&args); err != nil {
				return tools.Errorf("invalid arguments: %v", err), nil
			}
			pat := strings.TrimSpace(args.Pattern)
			if pat == "" {
				return tools.Errorf("glob_files: pattern is required"), nil
			}
			basePath := strings.TrimSpace(args.Path)
			if basePath == "" && EffectiveMode(call.Mode) == agent.ModeHost {
				expanded := ExpandHome(pat)
				if filepath.IsAbs(expanded) {
					basePath, pat = splitStaticGlobPrefix(expanded)
				}
			}
			limit := args.Limit
			if limit <= 0 {
				limit = defaultGlobLimit
			}
			if limit > maxGlobLimit {
				limit = maxGlobLimit
			}
			a, root, err := b.fileCtx(call, basePath)
			if err != nil {
				return tools.Errorf("%v", err), nil
			}
			if err := checkConfinedPath(root, a.Roots); err != nil {
				return tools.Errorf("glob_files: %v", err), nil
			}
			info, err := os.Stat(root)
			if err != nil {
				return tools.Errorf("glob_files: %v", err), nil
			}
			if !info.IsDir() {
				return tools.Errorf("glob_files: %s is not a directory", args.Path), nil
			}
			matcher, err := compileGlob(pat)
			if err != nil {
				return tools.Errorf("glob_files: invalid pattern %q: %v", pat, err), nil
			}
			ign := loadGitignore(root, args.IncludeIgnored)
			type hit struct {
				rel string
				mod time.Time
			}
			var hits []hit
			walkErr := walkConfined(ctx, root, a.Roots, args.IncludeIgnored, ign, func(rel, abs string, d fs.DirEntry) error {
				if d.IsDir() {
					return nil
				}
				if !matcher(rel) {
					return nil
				}
				fi, err := d.Info()
				var mod time.Time
				if err == nil {
					mod = fi.ModTime()
				}
				hits = append(hits, hit{rel: rel, mod: mod})
				return nil
			})
			if walkErr != nil && ctx.Err() != nil {
				return tools.Errorf("glob_files: cancelled"), nil
			}
			if len(hits) == 0 {
				return tools.Text("(no matching files)"), nil
			}
			sort.Slice(hits, func(i, j int) bool {
				if !hits[i].mod.Equal(hits[j].mod) {
					return hits[i].mod.After(hits[j].mod)
				}
				return hits[i].rel < hits[j].rel
			})
			var sb strings.Builder
			total := len(hits)
			if len(hits) > limit {
				hits = hits[:limit]
			}
			for _, h := range hits {
				sb.WriteString(h.rel)
				sb.WriteByte('\n')
			}
			if total > len(hits) {
				fmt.Fprintf(&sb, "…[%d more matching files omitted; refine pattern or raise limit]\n", total-len(hits))
			}
			out, _ := b.clipFor(ctx, call, "glob_files", sb.String())
			return tools.Text(out), nil
		},
	}
}

func (b *basic) grepTool() *tools.Tool {
	return &tools.Tool{
		Name: "grep_search",
		Description: "Search text inside workspace files using regex (or literal strings with fixed_strings=true). " +
			"Automatically respects .gitignore, skips binary files and node_modules/.git, and returns path:line: content. Prefer this over shell grep/rg.",
		Params: tools.Schema(map[string]any{
			"pattern":         tools.Prop("string", "Regular expression (or literal text when fixed_strings=true) to search for."),
			"path":            tools.Prop("string", "File or directory relative to the workspace or absolute. Default: workspace."),
			"glob":            tools.Prop("string", "Optional file glob filter, e.g. '*.go', '**/*.tsx'."),
			"ignore_case":     tools.Prop("boolean", "Case-insensitive search."),
			"fixed_strings":   tools.Prop("boolean", "Treat pattern as a literal string rather than a regular expression."),
			"context":         tools.Prop("integer", "Lines of context before and after each match (0-5)."),
			"files_only":      tools.Prop("boolean", "Return only matching file paths without line content."),
			"limit":           tools.Prop("integer", "Maximum matching lines (or files when files_only=true) to return (default 100, max 500)."),
			"include_ignored": tools.Prop("boolean", "Include files normally ignored by .gitignore or default skip lists."),
		}, "pattern"),
		Category:     tools.CategoryRead,
		PathArgs:     []string{"path"},
		AllowedRoots: []string{SpillBaseDir()},
		Classify: func(call tools.Call) (string, string) {
			return tools.CategoryRead, "search " + call.String("pattern")
		},
		Execute: func(ctx context.Context, call tools.Call) (tools.Result, error) {
			var args struct {
				Pattern        string `json:"pattern"`
				Path           string `json:"path"`
				Glob           string `json:"glob"`
				IgnoreCase     bool   `json:"ignore_case"`
				FixedStrings   bool   `json:"fixed_strings"`
				Context        int    `json:"context"`
				FilesOnly      bool   `json:"files_only"`
				Limit          int    `json:"limit"`
				IncludeIgnored bool   `json:"include_ignored"`
			}
			if err := call.Decode(&args); err != nil {
				return tools.Errorf("invalid arguments: %v", err), nil
			}
			if args.Pattern == "" {
				return tools.Errorf("grep_search: pattern is required"), nil
			}
			rawPat := args.Pattern
			if args.FixedStrings {
				rawPat = regexp.QuoteMeta(rawPat)
			}
			if args.IgnoreCase {
				rawPat = "(?i)" + rawPat
			}
			re, err := regexp.Compile(rawPat)
			if err != nil {
				return tools.Errorf("grep_search: invalid regex %q: %v", args.Pattern, err), nil
			}
			var fileFilter func(string) bool
			if strings.TrimSpace(args.Glob) != "" {
				fileFilter, err = compileGlob(strings.TrimSpace(args.Glob))
				if err != nil {
					return tools.Errorf("grep_search: invalid glob %q: %v", args.Glob, err), nil
				}
			}
			ctxLines := args.Context
			if ctxLines < 0 {
				ctxLines = 0
			}
			if ctxLines > 5 {
				ctxLines = 5
			}
			limit := args.Limit
			if limit <= 0 {
				limit = defaultGrepLimit
			}
			if limit > maxGrepLimit {
				limit = maxGrepLimit
			}
			a, target, err := b.fileCtx(call, args.Path)
			if err != nil {
				return tools.Errorf("%v", err), nil
			}
			if err := checkConfinedPath(target, a.Roots); err != nil {
				return tools.Errorf("grep_search: %v", err), nil
			}
			info, err := os.Stat(target)
			if err != nil {
				return tools.Errorf("grep_search: %v", err), nil
			}

			var sb strings.Builder
			matchedCount := 0
			filesMatched := 0
			truncated := false

			searchFile := func(rel, abs string) error {
				if truncated {
					return fs.SkipAll
				}
				if err := checkConfinedPath(abs, a.Roots); err != nil {
					return nil
				}
				fi, err := os.Stat(abs)
				if err != nil || fi.IsDir() || fi.Size() > maxSearchFileSize || fi.Size() == 0 {
					return nil
				}
				f, err := os.Open(abs)
				if err != nil {
					return nil
				}
				defer f.Close()

				// Skip binary files by sniffing the first 512 bytes for NUL.
				var probe [512]byte
				n, _ := io.ReadFull(f, probe[:])
				if n > 0 && bytes.IndexByte(probe[:n], 0) >= 0 {
					return nil
				}
				if _, err := f.Seek(0, io.SeekStart); err != nil {
					return nil
				}

				if args.FilesOnly {
					sc := bufio.NewScanner(f)
					sc.Buffer(make([]byte, 64<<10), 1<<20)
					for sc.Scan() {
						if re.Match(sc.Bytes()) {
							filesMatched++
							matchedCount++
							sb.WriteString(rel)
							sb.WriteByte('\n')
							if matchedCount >= limit {
								truncated = true
								return fs.SkipAll
							}
							return nil
						}
					}
					return nil
				}

				// Read lines when context is needed, or stream line-by-line when context == 0.
				if ctxLines == 0 {
					sc := bufio.NewScanner(f)
					sc.Buffer(make([]byte, 64<<10), 1<<20)
					lineNo := 0
					fileHit := false
					for sc.Scan() {
						lineNo++
						line := sc.Text()
						if !re.MatchString(line) {
							continue
						}
						if !fileHit {
							fileHit = true
							filesMatched++
						}
						matchedCount++
						fmt.Fprintf(&sb, "%s:%d: %s\n", rel, lineNo, clipSearchLine(line))
						if matchedCount >= limit {
							truncated = true
							return fs.SkipAll
						}
					}
					return nil
				}

				var lines []string
				sc := bufio.NewScanner(f)
				sc.Buffer(make([]byte, 64<<10), 1<<20)
				for sc.Scan() {
					lines = append(lines, sc.Text())
				}
				var hitIdxs []int
				for i, line := range lines {
					if re.MatchString(line) {
						hitIdxs = append(hitIdxs, i)
					}
				}
				if len(hitIdxs) == 0 {
					return nil
				}
				filesMatched++
				printed := map[int]bool{}
				lastPrinted := -2
				for _, idx := range hitIdxs {
					start := max(0, idx-ctxLines)
					end := min(len(lines)-1, idx+ctxLines)
					if lastPrinted >= 0 && start > lastPrinted+1 {
						sb.WriteString("--\n")
					}
					for j := start; j <= end; j++ {
						if printed[j] {
							continue
						}
						printed[j] = true
						sep := '-'
						if j == idx {
							sep = ':'
						}
						fmt.Fprintf(&sb, "%s:%d%c %s\n", rel, j+1, sep, clipSearchLine(lines[j]))
					}
					lastPrinted = max(lastPrinted, end)
					matchedCount++
					if matchedCount >= limit {
						truncated = true
						return fs.SkipAll
					}
				}
				return nil
			}

			if !info.IsDir() {
				if info.Size() > maxSearchFileSize {
					return tools.Errorf("grep_search: file %s is too large (%d bytes, max %d bytes); use read_file with offset/limit to inspect", args.Path, info.Size(), maxSearchFileSize), nil
				}
				rel := filepath.Base(target)
				if call.Workspace != "" {
					if r, err := filepath.Rel(call.Workspace, target); err == nil && !strings.HasPrefix(r, "..") {
						rel = filepath.ToSlash(r)
					}
				}
				_ = searchFile(rel, target)
			} else {
				ign := loadGitignore(target, args.IncludeIgnored)
				_ = walkConfined(ctx, target, a.Roots, args.IncludeIgnored, ign, func(rel, abs string, d fs.DirEntry) error {
					if d.IsDir() {
						return nil
					}
					if fileFilter != nil && !fileFilter(rel) {
						return nil
					}
					return searchFile(rel, abs)
				})
			}

			if ctx.Err() != nil {
				return tools.Errorf("grep_search: cancelled"), nil
			}
			if matchedCount == 0 {
				return tools.Text("(no matches)"), nil
			}
			if truncated {
				fmt.Fprintf(&sb, "…[truncated at %d matches across %d files; narrow path or pattern]\n", matchedCount, filesMatched)
			}
			out, _ := b.clipFor(ctx, call, "grep_search", sb.String())
			return tools.Text(out), nil
		},
	}
}

func clipSearchLine(s string) string {
	s = strings.TrimRight(s, "\r")
	if len(s) <= maxSearchLineLen {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxSearchLineLen {
		return s
	}
	return string(runes[:maxSearchLineLen]) + "…"
}

type gitignoreRule struct {
	negate  bool
	dirOnly bool
	rooted  bool
	match   func(string) bool
}

func loadGitignore(root string, includeIgnored bool) []gitignoreRule {
	if includeIgnored {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(root, ".gitignore"))
	if err != nil {
		return nil
	}
	var rules []gitignoreRule
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		r := gitignoreRule{}
		if strings.HasPrefix(line, "!") {
			r.negate = true
			line = line[1:]
		}
		if strings.HasSuffix(line, "/") {
			r.dirOnly = true
			line = strings.TrimSuffix(line, "/")
		}
		if strings.HasPrefix(line, "/") {
			r.rooted = true
			line = strings.TrimPrefix(line, "/")
		} else if strings.Contains(line, "/") {
			r.rooted = true
		}
		if line == "" {
			continue
		}
		m, err := compileGlob(line)
		if err != nil {
			continue
		}
		r.match = m
		rules = append(rules, r)
	}
	return rules
}

func isIgnored(rules []gitignoreRule, rel string, isDir bool) bool {
	if len(rules) == 0 {
		return false
	}
	base := path.Base(rel)
	ignored := false
	for _, r := range rules {
		if r.dirOnly && !isDir {
			continue
		}
		hit := false
		if r.rooted {
			hit = r.match(rel)
		} else {
			hit = r.match(base) || r.match(rel)
		}
		if hit {
			ignored = !r.negate
		}
	}
	return ignored
}

func checkConfinedPath(p string, allowedRoots []string) error {
	if len(allowedRoots) == 0 {
		return nil
	}
	rp := resolveReal(p)
	for _, r := range allowedRoots {
		if r == "" {
			continue
		}
		rr := resolveReal(r)
		if agent.UnderFold(rp, rr) {
			return nil
		}
	}
	return fmt.Errorf("path %q is outside the allowed workspace roots", p)
}

func walkConfined(ctx context.Context, root string, allowedRoots []string, includeIgnored bool, ign []gitignoreRule, fn func(rel, abs string, d fs.DirEntry) error) error {
	if err := checkConfinedPath(root, allowedRoots); err != nil {
		return err
	}
	var resolvedRoots []string
	for _, r := range allowedRoots {
		if r == "" {
			continue
		}
		resolvedRoots = append(resolvedRoots, resolveReal(r))
	}
	withinRoots := func(p string) bool {
		if len(resolvedRoots) == 0 {
			return true
		}
		rp, err := filepath.EvalSymlinks(p)
		if err != nil {
			return false
		}
		rp = filepath.Clean(rp)
		for _, rr := range resolvedRoots {
			if agent.UnderFold(rp, rr) {
				return true
			}
		}
		return false
	}

	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return nil
		}
		if p == root {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			// Skip symlinks pointing outside workspace roots; also avoid directory symlink cycles.
			if !withinRoots(p) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if fi, err := os.Stat(p); err == nil && fi.IsDir() {
				return nil
			}
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		name := d.Name()
		if d.IsDir() {
			if !includeIgnored && (defaultSkipDirs[name] || isIgnored(ign, rel, true)) {
				return filepath.SkipDir
			}
			return fn(rel, p, d)
		}
		if !includeIgnored && isIgnored(ign, rel, false) {
			return nil
		}
		return fn(rel, p, d)
	})
}

// compileGlob compiles a glob supporting *, ?, and ** across path segments.
// Patterns without '/' match either the full path or the basename.
func compileGlob(pattern string) (func(string) bool, error) {
	pat := filepath.ToSlash(strings.TrimPrefix(pattern, "./"))
	hasSlash := strings.Contains(pat, "/")
	reStr := globToRegex(pat)
	re, err := regexp.Compile("^" + reStr + "$")
	if err != nil {
		return nil, err
	}
	return func(rel string) bool {
		rel = filepath.ToSlash(rel)
		if re.MatchString(rel) {
			return true
		}
		if !hasSlash {
			return re.MatchString(path.Base(rel))
		}
		return false
	}, nil
}

func globToRegex(pat string) string {
	var sb strings.Builder
	for i := 0; i < len(pat); i++ {
		switch pat[i] {
		case '*':
			if i+1 < len(pat) && pat[i+1] == '*' {
				if i+2 < len(pat) && pat[i+2] == '/' {
					sb.WriteString("(?:.*/)?")
					i += 2
				} else {
					sb.WriteString(".*")
					i++
				}
			} else {
				sb.WriteString("[^/]*")
			}
		case '?':
			sb.WriteString("[^/]")
		case '.', '+', '(', ')', '|', '^', '$', '[', ']', '{', '}', '\\':
			sb.WriteByte('\\')
			sb.WriteByte(pat[i])
		default:
			sb.WriteByte(pat[i])
		}
	}
	return sb.String()
}

// splitStaticGlobPrefix splits an absolute glob expression (such as
// "/Users/me/.config/*clash*/*.yaml") into its static directory root
// ("/Users/me/.config") and relative glob pattern ("*clash*/*.yaml").
func splitStaticGlobPrefix(absPat string) (string, string) {
	slashed := filepath.ToSlash(absPat)
	idx := strings.IndexAny(slashed, "*?[")
	if idx < 0 {
		return filepath.Dir(absPat), filepath.Base(absPat)
	}
	prefix := slashed[:idx]
	slash := strings.LastIndex(prefix, "/")
	if slash <= 0 {
		return "/", strings.TrimPrefix(slashed, "/")
	}
	return filepath.FromSlash(slashed[:slash]), slashed[slash+1:]
}

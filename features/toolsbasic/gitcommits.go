package toolsbasic

import (
	"os"
	"path/filepath"
	"strings"
)

// GitCommit is a git command in a shell command line that adds commits to
// a branch.
type GitCommit struct {
	// Dir is the folder git runs in.
	Dir string
	// Branch is the branch the command line switched to before it there;
	// empty means the one checked out now.
	Branch string
}

// GitCommits finds the commits a shell command line run in cwd makes
// (commit, merge, cherry-pick, revert, am). Like ClassifyCommand it is a
// best-effort reading for the rules engine, not a boundary: scripts and
// computed command names are not seen.
func GitCommits(cmd, cwd string) []GitCommit {
	p := &commitScan{switched: map[string]string{}, vars: map[string]string{}}
	p.scan(cmd, cwd, 0)
	return p.out
}

type commitScan struct {
	out      []GitCommit
	switched map[string]string // folder → branch switched to
	vars     map[string]string
}

func (p *commitScan) scan(cmd, dir string, depth int) {
	if depth > 4 {
		return
	}
	var outer []string // folders to return to after a ( subshell )
	for _, w := range shellCommands(cmd) {
		switch {
		case len(w) == 1 && w[0] == "(":
			outer = append(outer, dir)
			continue
		case len(w) == 1 && w[0] == ")":
			if n := len(outer); n > 0 {
				dir, outer = outer[n-1], outer[:n-1]
			}
			continue
		}
		for name, val := range assignments([][]string{w}) {
			p.vars[name] = val
		}
		dir = p.command(strip(expand(w, p.vars)), dir, depth)
	}
}

// command reads one simple command and returns the folder the next one
// runs in.
func (p *commitScan) command(f []string, dir string, depth int) string {
	for len(f) > 0 && (f[0] == "{" || f[0] == "!" || f[0] == "if" || f[0] == "then" || f[0] == "else" || f[0] == "do" || f[0] == "while") {
		f = strip(f[1:])
	}
	if len(f) == 0 {
		return dir
	}
	switch filepath.Base(f[0]) {
	case "cd", "pushd":
		if to, _ := sub(f); to != "" {
			return under(dir, to)
		}
	case "sh", "bash", "zsh", "dash", "ksh":
		for i, a := range f[1:] {
			if strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.HasSuffix(a, "c") && i+2 < len(f) {
				p.scan(f[i+2], dir, depth+1)
				break
			}
		}
	case "eval":
		p.scan(strings.Join(f[1:], " "), dir, depth+1)
	case "git":
		p.git(f, dir, depth)
	}
	return dir
}

func (p *commitScan) git(f []string, dir string, depth int) {
	name, rest := sub(f, "-C", "-c", "--git-dir", "--work-tree", "--namespace")
	if alias := gitAlias(f, name, rest); alias != nil && depth < 4 {
		p.command(strip(alias), dir, depth+1)
		return
	}
	for i := 1; i+1 < len(f) && f[i] != name; i++ {
		if f[i] == "-C" {
			dir = under(dir, f[i+1])
			i++
		}
	}
	switch name {
	case "commit":
		if !has(rest, "--dry-run") {
			p.out = append(p.out, GitCommit{Dir: dir, Branch: p.switched[dir]})
		}
	case "merge", "cherry-pick", "revert", "am":
		if !has(rest, "--abort", "--quit", "--skip") {
			p.out = append(p.out, GitCommit{Dir: dir, Branch: p.switched[dir]})
		}
	case "checkout", "switch":
		if b := switchedTo(name, rest, dir); b != "" {
			p.switched[dir] = b
		}
	}
}

// switchedTo is the branch a git checkout / switch leaves checked out, or
// "" when it does not switch or that cannot be told.
func switchedTo(name string, rest []string, dir string) string {
	for i, a := range rest {
		switch a {
		case "-b", "-B", "-c", "-C", "--create", "--force-create", "--orphan":
			if i+1 < len(rest) {
				return rest[i+1]
			}
			return ""
		}
	}
	if has(rest, "--", "-d", "--detach", "-p", "--patch", "-") {
		return ""
	}
	to, more := sub(append([]string{name}, rest...))
	if name == "checkout" {
		// `git checkout file` restores a file
		if path, _ := sub(append([]string{to}, more...)); path != "" {
			return ""
		}
		if _, err := os.Lstat(filepath.Join(dir, to)); err == nil {
			return ""
		}
	}
	return to
}

func under(dir, to string) string {
	if rest, ok := strings.CutPrefix(to, "~"); ok && (rest == "" || rest[0] == '/') {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, rest)
		}
	}
	if filepath.IsAbs(to) {
		return filepath.Clean(to)
	}
	return filepath.Join(dir, to)
}

// shellCommands splits a command line into simple commands of words, with
// quotes and backslashes undone, so `cd "/a b" && git commit -m "x; y"` is
// two commands. "(" and ")" are commands of their own. A # comment is
// dropped.
func shellCommands(cmd string) [][]string {
	var (
		out   [][]string
		words []string
		word  strings.Builder
		in    bool // a word has started (it may be empty: "")
	)
	endWord := func() {
		if in {
			words = append(words, word.String())
			word.Reset()
			in = false
		}
	}
	end := func() {
		endWord()
		if len(words) > 0 {
			out = append(out, words)
			words = nil
		}
	}
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		switch c {
		case '\\':
			if i+1 < len(cmd) {
				i++
				if cmd[i] != '\n' {
					word.WriteByte(cmd[i])
					in = true
				}
			}
		case '\'':
			in = true
			for i++; i < len(cmd) && cmd[i] != '\''; i++ {
				word.WriteByte(cmd[i])
			}
		case '"':
			in = true
			for i++; i < len(cmd) && cmd[i] != '"'; i++ {
				if cmd[i] == '\\' && i+1 < len(cmd) && strings.IndexByte("\"\\$`", cmd[i+1]) >= 0 {
					i++
				}
				word.WriteByte(cmd[i])
			}
		case '#':
			if in {
				word.WriteByte(c)
				continue
			}
			for i+1 < len(cmd) && cmd[i+1] != '\n' {
				i++
			}
		case ' ', '\t', '\r':
			endWord()
		case '\n', ';', '&', '|', '`':
			end()
		case '(', ')':
			end()
			out = append(out, []string{string(c)})
		default:
			word.WriteByte(c)
			in = true
		}
	}
	end()
	return out
}

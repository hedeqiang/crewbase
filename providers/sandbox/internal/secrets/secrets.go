// Package secrets names the files a sandboxed command must not read:
// Crewbase's own vault, gateway token and relay key. A command that has the
// token could drive the gateway as the owner and approve its own requests.
package secrets

import (
	"os"
	"path/filepath"
	"strings"
)

// names are the secret entries of a data directory.
var names = []string{"vault", "token", "relay-key.pem"}

// Paths lists the secret paths of every data directory known here: root
// (the running daemon's), ~/.crewbase and CREWBASE_HOME, of this process
// and of the command's env. They may not exist, and are not resolved.
func Paths(root string, env []string) []string {
	homes := []string{root}
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		homes = append(homes, filepath.Join(h, ".crewbase"))
	}
	homes = append(homes, os.Getenv("CREWBASE_HOME"))
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "CREWBASE_HOME="); ok {
			homes = append(homes, v)
		}
	}
	seen := map[string]bool{}
	var out []string
	for _, dir := range homes {
		if dir == "" {
			continue
		}
		dir, err := filepath.Abs(dir)
		if err != nil || seen[dir] {
			continue
		}
		seen[dir] = true
		for _, name := range names {
			out = append(out, filepath.Join(dir, name))
		}
	}
	return out
}

// Existing splits the paths that exist into directories and files, with
// symlinks resolved and duplicates removed: what a mount can cover.
func Existing(root string, env []string) (dirs, files []string) {
	seen := map[string]bool{}
	for _, p := range Paths(root, env) {
		r, err := filepath.EvalSymlinks(p)
		if err != nil || seen[r] {
			continue
		}
		st, err := os.Stat(r)
		if err != nil {
			continue
		}
		seen[r] = true
		if st.IsDir() {
			dirs = append(dirs, r)
		} else {
			files = append(files, r)
		}
	}
	return dirs, files
}

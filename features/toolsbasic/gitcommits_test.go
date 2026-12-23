package toolsbasic_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/hedeqiang/crewbase/features/toolsbasic"
)

func TestGitCommits(t *testing.T) {
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "api.go"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	here := []toolsbasic.GitCommit{{Dir: ws}}
	on := func(branch string) []toolsbasic.GitCommit { return []toolsbasic.GitCommit{{Dir: ws, Branch: branch}} }
	at := func(dir string) []toolsbasic.GitCommit { return []toolsbasic.GitCommit{{Dir: dir}} }
	for cmd, want := range map[string][]toolsbasic.GitCommit{
		"git commit -m x":                              here,
		"git add -A && git commit -qm 'fix; done'":     here,
		"FOO=1 git -c user.name=a commit -am x":        here,
		"sh -c 'git add . && git commit -m x'":         here,
		"bash -lc \"git commit -m 'x'\"":               here,
		"(git commit -m x)":                            here,
		"if true; then git commit -m x; fi":            here,
		"G=git; $G commit -m x":                        here,
		"git -c alias.ci=commit ci -m x":               here,
		"git merge feature":                            here,
		"git cherry-pick abc":                          here,
		"git revert HEAD":                              here,
		"git commit -m \"$(cat <<'EOF'\nmsg\nEOF\n)\"": here,
		"git checkout api.go && git commit -m x":       here,
		"git checkout HEAD api.go; git commit -m x":    here,
		"git checkout -b fix && git commit -m x":       on("fix"),
		"git switch -c fix main; git commit -m x":      on("fix"),
		"git checkout main && git merge fix":           on("main"),
		"cd \"/a b/c\" && git commit -m x":             at("/a b/c"),
		"cd sub && git commit -m x":                    at(filepath.Join(ws, "sub")),
		"(cd sub && ls); git commit -m x":              here,
		"git -C ../other commit -m x":                  at(filepath.Join(filepath.Dir(ws), "other")),
		"git status && git log -1":                     nil,
		"git merge --abort":                            nil,
		"git commit --dry-run":                         nil,
		"git pull --ff-only":                           nil,
		"echo 'git commit -m x'":                       nil,
		"git log --grep=commit # git commit":           nil,
		"grep -rn \"git commit\" docs":                 nil,
		"git config alias.x 'commit'":                  nil,
	} {
		if got := toolsbasic.GitCommits(cmd, ws); !slices.Equal(got, want) {
			t.Errorf("%q = %+v, want %+v", cmd, got, want)
		}
	}
}

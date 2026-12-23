package secrets

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestPathsCoverEveryDataDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CREWBASE_HOME", "")
	root, other := t.TempDir(), t.TempDir()
	got := Paths(root, []string{"CREWBASE_HOME=" + other, "CREWBASE_HOME=" + root})
	for _, dir := range []string{root, other, filepath.Join(home, ".crewbase")} {
		if !slices.Contains(got, filepath.Join(dir, "token")) || !slices.Contains(got, filepath.Join(dir, "vault")) {
			t.Errorf("%s not covered: %q", dir, got)
		}
	}
	if len(got) != 3*len(names) {
		t.Errorf("duplicates: %q", got)
	}
}

func TestExistingSkipsMissing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CREWBASE_HOME", "")
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "vault"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "token"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	dirs, files := Existing(root, nil)
	if !slices.Equal(dirs, []string{filepath.Join(root, "vault")}) || !slices.Equal(files, []string{filepath.Join(root, "token")}) {
		t.Fatalf("dirs %q files %q", dirs, files)
	}
}

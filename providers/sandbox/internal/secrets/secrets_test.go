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

func TestHostCredentialPathsAndAllowRead(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CREWBASE_HOME", "")

	// Symlink ~/.ssh to a real directory outside home to verify symlink normalization.
	realSSH, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realSSH, filepath.Join(home, ".ssh")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".config", "gh"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".docker"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".netrc"), []byte("machine x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".docker", "config.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}

	got := HostCredentialPaths(nil, nil)
	for _, want := range []string{
		realSSH,
		filepath.Join(home, ".aws"),
		filepath.Join(home, ".gnupg"),
		filepath.Join(home, ".kube"),
		filepath.Join(home, ".netrc"),
		filepath.Join(home, ".npmrc"),
		filepath.Join(home, ".pypirc"),
		filepath.Join(home, ".config", "gh"),
		filepath.Join(home, ".docker", "config.json"),
	} {
		if !slices.Contains(got, want) {
			t.Errorf("missing default credential path %q in %q", want, got)
		}
	}

	// Exempting ~/.ssh and ~/.docker/config.json removes them, leaving others denied.
	exempt := HostCredentialPaths(nil, []string{"~/.ssh", filepath.Join(home, ".docker", "config.json")})
	if slices.Contains(exempt, realSSH) || slices.Contains(exempt, filepath.Join(home, ".ssh")) {
		t.Errorf("~/.ssh should be exempted: %q", exempt)
	}
	if slices.Contains(exempt, filepath.Join(home, ".docker", "config.json")) {
		t.Errorf("~/.docker/config.json should be exempted: %q", exempt)
	}
	if !slices.Contains(exempt, filepath.Join(home, ".aws")) || !slices.Contains(exempt, filepath.Join(home, ".netrc")) {
		t.Errorf("non-exempt paths must remain denied: %q", exempt)
	}

	// ExistingWithAllow includes existing host credentials and respects exemptions.
	dirs, files := ExistingWithAllow("", nil, []string{"~/.config/gh"})
	if !slices.Contains(dirs, realSSH) {
		t.Errorf("expected realSSH dir in ExistingWithAllow: %q", dirs)
	}
	if slices.Contains(dirs, filepath.Join(home, ".config", "gh")) {
		t.Errorf("exempted ~/.config/gh should not be in ExistingWithAllow dirs: %q", dirs)
	}
	if !slices.Contains(files, filepath.Join(home, ".netrc")) || !slices.Contains(files, filepath.Join(home, ".docker", "config.json")) {
		t.Errorf("expected credential files in ExistingWithAllow: %q", files)
	}

	// Targeted sub-path allow works for AllowedHostReadSubpaths, never for daemon secrets.
	sub := AllowedHostReadSubpaths(home, nil, []string{"~/.ssh/known_hosts", filepath.Join(home, "token")})
	if !slices.Contains(sub, filepath.Join(realSSH, "known_hosts")) {
		t.Errorf("expected known_hosts in AllowedHostReadSubpaths: %q", sub)
	}
	if slices.Contains(sub, filepath.Join(home, "token")) {
		t.Errorf("daemon secret must never appear in AllowedHostReadSubpaths: %q", sub)
	}
}

func TestHostCredentialMaliciousParentSymlinkIgnoredAndNestedDeduplicated(t *testing.T) {
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(parent, "alice")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CREWBASE_HOME", "")

	// Malicious symlink ~/.ssh -> parent of $HOME must NEVER cause parent to be denied.
	if err := os.Symlink(parent, filepath.Join(home, ".ssh")); err != nil {
		t.Fatal(err)
	}
	got := HostCredentialPaths(nil, nil)
	if slices.Contains(got, parent) {
		t.Fatalf("malicious symlink caused ancestor of $HOME (%q) to be denied: %q", parent, got)
	}

	// Nested paths under a covered directory must be deduplicated in ExistingWithAllow
	// so bubblewrap never mounts children onto a read-only tmpfs (EROFS).
	nestedRoot := filepath.Join(home, ".aws")
	if err := os.MkdirAll(filepath.Join(nestedRoot, "vault"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nestedRoot, "token"), []byte("t"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".netrc"), []byte("n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dirs, files := ExistingWithAllow(nestedRoot, nil, nil)
	if !slices.Contains(dirs, nestedRoot) {
		t.Fatalf("expected %s in dirs: %q", nestedRoot, dirs)
	}
	if slices.Contains(dirs, filepath.Join(nestedRoot, "vault")) {
		t.Fatalf("nested dir under covered parent must be omitted: %q", dirs)
	}
	if slices.Contains(files, filepath.Join(nestedRoot, "token")) {
		t.Fatalf("nested file under covered parent must be omitted: %q", files)
	}
	if !slices.Contains(files, filepath.Join(home, ".netrc")) {
		t.Fatalf("sibling file .netrc should still be covered: %q", files)
	}
}

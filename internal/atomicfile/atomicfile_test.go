package atomicfile

import (
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

func TestWriteFileConcurrent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "state.json")

	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			payload := []byte(`{"n":` + string(rune('a'+n%26)) + `}`)
			if err := WriteFile(path, payload, 0o600); err != nil {
				t.Errorf("WriteFile %d: %v", n, err)
			}
		}(i)
	}
	wg.Wait()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("empty file after concurrent writes")
	}
	ents, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(ents) != 1 || ents[0].Name() != "state.json" {
		t.Fatalf("unexpected temp files left behind: %v", ents)
	}
}

func TestWriteFileReplacesAndSetsPerm(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cfg.json")
	if err := WriteFile(path, []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteFile(path, []byte("two"), 0o640); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil || string(b) != "two" {
		t.Fatal(string(b), err)
	}
	if st, err := os.Stat(path); err != nil || (runtime.GOOS != "windows" && st.Mode().Perm() != 0o640) {
		t.Fatal(st, err)
	}
	if err := syncDir(filepath.Dir(path)); err != nil {
		t.Fatal("directory sync:", err)
	}
}

func TestWriteFileCreatesParentByPrivacy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no unix permissions")
	}
	root := t.TempDir()
	for _, tc := range []struct {
		perm, dir os.FileMode
	}{{0o600, 0o700}, {0o644, 0o755}} {
		dir := filepath.Join(root, tc.perm.String())
		if err := WriteFile(filepath.Join(dir, "f"), []byte("x"), tc.perm); err != nil {
			t.Fatal(err)
		}
		st, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		// the umask may only remove bits
		if got := st.Mode().Perm(); got&^tc.dir != 0 || got&0o700 != 0o700 {
			t.Fatalf("perm %v: dir mode %v, want within %v", tc.perm, got, tc.dir)
		}
	}
}

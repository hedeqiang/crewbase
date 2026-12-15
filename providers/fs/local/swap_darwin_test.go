//go:build darwin

package local_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"golang.org/x/sys/unix"
)

// A directory swapped for a link to outside, between the check and the
// write, must not carry a write out of the roots.
func TestSwappedSymlinkCannotRedirectWrites(t *testing.T) {
	e := setup(t, nil)
	d := e.p("d")
	os.MkdirAll(d, 0o755)
	if err := os.Symlink(e.out, d+".link"); err != nil {
		t.Fatal(err)
	}
	var stop atomic.Bool
	done := make(chan struct{})
	go func() {
		defer close(done)
		for !stop.Load() {
			unix.RenamexNp(d, d+".link", unix.RENAME_SWAP) // d <-> symlink to outside, atomically
		}
	}()
	ok := 0
	for i := 0; i < 5000; i++ {
		if _, err := e.fs.Write(context.Background(), e.a, filepath.Join(d, fmt.Sprintf("f%d", i)), []byte("escaped")); err == nil {
			ok++
		}
	}
	stop.Store(true)
	<-done
	ents, _ := os.ReadDir(e.out)
	var names []string
	for _, x := range ents {
		if x.Name()[0] != '.' {
			names = append(names, x.Name())
		}
	}
	t.Logf("writes ok=%d; files that landed OUTSIDE roots: %d %v", ok, len(names), names[:min(5, len(names))])
	if len(names) > 0 {
		t.Errorf("TOCTOU: fs-local wrote %d files outside its roots", len(names))
	}
}

//go:build unix

package toolsbasic

import (
	"fmt"
	"os"
	"syscall"
)

func checkDirOwner(fi os.FileInfo, path string) error {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("spill directory %q ownership unavailable", path)
	}
	if st.Uid != uint32(os.Getuid()) {
		return fmt.Errorf("spill directory %q is owned by uid %d, want %d", path, st.Uid, os.Getuid())
	}
	return nil
}

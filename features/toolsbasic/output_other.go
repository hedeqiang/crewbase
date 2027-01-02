//go:build !unix

package toolsbasic

import "os"

func checkDirOwner(os.FileInfo, string) error { return nil }

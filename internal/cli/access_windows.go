//go:build windows

package cli

import "os"

// canWrite reports whether dir looks writable, without writing anything.
func canWrite(dir string) bool {
	fi, err := os.Stat(dir)
	return err == nil && fi.Mode().Perm()&0o200 != 0
}

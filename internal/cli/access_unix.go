//go:build !windows

package cli

import "syscall"

// canWrite reports whether this process may create files in dir, without
// writing anything (doctor is read-only).
func canWrite(dir string) bool { return syscall.Access(dir, 2 /* W_OK */) == nil }

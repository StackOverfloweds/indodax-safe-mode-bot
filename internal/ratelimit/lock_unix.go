//go:build unix

package ratelimit

import (
	"os"
	"syscall"
)

// lock menunggu giliran; pemegangnya hanya membaca dan menulis satu baris.
func lock(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX) }

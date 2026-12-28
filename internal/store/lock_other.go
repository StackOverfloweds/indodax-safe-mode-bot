//go:build !unix

package store

import (
	"os"
	"path/filepath"
)

// Lock di luar Unix hanya membuat file; pastikan sendiri hanya satu bot yang berjalan.
func Lock(dir string) (*os.File, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return os.OpenFile(filepath.Join(dir, "bot.lock"), os.O_CREATE|os.O_RDWR, 0o600)
}

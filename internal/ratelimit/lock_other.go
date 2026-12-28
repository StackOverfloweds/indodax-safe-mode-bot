//go:build !unix

package ratelimit

import "os"

func lock(*os.File) error { return nil }

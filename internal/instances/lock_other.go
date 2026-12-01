//go:build !unix

package instances

import "os"

// Non-unix fallback: process-local serialization only. godpack's primary
// platforms are darwin/linux; keep the package buildable elsewhere.
func lockFile(*os.File) error   { return nil }
func unlockFile(*os.File) error { return nil }

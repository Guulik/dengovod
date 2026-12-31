//go:build !unix

package main

import "os"

// Without the launcher's POSIX permission and link guarantees, fail closed.
func owned(os.FileInfo) bool { return false }

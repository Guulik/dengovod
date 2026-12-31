//go:build !darwin && !linux

package backup

import "os"

func owned(os.FileInfo, bool) bool { return false }
func lock(*os.File) error          { return ErrUnsafe }

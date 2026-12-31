//go:build !unix

package assistantaccess

import "os"

// Fail closed until owner-only ACL checks are available.
func privateFile(os.FileInfo) bool { return false }

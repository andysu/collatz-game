//go:build !unix

package runner

import "os"

// lockFile does nothing where flock is not available: do not run cal -verify
// and a run on the same directory at the same time.
func lockFile(*os.File) error { return nil }

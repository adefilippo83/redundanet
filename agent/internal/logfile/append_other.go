//go:build !unix

package logfile

import "os"

// appending is false where there is no service log file to keep: the
// Windows task writes none.
func appending(*os.File) bool { return false }

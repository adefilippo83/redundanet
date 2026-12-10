//go:build unix

package logfile

import (
	"os"

	"golang.org/x/sys/unix"
)

// appending says whether f was opened to append.
func appending(f *os.File) bool {
	flags, err := unix.FcntlInt(f.Fd(), unix.F_GETFL, 0)
	return err == nil && flags&unix.O_APPEND != 0
}

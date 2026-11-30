package backup

import (
	"os"
	"syscall"
)

// sfDataless is SF_DATALESS of <sys/stat.h>: the file's bytes are kept by
// a file provider and not on this disk.
const sfDataless = 0x40000000

// dataless reports a file evicted to the cloud: iCloud Drive's optimised
// storage, or another provider's online-only file. It is a hint for the
// bar alone, so that the bytes of such files are not counted as work in
// every run. What the run does with the file is found out by reading it,
// as skipReason says.
func dataless(fi os.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && st.Flags&sfDataless != 0
}

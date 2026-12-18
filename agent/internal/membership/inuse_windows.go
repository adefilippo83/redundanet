package membership

import (
	"errors"
	"syscall"
)

// errSharingViolation is ERROR_SHARING_VIOLATION, which the syscall
// package does not name.
const errSharingViolation = syscall.Errno(32)

// fileInUse says whether a rename failed because somebody has the file
// open: Windows answers "access is denied" for a file opened without
// leave to delete it, which is how Go opens one, and a sharing violation
// otherwise.
func fileInUse(err error) bool {
	var no syscall.Errno
	return errors.As(err, &no) && (no == syscall.ERROR_ACCESS_DENIED || no == errSharingViolation)
}

//go:build !windows

package membership

// fileInUse says whether a rename failed because somebody has the file
// open. Only Windows refuses a rename for that.
func fileInUse(error) bool { return false }

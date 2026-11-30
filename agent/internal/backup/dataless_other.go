//go:build !darwin

package backup

import "os"

// dataless is a hint for the bar on macOS; on Windows cloudPlaceholder
// keeps such files out of the count and the run alike.
func dataless(os.FileInfo) bool { return false }

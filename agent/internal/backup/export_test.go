package backup

import "time"

// SetClock replaces the clock that paces the reports, and returns the
// function that puts the real one back.
func SetClock(f func() time.Time) (restore func()) {
	old := clock
	clock = f
	return func() { clock = old }
}

// Weights reports the weight behind a run and the weight its count found
// ahead of it.
func Weights(p Progress) (behind, ahead int64) { return p.behind, p.ahead }

// The weights, for a test that adds them up by hand.
const (
	FileWeight   = fileWeight
	ProbeWeight  = probeWeight
	ObjectWeight = objectWeight
	HashShare    = hashShare
	CountLimit   = countLimit
)

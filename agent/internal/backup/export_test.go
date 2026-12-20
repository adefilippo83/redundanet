package backup

import (
	"context"
	"time"
)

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

// SetAtOnce replaces how many files, and how many bytes of them, a run
// has with the servers at the same time, and returns the function that
// puts the real numbers back.
func SetAtOnce(files int, bytes int64) (restore func()) {
	oldFiles, oldBytes := filesAtOnce, bytesAtOnce
	filesAtOnce, bytesAtOnce = files, bytes
	return func() { filesAtOnce, bytesAtOnce = oldFiles, oldBytes }
}

// AtOnce is the real numbers.
func AtOnce() (files int, bytes int64) { return filesAtOnce, bytesAtOnce }

// EntersWhenStopped says whether a file is let in, with room for it, once
// the run has been stopped.
func EntersWhenStopped() bool {
	m := room{freed: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return m.enter(ctx, 1)
}

package main

import (
	"errors"
	"log/slog"
)

// podExec is not built for Windows: `pod` is what a Linux container runs.
var podExec = func(bin string, argv, env []string) error {
	return errors.New("pod: not on Windows; the agent runs there as a service, see `redundanet setup`")
}

// podLock is the lock a container takes on its device's volume, which
// Windows has no use for.
func podLock(d string, lg *slog.Logger) error { return nil }

// podRelease has nothing to let go of.
func podRelease() {}

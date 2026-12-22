//go:build !windows

package main

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// podExec puts the agent in this process's place, so that the agent is
// what the container runs and what its signals reach. It returns only
// when it could not. A variable for the tests, which start no program.
var podExec = func(bin string, argv, env []string) error {
	return syscall.Exec(bin, argv, env)
}

// podLockEvery is how often a container that waits for the device's
// volume asks again; a test shortens it.
var podLockEvery = 2 * time.Second

// podLocked is the lock's file, kept open for as long as this process and
// the agent that takes its place live.
var podLocked *os.File

// podLock takes the device's volume for this container, and waits while
// another has it. A device is one agent: only one process writes a
// device's root, and on a laptop a second agent stops at the local API's
// port, which two containers do not share. Where a new pod is started
// before the old one is stopped, as a rolling update does, the new one
// waits here until the old one is gone, and nothing has to be set for it.
//
// The lock is an advisory one on a file of the volume, held through the
// file being open: the agent that takes this process's place inherits
// the file, and the lock goes when that agent exits, however it exits. A
// volume that takes no such lock is said so and is not refused.
func podLock(d string, lg *slog.Logger) error {
	f, err := os.OpenFile(filepath.Join(d, "pod.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("pod: the device's volume: %w", err)
	}
	fd := int(f.Fd())
	for asked := 0; ; asked++ {
		err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			break
		}
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if !errors.Is(err, unix.EWOULDBLOCK) {
			lg.Warn("the device's volume takes no lock, so nothing here keeps a second container from running an agent on it: see that only one pod mounts it", "err", err)
			_ = f.Close()
			return nil
		}
		if asked%30 == 0 {
			lg.Warn("another container runs an agent on this device's volume, and this one waits for it to stop: a device is one agent. If both are meant to run, each needs a volume of its own")
		}
		time.Sleep(podLockEvery)
	}
	// Not closed when the agent is put in this process's place.
	if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFD, 0); err != nil {
		_ = f.Close()
		return fmt.Errorf("pod: keeping the lock on the device's volume for the agent: %w", err)
	}
	podLocked = f
	return nil
}

// podRelease lets go of the volume, as the agent's exit does. The tests
// call it: a test runs `pod` more than once in one process.
func podRelease() {
	if podLocked != nil {
		_ = podLocked.Close()
		podLocked = nil
	}
}

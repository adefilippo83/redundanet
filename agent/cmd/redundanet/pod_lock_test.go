//go:build !windows

package main

import (
	"bytes"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// lockedBuffer is a log two goroutines write to and read.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// A device is one agent. A second container on the same volume, as a
// rolling update starts one before it stops the first, waits until the
// first is gone, says why it waits, and then has the volume. The agent
// that takes the container's place keeps the lock: its file is not one
// that is closed when a program is replaced.
func TestASecondPodWaitsForTheDevicesVolume(t *testing.T) {
	every := podLockEvery
	podLockEvery = 10 * time.Millisecond
	t.Cleanup(func() {
		podLockEvery = every
		podRelease()
	})
	d := t.TempDir()
	quiet := slog.New(slog.NewTextHandler(&lockedBuffer{}, nil))
	if err := podLock(d, quiet); err != nil {
		t.Fatal(err)
	}
	first := podLocked
	if first == nil {
		t.Fatal("the first container holds nothing")
	}
	flags, err := unix.FcntlInt(first.Fd(), unix.F_GETFD, 0)
	if err != nil || flags&unix.FD_CLOEXEC != 0 {
		t.Fatalf("the lock's file would be closed when the agent takes the container's place: flags %#x, %v", flags, err)
	}

	var log lockedBuffer
	done := make(chan error, 1)
	go func() { done <- podLock(d, slog.New(slog.NewTextHandler(&log, nil))) }()
	// It says that it waits; until it has said so, nothing is known
	// about how far it came.
	deadline := time.Now().Add(30 * time.Second)
	for !strings.Contains(log.String(), "waits for it to stop") {
		select {
		case err := <-done:
			t.Fatalf("a second container had the volume while the first held it: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("a second container neither had the volume nor said that it waits")
		}
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case err := <-done:
		t.Fatalf("a second container had the volume while the first held it: %v", err)
	default:
	}

	// The first agent exits: its files are closed, whatever it did.
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the second container did not have the volume after the first was gone")
	}
	if podLocked == nil || podLocked == first {
		t.Fatal("the second container holds nothing of its own")
	}
}

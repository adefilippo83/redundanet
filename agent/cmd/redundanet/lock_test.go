package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/store"
)

// The maintenance tells the store the grace the manifest in force names
// before it drops a member's data. A revision that removes a member and
// names a shorter grace does not shorten the wait: the grace in force
// stays for its own days, and `storage status` says until when. With no
// manifest in hand the store goes on with the grace it has.
func TestTheMaintenanceTellsTheStoreTheGrace(t *testing.T) {
	disk, dataDir := t.TempDir(), t.TempDir()
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	lg := slog.New(slog.NewTextHandler(io.Discard, nil))
	st, err := store.Open(store.Config{Root: storeRoot(t, disk), RecordPath: filepath.Join(dataDir, "storage-id"), Floor: 1, Now: func() time.Time { return now }, Log: lg})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	status := func() string {
		t.Helper()
		var b bytes.Buffer
		if err := storageStatus(&b, disk, dataDir, 1); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	says := func(what, out string, wants ...string) {
		t.Helper()
		for _, w := range wants {
			if !strings.Contains(out, w) {
				t.Fatalf("%s: the status does not say %q:\n%s", what, w, out)
			}
		}
	}
	roots := func() int {
		t.Helper()
		h, err := st.Held()
		if err != nil {
			t.Fatal(err)
		}
		return h.Roots
	}
	gone := identity.Key{9}
	if err := st.PutRoot(store.RootRecord{Member: gone, Device: identity.Key{8}, Version: 1, Envelope: []byte("x")}); err != nil {
		t.Fatal(err)
	}
	listed, named := true, 30*24*time.Hour
	tick := func() {
		storeTick(context.Background(), st, func(identity.Key) bool { return listed }, func() time.Duration { return named }, nil, nil, nil, lg)
	}
	tick()
	says("every member listed", status(), "data is still kept: 0, each for 30 days")

	// One revision removes the member and names a grace of one day.
	listed, named = false, 24*time.Hour
	tick()
	says("the member removed under a shorter grace", status(), "data is still kept: 1, each for 30 days; the first noted on 2026-12-11 12:00 UTC",
		"the manifest names a grace of 1 day: the 30 days in force stay until 2027-01-10 12:00 UTC")
	now = now.Add(48 * time.Hour)
	tick()
	if roots() != 1 {
		t.Fatal("a removed member's data went after the shorter grace the revision named")
	}
	// No manifest in hand names no grace: nothing changes.
	named = 0
	now = now.Add(24 * time.Hour)
	tick()
	if g, _ := st.Grace(); g.Span != 30*24*time.Hour || !g.Waiting {
		t.Fatalf("the grace with no manifest in hand: %+v", g)
	}
	// The thirty days have run: the data goes, and one day is in force.
	named = 24 * time.Hour
	now = now.Add(28 * 24 * time.Hour)
	tick()
	if roots() != 0 {
		t.Fatal("the data stayed after the grace in force had run")
	}
	says("after the wait", status(), "data is still kept: 0, each for 1 day")
}

// The store's maintenance tells the store the retention lock the manifest
// asks for before it drops anything, so a lock set since the last tick
// keeps what that tick would have dropped; with no manifest in hand the
// store goes on with the lock it has. `storage status` says what the
// store then holds and until when.
func TestTheMaintenanceTellsTheStoreTheLock(t *testing.T) {
	disk, dataDir := t.TempDir(), t.TempDir()
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	lg := slog.New(slog.NewTextHandler(io.Discard, nil))
	st, err := store.Open(store.Config{Root: storeRoot(t, disk), RecordPath: filepath.Join(dataDir, "storage-id"), Floor: 1, Now: func() time.Time { return now }, Log: lg})
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	defer func() {
		if !closed {
			_ = st.Close()
		}
	}()
	status := func() string {
		t.Helper()
		var b bytes.Buffer
		if err := storageStatus(&b, disk, dataDir, 1); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	says := func(what, out string, wants ...string) {
		t.Helper()
		for _, w := range wants {
			if !strings.Contains(out, w) {
				t.Fatalf("%s: the status does not say %q:\n%s", what, w, out)
			}
		}
	}
	says("a new store", status(), "retention lock: none", "still kept: 0 objects, each for 30 days", "roots kept: 0")

	// A member with a share and a root is no longer active, and the
	// manifest names a grace of one day.
	gone := identity.Key{9}
	if err := st.PutRoot(store.RootRecord{Member: gone, Device: identity.Key{8}, Version: 1, Envelope: []byte("x")}); err != nil {
		t.Fatal(err)
	}
	days, have := 0, false
	tick := func() {
		storeTick(context.Background(), st, func(identity.Key) bool { return false }, func() time.Duration { return 24 * time.Hour }, nil,
			func() (int, bool) { return days, have }, nil, lg)
	}
	roots := func() int {
		t.Helper()
		h, err := st.Held()
		if err != nil {
			t.Fatal(err)
		}
		return h.Roots
	}
	tick() // the member is noted as gone; no manifest in hand says nothing of a lock
	if l, _ := st.Lock(); l.Days != 0 {
		t.Fatalf("a lock with no manifest in hand: %+v", l)
	}
	// Two days on the grace has run. The revision that set a lock of 90
	// days arrived since the last tick: this tick must not drop the data.
	now = now.Add(48 * time.Hour)
	days, have = 90, true
	tick()
	if roots() != 1 {
		t.Fatal("the tick dropped a removed member's data under a lock set since the last tick")
	}
	says("a lock of 90 days", status(), "retention lock: 90 days, in force since 2026-12-13 12:00 UTC", "still kept: 0 objects, each for 90 days",
		"data is still kept: 1, each for 90 days; the first noted on 2026-12-11 12:00 UTC", "roots kept: 1")

	// The manifest is not in hand for a while: the lock stays.
	have = false
	now = now.Add(24 * time.Hour)
	tick()
	if l, _ := st.Lock(); l.Days != 90 || l.Waiting {
		t.Fatalf("the lock with no manifest in hand: %+v", l)
	}
	// A revision asks for 30 days: it waits 90, and says until when.
	days, have = 30, true
	tick()
	says("a weaker lock asked", status(), "retention lock: 90 days", "the manifest asks for 30 days: this one stays in force until 2027-03-14 12:00 UTC")
	// One takes the lock out: the same wait, from now.
	days = 0
	tick()
	says("the lock taken out", status(), "the manifest asks for no lock: this one stays in force until 2027-03-14 12:00 UTC")
	if roots() != 1 {
		t.Fatal("the data went while the lock was still in force")
	}
	// The wait runs, the lock is out, and the grace long past: the data goes.
	now = now.Add(90 * 24 * time.Hour)
	tick()
	if l, _ := st.Lock(); l.Days != 0 || l.Waiting {
		t.Fatalf("the lock after its wait: %+v", l)
	}
	if roots() != 0 {
		t.Fatal("the data stayed after the lock was out and the grace had run")
	}
	says("no lock again", status(), "retention lock: none", "data is still kept: 0")

	// The agent opens this store with a day of 24 hours, as every agent
	// not started for a trial does. From then on no flag makes its day
	// shorter: the agent started with --trial-day does not get the store.
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	closed = true
	served, err := openStoreDay(disk, dataDir, 1, 24*time.Hour, lg)
	if err != nil {
		t.Fatal(err)
	}
	if err := served.Close(); err != nil {
		t.Fatal(err)
	}
	if short, err := openStoreDay(disk, dataDir, 1, 10*time.Minute, lg); !errors.Is(err, store.ErrDay) {
		if err == nil {
			_ = short.Close()
		}
		t.Fatalf("a store that counts in days of 24 hours, opened with a day of ten minutes: %v", err)
	}
	says("after the refusal", status(), "retention lock: none")

	// A store made for a trial says what its day is.
	disk, dataDir = t.TempDir(), t.TempDir()
	trial, err := openStoreDay(disk, dataDir, 1, 10*time.Minute, lg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := trial.ApplyLock(30); err != nil {
		t.Fatal(err)
	}
	if err := trial.Close(); err != nil {
		t.Fatal(err)
	}
	says("a trial's day", status(), "retention lock: 30 days", "a day is 10m0s on this device", "each for 30 days")
}

// storeRoot is where openStore puts the store on a disk, made as it makes
// it: the test opens the store itself, to give it a clock.
func storeRoot(t *testing.T, disk string) string {
	t.Helper()
	root := filepath.Join(disk, "redundanet3")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	return root
}

// --trial-day shortens every wait a storage device keeps data for, so it
// is refused on the network the binary was built for, and outside the
// range a trial can mean.
func TestTrialDayIsRefusedOnTheBuiltInNetwork(t *testing.T) {
	d, err := builtinDescriptor()
	if err != nil {
		t.Fatalf("the network built into the source: %v", err)
	}
	lg := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := checkTrialDay(0, d.Network, lg); err != nil {
		t.Fatalf("no trial day on the built-in network: %v", err)
	}
	if err := checkTrialDay(time.Minute, d.Network, lg); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("a trial day on the built-in network: %v", err)
	}
	if err := checkTrialDay(time.Minute, "a-trial-of-"+d.Network, lg); err != nil {
		t.Fatalf("a trial day on another network: %v", err)
	}
	for _, bad := range []time.Duration{-time.Minute, 500 * time.Millisecond, 1500 * time.Millisecond, 25 * time.Hour} {
		if err := checkTrialDay(bad, "another", lg); err == nil {
			t.Fatalf("a trial day of %s was accepted", bad)
		}
	}
}

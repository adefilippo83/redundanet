package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/store"
	"github.com/adefilippo83/redundanet/agent/internal/surplus"
)

// The store's maintenance notes the storage devices of the list in force,
// so that a week later their word counts for a surplus release, and with
// no list in hand it neither notes nor forgets anyone.
func TestTheMaintenanceNotesTheStorageList(t *testing.T) {
	root := filepath.Join(t.TempDir(), "disk")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	lg := slog.New(slog.NewTextHandler(io.Discard, nil))
	st, err := store.Open(store.Config{Root: root, RecordPath: filepath.Join(t.TempDir(), "storage-id"), Now: func() time.Time { return now }, Log: lg})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	dev := identity.Key{7}
	var list []identity.Key
	have := false
	tick := func() {
		storeTick(context.Background(), st, nil, nil, func() ([]identity.Key, bool) { return list, have }, nil, nil, lg)
	}
	settled := func(what string, want bool) {
		t.Helper()
		if got, err := st.ListedFor(dev, surplus.Settled); err != nil || got != want {
			t.Fatalf("%s: settled %v (%v), want %v", what, got, err, want)
		}
	}
	tick() // no list in hand
	settled("before any list", false)
	list, have = []identity.Key{dev}, true
	tick()
	settled("just listed", false)
	now = now.Add(surplus.Settled)
	settled("a week on", true)
	list, have = nil, false // the list is not in hand for a while: nobody is forgotten
	tick()
	settled("with no list in hand", true)
	list, have = []identity.Key{}, true // a list without it
	tick()
	settled("off the list", false)
}

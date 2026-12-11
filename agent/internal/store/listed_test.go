package store

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// A storage device counts as on the list for as long as this node has
// seen it there without a break: not before it was noted, not while it is
// new, again from nothing when it left and came back, and the same after
// the node restarts.
func TestListedFor(t *testing.T) {
	root := filepath.Join(t.TempDir(), "disk")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(t.TempDir(), "node", "storage-id")
	c := &clock{t: time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)}
	open := func() *Store {
		s, err := Open(Config{Root: root, RecordPath: record, Floor: 1, Now: c.now})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	defer func() { _ = s.Close() }()
	const week = 7 * 24 * time.Hour
	a, b := identity.Key{1}, identity.Key{2}
	is := func(what string, dev identity.Key, want bool) {
		t.Helper()
		got, err := s.ListedFor(dev, week)
		if err != nil || got != want {
			t.Fatalf("%s: listed for a week %v (%v), want %v", what, got, err, want)
		}
	}
	note := func(devs ...identity.Key) {
		t.Helper()
		if err := s.NoteStorage(devs); err != nil {
			t.Fatal(err)
		}
	}

	is("never noted", a, false)
	note(a, b)
	is("just noted", a, false)
	c.t = c.t.Add(week - time.Second)
	note(a, b) // the same list again changes nothing
	is("a second short of a week", a, false)
	c.t = c.t.Add(time.Second)
	is("a week on", a, true)
	is("a week on", b, true)

	// The node restarts: the days are kept with the shares.
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	is("after a restart", a, true)

	// One leaves the list and comes back a day later: it starts again,
	// and the other is as it was.
	note(a)
	is("off the list", b, false)
	c.t = c.t.Add(24 * time.Hour)
	note(a, b)
	is("back on the list", b, false)
	is("the one that stayed", a, true)
	c.t = c.t.Add(week)
	is("a week after it came back", b, true)

	// A clock set back makes nobody settled.
	c.t = c.t.Add(-30 * 24 * time.Hour)
	is("with the clock a month back", a, false)
}

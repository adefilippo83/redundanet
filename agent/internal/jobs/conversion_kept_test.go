package jobs

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/localdb"
	"github.com/adefilippo83/redundanet/agent/internal/rebalance"
)

// What the last conversion run found outlives a restart: the first run
// after a start counts its snapshots again from none, and walking the
// first takes an hour on a device of a hundred thousand files. Until it
// is done the heartbeat says what the last run found, as pc-redundanet's
// would have on 10 December 2026, when every update made the hub's page
// call seven old objects still to convert for an hour.
func TestTheConversionIsKeptAcrossARestart(t *testing.T) {
	var member, device identity.Key
	member[0], device[0] = 1, 2
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	open := func() (*Runner, func()) {
		t.Helper()
		db, err := localdb.Open(dir, func() time.Time { return now })
		if err != nil {
			t.Fatal(err)
		}
		r, err := New(Config{DataDir: dir, Engine: engine.NewFake(member, device, 2, 4), DB: db, Member: member, Device: device, Now: func() time.Time { return now }})
		if err != nil {
			db.Close()
			t.Fatal(err)
		}
		return r, func() { db.Close() }
	}
	said := func(r *Runner, done, of int) {
		t.Helper()
		d, o, to, ok := r.Conversion()
		if !ok || d != done || o != of || to != "2-of-4" {
			t.Fatalf("the heartbeat says %d of %d to %q (%v), want %d of %d", d, o, to, ok, done, of)
		}
	}
	status := func(done, of int) rebalance.Status {
		return rebalance.Status{From: "2-of-3", To: "2-of-4", Snapshots: of, Done: done}
	}

	r, done := open()
	r.mu.Lock()
	r.noteConversion(status(5, 17), false, false)
	r.endConversion(status(17, 17), false)
	r.mu.Unlock()
	said(r, 17, 17)
	done()

	// The restart: the new run on its way says none yet, which does not
	// unsay the last; its end says what it found.
	r, done = open()
	defer done()
	said(r, 17, 17)
	r.mu.Lock()
	r.noteConversion(status(0, 17), false, false)
	r.mu.Unlock()
	said(r, 17, 17)
	r.mu.Lock()
	r.endConversion(status(17, 18), false)
	r.mu.Unlock()
	said(r, 17, 18)

	// A transition taken out of the manifest leaves nothing to say, and
	// nothing kept.
	r.mu.Lock()
	r.endConversion(rebalance.Status{Nothing: true}, false)
	r.mu.Unlock()
	if _, _, _, ok := r.Conversion(); ok {
		t.Fatal("the heartbeat still says a conversion")
	}
	if _, err := os.Stat(filepath.Join(dir, conversionFile)); !os.IsNotExist(err) {
		t.Fatalf("%s is still there: %v", conversionFile, err)
	}
}

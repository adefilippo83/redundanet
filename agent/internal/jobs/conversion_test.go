package jobs

import (
	"testing"

	"github.com/adefilippo83/redundanet/agent/internal/rebalance"
)

// What the heartbeat is told of the conversion, run after run.
func TestConversionForTheHeartbeat(t *testing.T) {
	r := &Runner{}
	said := func(want string, done, of int) {
		t.Helper()
		d, o, to, ok := r.Conversion()
		if of == 0 {
			if ok {
				t.Errorf("%s: the runner says %d of %d", want, d, o)
			}
			return
		}
		if !ok || d != done || o != of || to != "2-of-4" {
			t.Errorf("%s: %d of %d to %q (%v), want %d of %d", want, d, o, to, ok, done, of)
		}
	}
	status := func(done, of int) rebalance.Status {
		return rebalance.Status{From: "2-of-3", To: "2-of-4", Snapshots: of, Done: done}
	}
	said("before any run", 0, 0)
	// The first run: it says how far it is as it goes.
	r.noteConversion(rebalance.Status{Running: true}, false, false)
	said("a run that has not read its snapshots", 0, 0)
	r.noteConversion(status(1, 3), false, false)
	said("a first run on its way", 1, 3)
	// It stops on an error: it got so far.
	r.noteConversion(status(2, 3), true, true)
	said("a first run that stopped", 2, 3)
	// The next run finishes.
	r.noteConversion(status(0, 3), false, false)
	said("a second run on its way, none finished before", 0, 3)
	r.noteConversion(status(3, 3), true, false)
	said("a run that finished", 3, 3)
	// Later runs count from none again: on their way, or stopped on an
	// error, they do not unsay that everything is converted.
	r.noteConversion(rebalance.Status{Running: true}, false, false)
	r.noteConversion(status(1, 4), false, false)
	said("a later run on its way", 3, 3)
	r.noteConversion(status(1, 4), true, true)
	said("a later run that stopped", 3, 3)
	// One that finishes says what it found, more snapshots or fewer done.
	r.noteConversion(status(4, 4), true, false)
	said("a later run that finished", 4, 4)
	r.noteConversion(status(3, 4), true, false)
	said("a run that ended with a snapshot not converted", 3, 4)
	r.noteConversion(status(1, 4), false, false)
	said("the run after it, on its way", 1, 4)
	// Another change of encoding starts from what its runs find.
	r.noteConversion(status(4, 4), true, false)
	r.noteConversion(rebalance.Status{From: "2-of-4", To: "3-of-5", Snapshots: 4, Done: 1}, false, false)
	if d, o, to, ok := r.Conversion(); !ok || d != 1 || o != 4 || to != "3-of-5" {
		t.Errorf("a run to another encoding: %d of %d to %q (%v)", d, o, to, ok)
	}
	// No change of encoding declared any more: nothing to say.
	r.noteConversion(rebalance.Status{Nothing: true}, true, false)
	said("with no transition", 0, 0)
}

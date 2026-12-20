package cleanup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/object"
)

// silent is a grid whose reads fail a number of times before they pass,
// with the error the test gives: a laptop that woke up, or a server that
// says the object is not there.
type silent struct {
	*engine.Fake
	mu    sync.Mutex // a walk reads several listings at the same time
	fails int
	with  error
	reads int
}

func (s *silent) Get(ctx context.Context, rc object.ReadCap, w io.Writer, rng *engine.Range) error {
	s.mu.Lock()
	s.reads++
	fail := s.fails > 0
	if fail {
		s.fails--
	}
	s.mu.Unlock()
	if fail {
		return s.with
	}
	return s.Fake.Get(ctx, rc, w, rng)
}

// A read of the reachable set that got no answer is tried again after a
// pause, and the cleanup goes on: one read lost to a laptop's sleep was
// the whole walk lost. A read that failed for what the servers said is
// not waited for. And a run that ends for want of answers says so in its
// report, which is what brings it back sooner.
func TestAReadThatGotNoAnswerIsTriedAgain(t *testing.T) {
	was := readPauses
	readPauses = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	defer func() { readPauses = was }()
	unreachable := fmt.Errorf("%w: 0 of 2 shares on 0 of 4 servers: %w", engine.ErrNotReadable, engine.ErrUnreachable)
	ctx := context.Background()
	build := func() (*world, *silent) {
		w := newWorld(t)
		w.put([]byte("garbage"))
		top := w.tree(map[string][]byte{"a": []byte("kept")}, nil)
		if _, err := w.f.PutRoot(ctx, engine.Root{IndexCap: w.index(w.device, top)}); err != nil {
			t.Fatal(err)
		}
		return w, &silent{Fake: w.f}
	}
	run := func(w *world, g *silent) (*Report, error) {
		return Run(ctx, Config{Grid: g, Member: w.member, Now: func() time.Time { return w.now }})
	}

	// Silent three times, which is as often as a read waits: the run
	// completes, having read the index four times and the folder once.
	w, g := build()
	g.fails, g.with = len(readPauses), unreachable
	rep, err := run(w, g)
	if err != nil || rep.Error != "" || rep.Unanswered || rep.Tombstoned != 1 {
		t.Fatalf("a run whose first read was silent three times: %+v %v", rep, err)
	}
	if g.reads != len(readPauses)+2 {
		t.Fatalf("%d reads, want %d", g.reads, len(readPauses)+2)
	}
	// Silent once more than that: nothing is deleted, and the report
	// says the run ended for want of answers.
	w, g = build()
	g.fails, g.with = len(readPauses)+1, unreachable
	rep, err = run(w, g)
	if !errors.Is(err, ErrUnreadable) || !errors.Is(err, engine.ErrUnreachable) || rep == nil || !rep.Unanswered || rep.Tombstoned != 0 || w.f.Deletes != 0 {
		t.Fatalf("a run whose read stayed silent: %+v %v, %d deletes", rep, err, w.f.Deletes)
	}
	if g.reads != len(readPauses)+1 {
		t.Fatalf("%d reads of a silent object, want %d", g.reads, len(readPauses)+1)
	}
	// An object the servers say they do not hold: read once, and the run
	// did not end for want of answers.
	w, g = build()
	g.fails, g.with = 1, engine.ErrNotReadable
	rep, err = run(w, g)
	if !errors.Is(err, ErrUnreadable) || rep == nil || rep.Unanswered || g.reads != 1 || w.f.Deletes != 0 {
		t.Fatalf("a run with an object that is not there: %+v %v after %d reads", rep, err, g.reads)
	}
	// Too few servers answering the roots query is want of answers too.
	w, g = build()
	w.f.RootsAnswered = 0
	rep, err = run(w, g)
	if !errors.Is(err, ErrQuorum) || rep == nil || !rep.Unanswered {
		t.Fatalf("a run without the roots: %+v %v", rep, err)
	}
	// A read that waits ends with the run's context.
	w, g = build()
	g.fails, g.with = 1, unreachable
	readPauses = []time.Duration{time.Hour}
	cctx, cancel := context.WithCancel(ctx)
	time.AfterFunc(50*time.Millisecond, cancel)
	if _, err := Run(cctx, Config{Grid: g, Member: w.member, Now: func() time.Time { return w.now }}); !errors.Is(err, context.Canceled) {
		t.Fatalf("a run cancelled while a read waited: %v", err)
	}
}

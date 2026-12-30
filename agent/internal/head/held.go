package head

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// Held is a head that keeps the device's index and has the note from its
// keeper: what the S3 interface works through while it is on.
//
// Holding rests on one thing: this process is the only one that writes
// the device's root. The agent is, and TestOnlyTheHeadWritesARoot keeps
// every other package of it away from PutRoot.
type Held struct {
	h  *Head
	ix sync.Mutex // one change to the index at a time; taken before the writer's lock

	// The fields below are under h.mu.
	index    *snapshot.Index
	indexCap string // "" while the root names no index
	version  uint64 // the root's version, 0 for a device that has none
	found    string // the note the root carried when it was read
	note     func() (string, error)
	changed  func()
	wrote    func(ok bool)
	released bool
}

// errReleased says the head was let go of while a change waited for it.
var errReleased = errors.New("head: no longer held")

// ErrHeld says the head is held already. One part of the agent keeps the
// note, not two.
var ErrHeld = errors.New("head: already held")

func copyIndex(x *snapshot.Index) *snapshot.Index {
	c := *x
	c.Snapshots = append([]snapshot.Snapshot(nil), x.Snapshots...)
	return &c
}

func (h *Head) holder() *Held {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.held
}

// Hold reads this device's root, by the rule every reading of it goes by,
// and keeps the index from then on. Until Keep names where the note comes
// from, every root written carries the note that was found, so a keeper
// that fails to read the note lets go and has dropped nothing.
func (h *Head) Hold(ctx context.Context) (*Held, error) {
	// With the writer's lock: a change that is on its way is in the root
	// before this reads it.
	h.wr.Lock()
	defer h.wr.Unlock()
	if h.holder() != nil {
		return nil, ErrHeld
	}
	st, err := h.load(ctx)
	if err != nil {
		return nil, err
	}
	k := &Held{h: h, index: st.index, indexCap: st.indexCap, version: st.version, found: st.note}
	h.mu.Lock()
	h.held = k
	h.mu.Unlock()
	h.log.Info("the root is held", "version", st.version, "snapshots", len(st.index.Snapshots), "note_bytes", len(st.note))
	return k, nil
}

// Found is the note the root carried when it was read.
func (k *Held) Found() string { return k.found }

// Keep names the keeper of the note. note is called with the writer's
// lock held, right before a root is written, and what it returns is that
// root's note. changed is called after another part of the agent, a
// backup run or a conversion, published an index.
func (k *Held) Keep(note func() (string, error), changed func()) {
	k.h.mu.Lock()
	k.note, k.changed = note, changed
	k.h.mu.Unlock()
}

// Wrote names who is told how each root went that was written while the
// head is held: with the writer's lock still held, so before the note of
// the next root is asked for, and with whether the root reached a
// majority. The keeper of the note learns by it which of its notes the
// network holds.
func (k *Held) Wrote(fn func(ok bool)) {
	k.h.mu.Lock()
	k.wrote = fn
	k.h.mu.Unlock()
}

func (k *Held) told(ok bool) {
	k.h.mu.Lock()
	fn := k.wrote
	k.h.mu.Unlock()
	if fn != nil {
		fn(ok)
	}
}

// Release lets go: the head reads the root again for every change and
// carries the note it finds. A write that is on its way ends first.
func (k *Held) Release() {
	k.h.wr.Lock()
	defer k.h.wr.Unlock()
	k.h.mu.Lock()
	defer k.h.mu.Unlock()
	if k.released {
		return
	}
	k.released = true
	if k.h.held == k {
		k.h.held = nil
	}
	k.h.log.Info("the root is no longer held", "version", k.version)
}

// Index is a copy of the device's index as it is now.
func (k *Held) Index() *snapshot.Index {
	k.h.mu.Lock()
	defer k.h.mu.Unlock()
	return copyIndex(k.index)
}

// Settled is a copy of the index once no change to it is under way: a
// change that had begun is finished first, and the index given has it.
// What the caller noted before it asked is seen by every change that
// begins after.
func (k *Held) Settled() *snapshot.Index {
	k.ix.Lock()
	defer k.ix.Unlock()
	return k.Index()
}

func (k *Held) tell() {
	k.h.mu.Lock()
	fn := k.changed
	k.h.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// theNote is the note of the root about to be written. The writer's lock
// is held.
func (k *Held) theNote() (string, error) {
	k.h.mu.Lock()
	fn, found := k.note, k.found
	k.h.mu.Unlock()
	if fn == nil {
		return found, nil
	}
	return fn()
}

// Commit writes the root with the index as it is and the note as it is
// now: the keeper's write for a change that waits in the note. It returns
// the root's version, not zero with an error when the version was spent,
// and the length of the note.
func (k *Held) Commit(ctx context.Context) (uint64, int, error) {
	k.h.wr.Lock()
	defer k.h.wr.Unlock()
	k.h.mu.Lock()
	released, indexCap := k.released, k.indexCap
	k.h.mu.Unlock()
	if released {
		return 0, 0, errReleased
	}
	note, err := k.theNote()
	if err != nil {
		return 0, 0, err
	}
	v, err := k.h.cfg.Engine.PutRoot(ctx, engine.Root{WrittenAt: k.h.cfg.Now(), IndexCap: indexCap, Note: note})
	k.told(err == nil)
	if err != nil {
		return v, len(note), err
	}
	k.h.mu.Lock()
	k.version = v
	k.h.mu.Unlock()
	return v, len(note), nil
}

// Fold is Publish for the keeper of the note: a change to the index that
// takes changes out of the note in the same root. cut is called with the
// writer's lock held, after the index object is stored and before the
// root is written: from then on the note is what follows the changes the
// new index holds. What cut returns is called with whether the root
// reached a majority. An error from cut ends the fold with nothing
// written. The root is written even when the index stays as it was,
// since the note does not.
func (k *Held) Fold(ctx context.Context, change func(*snapshot.Index) error, cut func() (func(ok bool), error)) (uint64, error) {
	return k.publish(ctx, change, cut, true)
}

func (k *Held) publish(ctx context.Context, change func(*snapshot.Index) error, cut func() (func(ok bool), error), always bool) (uint64, error) {
	h := k.h
	// One change to the index at a time: each is made to the index the
	// one before it left.
	k.ix.Lock()
	defer k.ix.Unlock()
	h.mu.Lock()
	released, x, indexCap, version := k.released, copyIndex(k.index), k.indexCap, k.version
	h.mu.Unlock()
	if released {
		return 0, errReleased
	}
	before, err := x.Encode()
	if err != nil {
		return 0, err
	}
	if err := change(x); err != nil {
		return 0, err
	}
	after, err := x.Encode()
	if err != nil {
		return 0, err
	}
	same := bytes.Equal(before, after)
	if same && !always {
		return version, nil
	}
	// The index object is stored without the writer's lock: a change that
	// waits in the note is written meanwhile.
	if !same {
		rc, err := h.cfg.Engine.Put(ctx, bytes.NewReader(after), int64(len(after)))
		if err != nil {
			return 0, fmt.Errorf("index object: %w", err)
		}
		indexCap = rc.String()
	}
	h.wr.Lock()
	defer h.wr.Unlock()
	h.mu.Lock()
	released = k.released
	h.mu.Unlock()
	if released {
		return 0, errReleased
	}
	var done func(bool)
	if cut != nil {
		if done, err = cut(); err != nil {
			return 0, err
		}
	}
	var v uint64
	note, err := k.theNote()
	if err == nil {
		v, err = h.cfg.Engine.PutRoot(ctx, engine.Root{WrittenAt: h.cfg.Now(), IndexCap: indexCap, Note: note})
		k.told(err == nil)
	}
	if err == nil {
		h.mu.Lock()
		k.index, k.indexCap, k.version = x, indexCap, v
		h.mu.Unlock()
	}
	if done != nil {
		done(err == nil)
	}
	if err != nil {
		return v, err
	}
	h.log.Debug("root written", "version", v, "snapshots", len(x.Snapshots), "note_bytes", len(note), "held", true)
	return v, nil
}

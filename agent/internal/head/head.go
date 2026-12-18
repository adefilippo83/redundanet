// Package head is the one writer of a device's root record.
//
// The root names the device's index, the list of its snapshots, and
// carries a short note. More than one part of the agent changes the
// index: a backup run adds its snapshot, and a conversion puts a rewritten
// snapshot in the place of the one it was made from. Each used to read the
// root when it began, change its own copy of the index, and publish that
// copy when it was done, which could be hours later: whatever another had
// published in between was dropped.
//
// Here a change is a function. The head reads the root as the storage
// servers hold it at that moment, applies the function to the index the
// root names, and publishes the result, all under one lock, so no two
// changes start from the same index.
//
// The head reads a root by the rule a backup run has always read it by
// (engine.Roots.Trusted): enough servers answered, and none returned an
// older root of this device than the device confirmed. It publishes
// nothing over a root of this device that is there and does not open,
// since everything that root names would be dropped. And every root it
// writes carries the note of the root before it: the note is not the
// head's to read or to change.
//
// That is the head while nothing on the device keeps the note. The S3
// interface does: its buckets' waiting changes are the note (RFC 0003),
// and it writes the root for every group of them, too often to read it
// each time. So the interface holds the head (Hold): the root is read
// once, by the same rule, and from then on the head keeps the index and
// asks the interface for the note of every root it writes. A backup run
// and a conversion go on as before, through Publish, which then changes
// the index the head keeps. When the interface lets go (Release) the head
// reads again for every change and carries the note it finds, unread, so
// no waiting change is dropped by turning the interface off.
package head

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// Config wires a head.
type Config struct {
	Engine engine.Engine
	Member identity.Key
	Device identity.Key
	Now    func() time.Time
	Log    *slog.Logger
}

// Head writes one device's root. A process has one for its device, and
// everything in it that changes the device's index goes through it.
type Head struct {
	cfg Config
	log *slog.Logger
	wr  sync.Mutex // one writer of the root at a time
	mu  sync.Mutex // the field below
	// held is set while the interface holds the head.
	held *Held
}

// ErrUnreadable says this device's root is on the storage servers and
// does not open. Nothing is published over such a root: the snapshots it
// names would be gone from the index.
var ErrUnreadable = errors.New("head: this device's root on the storage servers does not open, and nothing is published over a root that cannot be read. An agent newer than this one may have written it: see redundanet update status")

// New makes the head of a device. It reads nothing until it is used.
func New(cfg Config) *Head {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &Head{cfg: cfg, log: cfg.Log.With("component", "head")}
}

// state is this device's root as the storage servers hold it.
type state struct {
	index    *snapshot.Index
	named    bool   // the root names an index
	indexCap string // the index's capability, "" when the root names none
	note     string // what the root carries beside the index
	version  uint64 // the root's version, 0 for a device that has none
}

// load reads this device's root and the index it names. A device with no
// root, or with a root that names no index yet, has an empty one.
func (h *Head) load(ctx context.Context) (*state, error) {
	roots, err := h.cfg.Engine.GetRoots(ctx, h.cfg.Member)
	if err != nil {
		return nil, err
	}
	// What is published is built on this reading. One taken from too few
	// servers, or from servers that return an older root than this device
	// confirmed, would be published without what came after it.
	if err := roots.Trusted(); err != nil {
		return nil, err
	}
	st := &state{index: &snapshot.Index{Version: snapshot.IndexVersion, Device: h.cfg.Device.String()}}
	for _, v := range roots.Views {
		if v.Device != h.cfg.Device {
			continue
		}
		if v.Root == nil {
			return nil, ErrUnreadable
		}
		st.note, st.version = v.Root.Note, v.Version
		if v.Root.IndexCap == "" {
			break
		}
		rc, err := object.ParseReadCap(v.Root.IndexCap)
		if err != nil {
			return nil, fmt.Errorf("index capability: %w", err)
		}
		var buf bytes.Buffer
		if err := h.cfg.Engine.Get(ctx, rc, &buf, nil); err != nil {
			return nil, fmt.Errorf("index object: %w", err)
		}
		x, err := snapshot.DecodeIndex(buf.Bytes())
		if err != nil {
			return nil, err
		}
		st.index, st.named, st.indexCap = x, true, v.Root.IndexCap
		break
	}
	return st, nil
}

// Read is this device's index as the storage servers hold it now, for a
// caller that only looks. The second result is false for a device whose
// root names no index yet: the index is then an empty one. While the head
// is held it is the index the head keeps, which is the one the servers
// hold: nothing else writes this device's root.
func (h *Head) Read(ctx context.Context) (*snapshot.Index, bool, error) {
	if k := h.holder(); k != nil {
		h.mu.Lock()
		defer h.mu.Unlock()
		return copyIndex(k.index), k.indexCap != "", nil
	}
	st, err := h.load(ctx)
	if err != nil {
		return nil, false, err
	}
	return st.index, st.named, nil
}

// Publish makes one change to this device's index and writes the root.
// The change is applied to the index as the storage servers hold it at
// that moment, not to a copy the caller read earlier, and the root that
// is written carries the note the root before it carried, or the note as
// its keeper has it at that moment while the head is held. The change may
// be called more than once.
//
// The version returned is the new root's. It is not zero with an error
// when the root was written and did not reach a majority: the version is
// spent, as engine.PutRoot says. A change that fails, and a change that
// leaves the index as it was, write nothing; the second returns the
// version of the root that stands.
func (h *Head) Publish(ctx context.Context, change func(*snapshot.Index) error) (uint64, error) {
	for {
		if k := h.holder(); k != nil {
			v, err := k.publish(ctx, change, nil, false)
			if errors.Is(err, errReleased) {
				continue
			}
			if err == nil {
				k.tell()
			}
			return v, err
		}
		v, again, err := h.publish(ctx, change)
		if again {
			continue
		}
		return v, err
	}
}

// publish is Publish while nothing holds the head: the root is read, the
// change is made and the root is written under one lock. The last result
// says the head was taken hold of meanwhile and nothing was done.
func (h *Head) publish(ctx context.Context, change func(*snapshot.Index) error) (uint64, bool, error) {
	h.wr.Lock()
	defer h.wr.Unlock()
	if h.holder() != nil {
		return 0, true, nil
	}
	st, err := h.load(ctx)
	if err != nil {
		return 0, false, err
	}
	before, err := st.index.Encode()
	if err != nil {
		return 0, false, err
	}
	if err := change(st.index); err != nil {
		return 0, false, err
	}
	after, err := st.index.Encode()
	if err != nil {
		return 0, false, err
	}
	if bytes.Equal(before, after) {
		return st.version, false, nil
	}
	rc, err := h.cfg.Engine.Put(ctx, bytes.NewReader(after), int64(len(after)))
	if err != nil {
		return 0, false, fmt.Errorf("index object: %w", err)
	}
	v, err := h.cfg.Engine.PutRoot(ctx, engine.Root{WrittenAt: h.cfg.Now(), IndexCap: rc.String(), Note: st.note})
	if err != nil {
		return v, false, err
	}
	h.log.Debug("root written", "version", v, "snapshots", len(st.index.Snapshots), "note_bytes", len(st.note))
	return v, false, nil
}

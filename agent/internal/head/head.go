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
	mu  sync.Mutex // one change at a time, from the reading to the root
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
	index   *snapshot.Index
	named   bool   // the root names an index
	note    string // what the root carries beside the index
	version uint64 // the root's version, 0 for a device that has none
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
		st.index, st.named = x, true
		break
	}
	return st, nil
}

// Read is this device's index as the storage servers hold it now, for a
// caller that only looks. The second result is false for a device whose
// root names no index yet: the index is then an empty one.
func (h *Head) Read(ctx context.Context) (*snapshot.Index, bool, error) {
	st, err := h.load(ctx)
	if err != nil {
		return nil, false, err
	}
	return st.index, st.named, nil
}

// Publish makes one change to this device's index and writes the root.
// The change is applied to the index as the storage servers hold it at
// that moment, not to a copy the caller read earlier, and the root that
// is written carries the note the root before it carried.
//
// The version returned is the new root's. It is not zero with an error
// when the root was written and did not reach a majority: the version is
// spent, as engine.PutRoot says. A change that fails, and a change that
// leaves the index as it was, write nothing; the second returns the
// version of the root that stands.
func (h *Head) Publish(ctx context.Context, change func(*snapshot.Index) error) (uint64, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	st, err := h.load(ctx)
	if err != nil {
		return 0, err
	}
	before, err := st.index.Encode()
	if err != nil {
		return 0, err
	}
	if err := change(st.index); err != nil {
		return 0, err
	}
	after, err := st.index.Encode()
	if err != nil {
		return 0, err
	}
	if bytes.Equal(before, after) {
		return st.version, nil
	}
	rc, err := h.cfg.Engine.Put(ctx, bytes.NewReader(after), int64(len(after)))
	if err != nil {
		return 0, fmt.Errorf("index object: %w", err)
	}
	v, err := h.cfg.Engine.PutRoot(ctx, engine.Root{WrittenAt: h.cfg.Now(), IndexCap: rc.String(), Note: st.note})
	if err != nil {
		return v, err
	}
	h.log.Debug("root written", "version", v, "snapshots", len(st.index.Snapshots), "note_bytes", len(st.note))
	return v, nil
}

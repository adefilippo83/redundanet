// Package rebalance is the owner's side of a k-of-n change, RFC 0001's
// "Rebalance": each device converts what its own root references. For
// every snapshot in the device's index it walks the directory tree, reads
// each object still under the old encoding, stores it again under the
// manifest's encoding, which makes a new object with its own key and
// storage index, rewrites the directory objects up to the top, updates
// the local database before anything is published, and publishes the
// root after each snapshot. The old objects become unreferenced and the
// cleanup job retires them.
//
// A run that stops resumes where it left off. A snapshot it finished is
// published and costs only lookups the next time. Inside the snapshot it
// stopped in, an object it stored already is found by its content under
// the new encoding, in the local database or on the servers, and is not
// read again; the directories of that snapshot are read again, and they
// are small. A read that fails is tried again after a pause before the
// run gives up: a laptop that slept loses every connection at once and
// has them back within a minute.
package rebalance

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/head"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/localdb"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// Grid is what the job needs of the engine: reads, writes under the
// current encoding, roots, and the encoding of an object the local
// database does not know.
type Grid interface {
	engine.Engine
	Describe(ctx context.Context, rc object.ReadCap) (*object.Descriptor, error)
}

// Config wires one run.
type Config struct {
	Grid     Grid
	DB       *localdb.DB
	Member   identity.Key
	Device   identity.Key
	Manifest func() *manifest.Manifest
	SpoolDir string
	Progress func(Status)
	Now      func() time.Time
	Log      *slog.Logger
	// Head writes this device's root. The agent has one for everything
	// that changes the device's index; a run given none makes its own.
	Head *head.Head
}

// Status is what the local page shows about the conversion.
type Status struct {
	Running   bool      `json:"running"`
	From      string    `json:"from,omitempty"` // "2-of-4"
	To        string    `json:"to,omitempty"`
	Snapshot  string    `json:"snapshot,omitempty"` // the snapshot being converted
	Snapshots int       `json:"snapshots"`          // in the index
	Done      int       `json:"snapshots_done"`     // converted this run or before
	Objects   int       `json:"objects"`            // objects re-encoded this run
	Found     int       `json:"objects_found"`      // objects an earlier run had stored already
	Bytes     int64     `json:"bytes"`              // plaintext bytes re-encoded this run
	At        time.Time `json:"at,omitempty"`       // when the run ended
	Err       string    `json:"error,omitempty"`    //
	Nothing   bool      `json:"nothing_to_do"`      // no transition in the manifest, or no index
}

// Run converts this device's snapshots to the manifest's encoding.
func Run(ctx context.Context, cfg Config) (*Status, error) {
	if cfg.Grid == nil || cfg.DB == nil || cfg.Manifest == nil || cfg.Member.IsZero() || cfg.Device.IsZero() {
		return nil, errors.New("rebalance: grid, db, manifest, member and device are required")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	lg := cfg.Log.With("component", "rebalance")
	st := &Status{Running: true}
	report := func() {
		if cfg.Progress != nil {
			cfg.Progress(*st)
		}
	}
	finish := func(err error) (*Status, error) {
		st.Running, st.At = false, cfg.Now()
		if err != nil {
			st.Err = err.Error()
		}
		report()
		return st, err
	}
	m := cfg.Manifest()
	if m == nil || m.Network.EncodingTransition == nil {
		st.Nothing = true
		return finish(nil)
	}
	t := m.Network.EncodingTransition
	target := object.DefaultParams(m.Network.Encoding.K, m.Network.Encoding.N)
	st.From, st.To = fmt.Sprintf("%d-of-%d", t.From.K, t.From.N), fmt.Sprintf("%d-of-%d", t.To.K, t.To.N)
	report()

	if cfg.Head == nil {
		cfg.Head = head.New(head.Config{Engine: cfg.Grid, Member: cfg.Member, Device: cfg.Device, Now: cfg.Now, Log: cfg.Log})
	}
	// This device's index as it is now, through its root. The run walks
	// this list; each snapshot it rewrites goes into the index as it is
	// when that one is done.
	x, named, err := cfg.Head.Read(ctx)
	if err != nil {
		return finish(err)
	}
	if !named {
		st.Nothing = true
		return finish(nil)
	}
	r := &run{cfg: cfg, lg: lg, st: st, target: target, params: map[string]object.Params{}, replaced: map[string]string{}, dirs: map[string]string{}, report: report}
	st.Snapshots = len(x.Snapshots)
	for i := range x.Snapshots {
		snap := &x.Snapshots[i]
		st.Snapshot = snap.ID
		report()
		before := st.Objects
		newTop, changed, err := r.convertDir(ctx, snap.Top)
		if err != nil {
			return finish(fmt.Errorf("snapshot %s: %w", snap.ID, err))
		}
		st.Done++
		if !changed {
			continue
		}
		id, oldTop := snap.ID, snap.Top
		snap.Top = newTop
		// The local database first, then the index and the root: a run
		// that stops between the two leaves a consistent cache either way.
		// The map of replacements is kept for the whole run: snapshots
		// share their unchanged objects, and each is converted once.
		if err := cfg.DB.RewriteCaps(r.replaced); err != nil {
			return finish(err)
		}
		// The rewritten snapshot takes the place of the one it was made
		// from in the index as it is now, which a backup run may have
		// added to since this run read it. One that is no longer there
		// (retention let it go meanwhile) is left out.
		if _, err := cfg.Head.Publish(context.WithoutCancel(ctx), func(cur *snapshot.Index) error {
			for i := range cur.Snapshots {
				if s := &cur.Snapshots[i]; s.ID == id && s.Top == oldTop {
					s.Top = newTop
				}
			}
			return nil
		}); err != nil {
			return finish(fmt.Errorf("root: %w", err))
		}
		lg.Info("snapshot converted", "snapshot", snap.ID, "objects", st.Objects-before, "found", st.Found, "bytes", st.Bytes)
	}
	st.Snapshot = ""
	return finish(nil)
}

type run struct {
	cfg      Config
	lg       *slog.Logger
	st       *Status
	target   object.Params
	params   map[string]object.Params // the encoding of each capability seen
	replaced map[string]string        // old capability -> new, for the scan rows
	dirs     map[string]string        // directory capability -> its converted form, once walked
	report   func()
}

// readPauses is how long a read that failed waits before each further
// try. Most failures here are a laptop that slept or changed network: the
// connections to the servers come back within a minute. An object that is
// really out of reach costs the sum of them once per run.
var readPauses = []time.Duration{30 * time.Second, 2 * time.Minute, 5 * time.Minute}

// read reads an object into what fresh returns, which is called before
// every try so that a try never appends to what a failed one left.
func (r *run) read(ctx context.Context, rc object.ReadCap, fresh func() (io.Writer, error)) error {
	for try := 0; ; try++ {
		w, err := fresh()
		if err != nil {
			return err
		}
		err = r.cfg.Grid.Get(ctx, rc, w, nil)
		if err == nil || ctx.Err() != nil || try >= len(readPauses) {
			return err
		}
		r.lg.Info("read failed; trying again", "after", readPauses[try].String(), "err", err)
		t := time.NewTimer(readPauses[try])
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
	}
}

// readAll is read for an object that fits in memory.
func (r *run) readAll(ctx context.Context, rc object.ReadCap) ([]byte, error) {
	var buf bytes.Buffer
	err := r.read(ctx, rc, func() (io.Writer, error) {
		buf.Reset()
		return &buf, nil
	})
	return buf.Bytes(), err
}

// stored is the capability of an object's content under the new encoding
// when an earlier run stored it and stopped before its snapshot was
// published. The content is known by the hash the local database keeps
// for the old capability; whether it is stored is the engine's word (the
// local database while its word is recent, the servers otherwise, which
// also keeps the cleanup from retiring it).
func (r *run) stored(ctx context.Context, capStr string, size int64) (string, bool) {
	o, err := r.cfg.DB.LookupByCap(capStr)
	if err != nil || o == nil {
		return "", false
	}
	rc, ok, err := r.cfg.Grid.Has(ctx, o.PlaintextHash, size)
	if err != nil || !ok {
		return "", false
	}
	return rc.String(), true
}

// encodingOf is the encoding an object was written under: the local
// database's word, or a holder's descriptor.
func (r *run) encodingOf(ctx context.Context, capStr string) (object.Params, error) {
	if p, ok := r.params[capStr]; ok {
		return p, nil
	}
	if o, err := r.cfg.DB.LookupByCap(capStr); err == nil && o != nil {
		r.params[capStr] = o.Params
		return o.Params, nil
	}
	rc, err := object.ParseReadCap(capStr)
	if err != nil {
		return object.Params{}, err
	}
	d, err := r.cfg.Grid.Describe(ctx, rc)
	if err != nil {
		return object.Params{}, err
	}
	p := d.Params()
	r.params[capStr] = p
	return p, nil
}

func (r *run) current(p object.Params) bool {
	return p.K == r.target.K && p.N == r.target.N && p.SegmentSize == r.target.SegmentSize
}

// convertDir converts everything below a directory, then the directory
// itself when a child changed or it sits under the old encoding, and
// returns the directory's capability afterwards.
func (r *run) convertDir(ctx context.Context, capStr string) (string, bool, error) {
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	if done, ok := r.dirs[capStr]; ok {
		return done, done != capStr, nil
	}
	rc, err := object.ParseReadCap(capStr)
	if err != nil {
		return "", false, err
	}
	db, err := r.readAll(ctx, rc)
	if err != nil {
		return "", false, fmt.Errorf("directory: %w", err)
	}
	d, err := snapshot.DecodeDirectory(db)
	if err != nil {
		return "", false, err
	}
	changed := false
	for i := range d.Entries {
		en := &d.Entries[i]
		switch en.Kind {
		case snapshot.KindDir, snapshot.KindPage:
			// A page of a folder kept in pages is a listing, converted as
			// a folder's is: the listing of pages then names the new one.
			newCap, c, err := r.convertDir(ctx, en.Cap)
			if err != nil {
				return "", false, err
			}
			if c {
				en.Cap, changed = newCap, true
			}
		case snapshot.KindFile:
			if en.Cap != "" {
				newCap, c, err := r.convertObject(ctx, en.Cap)
				if err != nil {
					return "", false, err
				}
				if c {
					en.Cap, changed = newCap, true
				}
			}
			for j, ch := range en.Chunks {
				newCap, c, err := r.convertObject(ctx, ch)
				if err != nil {
					return "", false, err
				}
				if c {
					en.Chunks[j], changed = newCap, true
				}
			}
		}
	}
	p, err := r.encodingOf(ctx, capStr)
	if err != nil {
		return "", false, err
	}
	if !changed && r.current(p) {
		r.dirs[capStr] = capStr
		return capStr, false, nil
	}
	b, err := d.Encode()
	if err != nil {
		return "", false, err
	}
	newRC, err := r.cfg.Grid.Put(ctx, bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return "", false, fmt.Errorf("directory: %w", err)
	}
	r.params[newRC.String()] = r.target
	r.dirs[capStr] = newRC.String()
	r.st.Objects++
	r.st.Bytes += int64(len(b))
	r.report()
	return newRC.String(), true, nil
}

// convertObject re-encodes one object unless it is current already.
func (r *run) convertObject(ctx context.Context, capStr string) (string, bool, error) {
	p, err := r.encodingOf(ctx, capStr)
	if err != nil {
		return "", false, err
	}
	if r.current(p) {
		return capStr, false, nil
	}
	if n, ok := r.replaced[capStr]; ok {
		return n, true, nil
	}
	rc, err := object.ParseReadCap(capStr)
	if err != nil {
		return "", false, err
	}
	if n, ok := r.stored(ctx, capStr, int64(rc.Size)); ok {
		r.params[n] = r.target
		r.replaced[capStr] = n
		r.st.Found++
		r.report()
		return n, true, nil
	}
	spool, err := os.CreateTemp(r.cfg.SpoolDir, "rn3-convert-*")
	if err != nil {
		return "", false, err
	}
	defer os.Remove(spool.Name())
	defer spool.Close()
	err = r.read(ctx, rc, func() (io.Writer, error) {
		if err := spool.Truncate(0); err != nil {
			return nil, err
		}
		_, err := spool.Seek(0, 0)
		return spool, err
	})
	if err != nil {
		return "", false, fmt.Errorf("object: %w", err)
	}
	if _, err := spool.Seek(0, 0); err != nil {
		return "", false, err
	}
	newRC, err := r.cfg.Grid.Put(ctx, spool, int64(rc.Size))
	if err != nil {
		return "", false, fmt.Errorf("object: %w", err)
	}
	r.params[newRC.String()] = r.target
	r.replaced[capStr] = newRC.String()
	r.st.Objects++
	r.st.Bytes += int64(rc.Size)
	r.report()
	return newRC.String(), true, nil
}

var _ Grid = (*engine.Native)(nil)

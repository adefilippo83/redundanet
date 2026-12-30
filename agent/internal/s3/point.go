package s3

import (
	"bytes"
	"context"
	"net/http"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
	"github.com/adefilippo83/redundanet/agent/internal/tail"
)

// A bucket is a pointer to a tree that never changes, so three things
// that look like copies are one change of a pointer and move no object:
//
//   - a copy of a bucket as it is or as it was at an earlier state, under
//     another name, which a client reads through S3 like any bucket;
//   - a bucket set back to an earlier state. What it was just before is
//     kept for its history days;
//   - a bucket of another device of the member taken over by this one,
//     with the changes that device's root still carried in its note. That
//     is how a bucket goes on after its device is lost. It is folded
//     before it is answered: from then on this device's index names it.
//
// The objects are shared between the trees that name them, and the
// cleanup keeps an object while any tree does.

// PointFrom names the tree a bucket is pointed at.
type PointFrom struct {
	// Device is the device whose bucket it is; the zero key is this one.
	Device identity.Key
	Bucket string
	// At is the id of a snapshot of the bucket, which is what an earlier
	// state of it is called; "" is the bucket as it is now.
	At string
	// Replace lets the bucket exist: it is set back, not made.
	Replace bool
}

// stateOf finds a state of a bucket in an index: a snapshot of the
// bucket, one of those kept when the bucket was set back, or what it held
// before a removal; with no id, the bucket's newest.
func stateOf(x *snapshot.Index, bucket, at string) *snapshot.Snapshot {
	var snap *snapshot.Snapshot
	for i := range x.Snapshots {
		s := &x.Snapshots[i]
		switch {
		case s.Set == setOf(bucket) && (at == "" || s.ID == at):
			snap = s
		case (s.Set == keptSetOf(bucket) || s.Set == beforeSetOf(bucket)) && at != "" && s.ID == at:
			snap = s
		}
	}
	return snap
}

var errBusy = &apiError{http.StatusServiceUnavailable, "SlowDown", "the bucket changed while its state was looked for; it is tried again"}

// pinState gives the index with a state of one of this device's buckets
// pinned in it, when the bucket has it. release unpins.
func (g *Gateway) pinState(bucket, at string) (*snapshot.Index, func(), error) {
	pinned := at
	if pinned != "" {
		g.pin(pinned)
	}
	release := func() {
		if pinned != "" {
			g.unpin(pinned)
		}
	}
	for try := 0; try < 4; try++ {
		// The pin was set before the index is asked for, and the index
		// given is of no change still under way: a fold that began
		// before the pin is in it, and one that begins after sees the pin.
		x, err := g.settled()
		if err != nil {
			release()
			return nil, nil, err
		}
		snap := stateOf(x, bucket, at)
		if snap == nil || snap.ID == pinned {
			return x, release, nil
		}
		// The bucket as it is now: its newest state is pinned, and looked
		// at again.
		release()
		pinned = snap.ID
		g.pin(pinned)
	}
	release()
	return nil, nil, errBusy
}

// rootIndex is the index a root names: an empty one for a root that
// names none yet.
func rootIndex(ctx context.Context, eng engine.Engine, indexCap string) (*snapshot.Index, error) {
	x := &snapshot.Index{Version: snapshot.IndexVersion}
	if indexCap == "" {
		return x, nil
	}
	rc, err := object.ParseReadCap(indexCap)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := eng.Get(ctx, rc, &buf, nil); err != nil {
		return nil, err
	}
	return snapshot.DecodeIndex(buf.Bytes())
}

// basis is the changes that make a bucket of this device, name, hold
// what a bucket holds in an index and in the changes that waited beside
// it: the one that points the bucket at the tree, or makes it, and the
// changes after that. base is nil when there is no such bucket there.
func (g *Gateway) basis(ctx context.Context, x *snapshot.Index, waiting []record, bucket, name, at string, flags uint64) (base *record, after []record, ae *apiError) {
	snap := stateOf(x, bucket, at)
	// The bucket to begin from, and the changes after it.
	if snap != nil && len(snap.Folders) > 0 {
		top, err := g.listing(ctx, snap.Top, false)
		if err != nil {
			return nil, nil, asAPI(err)
		}
		e := top.Find(bucket)
		if e == nil || e.Kind != snapshot.KindDir || e.Cap == "" {
			return nil, nil, &apiError{http.StatusNotFound, "NoSuchBucket", "the snapshot does not list the bucket"}
		}
		ce := *e
		base = &record{Op: opPoint, Bucket: name, Entry: &ce, Flags: flags}
	}
	for i := range waiting {
		rec := waiting[i]
		if rec.Bucket != bucket {
			continue
		}
		switch rec.Op {
		case opMake:
			if base == nil {
				base, after = &record{Op: opMake, Bucket: name}, nil
			}
		case opPoint:
			base, after = &record{Op: opPoint, Bucket: name, Entry: rec.Entry, Flags: flags}, nil
		case opRemove, opGiven:
			base, after = nil, nil
		case opPut, opDelete:
			// An object of an upload in parts is the object; the upload
			// itself, were it still open, is not taken over.
			after = append(after, record{Op: rec.Op, Bucket: name, Key: rec.Key, Entry: rec.Entry, Flags: rec.Flags & flagWrapped})
		}
	}
	return base, after, nil
}

// Point makes the bucket name the tree that from names.
func (g *Gateway) Point(ctx context.Context, name string, from PointFrom) *apiError {
	if !bucketName.MatchString(name) || !bucketName.MatchString(from.Bucket) {
		return &apiError{http.StatusBadRequest, "InvalidBucketName", "a bucket's name is 3 to 63 lower-case letters, digits, dots and hyphens"}
	}
	if err := g.ready(ctx); err != nil {
		return asAPI(err)
	}
	if g.awaited(name) {
		return errAwaited
	}
	own := from.Device.IsZero() || from.Device == g.cfg.Device
	var x *snapshot.Index
	var waiting []record
	if own {
		if from.At == "" {
			// As it is now: what waits goes into a snapshot first.
			if err := g.Fold(ctx); err != nil {
				return asAPI(err)
			}
		}
		// The state is pinned until the change that names its tree is in
		// a root: a fold between here and there, such as the one that
		// keeps what a set-back replaces, leaves it in the index.
		var release func()
		var err error
		if x, release, err = g.pinState(from.Bucket, from.At); err != nil {
			return asAPI(err)
		}
		defer release()
	} else {
		roots, err := g.cfg.Engine.GetRoots(ctx, g.cfg.Member)
		if err != nil {
			return asAPI(err)
		}
		if err := roots.Trusted(); err != nil {
			return asAPI(err)
		}
		found := false
		for _, v := range roots.Views {
			if v.Device != from.Device {
				continue
			}
			if v.Root == nil {
				return &apiError{http.StatusConflict, "InvalidRequest", "that device's root does not open with the member's key"}
			}
			found = true
			if x, err = rootIndex(ctx, g.cfg.Engine, v.Root.IndexCap); err != nil {
				return asAPI(err)
			}
			if from.At == "" {
				// What that device was told OK for and had not folded.
				if waiting, err = tail.Decode(v.Root.Note); err != nil {
					return &apiError{http.StatusConflict, "InvalidRequest", "the changes that device's root carries are not in a form this version reads: " + err.Error()}
				}
			}
		}
		if !found {
			return &apiError{http.StatusNotFound, "NoSuchBucket", "the member has no root of that device"}
		}
	}
	var flags uint64
	if from.Replace {
		flags = flagReplace
	}
	base, after, ae := g.basis(ctx, x, waiting, from.Bucket, name, from.At, flags)
	if ae != nil {
		return ae
	}
	if base == nil {
		if from.At != "" {
			return &apiError{http.StatusNotFound, "NoSuchVersion", "the bucket has no such snapshot, or it is the one that says the bucket was deleted"}
		}
		return errNoSuchBucket
	}
	if base.Op == opMake && g.bucket(name) != nil {
		return &apiError{http.StatusConflict, "BucketAlreadyOwnedByYou", "the bucket exists"}
	}
	if e := g.commitAll(ctx, append([]record{*base}, after...)); e != nil {
		return e
	}
	if !own {
		// Until now only the other device's root named the tree.
		if err := g.Fold(ctx); err != nil {
			return asAPI(err)
		}
	} else if from.Replace {
		// A set-back is folded before it is answered too, so the history
		// shows at once what the bucket is and what it was. The set-back
		// is made either way: a fold that fails here is made later.
		_ = g.Fold(ctx)
	}
	g.log.Info("a bucket was pointed at a tree", "taken_over", !own, "set_back", from.Replace, "earlier_state", from.At != "", "changes_after", len(after))
	return nil
}

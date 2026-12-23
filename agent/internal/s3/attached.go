package s3

import (
	"context"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// The side of a device attached to a bucket that another device of the
// member keeps (RFC 0004). The gateway holds nothing of such a bucket: no
// tree, no tail, no listing. It stores the bytes its programs send, as it
// does for a bucket of its own, and asks the keeping device for the rest
// through the bucket's Keeper.

// AttachedBucket is a bucket this device is attached to, as the listing
// of the buckets shows it.
type AttachedBucket struct {
	Name  string
	Since time.Time
}

// bucketFor is the bucket a request names: one of this device's own, or
// one it is attached to. A device attaches to no bucket whose name one
// of its own has and makes none with the name of one it is attached to,
// so a name is one or the other; were it ever both, the device's own is
// the one answered, which its root carries.
func (g *Gateway) bucketFor(name string) *bucket {
	if b := g.bucket(name); b != nil {
		return b
	}
	if g.cfg.Attached != nil {
		if k := g.cfg.Attached(name); k != nil {
			return &bucket{name: name, keeper: k}
		}
	}
	return nil
}

// attached says whether this device is attached to a bucket of the name.
func (g *Gateway) attached(name string) bool {
	return g.cfg.Attached != nil && g.cfg.Attached(name) != nil
}

// awaited says the agent was started to attach to a bucket of the name
// and has not yet: the device has none of the name and makes none.
func (g *Gateway) awaited(name string) bool {
	return g.cfg.Awaited != nil && g.cfg.Awaited(name) && g.bucket(name) == nil
}

// isLoaded says the buckets were read, without reading them.
func (g *Gateway) isLoaded() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.loaded && !g.closed
}

// commitIn is commit for changes in a bucket. Those of a bucket another
// device keeps are asked of that device, after an entry too long for a
// tail was put in a listing of its own here, by the device that holds
// the bytes. The answer is the keeping device's: OK once the network
// holds the changes.
func (g *Gateway) commitIn(ctx context.Context, b *bucket, recs ...record) *apiError {
	if b == nil || b.keeper == nil {
		return g.commitAll(ctx, recs)
	}
	for i := range recs {
		if e := recs[i].Entry; e != nil && e.Name != nil {
			// An entry copied from a listing carries the name it had
			// there. The keeping device names it by the change's key.
			c := *e
			c.Name, c.UTF8 = nil, false
			recs[i].Entry = &c
		}
		if err := g.shorten(ctx, &recs[i]); err != nil {
			return asAPI(err)
		}
	}
	return b.keeper.Change(ctx, b.name, recs)
}

// objectIn is the entry of a key in a bucket, nil when there is none.
func (g *Gateway) objectIn(ctx context.Context, b *bucket, key string) (*snapshot.Entry, *apiError) {
	if b.keeper == nil {
		return g.object(ctx, b, key)
	}
	e, in, ae := b.keeper.Entry(ctx, b.name, key)
	if ae != nil || in == "" {
		return e, ae
	}
	// Too long for a message: the keeping device named a listing of the
	// one entry.
	e, err := g.unwrapped(ctx, &record{Flags: flagWrapped, Entry: &snapshot.Entry{Kind: snapshot.KindDir, Cap: in}})
	if err != nil {
		return nil, asAPI(err)
	}
	return e, nil
}

// uploadIn is an upload in parts of a bucket, nil when there is none,
// with as much of its parts as with says. For a bucket of this device it
// is the upload itself, which the committer changes: its parts are read
// under the gateway's lock.
func (g *Gateway) uploadIn(ctx context.Context, b *bucket, id, key string, with int) (*multipart, *apiError) {
	if b.keeper == nil {
		return g.upload(id, b.name, key), nil
	}
	if !isUploadID(id) {
		return nil, nil
	}
	return b.keeper.Upload(ctx, b.name, key, id, with)
}

// listIn is a page of a bucket's listing.
func (g *Gateway) listIn(ctx context.Context, b *bucket, prefix, after string, slash bool, max int) ([]listed, bool, *apiError) {
	if b.keeper != nil {
		return b.keeper.List(ctx, b.name, prefix, after, slash, max)
	}
	items, more, err := g.list(ctx, b, prefix, after, slash, max)
	if err != nil {
		return nil, false, asAPI(err)
	}
	return items, more, nil
}

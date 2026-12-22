package s3

import (
	"context"
	"fmt"
	"strings"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
	"github.com/adefilippo83/redundanet/agent/internal/tail"
)

// The tail is what the buckets changed by since their last snapshot. It
// travels in the note of the device's root record, so a change is on the
// network with one write of the root instead of a rewrite of every folder
// listing above it. Its form is internal/tail's, which every device of
// the member reads; what the changes mean is here.
//
// A root is sent whole to every storage server at each write, and each
// server keeps the last versions of it. So the tail is kept short: at the
// soft limit a fold begins in the background, which writes the listings
// and takes what it wrote out of the tail, and the tail is never longer
// than the hard one.

// record is one change, in the tail's form.
type record = tail.Record

// The changes. They are part of what a root carries: a word is not
// renamed and its meaning does not change.
const (
	opPut    = "put" // a key has this content
	opDelete = "del" // a key is gone
	opMake   = "mkb" // a bucket was made
	opRemove = "rmb" // an empty bucket was deleted
	// opPoint makes a bucket the tree its entry names: a copy of a bucket
	// as a snapshot holds it, a bucket set back to an earlier state, a
	// bucket of another device of the member taken over. No object moves.
	opPoint = "ptr"
	// An upload in parts: begun, a part stored, given up. The put that
	// completes one names it.
	opUpload = "mpu"
	opPart   = "prt"
	opAbort  = "abt"
)

// The flags of a change.
const (
	// flagReplace, on a ptr: the bucket may exist. It is set back, not
	// made.
	flagReplace uint64 = 1 << iota
	// flagWrapped, on a put and a prt: the entry is too long for the tail
	// and is in a listing of its own, which the record names as a folder.
	flagWrapped
)

const (
	// softTail is how long the note gets before a fold begins in the
	// background, and hardTail what it never passes: a write that would
	// pass it waits for the fold.
	softTail = 16 << 10
	hardTail = 32 << 10
	// wrapOver is how long an entry gets, encoded, before it is wrapped.
	// An object of some tens of megabytes names so many chunks that its
	// entry alone would fill the tail.
	wrapOver = 1 << 10
)

// meta is what S3 keeps of an object besides its bytes: the entry's own
// field for it.
type meta = snapshot.ObjectMeta

func metaOf(e *snapshot.Entry) meta {
	var m meta
	if e.Object != nil {
		m = *e.Object
	}
	if m.Modified == 0 {
		m.Modified = e.Mtime
	}
	if m.ETag == "" {
		// An object nobody gave an ETag: one from what names its bytes.
		m.ETag = hexSHA256([]byte(e.Cap + strings.Join(e.Chunks, "") + string(e.Inline)))[:32] + "-0"
	}
	return m
}

// recordSize is how many bytes a record adds to a tail before it is
// compressed.
func recordSize(rec *record) int {
	b, err := identity.Marshal(rec)
	if err != nil {
		return hardTail // it will not encode in a tail either, and is refused there
	}
	return len(b)
}

// noteBound is at least as long as the note of changes that take raw
// bytes together, without compressing them: what deflate adds to bytes it
// cannot shorten, and base64 to that.
func noteBound(raw int) int {
	return len(tail.Prefix) + (raw+64)*4/3 + 4
}

// shorten wraps a record's entry when it is too long for the tail: the
// entry goes into a listing of its own, stored like any listing, and the
// record names that listing as a folder. Every device counts what a
// folder in a tail names, so the object's chunks are referenced through
// it. The fold writes the entry itself into its folder's listing.
func (g *Gateway) shorten(ctx context.Context, rec *record) error {
	e := rec.Entry
	if e == nil || e.Kind != snapshot.KindFile || (rec.Op != opPut && rec.Op != opPart) {
		return nil
	}
	b, err := identity.Marshal(e)
	if err != nil {
		return err
	}
	if len(b) <= wrapOver {
		return nil
	}
	one := *e
	one.Name, one.UTF8 = snapshot.MakeName(wrappedName)
	capStr, err := g.putListing(ctx, []snapshot.Entry{one})
	if err != nil {
		return err
	}
	w := snapshot.Entry{Kind: snapshot.KindDir, Cap: capStr}
	w.Name, w.UTF8 = snapshot.MakeName(wrappedName)
	rec.Entry, rec.Flags = &w, rec.Flags|flagWrapped
	return nil
}

// unwrapped is a record's entry as the object's: the one a wrapped record
// names through its listing.
func (g *Gateway) unwrapped(ctx context.Context, rec *record) (*snapshot.Entry, error) {
	if rec.Flags&flagWrapped == 0 {
		return rec.Entry, nil
	}
	if rec.Entry == nil || rec.Entry.Kind != snapshot.KindDir || rec.Entry.Cap == "" {
		return nil, fmt.Errorf("s3: a wrapped change without its listing")
	}
	d, err := g.listing(ctx, rec.Entry.Cap, false)
	if err != nil {
		return nil, err
	}
	if len(d.Entries) != 1 || d.Entries[0].Kind != snapshot.KindFile {
		return nil, fmt.Errorf("s3: a wrapped change whose listing is not of one object")
	}
	e := d.Entries[0]
	e.Name, e.UTF8 = nil, false
	return &e, nil
}

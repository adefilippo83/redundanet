package s3

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/seat"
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
	// flagGiven, on a kps: the device kept the bucket at the number and
	// gave it up.
	flagGiven
	// On a lnd: the one it names reads the bucket and changes nothing in
	// it; it is every device of the member; it is an issuer of seats.
	flagReadOnly
	flagEvery
	flagIssuer
	// flagWaits, on a lnd of a device or of every device: the one it
	// names is counted and takes nothing (RFC 0007, "Whose word about a
	// bucket counts"). A bucket is being shared with it, or was taken
	// back from it and it is not read yet that it claims nothing.
	flagWaits
	// flagCircle, on a lnd that names nobody, beside the kps of the
	// bucket: the bucket is held to its circle, which is in force when
	// Part is 1 and is not yet when it is 0 (mark). An agent from before
	// the rule does not read a lnd with a flag it does not know, and a
	// device that does not read a lending takes no bucket: so it takes
	// none from a root that carries this. On a clm: the claim is of a
	// device that knows the rule, and where the rule is in force no
	// other claim counts (counted, in switch.go).
	flagCircle
)

// mark is the record that says a bucket is held to its circle: in force
// or, until a reading after it showed nobody ahead, not yet.
func mark(bucket string, inForce bool) record {
	rec := record{Op: opLent, Bucket: bucket, Flags: flagCircle}
	if inForce {
		rec.Part = 1
	}
	return rec
}

// isMark says a record is that one, and no lending. It has the one
// form: a record with the flag that says more is no mark, and is a
// lending this version does not read (adopt).
func isMark(rec *record) bool {
	return rec.Op == opLent && rec.Flags == flagCircle && rec.Key == "" && rec.Entry == nil && (rec.Part == 0 || rec.Part == 1)
}

// What stands in the tail (RFC 0007, "The switch"): who keeps a bucket
// that has a number, who claims it, who stands by for it and with which
// wait the device that keeps it did, and with whom it is shared and
// lent. No fold takes these out: they are not changes
// of a bucket's keys, they say whose the bucket is, and every root the
// device writes carries them as they are at that moment. A device whose
// buckets have no number carries none, and its tail is byte for byte
// what it was.
//
// They are records of the tail's one form. An agent from before reads
// such a tail of another device as it reads any: they name nothing on
// the network, so a cleanup counts nothing for them, and a bucket taken
// over by a person (`s3 copy --device`) passes them over.
const (
	// opKeeps: this device keeps the bucket at the number in Part, or
	// with flagGiven last kept it at that number and gave it up.
	opKeeps = "kps"
	// opClaims: this device claims the bucket at the number in Part,
	// and has not made the claim good.
	opClaims = "clm"
	// opStands: this device stands by for the bucket, and takes it
	// after Part seconds without an answer of the device that keeps it.
	opStands = "sby"
	// opLent: the bucket is shared with the device, or lent to the
	// issuer, that Key names, or with flagEvery shared with every device
	// of the member. For an issuer the entry carries the lending
	// (lentForm).
	opLent = "lnd"
	// opWaited: this device keeps the bucket, and stood by for it with
	// Part seconds when it took it. The device it took the bucket from
	// stands by for it with the same, once it has let the bucket go.
	opWaited = "wtd"
	// opGiven is a change, the one a switch makes on the device that
	// kept the bucket: the bucket is another device's now, and leaves
	// this one as a deleted bucket does, whatever it holds.
	opGiven = "gvn"
)

// stands says a record is one that stands in the tail.
func stands(op string) bool {
	switch op {
	case opKeeps, opClaims, opStands, opLent, opWaited:
		return true
	}
	return false
}

// split takes the records that stand out of a tail as it was read.
func split(recs []record) (standing, changes []record) {
	for i := range recs {
		if stands(recs[i].Op) {
			standing = append(standing, recs[i])
		} else {
			changes = append(changes, recs[i])
		}
	}
	return standing, changes
}

// lentForm is what a lnd carries of a lending to an issuer, in the
// entry's own bytes: what the book of seats of a device that takes the
// bucket needs to answer the issuer's seats as the device before it
// did. It has a version and is decoded strictly: a new field is a new
// version, and a device that does not read a lending does not take the
// bucket.
type lentForm struct {
	V      int    `cbor:"v"`
	Name   string `cbor:"n"`
	Serial uint64 `cbor:"s"`
	Hours  int    `cbor:"h"`
	Made   int64  `cbor:"m"`           // the appointment's, unix seconds
	Lent   int64  `cbor:"l"`           // when it was lent, unix seconds
	Ends   int64  `cbor:"e,omitempty"` // when the appointment ends, unix seconds; 0 never
}

const lentVersion = 1

// Carried is a lending to an issuer as a root carries it for the device
// that takes the bucket (Seats.Issued, Seats.Adopt).
type Carried = seat.Carried

// lentRecord is the record of a lending to an issuer.
func lentRecord(bucket string, c Carried) (record, error) {
	f := lentForm{V: lentVersion, Name: c.Name, Serial: c.Serial, Hours: c.Hours, Made: c.Made.Unix(), Lent: c.Lent.Unix()}
	if !c.Ends.IsZero() {
		f.Ends = c.Ends.Unix()
	}
	b, err := identity.Marshal(&f)
	if err != nil {
		return record{}, err
	}
	flags := flagIssuer
	if c.ReadOnly {
		flags |= flagReadOnly
	}
	return record{Op: opLent, Bucket: bucket, Key: c.Issuer.String(), Flags: flags, Entry: &snapshot.Entry{Kind: snapshot.KindFile, Inline: b}}, nil
}

// carriedOf reads the record of a lending to an issuer.
func carriedOf(rec *record) (Carried, error) {
	var c Carried
	k, err := identity.ParseKey(rec.Key)
	if err != nil || k.IsZero() || rec.Flags&flagIssuer == 0 || rec.Entry == nil {
		return c, errors.New("a lending that names no issuer")
	}
	var f lentForm
	if err := identity.Unmarshal(rec.Entry.Inline, &f); err != nil || f.V != lentVersion {
		return c, errors.New("a lending in a form this version does not read")
	}
	c = Carried{Issuer: k, Name: f.Name, Serial: f.Serial, Hours: f.Hours, Made: time.Unix(f.Made, 0).UTC(), Lent: time.Unix(f.Lent, 0).UTC(), ReadOnly: rec.Flags&flagReadOnly != 0}
	if f.Ends != 0 {
		c.Ends = time.Unix(f.Ends, 0).UTC()
	}
	return c, nil
}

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

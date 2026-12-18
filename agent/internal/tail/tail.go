// Package tail is the form of what a device's root record carries beside
// its index: the changes the device's buckets wait with (RFC 0003, "A
// bucket is a tree and a tail").
//
// A bucket is a snapshot, a tree that never changes, and a tail: the list
// of the changes made since the tree was written. The tail travels in the
// note of the root, so a change is on the network with one write of the
// root. Until a fold writes it into a new tree, the tail is the only
// thing that names the objects of those changes.
//
// So every device of the member has to read a tail, whichever device
// wrote it: a cleanup counts what a tail names as referenced, as it
// counts what a snapshot names. That is all this package is for here.
// What the changes mean is the interface's, and nothing in the agent
// writes a tail yet.
//
// A tail is decoded strictly, as a listing is. A note that is not a tail
// of this version is not read in part: the caller is told, and a cleanup
// that is told deletes nothing.
package tail

import (
	"bytes"
	"compress/flate"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// Prefix begins the note of a root that carries a tail. The digit is the
// version of the form: the records as deterministic CBOR, deflated, in
// base64 without padding.
const Prefix = "s3t1:"

// family begins a tail of any version.
const family = "s3t"

// maxInflated bounds what a note may inflate to. A tail is some tens of
// kilobytes at its longest.
const maxInflated = 8 << 20

// Record is one change.
//
// Whatever a change names on the network is in Entry: a file's
// capabilities are objects, and a folder's capability is a listing with
// everything below it. A change that names nothing has no entry. Op and
// Flags are the interface's words and are carried, not read.
type Record struct {
	Op     string          `cbor:"op"`
	Bucket string          `cbor:"b,omitempty"`
	Key    string          `cbor:"k,omitempty"`
	Entry  *snapshot.Entry `cbor:"e,omitempty"`
	At     int64           `cbor:"t"`           // when it was made, unix nanoseconds
	Upload string          `cbor:"u,omitempty"` // the upload in parts it belongs to
	Part   int             `cbor:"n,omitempty"` // the part's number
	Flags  uint64          `cbor:"f,omitempty"`
}

// ErrForm says a note is not a tail this version reads.
var ErrForm = errors.New("tail: the root's note is not in a form this version reads")

// Encode is the note of a tail. No changes make an empty note: a root
// without a tail encodes as a root did before there were tails.
func Encode(recs []Record) (string, error) {
	if len(recs) == 0 {
		return "", nil
	}
	b, err := identity.Marshal(recs)
	if err != nil {
		return "", err
	}
	var z bytes.Buffer
	fw, err := flate.NewWriter(&z, flate.DefaultCompression)
	if err != nil {
		return "", err
	}
	if _, err := fw.Write(b); err != nil {
		return "", err
	}
	if err := fw.Close(); err != nil {
		return "", err
	}
	note := Prefix + base64.RawStdEncoding.EncodeToString(z.Bytes())
	// Read back before it is given out, as a listing is: a tail that
	// would not decode again would be published as the only thing that
	// names its objects.
	if _, err := Decode(note); err != nil {
		return "", fmt.Errorf("tail: %d changes would not read back: %w", len(recs), err)
	}
	return note, nil
}

// Decode reads a root's note. An empty note holds no changes. Anything
// else that is not a tail of this version is an error that wraps ErrForm.
func Decode(note string) ([]Record, error) {
	if note == "" {
		return nil, nil
	}
	body, ok := strings.CutPrefix(note, Prefix)
	if !ok {
		if strings.HasPrefix(note, family) {
			return nil, fmt.Errorf("%w: an agent newer than this one wrote it (%q, and this version reads %q)", ErrForm, note[:min(len(note), len(Prefix))], Prefix)
		}
		return nil, ErrForm
	}
	z, err := base64.RawStdEncoding.DecodeString(body)
	if err != nil {
		return nil, fmt.Errorf("%w: it does not decode", ErrForm)
	}
	// The reader is read a byte at a time, so what is left in it after
	// the deflated stream ended is bytes that are not the tail's.
	zr := bytes.NewReader(z)
	b, err := io.ReadAll(io.LimitReader(flate.NewReader(zr), maxInflated+1))
	if err != nil {
		return nil, fmt.Errorf("%w: it does not inflate", ErrForm)
	}
	if len(b) > maxInflated {
		return nil, fmt.Errorf("%w: it inflates to more than %d bytes", ErrForm, maxInflated)
	}
	if zr.Len() != 0 {
		return nil, fmt.Errorf("%w: %d bytes follow the tail", ErrForm, zr.Len())
	}
	var recs []Record
	if err := identity.UnmarshalListing(b, &recs); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrForm, err)
	}
	if len(recs) == 0 {
		return nil, fmt.Errorf("%w: a tail with no changes", ErrForm)
	}
	for i := range recs {
		if e := recs[i].Entry; e != nil {
			switch e.Kind {
			case snapshot.KindFile:
			case snapshot.KindDir:
				// A folder is named by its listing alone. Chunks beside
				// it would be objects that Names does not give.
				if len(e.Chunks) > 0 {
					return nil, fmt.Errorf("%w: a change names a folder with chunks", ErrForm)
				}
			default:
				// What an entry of another kind would name is not known
				// here, and what is not known is not skipped.
				return nil, fmt.Errorf("%w: a change names a %q", ErrForm, e.Kind)
			}
		}
	}
	return recs, nil
}

// Names is what a root's note names on the network that the root's index
// may not: the objects of the changes that wait, and the listings whose
// trees a change points at. A listing is to be walked as a snapshot's top
// is. An empty note names nothing; a note that is not a tail of this
// version is an error, and the caller must not go on as if it named
// nothing.
func Names(note string) (objects, listings []string, err error) {
	recs, err := Decode(note)
	if err != nil {
		return nil, nil, err
	}
	for i := range recs {
		e := recs[i].Entry
		if e == nil {
			continue
		}
		if e.Kind == snapshot.KindDir {
			if e.Cap != "" {
				listings = append(listings, e.Cap)
			}
			continue
		}
		if e.Cap != "" {
			objects = append(objects, e.Cap)
		}
		objects = append(objects, e.Chunks...)
	}
	return objects, listings, nil
}

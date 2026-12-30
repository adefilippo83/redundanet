package s3

import (
	"context"
	"encoding/hex"
	"errors"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// A bucket shared by a member's devices (RFC 0004). One device keeps a
// bucket: its root carries the bucket's tree and tail, and it alone
// writes them. Another device of the member is attached to the bucket:
// it stores the bytes of what its programs send itself, and asks the
// keeping device for the change that names them. What it reads, it asks
// the keeping device for the entry of and then reads from the storage
// servers itself.
//
// The question travels in the protocol a device answers its member's
// other devices with (shareproto.TypeBucket), as this file encodes it.
// There are four: make these changes, the entry of this key, a page of
// the listing, and the uploads in parts.

// Keeper is what a device attached to a bucket asks the device that
// keeps it. Every answer is the keeping device's own: an S3 error is the
// one a program of the keeping device would have heard.
type Keeper interface {
	// Change makes the changes, in their order, and answers once the
	// network holds them.
	Change(ctx context.Context, bucket string, recs []record) *apiError
	// Entry is the entry of a key, nil when there is none. An entry too
	// long for a message is answered as the name of a listing of one
	// entry that holds it, which the asking device reads from the
	// network itself.
	Entry(ctx context.Context, bucket, key string) (e *snapshot.Entry, in string, ae *apiError)
	// List is a page of the listing. An entry it answers carries what a
	// listing shows and not what names the bytes.
	List(ctx context.Context, bucket, prefix, after string, slash bool, max int) ([]listed, bool, *apiError)
	// Upload is an upload in parts, nil when there is none, with as much
	// of its parts as with asks for.
	Upload(ctx context.Context, bucket, key, id string, with int) (*multipart, *apiError)
	// Uploads is the bucket's uploads in progress, without their parts.
	Uploads(ctx context.Context, bucket string) ([]*multipart, *apiError)
}

// The questions.
const (
	askChange = "chg" // make these changes
	askEntry  = "ent" // the entry of a key
	askList   = "lst" // a page of a listing
	askUpload = "upl" // an upload in parts, or the bucket's uploads
	// The two questions of a switch (RFC 0007), which have the version
	// askSwitch: does this device keep the bucket and at which number,
	// and give the bucket a number, since a device stands by for it.
	askWho    = "who"
	askNumber = "num"
)

// How much of an upload's parts a question asks for.
const (
	partsNone  = 0 // the upload alone
	partsShown = 1 // its parts as a listing of them shows them
	partsNamed = 2 // and what names their bytes, for completing it
)

// askVersion is the version of the question and of its answer. A device
// refuses a version it does not know: the two forms are read strictly,
// since a change is an entry that goes into a listing, and a field one
// side does not know must not be dropped on the way.
const askVersion = 1

// askSwitch is the version of the two questions of a switch and of
// their answer, which carries what version 1 has no field for. A device
// from before refuses it as a version it does not know, and is then a
// device whose buckets have no number.
const askSwitch = 2

// versionOf is the version a question is asked in.
func versionOf(op string) int {
	if op == askWho || op == askNumber {
		return askSwitch
	}
	return askVersion
}

// answerMax is how long the items of a listing, the parts of an upload
// or the uploads of a bucket get in one answer before it ends with More
// set: a message between devices is at most 1 MiB (shareproto), and an
// answer stays well under it. A variable for the tests.
var answerMax = 384 << 10

// The bounds of a question.
const (
	// changesMax is the most changes one question carries.
	changesMax = 1000
	// changeMax is the most bytes one change takes, encoded: a key and an
	// entry that was wrapped when it was longer than wrapOver, or the
	// headers of an upload.
	changeMax = 16 << 10
	// partsMax is the highest number a part may have, as on S3.
	partsMax = 10000
)

// entryMax is how long an entry gets, encoded, before the keeping device
// answers with the name of a listing that holds it and not with the
// entry: an entry names every chunk of its object, 118 bytes for each. A
// variable for the tests.
var entryMax = 900 << 10

// A listing made for an entry too long for a message is used again for
// as long as longFor, for as many entries as longMost: an object is
// asked for more than once, and each listing is bytes on the network. A
// storage server keeps what nothing names for seven days, so a listing
// a day old is still there.
const (
	longFor  = 24 * time.Hour
	longMost = 256
)

// longEntry is such a listing.
type longEntry struct {
	cap string
	at  time.Time
}

type question struct {
	V      int      `cbor:"v"`
	Op     string   `cbor:"o"`
	Bucket string   `cbor:"b"`
	Key    string   `cbor:"k,omitempty"`
	Recs   []record `cbor:"r,omitempty"`
	Prefix string   `cbor:"p,omitempty"`
	After  string   `cbor:"a,omitempty"`
	Slash  bool     `cbor:"s,omitempty"`
	Max    int      `cbor:"m,omitempty"`
	Upload string   `cbor:"u,omitempty"`
	With   int      `cbor:"w,omitempty"` // an upload: how much of its parts
	From   int      `cbor:"n,omitempty"` // an upload: the parts after this number
}

// heardItem is one line of a listing as the keeping device answers it:
// what a listing shows.
type heardItem struct {
	Key      string `cbor:"k"`
	Size     int64  `cbor:"s,omitempty"`
	ETag     string `cbor:"e,omitempty"`
	Modified int64  `cbor:"t,omitempty"`
	Folder   bool   `cbor:"d,omitempty"` // a whole folder rolled up: a common prefix
	Marker   bool   `cbor:"f,omitempty"` // an empty folder, listed as the key that names it
}

type heardPart struct {
	N    int      `cbor:"n"`
	Size int64    `cbor:"s"`
	ETag string   `cbor:"e"`
	At   int64    `cbor:"t"`
	Caps []string `cbor:"c,omitempty"`
}

type heardUpload struct {
	ID      string      `cbor:"id"`
	Key     string      `cbor:"k"`
	Created int64       `cbor:"t"`
	Meta    *meta       `cbor:"m,omitempty"`
	Parts   []heardPart `cbor:"p,omitempty"`
}

// heard is an answer: an S3 error, or what was asked for.
type heard struct {
	V       int    `cbor:"v"`
	Status  int    `cbor:"st,omitempty"`
	Code    string `cbor:"c,omitempty"`
	Message string `cbor:"msg,omitempty"`
	// Entry is the entry of a key. In names, when the entry is too long
	// for a message, a listing of one entry that holds it: the asking
	// device reads that from the network.
	Entry   *snapshot.Entry `cbor:"e,omitempty"`
	In      string          `cbor:"in,omitempty"`
	Items   []heardItem     `cbor:"i,omitempty"`
	More    bool            `cbor:"more,omitempty"`
	Upload  *heardUpload    `cbor:"u,omitempty"`
	Uploads []heardUpload   `cbor:"us,omitempty"`
	// Version 2's, the answer to the questions of a switch: whether the
	// device keeps the bucket, and the number it keeps it at, 0 for a
	// bucket that has none.
	Keeps  bool `cbor:"kp,omitempty"`
	Number int  `cbor:"num,omitempty"`
}

var (
	errNotShared = errAccessDenied("the bucket is not shared with this device: redundanet s3 share, on the device that keeps it")
	errKeeperOff = &apiError{http.StatusServiceUnavailable, "ServiceUnavailable", "the device that keeps the bucket has its S3 interface off; ask again"}
	errAway      = &apiError{http.StatusServiceUnavailable, "ServiceUnavailable", "the device that keeps the bucket did not answer; ask again"}
	errNewer     = &apiError{http.StatusNotImplemented, "NotImplemented", "the device that keeps the bucket and this one run versions that do not read each other's questions; update the older"}
	errKeepers   = errAccessDenied("the device that keeps the bucket does this, and no device attached to it")
	errReadsOnly = errAccessDenied("this device's seat was lent to read the bucket, and changes nothing in it")
	errNoStandby = errAccessDenied("a seat stands by for no bucket: a device that stands by holds the member's key")
)

func refusal(e *apiError) *heard {
	return &heard{V: askVersion, Status: e.Status, Code: e.Code, Message: e.Message}
}

// readQuestion decodes a question and holds it to its bounds. An error
// is the refusal to answer with.
func readQuestion(raw []byte) (*question, *apiError) {
	var v struct {
		V int `cbor:"v"`
	}
	if err := identity.UnmarshalLenient(raw, &v); err != nil {
		return nil, errInvalid("a question that does not read")
	}
	if v.V != askVersion && v.V != askSwitch {
		return nil, errNewer
	}
	var q question
	if err := identity.Unmarshal(raw, &q); err != nil {
		return nil, errInvalid("a question that does not read")
	}
	switch {
	case q.V != versionOf(q.Op):
		return nil, errNewer
	case !bucketName.MatchString(q.Bucket):
		return nil, errInvalid("a question without a bucket's name")
	case len(q.Key) > 1024 || len(q.Prefix) > 1024 || len(q.After) > 1100:
		return nil, errKeyTooLong
	case q.Max < 0 || q.Max > 1000 || q.From < 0 || q.From > partsMax:
		return nil, errInvalid("a question out of its bounds")
	case q.With < partsNone || q.With > partsNamed:
		return nil, errInvalid("a question out of its bounds")
	case q.Upload != "" && !isUploadID(q.Upload):
		return nil, errNoSuchUpload
	case len(q.Recs) > changesMax:
		return nil, errInvalid("more than %d changes in one question", changesMax)
	}
	return &q, nil
}

// isUploadID says whether s has the form of an upload's name.
func isUploadID(s string) bool {
	if len(s) != 32 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// kept answers a question about a bucket of this gateway. Whether the
// asking device may ask about the bucket was decided before: see
// Service.Kept.
func (g *Gateway) kept(ctx context.Context, q *question) *heard {
	if err := g.ready(ctx); err != nil {
		return refusal(asAPI(err))
	}
	b := g.bucket(q.Bucket)
	if b == nil {
		return refusal(errNoSuchBucket)
	}
	switch q.Op {
	case askWho:
		if ae := g.sure(ctx, q.Bucket); ae != nil {
			return refusal(ae)
		}
		keeps, n := g.who(q.Bucket)
		return &heard{V: askSwitch, Keeps: keeps, Number: n}
	case askNumber:
		n, ae := g.number(ctx, q.Bucket)
		if ae != nil {
			return refusal(ae)
		}
		return &heard{V: askSwitch, Keeps: true, Number: n}
	}
	// A bucket that has a number is answered while this device keeps
	// it and has read the roots lately (switch.go).
	if ae := g.may(ctx, q.Bucket); ae != nil {
		return refusal(ae)
	}
	h := &heard{V: askVersion}
	switch q.Op {
	case askChange:
		if e := g.keptChange(ctx, b, q.Recs); e != nil {
			return refusal(e)
		}
	case askEntry:
		e, ae := g.object(ctx, b, q.Key)
		if ae != nil {
			return refusal(ae)
		}
		if e == nil {
			break
		}
		one := *e
		one.Name, one.UTF8 = nil, false
		raw, err := identity.Marshal(&one)
		if err != nil {
			return refusal(asAPI(err))
		}
		if len(raw) <= entryMax {
			h.Entry = &one
			break
		}
		// Too long for a message: a listing of the one entry, which the
		// asking device reads from the network. Nothing names it, and a
		// cleanup takes it once the servers' seven days are over.
		capStr, err := g.longListing(ctx, &one, raw)
		if err != nil {
			return refusal(asAPI(err))
		}
		h.In = capStr
	case askList:
		max := q.Max
		if max == 0 {
			max = 1000
		}
		items, more, err := g.list(ctx, b, q.Prefix, q.After, q.Slash, max)
		if err != nil {
			return refusal(asAPI(err))
		}
		size := 0
		for _, it := range items {
			hi := heardItem{Key: it.Key, Marker: it.Marker}
			switch {
			case it.Entry == nil:
				hi.Folder = true
			case !it.Marker:
				m := metaOf(it.Entry)
				hi.Size, hi.ETag, hi.Modified = it.Entry.Size, m.ETag, m.Modified
			}
			if size += len(hi.Key) + len(hi.ETag) + 32; size > answerMax && len(h.Items) > 0 {
				more = true
				break
			}
			h.Items = append(h.Items, hi)
		}
		h.More = more
	case askUpload:
		if q.Upload == "" {
			h.Uploads, h.More = g.keptUploads(b, q.After)
			break
		}
		h.Upload, h.More = g.keptUpload(b, q)
	default:
		return refusal(errInvalid("an unknown question %q", q.Op))
	}
	return h
}

// longListing stores a listing of the one entry, or names the one it
// stored for the same entry lately. raw is the entry, encoded.
func (g *Gateway) longListing(ctx context.Context, e *snapshot.Entry, raw []byte) (string, error) {
	key := hexSHA256(raw)
	now := time.Now()
	g.mu.Lock()
	if l := g.long[key]; l != nil && now.Sub(l.at) < longFor {
		g.mu.Unlock()
		return l.cap, nil
	}
	g.mu.Unlock()
	one := *e
	one.Name, one.UTF8 = snapshot.MakeName(wrappedName)
	capStr, err := g.putListing(ctx, []snapshot.Entry{one})
	if err != nil {
		return "", err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.long) >= longMost {
		g.long = nil
	}
	if g.long == nil {
		g.long = map[string]*longEntry{}
	}
	g.long[key] = &longEntry{cap: capStr, at: now}
	return capStr, nil
}

// keptChange makes the changes another device asks for to a bucket this
// device keeps: the changes of an object and of an upload in parts, in
// that bucket, and nothing else. Making a bucket, deleting one and
// pointing one at another tree are the keeping device's own. A change
// goes into the tail and the listings as it arrived, so its form is held
// to what this device's own requests make. Several changes in one
// question are deletions: the answer is one, and only of deletions is
// one answer true for each.
func (g *Gateway) keptChange(ctx context.Context, b *bucket, recs []record) *apiError {
	if len(recs) == 0 {
		return errInvalid("a question without a change")
	}
	for i := range recs {
		rec := &recs[i]
		if len(recs) > 1 && rec.Op != opDelete {
			return errInvalid("several changes in one question are deletions")
		}
		if rec.Flags&^flagWrapped != 0 {
			return errInvalid("a change with a flag this version does not know")
		}
		if recordSize(rec) > changeMax {
			return errInvalid("a change longer than %d bytes", changeMax)
		}
		wrapped := rec.Flags&flagWrapped != 0
		switch rec.Op {
		case opPut:
			if rec.Bucket != b.name || rec.Part != 0 {
				return errInvalid("a change for another bucket")
			}
			_, folder, e := splitKey(rec.Key)
			if e != nil {
				return e
			}
			if e := g.objectEntry(ctx, rec, true); e != nil {
				return e
			}
			if folder && (wrapped || rec.Entry.Size != 0) {
				return errInvalid("a key that ends in a slash names a folder and has no bytes")
			}
			if rec.Upload != "" && g.upload(rec.Upload, b.name, rec.Key) == nil {
				return errNoSuchUpload
			}
		case opDelete:
			if rec.Bucket != b.name || rec.Entry != nil || rec.Upload != "" || rec.Part != 0 || wrapped {
				return errInvalid("a change for another bucket")
			}
			if _, _, e := splitKey(rec.Key); e != nil {
				return e
			}
		case opUpload:
			if rec.Bucket != b.name || rec.Part != 0 || wrapped || !isUploadID(rec.Upload) {
				return errInvalid("a change for another bucket")
			}
			if _, folder, e := splitKey(rec.Key); e != nil {
				return e
			} else if folder {
				return errInvalid("a key that ends in a slash names a folder and has no bytes")
			}
			if e := rec.Entry; e == nil || objectForm(e, false) != nil || len(e.Name) > 0 || len(capsOf(e)) > 0 || e.Size != 0 {
				return errInvalid("an upload without its headers")
			}
		case opPart:
			if rec.Bucket != "" || rec.Key != "" || rec.Part < 1 || rec.Part > partsMax {
				return errInvalid("a part numbered outside 1 to %d", partsMax)
			}
			if !g.hasUpload(rec.Upload, b.name) {
				return errNoSuchUpload
			}
			if e := g.objectEntry(ctx, rec, false); e != nil {
				return e
			}
		case opAbort:
			if rec.Bucket != "" || rec.Key != "" || rec.Entry != nil || rec.Part != 0 || wrapped {
				return errInvalid("a change for another bucket")
			}
			if !g.hasUpload(rec.Upload, b.name) {
				return errNoSuchUpload
			}
		default:
			return errKeepers
		}
	}
	return g.commitAll(ctx, recs)
}

// objectEntry holds the entry of a put or a part from another device to
// the two forms this device's own requests make: the object's entry, or
// the folder that names a listing of it when it was too long for a tail.
// The listing is read here, and kept for the committer, which reads it
// again.
func (g *Gateway) objectEntry(ctx context.Context, rec *record, inline bool) *apiError {
	e := rec.Entry
	if e == nil {
		return errInvalid("a change without an object")
	}
	if rec.Flags&flagWrapped == 0 {
		if len(e.Name) > 0 {
			return errInvalid("a change without an object")
		}
		return objectForm(e, inline)
	}
	if e.Kind != snapshot.KindDir || e.Cap == "" || !namedWrapped(e) || len(e.Chunks) > 0 || len(e.Inline) > 0 || e.Object != nil ||
		e.Size != 0 || e.Mtime != 0 || e.Mode != 0 || e.Target != "" || e.Reason != "" || e.Entries != 0 || e.Bytes != 0 {
		return errInvalid("a wrapped change without its listing")
	}
	if _, err := object.ParseReadCap(e.Cap); err != nil {
		return errInvalid("a wrapped change without its listing")
	}
	d, err := g.listing(ctx, e.Cap, false)
	if err != nil {
		return asAPI(err) // the network's, and asked again
	}
	if len(d.Entries) != 1 || !namedWrapped(&d.Entries[0]) {
		return errInvalid("a wrapped change whose listing is not of one object")
	}
	return objectForm(&d.Entries[0], inline)
}

// wrappedName is the name an entry has in a listing made for it alone.
const wrappedName = "object"

func namedWrapped(e *snapshot.Entry) bool {
	return len(e.Name) == 0 || string(e.Name) == wrappedName
}

// objectForm says whether an entry is an object's as a request of this
// device makes one: a file with what an object carries, that names its
// bytes on the network or, a small one where that may be, carries them.
func objectForm(e *snapshot.Entry, inline bool) *apiError {
	caps := capsOf(e)
	switch {
	case e.Kind != snapshot.KindFile || e.Object == nil || e.Size < 0:
		return errInvalid("a change without an object")
	case e.Mode != 0 || e.Target != "" || e.Reason != "" || e.Entries != 0 || e.Bytes != 0:
		return errInvalid("a change without an object")
	case e.Cap != "" && len(e.Chunks) > 0:
		return errInvalid("a change without an object")
	case len(e.Inline) > 0 && (!inline || len(caps) > 0 || len(e.Inline) > snapshot.InlineMax):
		return errInvalid("a change without an object")
	case len(caps) == 0 && int64(len(e.Inline)) != e.Size:
		return errInvalid("a change whose object has no bytes on the network")
	}
	// The bounds a request's headers are held to (metaFits).
	user, kept := 0, len(e.Object.Type)
	for k, v := range e.Object.User {
		user += len(k) + len(v)
	}
	for _, v := range e.Object.Headers {
		kept += len(v)
	}
	if user > maxUserMeta || kept > maxHeaderMeta {
		return &apiError{http.StatusBadRequest, "MetadataTooLarge", "the object's metadata is larger than 2 KB"}
	}
	for _, c := range caps {
		if _, err := object.ParseReadCap(c); err != nil {
			return errInvalid("a change that names bytes in a form this version does not read")
		}
	}
	return nil
}

// hasUpload says whether an upload in parts is of the bucket.
func (g *Gateway) hasUpload(id, bucket string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	u := g.uploads[id]
	return u != nil && u.Bucket == bucket
}

// keptUpload is an upload of the bucket as an answer carries it: its
// parts after q.From in their order, as many as fit, with what names
// their bytes when that was asked.
func (g *Gateway) keptUpload(b *bucket, q *question) (*heardUpload, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	u := g.uploads[q.Upload]
	if u == nil || u.Bucket != b.name || u.Key != q.Key {
		return nil, false
	}
	m := u.Meta
	out := &heardUpload{ID: u.ID, Key: u.Key, Created: u.Created.UnixNano(), Meta: &m}
	if q.With == partsNone {
		return out, false
	}
	nums := make([]int, 0, len(u.Parts))
	for n := range u.Parts {
		if n > q.From {
			nums = append(nums, n)
		}
	}
	sort.Ints(nums)
	size := 0
	for _, n := range nums {
		p := u.Parts[n]
		hp := heardPart{N: n, Size: p.Size, ETag: p.ETag, At: p.At.UnixNano()}
		size += len(p.ETag) + 32
		if q.With == partsNamed {
			hp.Caps = p.Caps
			for _, c := range p.Caps {
				size += len(c) + 4
			}
		}
		if size > answerMax && len(out.Parts) > 0 {
			return out, true
		}
		out.Parts = append(out.Parts, hp)
	}
	return out, false
}

// uploadMark is where a page of a bucket's uploads goes on from: a key
// and an upload's name. A key has no zero byte in it.
func uploadMark(key, id string) string { return key + "\x00" + id }

// keptUploads is the bucket's uploads in progress in the order of their
// keys, those after the mark, as many as fit.
func (g *Gateway) keptUploads(b *bucket, after string) ([]heardUpload, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	var all []*multipart
	for _, u := range g.uploads {
		if u.Bucket == b.name && uploadMark(u.Key, u.ID) > after {
			all = append(all, u)
		}
	}
	sort.Slice(all, func(i, j int) bool { return uploadMark(all[i].Key, all[i].ID) < uploadMark(all[j].Key, all[j].ID) })
	var out []heardUpload
	size := 0
	for _, u := range all {
		if size += len(u.Key) + 64; size > answerMax && len(out) > 0 {
			return out, true
		}
		out = append(out, heardUpload{ID: u.ID, Key: u.Key, Created: u.Created.UnixNano()})
	}
	return out, false
}

// Asker is the Keeper of a device attached to a bucket: it asks the
// device that keeps the bucket through Ask, the request between the two
// devices. Whatever goes wrong on the way is a 503 for the program, which
// asks again: the device is away, it does not answer this device, the
// request ended.
type Asker struct {
	// Ask sends a question to the keeping device and returns its answer.
	Ask func(ctx context.Context, ask []byte) ([]byte, error)

	mu       sync.Mutex
	asked    int64
	answered time.Time // when the keeping device last answered
	failed   time.Time // when it last did not, or refused the bucket
	why      string    // and what was wrong then
	last     error     // and the error itself
}

// failedWith says the last question failed with the error named: the
// keeping device's version, or its refusal of every device.
func (k *Asker) failedWith(target error) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.last != nil && errors.Is(k.last, target)
}

func (k *Asker) lastError() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.last
}

// AskerState is how the asking has gone, for the status.
type AskerState struct {
	Asked    int64
	Answered time.Time
	Failed   time.Time
	Why      string
}

func (k *Asker) State() AskerState {
	k.mu.Lock()
	defer k.mu.Unlock()
	return AskerState{Asked: k.asked, Answered: k.answered, Failed: k.failed, Why: k.why}
}

func (k *Asker) note(err error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.asked++
	if err == nil {
		k.answered, k.last = time.Now(), nil
		return
	}
	k.failed, k.why, k.last = time.Now(), err.Error(), err
}

func (k *Asker) ask(ctx context.Context, q *question) (*heard, *apiError) {
	q.V = versionOf(q.Op)
	raw, err := identity.Marshal(q)
	if err != nil {
		return nil, asAPI(err)
	}
	// Whether a device keeps the bucket is asked of devices that may
	// not: what they answer says nothing of how the keeping device
	// answers this one's programs.
	note := k.note
	if q.Op == askWho {
		note = func(error) {}
	}
	out, err := k.Ask(ctx, raw)
	if err != nil {
		if ctx.Err() == nil {
			// The program's own request ending is not the keeping
			// device's failure.
			note(err)
		}
		return nil, errAway
	}
	var v struct {
		V int `cbor:"v"`
	}
	// A refusal is version 1's whatever the question was.
	if err := identity.UnmarshalLenient(out, &v); err != nil || (v.V != askVersion && v.V != q.V) {
		note(errNewer)
		return nil, errNewer
	}
	var h heard
	if err := identity.Unmarshal(out, &h); err != nil {
		note(errNewer)
		return nil, errNewer
	}
	if h.Status != 0 {
		e := &apiError{h.Status, h.Code, h.Message}
		if h.Status >= 500 || h.Code == errNoSuchBucket.Code || h.Code == errNotShared.Code {
			// It answered, and not for the bucket: off, not shared with
			// this device any more, deleted.
			note(e)
		} else {
			note(nil)
		}
		return nil, e
	}
	note(nil)
	return &h, nil
}

// Who asks whether the device keeps the bucket, and at which number. A
// device from before answers that it does not read the question.
func (k *Asker) Who(ctx context.Context, bucket string) (keeps bool, n int, ae *apiError) {
	h, e := k.ask(ctx, &question{Op: askWho, Bucket: bucket})
	if e != nil {
		return false, 0, e
	}
	return h.Keeps, h.Number, nil
}

// Number asks the device that keeps the bucket to give it a number,
// and answers the number it has.
func (k *Asker) Number(ctx context.Context, bucket string) (int, *apiError) {
	h, e := k.ask(ctx, &question{Op: askNumber, Bucket: bucket})
	if e != nil {
		return 0, e
	}
	if !h.Keeps || h.Number < 1 {
		return 0, errNewer
	}
	return h.Number, nil
}

func (k *Asker) Change(ctx context.Context, bucket string, recs []record) *apiError {
	_, e := k.ask(ctx, &question{Op: askChange, Bucket: bucket, Recs: recs})
	return e
}

func (k *Asker) Entry(ctx context.Context, bucket, key string) (*snapshot.Entry, string, *apiError) {
	h, e := k.ask(ctx, &question{Op: askEntry, Bucket: bucket, Key: key})
	if e != nil {
		return nil, "", e
	}
	return h.Entry, h.In, nil
}

func (k *Asker) List(ctx context.Context, bucket, prefix, after string, slash bool, max int) ([]listed, bool, *apiError) {
	h, e := k.ask(ctx, &question{Op: askList, Bucket: bucket, Prefix: prefix, After: after, Slash: slash, Max: max})
	if e != nil {
		return nil, false, e
	}
	out := make([]listed, len(h.Items))
	for i, it := range h.Items {
		out[i] = listed{Key: it.Key, Marker: it.Marker}
		if !it.Folder {
			// What a listing shows of an object, as an entry carries it.
			out[i].Entry = &snapshot.Entry{Kind: snapshot.KindFile, Size: it.Size, Mtime: it.Modified, Object: &meta{ETag: it.ETag, Modified: it.Modified}}
		}
	}
	return out, h.More, nil
}

func (k *Asker) Upload(ctx context.Context, bucket, key, id string, with int) (*multipart, *apiError) {
	var u *multipart
	for from := 0; ; {
		h, e := k.ask(ctx, &question{Op: askUpload, Bucket: bucket, Key: key, Upload: id, With: with, From: from})
		if e != nil {
			return nil, e
		}
		if h.Upload == nil {
			return nil, nil
		}
		if u == nil {
			u = &multipart{ID: h.Upload.ID, Bucket: bucket, Key: h.Upload.Key, Created: time.Unix(0, h.Upload.Created), Parts: map[int]*part{}}
			if h.Upload.Meta != nil {
				u.Meta = *h.Upload.Meta
			}
		}
		for _, p := range h.Upload.Parts {
			if p.N <= from {
				return nil, errNewer // the parts come in their order, or the answer is not one this version reads
			}
			u.Parts[p.N] = &part{Size: p.Size, ETag: p.ETag, Caps: p.Caps, At: time.Unix(0, p.At)}
			from = p.N
		}
		if !h.More || len(h.Upload.Parts) == 0 {
			return u, nil
		}
	}
}

func (k *Asker) Uploads(ctx context.Context, bucket string) ([]*multipart, *apiError) {
	var out []*multipart
	for after := ""; ; {
		h, e := k.ask(ctx, &question{Op: askUpload, Bucket: bucket, After: after})
		if e != nil {
			return nil, e
		}
		for _, u := range h.Uploads {
			if mark := uploadMark(u.Key, u.ID); mark > after {
				after = mark
			} else {
				return nil, errNewer
			}
			out = append(out, &multipart{ID: u.ID, Bucket: bucket, Key: u.Key, Created: time.Unix(0, u.Created)})
		}
		if !h.More || len(h.Uploads) == 0 || len(out) >= 1000 {
			return out, nil
		}
	}
}

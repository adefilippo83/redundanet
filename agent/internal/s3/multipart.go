package s3

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// A multipart upload goes the way of every other change. That it began,
// each part stored and that it was given up are records in the tail, so a
// part the client was told OK for is named by the root. A fold takes
// them out of the tail and writes the uploads in progress as a tree of
// their own, in the form of a snapshot: a folder per upload, a file per
// part. The cleanup that exists reaches the parts through it, an upload
// goes on after a restart, and nothing is kept in a file beside the
// agent.

// uploadsName is the folder the uploads in progress are listed in. No
// bucket has the name: a bucket's begins with a letter or a digit.
const uploadsName = ".uploads"

type part struct {
	Size int64
	ETag string // the MD5 of the part, in hex
	Caps []string
	At   time.Time
}

type multipart struct {
	ID      string
	Bucket  string
	Key     string
	Created time.Time
	Meta    meta
	Parts   map[int]*part
}

// uploadHead is an upload besides its parts, as its folder keeps it.
type uploadHead struct {
	Bucket  string `cbor:"b"`
	Key     string `cbor:"k"`
	Created int64  `cbor:"t"`
	Meta    meta   `cbor:"m"`
}

// uploadsFor is how long an upload that was not completed is kept.
const uploadsFor = 6 * 24 * time.Hour

func (g *Gateway) newUploadID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (g *Gateway) upload(id, bucket, key string) *multipart {
	g.mu.Lock()
	defer g.mu.Unlock()
	u := g.uploads[id]
	if u == nil || u.Bucket != bucket || u.Key != key {
		return nil
	}
	return u
}

// applyUpload makes an upload's record to the uploads of a state. entry
// is the record's, read from its listing when it was wrapped. The caller
// holds the lock.
func (st *state) applyUpload(rec *record, entry *snapshot.Entry) *apiError {
	switch rec.Op {
	case opUpload:
		if rec.Upload == "" || st.uploads[rec.Upload] != nil {
			return errInvalid("an upload without a name of its own")
		}
		u := &multipart{ID: rec.Upload, Bucket: rec.Bucket, Key: rec.Key, Created: time.Unix(0, rec.At), Parts: map[int]*part{}}
		if entry != nil && entry.Object != nil {
			u.Meta = *entry.Object
		}
		st.uploads[rec.Upload] = u
	case opPart:
		u := st.uploads[rec.Upload]
		if u == nil || entry == nil {
			return errNoSuchUpload
		}
		u.Parts[rec.Part] = partOf(entry, time.Unix(0, rec.At))
	case opAbort:
		if st.uploads[rec.Upload] == nil {
			return errNoSuchUpload
		}
		delete(st.uploads, rec.Upload)
	}
	st.upVer++
	return nil
}

func capsOf(e *snapshot.Entry) []string {
	if e.Cap != "" {
		return []string{e.Cap}
	}
	return e.Chunks
}

func partOf(e *snapshot.Entry, at time.Time) *part {
	p := &part{Size: e.Size, Caps: capsOf(e), At: at}
	if e.Object != nil {
		p.ETag = e.Object.ETag
		if e.Object.Modified != 0 {
			p.At = time.Unix(0, e.Object.Modified)
		}
	}
	return p
}

// partEntry is a part as a record and a listing carry it.
func partEntry(caps []string, size int64, etag string, at time.Time) *snapshot.Entry {
	return entryOf(caps, nil, size, &meta{ETag: etag, Modified: at.UnixNano()}, at.UnixNano())
}

type uploadsPlan struct {
	all   []*multipart // copies
	parts int
}

// planUploads copies the uploads in progress when they differ from the
// ones the index holds, and drops the ones nobody completed in time. The
// caller holds the lock.
func (g *Gateway) planUploads() (*uploadsPlan, uint64) {
	now := g.cfg.Now()
	for id, u := range g.uploads {
		if now.Sub(u.Created) > uploadsFor {
			delete(g.uploads, id)
			g.upVer++
		}
	}
	if g.upVer == g.upSaved {
		return nil, g.upVer
	}
	p := &uploadsPlan{}
	for _, u := range g.uploads {
		c := *u
		c.Parts = make(map[int]*part, len(u.Parts))
		for n, pt := range u.Parts {
			c.Parts[n] = pt
			p.parts++
		}
		p.all = append(p.all, &c)
	}
	sort.Slice(p.all, func(i, j int) bool { return p.all[i].ID < p.all[j].ID })
	return p, g.upVer
}

// writeUploads stores the uploads in progress as a tree and returns its
// top listing.
func (g *Gateway) writeUploads(ctx context.Context, p *uploadsPlan) (string, error) {
	var dirs []snapshot.Entry
	for _, u := range p.all {
		head, err := identity.Marshal(uploadHead{Bucket: u.Bucket, Key: u.Key, Created: u.Created.UnixNano(), Meta: u.Meta})
		if err != nil {
			return "", err
		}
		caps, small, err := g.store(ctx, bytes.NewReader(head), int64(len(head)), true)
		if err != nil {
			return "", err
		}
		he := entryOf(caps, small, int64(len(head)), nil, u.Created.UnixNano())
		he.Name, he.UTF8 = snapshot.MakeName("upload")
		entries := []snapshot.Entry{*he}
		var size int64
		for n, pt := range u.Parts {
			pe := partEntry(pt.Caps, pt.Size, pt.ETag, pt.At)
			pe.Name, pe.UTF8 = snapshot.MakeName(strconv.Itoa(n))
			entries = append(entries, *pe)
			size += pt.Size
		}
		c, err := g.putListing(ctx, entries)
		if err != nil {
			return "", err
		}
		name, utf := snapshot.MakeName(u.ID)
		dirs = append(dirs, snapshot.Entry{Name: name, UTF8: utf, Kind: snapshot.KindDir, Cap: c, Entries: int64(len(u.Parts)), Bytes: size})
	}
	c, err := g.putListing(ctx, dirs)
	if err != nil {
		return "", err
	}
	name, utf := snapshot.MakeName(uploadsName)
	return g.putListing(ctx, []snapshot.Entry{{Name: name, UTF8: utf, Kind: snapshot.KindDir, Cap: c, Entries: int64(p.parts)}})
}

// readUploads reads the uploads in progress from their tree.
func (g *Gateway) readUploads(ctx context.Context, root *node) (map[string]*multipart, error) {
	out := map[string]*multipart{}
	ups, _, err := g.fetchDir(ctx, root.e.Cap)
	if err != nil {
		return nil, err
	}
	now := g.cfg.Now()
	for id, un := range ups {
		if !un.isDir() {
			continue
		}
		kids, _, err := g.fetchDir(ctx, un.e.Cap)
		if err != nil {
			return nil, err
		}
		u := &multipart{ID: id, Parts: map[int]*part{}}
		for name, k := range kids {
			if name == "upload" {
				var buf bytes.Buffer
				if err := g.read(ctx, &buf, &k.e, 0, k.e.Size); err != nil {
					return nil, err
				}
				var h uploadHead
				if err := identity.Unmarshal(buf.Bytes(), &h); err != nil {
					return nil, err
				}
				u.Bucket, u.Key, u.Created, u.Meta = h.Bucket, h.Key, time.Unix(0, h.Created), h.Meta
				continue
			}
			n, err := strconv.Atoi(name)
			if err != nil {
				continue
			}
			u.Parts[n] = partOf(&k.e, time.Unix(0, k.e.Mtime))
		}
		if u.Bucket == "" || now.Sub(u.Created) > uploadsFor {
			continue
		}
		out[id] = u
	}
	return out, nil
}

type completedPart struct {
	PartNumber int
	ETag       string
}

// assemble is the object a list of parts makes: its capabilities in
// order, its size and the ETag S3 gives such an object.
func (g *Gateway) assemble(u *multipart, listed []completedPart) (caps []string, size int64, etag string, e *apiError) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(listed) == 0 {
		return nil, 0, "", &apiError{400, "MalformedXML", "the list of parts is empty"}
	}
	if !sort.SliceIsSorted(listed, func(i, j int) bool { return listed[i].PartNumber < listed[j].PartNumber }) {
		return nil, 0, "", &apiError{400, "InvalidPartOrder", "the parts are not in ascending order"}
	}
	h := md5.New()
	for _, lp := range listed {
		p := u.Parts[lp.PartNumber]
		if p == nil || p.ETag != unquote(lp.ETag) {
			return nil, 0, "", &apiError{400, "InvalidPart", fmt.Sprintf("part %d was not uploaded with that ETag", lp.PartNumber)}
		}
		sum, _ := hex.DecodeString(p.ETag)
		h.Write(sum)
		caps = append(caps, p.Caps...)
		size += p.Size
	}
	return caps, size, fmt.Sprintf("%s-%d", hex.EncodeToString(h.Sum(nil)), len(listed)), nil
}

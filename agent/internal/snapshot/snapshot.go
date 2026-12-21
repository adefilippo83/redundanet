// Package snapshot is what a backup stores besides the files: directory
// objects, one per folder, listing children with their capabilities, and
// the index object listing a device's snapshots. Both are immutable
// objects encoded as deterministic CBOR with a versioned entry format
// (RFC 0001, "Roots and snapshots", "File kinds").
//
// A listing has one of three entry versions. Version 1 is a backup's.
// Version 2 is a bucket's (RFC 0003): version 1 plus, on a file, what an
// object of a bucket carries besides its bytes. Version 3 is a listing of
// pages (pages.go): a folder with many names is kept as several listings
// of version 1 or 2 under it. This package reads all three and keeps a
// listing's version when it encodes it again.
package snapshot

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// Format versions.
const (
	EntryVersion = 1
	// BucketEntryVersion is the entry version of a bucket's listings:
	// version 1 plus Entry.Object. A listing of a backup stays version 1,
	// byte for byte, and a version before this one stops at a listing of
	// version 2 and says which version it found.
	BucketEntryVersion = 2
	IndexVersion       = 1
	// InlineMax is the largest file kept inline in its directory entry.
	InlineMax = 256
	// ChunkSize splits files above it into fixed chunks, each its own object.
	ChunkSize = 64 << 20
)

// BucketSetPrefix starts the set name of a bucket: the bucket "laptop" is
// the set "s3:laptop". HiddenSetPrefix starts the name of a set that is a
// bucket's by its prefix and no bucket of a person: what the interface
// keeps for itself, such as the uploads in parts that are still open. A
// bucket's own name cannot begin with a dot.
const (
	BucketSetPrefix = "s3:"
	HiddenSetPrefix = BucketSetPrefix + "."
)

// IsBucketSet says whether a set is a bucket's. Its snapshots are kept
// and dropped by the bucket's history, not by the backup's retention.
func IsBucketSet(set string) bool { return strings.HasPrefix(set, BucketSetPrefix) }

// IsHiddenSet says whether a set is one no list of snapshots shows.
func IsHiddenSet(set string) bool { return strings.HasPrefix(set, HiddenSetPrefix) }

// Kinds of entry.
const (
	KindFile    = "file"
	KindDir     = "dir"
	KindSymlink = "symlink"
	KindSkipped = "skipped" // listed with the reason, not backed up this run
	// KindPage, in pages.go, is the one kind of a listing of pages.
)

// Entry is one child of a directory.
type Entry struct {
	Name    []byte   `cbor:"name"`              // the bytes the filesystem returned
	UTF8    bool     `cbor:"utf8"`              // whether Name is valid UTF-8
	Kind    string   `cbor:"kind"`              //
	Size    int64    `cbor:"size,omitempty"`    // file: bytes
	Mtime   int64    `cbor:"mtime,omitempty"`   // unix nanoseconds
	Mode    uint32   `cbor:"mode,omitempty"`    // permission bits; on Windows only the read-only bit
	Cap     string   `cbor:"cap,omitempty"`     // file up to ChunkSize or a directory: one object
	Chunks  []string `cbor:"chunks,omitempty"`  // file above ChunkSize: one capability per chunk
	Inline  []byte   `cbor:"inline,omitempty"`  // file under InlineMax: the bytes themselves
	Target  string   `cbor:"target,omitempty"`  // symlink
	Reason  string   `cbor:"reason,omitempty"`  // skipped: why
	Entries int64    `cbor:"entries,omitempty"` // dir: files below, for the page; page: the entries it stands for
	Bytes   int64    `cbor:"bytes,omitempty"`   // dir: bytes below
	// Object is set on a file that is an object of a bucket, in a listing
	// of BucketEntryVersion only. A file of a backup has none, and a
	// listing of version 1 encodes as it did before the field was.
	Object *ObjectMeta `cbor:"object,omitempty"`
}

// ObjectMeta is what an object of a bucket carries besides its bytes:
// what an S3 client is answered with when it asks for the object or its
// headers. Whatever else an object comes to carry goes into Headers under
// a name of its own, so the record keeps its fields.
type ObjectMeta struct {
	ETag     string            `cbor:"etag"`
	Modified int64             `cbor:"at"`             // when it was stored, unix nanoseconds
	Type     string            `cbor:"type,omitempty"` // Content-Type
	Headers  map[string]string `cbor:"hdr,omitempty"`  // the standard headers a client may set, names in lower case
	User     map[string]string `cbor:"user,omitempty"` // x-amz-meta-*, names in lower case without the prefix
}

// NameString is the name for display: the bytes when valid UTF-8, an
// escaped form otherwise.
func (e *Entry) NameString() string {
	if e.UTF8 {
		return string(e.Name)
	}
	return fmt.Sprintf("%q", e.Name)
}

// Directory is a directory object.
type Directory struct {
	Version int     `cbor:"version"`
	Entries []Entry `cbor:"entries"`
	// packed says the listing was stored packed (pages.go), and is
	// encoded so again.
	packed bool
}

// NewDirectory sorts the entries by name, so an unchanged folder encodes
// to the same bytes on every run.
func NewDirectory(entries []Entry) *Directory {
	sort.Slice(entries, func(i, j int) bool { return string(entries[i].Name) < string(entries[j].Name) })
	return &Directory{Version: EntryVersion, Entries: entries}
}

// NewBucketDirectory is a listing of a bucket: the entries sorted by
// name, under BucketEntryVersion.
func NewBucketDirectory(entries []Entry) *Directory {
	d := NewDirectory(entries)
	d.Version = BucketEntryVersion
	return d
}

// check says whether a listing is one of the three versions this package
// knows and carries only what its version has. It is asked before a
// listing is encoded and after one is decoded, so a listing of version 1
// with an object's record in it is neither stored nor read: a version
// before the field would stop at it without saying why. The same goes for
// a page outside a listing of pages.
func (d *Directory) check() error {
	switch d.Version {
	case EntryVersion:
		for i := range d.Entries {
			if d.Entries[i].Object != nil {
				return fmt.Errorf("snapshot: directory entry version %d has no object record, and %s carries one", EntryVersion, d.Entries[i].NameString())
			}
		}
	case BucketEntryVersion:
		for i := range d.Entries {
			if e := &d.Entries[i]; e.Object != nil && e.Kind != KindFile {
				return fmt.Errorf("snapshot: an object record is a file's, and %s is a %s", e.NameString(), e.Kind)
			}
		}
	case PageEntryVersion:
		return d.checkPages()
	default:
		return fmt.Errorf("snapshot: directory entry version %d is not %d, %d or %d: an agent newer than this one wrote the listing", d.Version, EntryVersion, BucketEntryVersion, PageEntryVersion)
	}
	for i := range d.Entries {
		if d.Entries[i].Kind == KindPage {
			return fmt.Errorf("snapshot: a page is an entry of a listing of version %d, and this one is of version %d", PageEntryVersion, d.Version)
		}
	}
	return nil
}

// Encode is the deterministic encoding, read back before it is given out:
// a directory that could not be decoded again would be stored, referenced
// by a snapshot that says all is well, and found unreadable by the restore.
// A listing that was read packed is packed again, so that a conversion
// stores a page as it found it.
func (d *Directory) Encode() ([]byte, error) {
	if err := d.check(); err != nil {
		return nil, err
	}
	b, err := identity.Marshal(d)
	if err != nil {
		return nil, err
	}
	if _, err := DecodeDirectory(b); err != nil {
		return nil, fmt.Errorf("snapshot: a listing of %d items would not read back: %w", len(d.Entries), err)
	}
	if d.packed {
		return Pack(b)
	}
	return b, nil
}

// DecodeDirectory parses a directory object, packed or not.
func DecodeDirectory(b []byte) (*Directory, error) {
	b, packed, err := Unpack(b)
	if err != nil {
		return nil, err
	}
	d := Directory{packed: packed}
	if err := identity.UnmarshalListing(b, &d); err != nil {
		return nil, fmt.Errorf("snapshot: directory: %w", err)
	}
	if err := d.check(); err != nil {
		return nil, err
	}
	return &d, nil
}

// Find returns the entry of a name.
func (d *Directory) Find(name string) *Entry {
	for i := range d.Entries {
		if string(d.Entries[i].Name) == name {
			return &d.Entries[i]
		}
	}
	return nil
}

// MakeName records a name as the filesystem gave it.
func MakeName(name string) ([]byte, bool) {
	return []byte(name), utf8.ValidString(name)
}

// Snapshot is one entry of the index: a backup run.
type Snapshot struct {
	ID       string    `cbor:"id"`       // the run's start time in RFC 3339, unique per device
	Started  time.Time `cbor:"started"`  //
	Finished time.Time `cbor:"finished"` //
	Set      string    `cbor:"set"`      // the backup set's name
	Folders  []string  `cbor:"folders"`  // the folders it covered, as configured
	Top      string    `cbor:"top"`      // read capability of the top directory object
	Files    int64     `cbor:"files"`    //
	Bytes    int64     `cbor:"bytes"`    // bytes of files, before encoding
	Uploaded int64     `cbor:"uploaded"` // bytes of objects actually sent this run
	Skipped  int64     `cbor:"skipped"`  // files listed with a reason instead of stored
	Partial  bool      `cbor:"partial"`  // the run did not finish; what is listed is stored
}

// Index is the index object: a device's snapshots, newest last.
type Index struct {
	Version   int        `cbor:"version"`
	Device    string     `cbor:"device"`
	Snapshots []Snapshot `cbor:"snapshots"`
}

// Encode is the deterministic encoding, read back before it is given out,
// as a directory's is: every snapshot of the device hangs from the index.
func (x *Index) Encode() ([]byte, error) {
	b, err := identity.Marshal(x)
	if err != nil {
		return nil, err
	}
	if _, err := DecodeIndex(b); err != nil {
		return nil, fmt.Errorf("snapshot: an index of %d snapshots would not read back: %w", len(x.Snapshots), err)
	}
	return b, nil
}

// DecodeIndex parses an index object.
func DecodeIndex(b []byte) (*Index, error) {
	var x Index
	if err := identity.UnmarshalListing(b, &x); err != nil {
		return nil, fmt.Errorf("snapshot: index: %w", err)
	}
	if x.Version != IndexVersion {
		return nil, fmt.Errorf("snapshot: index version %d is not %d", x.Version, IndexVersion)
	}
	return &x, nil
}

// Latest is the newest snapshot, nil when none.
func (x *Index) Latest() *Snapshot {
	if len(x.Snapshots) == 0 {
		return nil
	}
	return &x.Snapshots[len(x.Snapshots)-1]
}

// LatestBackup is the newest snapshot a backup run made, nil when none: a
// bucket's snapshots are in the index too, and are made far more often.
func (x *Index) LatestBackup() *Snapshot {
	for i := len(x.Snapshots) - 1; i >= 0; i-- {
		if !IsBucketSet(x.Snapshots[i].Set) {
			return &x.Snapshots[i]
		}
	}
	return nil
}

// LatestOf is the newest snapshot of a set, nil when the index holds none
// of it. A device has a snapshot for each of its sets, and the newest of
// them all says nothing about the files of another set.
func (x *Index) LatestOf(set string) *Snapshot {
	for i := len(x.Snapshots) - 1; i >= 0; i-- {
		if x.Snapshots[i].Set == set {
			return &x.Snapshots[i]
		}
	}
	return nil
}

// Find returns a snapshot by id.
func (x *Index) Find(id string) *Snapshot {
	for i := range x.Snapshots {
		if x.Snapshots[i].ID == id {
			return &x.Snapshots[i]
		}
	}
	return nil
}

// Retention is a device's policy: everything for Days, then one per day
// for Daily days, one per week for Weekly weeks, one per month for
// Monthly months.
type Retention struct {
	Days    int `yaml:"days" json:"days"`
	Daily   int `yaml:"daily" json:"daily"`
	Weekly  int `yaml:"weekly" json:"weekly"`
	Monthly int `yaml:"monthly" json:"monthly"`
}

// DefaultRetention is the RFC's default.
var DefaultRetention = Retention{Days: 7, Daily: 30, Weekly: 12, Monthly: 12}

// Prune applies the policy at time now and returns the snapshots to keep,
// in order. A partial snapshot is kept like any other until a complete
// one of the same set and day exists. A bucket's snapshots are all kept:
// they are the bucket's states, kept and dropped by its history.
func Prune(snaps []Snapshot, r Retention, now time.Time) []Snapshot {
	keep := map[string]bool{}
	byDay := map[string]*Snapshot{}
	// Complete runs replace partial ones of the same set and day.
	for i := range snaps {
		s := &snaps[i]
		day := s.Set + "/" + s.Started.UTC().Format("2006-01-02")
		if cur := byDay[day]; cur == nil || (cur.Partial && !s.Partial) || (cur.Partial == s.Partial && s.Started.After(cur.Started)) {
			byDay[day] = s
		}
	}
	chosen := func(s *Snapshot) bool {
		day := s.Set + "/" + s.Started.UTC().Format("2006-01-02")
		return byDay[day] == s
	}
	for i := range snaps {
		s := &snaps[i]
		age := now.Sub(s.Started)
		switch {
		case IsBucketSet(s.Set):
			keep[s.ID] = true
		case age <= time.Duration(r.Days)*24*time.Hour:
			keep[s.ID] = true
		}
	}
	buckets := func(format string, limit int, unit time.Duration) {
		seen := map[string]bool{}
		for i := len(snaps) - 1; i >= 0; i-- {
			s := &snaps[i]
			if !chosen(s) || now.Sub(s.Started) > time.Duration(limit)*unit {
				continue
			}
			b := s.Set + "/" + s.Started.UTC().Format(format)
			if format == "week" {
				y, w := s.Started.UTC().ISOWeek()
				b = fmt.Sprintf("%s/%d-W%02d", s.Set, y, w)
			}
			if !seen[b] {
				seen[b] = true
				keep[s.ID] = true
			}
		}
	}
	buckets("2006-01-02", r.Daily, 24*time.Hour)
	buckets("week", r.Weekly, 7*24*time.Hour)
	buckets("2006-01", r.Monthly, 31*24*time.Hour)
	var out []Snapshot
	for _, s := range snaps {
		if keep[s.ID] {
			out = append(out, s)
		}
	}
	return out
}

// ErrNotFound is a missing path inside a snapshot.
var ErrNotFound = errors.New("snapshot: no such path")

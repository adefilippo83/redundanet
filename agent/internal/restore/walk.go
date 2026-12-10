package restore

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/localdb"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// ErrNothingToWalk is what Walk answers when the device's records name no
// file of the snapshots: a device whose local database was lost and not
// yet rebuilt by a backup. The caller tests a sample of the snapshot
// itself then.
var ErrNothingToWalk = errors.New("restore: the device's records name no file to read back")

// Records is what the walking test needs of the device's own records:
// which files a backup stored and when a test last read each back.
type Records interface {
	LeastRestored(folders []string, seen time.Time, after *localdb.Untested, limit int) ([]localdb.Untested, error)
	MarkRestored(path string, at time.Time) error
}

// WalkOptions bounds one walking test.
type WalkOptions struct {
	// Min is how many files the test reads whatever the time.
	Min int
	// For is how long the test goes on reading. It is looked at between
	// files: the file being read when the time is up is read to its end.
	For time.Duration
	// Share is the part of the snapshots' bytes after which the test has
	// done its part of a walk through all of them; zero for no such end.
	Share float64
	// Now is the clock, time.Now when nil.
	Now func() time.Time
	// Room is the free space where the test puts what it reads back; a
	// file that would not fit is passed over. Not looked at when nil.
	Room func(dir string) (int64, error)
}

// Walk is the restore test that walks through a device's data: it reads
// back the files that no test read back for longest, from the newest
// snapshot of every set, and notes each one read, with the moment the
// test began. Run after run it goes
// through everything the snapshots hold as objects of their own. A file
// is reached through the snapshot's directories as the servers hold them,
// each read once, and compared with its source when the source has not
// changed, as Verify does. Among files equally long unread, the set this
// test read least from goes first, so every set is read from.
func Walk(ctx context.Context, e engine.Engine, db Records, snaps []*snapshot.Snapshot, o WalkOptions) (*Verification, error) {
	if o.Now == nil {
		o.Now = time.Now
	}
	start := o.Now()
	v := &Verification{At: start}
	var total int64
	sources := make([]*source, 0, len(snaps))
	for _, snap := range snaps {
		if snap == nil {
			continue
		}
		sources = append(sources, &source{snap: snap, db: db, dirs: map[string]*snapshot.Directory{}})
		total += snap.Bytes
		if v.Snapshot == "" || snap.Started.After(v.SnapshotAt) {
			v.Snapshot, v.SnapshotAt = snap.ID, snap.Started
		}
	}
	tmp, err := os.MkdirTemp("", "rn3-verify-")
	if err != nil {
		return v, err
	}
	defer os.RemoveAll(tmp)
	root, err := os.OpenRoot(tmp)
	if err != nil {
		return v, err
	}
	defer root.Close()
	scratch := &dest{root: root, base: tmp}
	var found []marked
	opts := Options{Overwrite: true, Log: slog.Default(), Marked: func(rc object.ReadCap, h *engine.Health) { found = append(found, marked{rc, h}) }}
	known := false
	for n := 0; ctx.Err() == nil; n++ {
		// The file no test read back for longest; among equals, from the
		// set this test read least from.
		var from *source
		var next *localdb.Untested
		for _, s := range sources {
			u, err := s.peek(start)
			if err != nil {
				return v, err
			}
			if u == nil {
				continue
			}
			if next == nil || u.Restored.Before(next.Restored) || (u.Restored.Equal(next.Restored) && s.read < from.read) {
				from, next = s, u
			}
		}
		if next == nil {
			break
		}
		known = true
		from.pop()
		en, err := from.find(ctx, e, next.Path)
		if err != nil {
			// A directory on the way to it did not read: the file did not
			// come back.
			v.Sampled++
			from.read++
			v.Failed = append(v.Failed, next.Path+": "+err.Error())
		} else if en != nil {
			if o.Room != nil {
				if free, err := o.Room(tmp); err == nil && free < en.Size+roomToSpare {
					continue // it does not fit where it would be read back to
				}
			}
			v.Sampled++
			from.read++
			name := fmt.Sprintf("f%d", n)
			dst := filepath.Join(tmp, name)
			found = found[:0]
			err := restoreEntry(ctx, e, en, scratch, name, opts, &Report{})
			bringBack(ctx, e, v, found)
			if err != nil {
				v.Failed = append(v.Failed, next.Path+": "+err.Error())
			} else {
				v.Verified++
				v.Bytes += en.Size
				// Noted at the moment the test began, not at the moment
				// the file came back: the walk a test begins then began
				// when that test did, which is the time its statement
				// has, and a clock set back while the test runs cannot
				// make a file look unread to the test that read it.
				if err := db.MarkRestored(next.Path, start); err != nil {
					return v, err
				}
				// The source, when it still looks like the snapshot's file.
				if fi, err := os.Lstat(next.Path); err == nil && fi.Mode().IsRegular() && fi.Size() == en.Size && fi.ModTime().UnixNano() == en.Mtime {
					v.Unchanged++
					if same, err := sameContent(next.Path, dst); err == nil && same {
						v.Compared++
					} else {
						v.Failed = append(v.Failed, next.Path+": differs from the unchanged source")
					}
				}
			}
			_ = os.Remove(dst)
		}
		if v.Sampled >= o.Min && (o.Now().Sub(start) >= o.For || (o.Share > 0 && float64(v.Bytes) >= o.Share*float64(total))) {
			break
		}
	}
	for _, s := range sources {
		if s.read > 0 {
			v.Tested++
		}
	}
	if !known {
		return v, ErrNothingToWalk
	}
	return v, ctx.Err()
}

// roomToSpare is the free space a file read back has to leave.
const roomToSpare = 64 << 20

// source is one snapshot the walk reads from: the files the device's
// records have for its folders, oldest read first, and its directories as
// far as the walk has read them.
type source struct {
	snap *snapshot.Snapshot
	db   Records
	dirs map[string]*snapshot.Directory
	buf  []localdb.Untested
	last *localdb.Untested
	end  bool
	read int // files this test read from it
}

// peek is the next file of the source, nil when the test has been through
// all of them: when the records give no more, or give one this very test
// read back.
func (s *source) peek(start time.Time) (*localdb.Untested, error) {
	if s.end {
		return nil, nil
	}
	if len(s.buf) == 0 {
		more, err := s.db.LeastRestored(s.snap.Folders, s.snap.Started, s.last, 64)
		if err != nil {
			return nil, err
		}
		if len(more) == 0 {
			s.end = true
			return nil, nil
		}
		s.buf = more
	}
	if !s.buf[0].Restored.IsZero() && !s.buf[0].Restored.Before(start.Truncate(time.Second)) {
		s.end = true
		return nil, nil
	}
	return &s.buf[0], nil
}

func (s *source) pop() {
	u := s.buf[0]
	s.last, s.buf = &u, s.buf[1:]
}

// dir reads a directory of the snapshot from the servers, once.
func (s *source) dir(ctx context.Context, e engine.Engine, capStr string) (*snapshot.Directory, error) {
	if d, ok := s.dirs[capStr]; ok {
		return d, nil
	}
	d, err := Directory(ctx, e, capStr)
	if err != nil {
		return nil, err
	}
	s.dirs[capStr] = d
	return d, nil
}

// find reaches a file of this device in the snapshot by its path, down
// from the top directory, which names each folder by its whole path. It
// answers nil when the snapshot has no such file: one that came after the
// snapshot, or that it lists without content.
func (s *source) find(ctx context.Context, e engine.Engine, p string) (*snapshot.Entry, error) {
	top, err := s.dir(ctx, e, s.snap.Top)
	if err != nil {
		return nil, err
	}
	sep := string(filepath.Separator)
	var folder *snapshot.Entry
	rest := ""
	for i := range top.Entries {
		name := strings.TrimRight(string(top.Entries[i].Name), sep)
		if top.Entries[i].Kind == snapshot.KindDir && strings.HasPrefix(p, name+sep) && (folder == nil || len(name) > len(p)-len(rest)-1) {
			folder, rest = &top.Entries[i], p[len(name)+1:]
		}
	}
	if folder == nil {
		return nil, nil
	}
	en := folder
	for _, part := range strings.Split(rest, sep) {
		if en.Kind != snapshot.KindDir {
			return nil, nil
		}
		d, err := s.dir(ctx, e, en.Cap)
		if err != nil {
			return nil, err
		}
		if en = d.Find(part); en == nil {
			return nil, nil
		}
	}
	if en.Kind != snapshot.KindFile || en.Reason != "" {
		return nil, nil
	}
	return en, nil
}

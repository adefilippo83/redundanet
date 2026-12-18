package s3

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// The agent's restore test reads back the files of the backup sets it
// knows from its own records of what it scanned. A bucket has no such
// records, so it has a pass of its own: the objects are read back in key
// order from where the last pass stopped, through the root, the index and
// the listings as the storage servers hold them (not the copies on the
// device's disk), and a pass after the last key begins again at the
// first. Every read is checked against the key in the object's
// capability, as any read is; an object a client stored in one piece is
// also compared with the MD5 the client was given.

// ReadBackReport is what a pass read.
type ReadBackReport struct {
	Buckets int
	Objects int
	OK      int
	Bytes   int64
	Failed  []string
}

var plainMD5 = regexp.MustCompile(`^[0-9a-f]{32}$`)

func (g *Gateway) cursorFile() string {
	if g.cfg.DataDir == "" {
		return ""
	}
	return filepath.Join(g.cfg.DataDir, "s3-readback.json")
}

type counting struct {
	h hash.Hash
	n int64
}

func (c *counting) Write(p []byte) (int, error) {
	c.n += int64(len(p))
	return c.h.Write(p)
}

// ReadBack reads objects back for the time given, and at least min of
// them when there are that many.
func (g *Gateway) ReadBack(ctx context.Context, lasting time.Duration, min int) (*ReadBackReport, error) {
	rep := &ReadBackReport{}
	// The index as the servers hold it.
	roots, err := g.cfg.Engine.GetRoots(ctx, g.cfg.Member)
	if err != nil {
		return rep, err
	}
	if err := roots.Trusted(); err != nil {
		return rep, err
	}
	indexCap := ""
	for _, v := range roots.Views {
		if v.Device == g.cfg.Device && v.Root != nil {
			indexCap = v.Root.IndexCap
		}
	}
	if indexCap == "" {
		return rep, nil
	}
	rc, err := object.ParseReadCap(indexCap)
	if err != nil {
		return rep, err
	}
	var buf bytes.Buffer
	if err := g.cfg.Engine.Get(ctx, rc, &buf, nil); err != nil {
		return rep, fmt.Errorf("index: %w", err)
	}
	x, err := snapshot.DecodeIndex(buf.Bytes())
	if err != nil {
		return rep, err
	}
	newest := map[string]*snapshot.Snapshot{}
	for i := range x.Snapshots {
		s := &x.Snapshots[i]
		// A bucket's own set: not what the interface keeps for itself,
		// whose objects are a bucket's too or are read when they are one's.
		if name, ok := strings.CutPrefix(s.Set, snapshot.BucketSetPrefix); ok && !snapshot.IsHiddenSet(s.Set) && bucketName.MatchString(name) {
			newest[name] = s
		}
	}
	var names []string
	for name, s := range newest {
		if len(s.Folders) > 0 {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		return rep, nil
	}
	cursors := map[string]string{}
	if p := g.cursorFile(); p != "" {
		if b, err := os.ReadFile(p); err == nil {
			_ = json.Unmarshal(b, &cursors)
		}
	}
	each := lasting / time.Duration(len(names))
	quota := (min + len(names) - 1) / len(names)
	for _, name := range names {
		rep.Buckets++
		start, read := time.Now(), 0
		var cursor []string
		if c := cursors[name]; c != "" {
			cursor = strings.Split(c, "/")
		}
		top, err := g.listing(ctx, newest[name].Top, true)
		if err != nil {
			rep.Failed = append(rep.Failed, name+": top listing: "+err.Error())
			continue
		}
		e := top.Find(name)
		if e == nil {
			rep.Failed = append(rep.Failed, name+": the snapshot does not list the bucket")
			continue
		}
		stopped, err := g.readBackDir(ctx, e.Cap, nil, cursor, func(key string, en *snapshot.Entry) bool {
			if ctx.Err() != nil || (read >= quota && time.Since(start) >= each) {
				return true
			}
			read++
			rep.Objects++
			if why := g.readBackObject(ctx, en); why != "" {
				rep.Failed = append(rep.Failed, name+"/"+key+": "+why)
			} else {
				rep.OK++
				rep.Bytes += en.Size
			}
			cursors[name] = key
			return false
		})
		if err != nil {
			rep.Failed = append(rep.Failed, name+": "+err.Error())
			continue
		}
		if !stopped {
			delete(cursors, name) // the last key was read: the next pass begins at the first
		}
	}
	for name := range cursors {
		if newest[name] == nil {
			delete(cursors, name)
		}
	}
	if p := g.cursorFile(); p != "" {
		if b, err := json.Marshal(cursors); err == nil {
			tmp := p + ".tmp"
			if os.WriteFile(tmp, b, 0o600) == nil {
				_ = os.Rename(tmp, p)
			}
		}
	}
	g.log.Info("buckets read back", "buckets", rep.Buckets, "objects", rep.Objects, "ok", rep.OK, "bytes", rep.Bytes, "failed", len(rep.Failed))
	return rep, nil
}

// readBackDir walks a folder in the order of its names and calls visit
// for every object after the cursor, which is the elements of the key the
// last pass read last.
func (g *Gateway) readBackDir(ctx context.Context, capStr string, path, cursor []string, visit func(key string, e *snapshot.Entry) bool) (bool, error) {
	d, err := g.listing(ctx, capStr, true)
	if err != nil {
		return false, fmt.Errorf("listing of /%s: %w", strings.Join(path, "/"), err)
	}
	entries := append([]snapshot.Entry(nil), d.Entries...)
	sort.Slice(entries, func(i, j int) bool { return string(entries[i].Name) < string(entries[j].Name) })
	depth := len(path)
	for i := range entries {
		e := &entries[i]
		name := string(e.Name)
		below := cursor
		if cursor != nil && depth < len(cursor) {
			switch {
			case name < cursor[depth]:
				continue // before the cursor, with all that is below it
			case name == cursor[depth]:
				if e.Kind != snapshot.KindDir || depth+1 >= len(cursor) {
					if e.Kind != snapshot.KindDir {
						continue // the key the last pass ended on
					}
					below = nil
				}
			default:
				below = nil // after the cursor: all of it is to read
			}
		} else {
			below = nil
		}
		next := append(append([]string(nil), path...), name)
		switch e.Kind {
		case snapshot.KindDir:
			if e.Cap == "" {
				continue
			}
			if stop, err := g.readBackDir(ctx, e.Cap, next, below, visit); err != nil || stop {
				return stop, err
			}
		case snapshot.KindFile:
			if visit(strings.Join(next, "/"), e) {
				return true, nil
			}
		}
	}
	return false, nil
}

// readBackObject reads one object whole and says what is wrong with it,
// "" for nothing.
func (g *Gateway) readBackObject(ctx context.Context, e *snapshot.Entry) string {
	c := &counting{h: md5.New()}
	if err := g.read(ctx, c, e, 0, e.Size); err != nil {
		return err.Error()
	}
	if c.n != e.Size {
		return fmt.Sprintf("%d bytes came back of %d", c.n, e.Size)
	}
	if e.Object != nil && plainMD5.MatchString(e.Object.ETag) {
		if got := hex.EncodeToString(c.h.Sum(nil)); got != e.Object.ETag {
			return "the bytes are not the ones the client stored: MD5 " + got + ", stored with " + e.Object.ETag
		}
	}
	return ""
}

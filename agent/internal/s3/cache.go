package s3

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"sort"
	"sync"
)

// A listing never changes once it is stored: what names it is made from
// its bytes. So a listing read from the network, or written to it, is
// kept on the device's disk and never read from the network again, and
// the copy cannot be out of date. The buckets' names in memory are then
// only the ones in use.
//
// The files hold capabilities, as the agent's own database does; they are
// the owner's alone.
type diskCache struct {
	dir   string
	limit int64

	mu      sync.Mutex
	written int64
}

func newDiskCache(dataDir string, limit int64) *diskCache {
	if dataDir == "" || limit <= 0 {
		return nil
	}
	c := &diskCache{dir: filepath.Join(dataDir, "s3-listings"), limit: limit}
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return nil
	}
	c.prune()
	return c
}

func (c *diskCache) path(capStr string) string {
	h := sha256.Sum256([]byte(capStr))
	return filepath.Join(c.dir, hex.EncodeToString(h[:16]))
}

func (c *diskCache) get(capStr string) []byte {
	if c == nil {
		return nil
	}
	b, err := os.ReadFile(c.path(capStr))
	if err != nil {
		return nil
	}
	return b
}

func (c *diskCache) put(capStr string, b []byte) {
	if c == nil {
		return
	}
	p := c.path(capStr)
	tmp, err := os.CreateTemp(c.dir, "tmp-*")
	if err != nil {
		return
	}
	_, werr := tmp.Write(b)
	cerr := tmp.Close()
	if werr != nil || cerr != nil {
		_ = os.Remove(tmp.Name())
		return
	}
	if err := os.Rename(tmp.Name(), p); err != nil {
		_ = os.Remove(tmp.Name())
		return
	}
	c.mu.Lock()
	c.written += int64(len(b))
	due := c.written > c.limit/8
	if due {
		c.written = 0
	}
	c.mu.Unlock()
	if due {
		c.prune()
	}
}

func (c *diskCache) drop(capStr string) {
	if c != nil {
		_ = os.Remove(c.path(capStr))
	}
}

// prune removes the listings written longest ago until the directory is
// under its limit.
func (c *diskCache) prune() {
	ents, err := os.ReadDir(c.dir)
	if err != nil {
		return
	}
	type file struct {
		name string
		size int64
		at   int64
	}
	var files []file
	var total int64
	for _, e := range ents {
		fi, err := e.Info()
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		files = append(files, file{e.Name(), fi.Size(), fi.ModTime().UnixNano()})
		total += fi.Size()
	}
	if total <= c.limit {
		return
	}
	sort.Slice(files, func(i, j int) bool { return files[i].at < files[j].at })
	for _, f := range files {
		if total <= c.limit*3/4 {
			break
		}
		if os.Remove(filepath.Join(c.dir, f.name)) == nil {
			total -= f.size
		}
	}
}

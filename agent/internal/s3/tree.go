package s3

import (
	"bytes"
	"context"
	"crypto/sha256"
	"net/http"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// A bucket is a tree of folders, as a backup's snapshot is: a key's
// slashes are its folders. So a restore gives the keys back as files,
// a listing under a prefix reads one folder, and a change rewrites the
// listings on one path. What a tree cannot hold is refused: an object and
// a prefix of the same name, an empty path element, "." and "..".
//
// Only the folders in use are in memory. A folder's children are read
// when something asks for them, from the device's disk when it has the
// listing and from the network otherwise, and the children of the folders
// used longest ago are dropped when there are more names in memory than
// the gateway is set to hold.

// node is one name in a bucket.
type node struct {
	e snapshot.Entry
	// kids are a folder's children once its listing was read or it was
	// made here; nil means the listing e.Cap names is not in memory.
	kids map[string]*node
	// made is the listings a folder is stored as, read with the children
	// or written by a fold: by the SHA-256 of a listing's own bytes, not
	// packed, its capability. One listing for a folder with few names,
	// and for one in pages every page and every listing of pages. A fold
	// stores a page again only when it is not among them. Whatever is
	// among them is named by the bucket's newest snapshot, which is what
	// keeps it on the network: a listing stored by a fold that did not
	// reach its root is not among them. The map is replaced and never
	// changed, so a fold reads the one it planned with without the lock.
	made   map[[32]byte]string
	dirty  bool     // a folder that differs from the listing e.Cap names
	ver    uint64   // counts the changes to the folder or below it
	used   uint64   // the gateway's clock when the children were last asked for
	sorted []string // kids' names in key order; nil when stale
}

func newDir(name string) *node {
	n, u := snapshot.MakeName(name)
	return &node{e: snapshot.Entry{Name: n, UTF8: u, Kind: snapshot.KindDir}, kids: map[string]*node{}, dirty: true, ver: 1}
}

func (n *node) isDir() bool { return n.e.Kind == snapshot.KindDir }

func (n *node) touch() {
	n.dirty = true
	n.ver++
}

// order is the names of a folder's children as S3 orders keys: by the
// bytes of the whole key, in which a folder's name ends in a slash.
func (n *node) order() []string {
	if n.sorted != nil || len(n.kids) == 0 {
		return n.sorted
	}
	type named struct{ name, form string }
	all := make([]named, 0, len(n.kids))
	for name, k := range n.kids {
		form := name
		if k.isDir() {
			form += "/"
		}
		all = append(all, named{name, form})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].form < all[j].form })
	n.sorted = make([]string, len(all))
	for i, a := range all {
		n.sorted[i] = a.name
	}
	return n.sorted
}

var (
	errKeyTooLong    = &apiError{http.StatusBadRequest, "KeyTooLongError", "a key is at most 1024 bytes and each part between slashes at most 255"}
	errParentIsFile  = &apiError{http.StatusConflict, "ObjectParentIsObject", "a part of the key before a slash is an object here; a bucket is kept as folders, and a name is an object or a folder"}
	errKeyIsFolder   = &apiError{http.StatusConflict, "ObjectIsPrefix", "other keys have this key and a slash as their prefix; a bucket is kept as folders, and a name is an object or a folder"}
	errBadKeyElement = errInvalid("a key has no empty part between slashes, no part that is . or .., and is valid UTF-8")
)

// splitKey is a key's path elements and whether it names a folder (it
// ends in a slash).
func splitKey(key string) (elems []string, folder bool, err *apiError) {
	if key == "" || len(key) > 1024 {
		return nil, false, errKeyTooLong
	}
	if !utf8.ValidString(key) || strings.ContainsRune(key, 0) {
		return nil, false, errBadKeyElement
	}
	if strings.HasSuffix(key, "/") {
		folder, key = true, strings.TrimSuffix(key, "/")
	}
	elems = strings.Split(key, "/")
	for _, el := range elems {
		switch {
		case el == "" || el == "." || el == "..":
			return nil, false, errBadKeyElement
		case len(el) > 255:
			return nil, false, errKeyTooLong
		}
	}
	return elems, folder, nil
}

// stored reads one listing as it is stored: the copy on the device's
// disk, or the network's, which is then kept. fromNetwork asks the
// network whatever the disk has, as a test of what the servers hold does.
// It answers the listing's own bytes too, unpacked when it is a page.
func (g *Gateway) stored(ctx context.Context, capStr string, fromNetwork bool) (*snapshot.Directory, []byte, error) {
	decode := func(b []byte) (*snapshot.Directory, []byte, error) {
		own, _, err := snapshot.Unpack(b)
		if err != nil {
			return nil, nil, err
		}
		d, err := snapshot.DecodeDirectory(b)
		return d, own, err
	}
	if !fromNetwork {
		if b := g.cache.get(capStr); b != nil {
			if d, own, err := decode(b); err == nil {
				g.stats.read(true)
				return d, own, nil
			}
			g.cache.drop(capStr)
		}
	}
	rc, err := object.ParseReadCap(capStr)
	if err != nil {
		return nil, nil, err
	}
	var buf bytes.Buffer
	if err := g.cfg.Engine.Get(ctx, rc, &buf, nil); err != nil {
		return nil, nil, err
	}
	d, own, err := decode(buf.Bytes())
	if err != nil {
		return nil, nil, err
	}
	g.stats.read(false)
	g.cache.put(capStr, buf.Bytes())
	return d, own, nil
}

// folder reads a folder's listing whole: the one listing of a folder with
// few names, or every page of one kept in pages, each from the disk or
// the network as stored reads it. It also answers what the folder is
// stored as, for node.made.
func (g *Gateway) folder(ctx context.Context, capStr string, fromNetwork bool) (*snapshot.Directory, map[[32]byte]string, error) {
	var mu sync.Mutex
	made := map[[32]byte]string{}
	read := func(ctx context.Context, c string) (*snapshot.Directory, error) {
		d, b, err := g.stored(ctx, c, fromNetwork)
		if err != nil {
			return nil, err
		}
		h := sha256.Sum256(b)
		mu.Lock()
		made[h] = c
		mu.Unlock()
		return d, nil
	}
	top, err := read(ctx, capStr)
	if err != nil {
		return nil, nil, err
	}
	d, err := snapshot.Unpaged(ctx, top, read)
	if err != nil {
		return nil, nil, err
	}
	return d, made, nil
}

// listing is a folder's listing, whole.
func (g *Gateway) listing(ctx context.Context, capStr string, fromNetwork bool) (*snapshot.Directory, error) {
	d, _, err := g.folder(ctx, capStr, fromNetwork)
	return d, err
}

// fetchDir reads a folder's listing into nodes, and says what the folder
// is stored as.
func (g *Gateway) fetchDir(ctx context.Context, capStr string) (map[string]*node, map[[32]byte]string, error) {
	d, made, err := g.folder(ctx, capStr, false)
	if err != nil {
		return nil, nil, err
	}
	kids := make(map[string]*node, len(d.Entries))
	for i := range d.Entries {
		kids[string(d.Entries[i].Name)] = &node{e: d.Entries[i]}
	}
	return kids, made, nil
}

// ensure reads a folder's listing if it is not in memory. The network is
// asked without the lock. It is for the one goroutine that changes the
// buckets, which is also the one that drops listings from memory: what it
// ensured is there when it takes the lock next. Any other reader goes
// through with.
func (g *Gateway) ensure(ctx context.Context, n *node) error {
	g.mu.Lock()
	if n.kids != nil {
		g.mu.Unlock()
		return nil
	}
	capStr := n.e.Cap
	g.mu.Unlock()
	kids, made, err := g.fetchDir(ctx, capStr)
	if err != nil {
		return err
	}
	g.mu.Lock()
	if n.kids == nil {
		n.kids, n.made = kids, made
		g.entries += len(kids)
	}
	g.mu.Unlock()
	return nil
}

// with calls fn with a folder's children, under the lock, reading the
// listing first when it is not in memory or was dropped meanwhile.
func (g *Gateway) with(ctx context.Context, n *node, fn func(kids map[string]*node)) error {
	for {
		g.mu.Lock()
		if n.kids != nil {
			g.clock++
			n.used = g.clock
			fn(n.kids)
			g.mu.Unlock()
			return nil
		}
		capStr := n.e.Cap
		g.mu.Unlock()
		kids, made, err := g.fetchDir(ctx, capStr)
		if err != nil {
			return err
		}
		g.mu.Lock()
		if n.kids == nil {
			n.kids, n.made = kids, made
			g.entries += len(kids)
		}
		g.mu.Unlock()
	}
}

// find is the node of a key's elements, nil when there is none.
func (g *Gateway) find(ctx context.Context, b *bucket, elems []string) (*node, error) {
	n := b.root
	for _, el := range elems {
		if !n.isDir() {
			return nil, nil
		}
		var c *node
		if err := g.with(ctx, n, func(kids map[string]*node) { c = kids[el] }); err != nil {
			return nil, err
		}
		if c == nil {
			return nil, nil
		}
		n = c
	}
	return n, nil
}

// preload reads every listing on a key's path, so that a change can be
// made under the lock.
func (g *Gateway) preload(ctx context.Context, b *bucket, elems []string) error {
	n := b.root
	for _, el := range elems {
		if !n.isDir() {
			return nil
		}
		if err := g.ensure(ctx, n); err != nil {
			return err
		}
		g.mu.Lock()
		g.clock++
		n.used = g.clock
		c := n.kids[el]
		g.mu.Unlock()
		if c == nil {
			return nil
		}
		n = c
	}
	if n.isDir() {
		return g.ensure(ctx, n)
	}
	return nil
}

// put sets a key to an object, or makes the folder a key ending in a
// slash names. The caller holds the lock and has preloaded the path. It
// reports how many names it added.
func (b *bucket) put(elems []string, folder bool, e *snapshot.Entry) (int, *apiError) {
	path := []*node{b.root}
	n := b.root
	last := len(elems) - 1
	added := 0
	for i, el := range elems {
		c := n.kids[el]
		if i == last && !folder {
			if c != nil && c.isDir() {
				if len(c.kids) > 0 || c.kids == nil {
					return 0, errKeyIsFolder
				}
			}
			var files, size int64 = 1, e.Size
			if c != nil && !c.isDir() {
				files, size = 0, e.Size-c.e.Size
			}
			if c == nil {
				added++
			}
			ne := *e
			ne.Name, ne.UTF8 = snapshot.MakeName(el)
			n.kids[el] = &node{e: ne}
			n.sorted = nil
			for _, p := range path {
				p.touch()
				p.e.Entries += files
				p.e.Bytes += size
			}
			return added, nil
		}
		switch {
		case c == nil:
			c = newDir(el)
			n.kids[el] = c
			n.sorted = nil
			added++
		case !c.isDir():
			if i == last {
				return 0, errKeyIsFolder
			}
			return 0, errParentIsFile
		}
		n = c
		path = append(path, n)
	}
	for _, p := range path {
		p.touch()
	}
	return added, nil
}

// has says whether a key is there: an object, or the folder a key ending
// in a slash names. The caller holds the lock and has preloaded the path.
func (b *bucket) has(elems []string, folder bool) bool {
	n := b.root
	for _, el := range elems {
		if n.kids == nil {
			return false
		}
		if n = n.kids[el]; n == nil {
			return false
		}
	}
	return n != b.root && n.isDir() == folder
}

// remove takes a key away, and the folders it leaves empty. A key that is
// not there is no error, as in S3.
func (b *bucket) remove(elems []string, folder bool) {
	path := []*node{b.root}
	n := b.root
	for _, el := range elems {
		if n.kids == nil {
			return
		}
		c := n.kids[el]
		if c == nil {
			return
		}
		path = append(path, c)
		n = c
	}
	target := path[len(path)-1]
	var files, size int64
	switch {
	case folder && (!target.isDir() || len(target.kids) > 0 || target.kids == nil):
		return // a folder with keys in it is not one object to delete
	case !folder && target.isDir():
		return
	case !folder:
		files, size = 1, target.e.Size
	}
	for i := len(path) - 1; i > 0; i-- {
		parent, c := path[i-1], path[i]
		if c == target || (c.isDir() && len(c.kids) == 0) {
			delete(parent.kids, elems[i-1])
			parent.sorted = nil
		}
	}
	for _, p := range path[:len(path)-1] {
		p.touch()
		p.e.Entries -= files
		p.e.Bytes -= size
	}
}

// held is how many names are in memory under a folder.
func held(n *node) int {
	if n.kids == nil {
		return 0
	}
	c := len(n.kids)
	for _, k := range n.kids {
		if k.isDir() {
			c += held(k)
		}
	}
	return c
}

// evict drops the children of the folders used longest ago when more
// names are in memory than the gateway is set to hold. A folder that
// differs from its listing stays: a change marks every folder above it,
// so a folder that does not differ has none below that does. Only the
// goroutine that changes the buckets calls it.
func (g *Gateway) evict() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.loaded || g.entries <= g.cfg.MemEntries {
		return
	}
	var clean []*node
	total := 0
	var walk func(n *node)
	walk = func(n *node) {
		if n.kids == nil {
			return
		}
		total += len(n.kids)
		if !n.dirty && n.e.Cap != "" {
			clean = append(clean, n)
		}
		for _, k := range n.kids {
			if k.isDir() {
				walk(k)
			}
		}
	}
	for _, b := range g.buckets {
		walk(b.root)
	}
	g.entries = total
	if total <= g.cfg.MemEntries {
		return
	}
	sort.Slice(clean, func(i, j int) bool { return clean[i].used < clean[j].used })
	target := g.cfg.MemEntries * 3 / 4
	for _, n := range clean {
		if g.entries <= target {
			break
		}
		if n.kids == nil {
			continue // went with a folder above it
		}
		g.entries -= held(n)
		n.kids, n.sorted, n.made = nil, nil, nil
		g.stats.evict()
	}
}

// listed is one line of a listing.
type listed struct {
	Key    string
	Entry  *snapshot.Entry // nil: a common prefix
	Marker bool            // an empty folder, listed as the key that names it
}

// list walks a bucket in key order: the keys under prefix that come after
// the key `after`, at most max of them, with whole folders rolled up into
// common prefixes when slash is the delimiter.
func (g *Gateway) list(ctx context.Context, b *bucket, prefix, after string, slash bool, max int) (out []listed, more bool, err error) {
	var walk func(n *node, base string) (bool, error)
	walk = func(n *node, base string) (bool, error) {
		type kid struct {
			name string
			n    *node
			e    snapshot.Entry
		}
		var kids []kid
		var self snapshot.Entry
		if err := g.with(ctx, n, func(m map[string]*node) {
			names := n.order()
			kids = make([]kid, 0, len(names))
			for _, name := range names {
				if c := m[name]; c != nil {
					kids = append(kids, kid{name, c, c.e})
				}
			}
			self = n.e
		}); err != nil {
			return false, err
		}
		if len(kids) == 0 && base != "" {
			// An empty folder is listed as the key that names it.
			if strings.HasPrefix(base, prefix) && base > after {
				if len(out) == max {
					return true, nil
				}
				out = append(out, listed{Key: base, Entry: &self, Marker: true})
			}
			return false, nil
		}
		for i := range kids {
			c := &kids[i]
			full := base + c.name
			if c.e.Kind != snapshot.KindDir {
				if !strings.HasPrefix(full, prefix) || full <= after {
					continue
				}
				if len(out) == max {
					return true, nil
				}
				out = append(out, listed{Key: full, Entry: &c.e})
				continue
			}
			full += "/"
			under := strings.HasPrefix(full, prefix)
			if !under && !strings.HasPrefix(prefix, full) {
				continue
			}
			// Every key below starts with full: all of them come before
			// `after` when full does and `after` is not below it.
			if full < after && !strings.HasPrefix(after, full) {
				continue
			}
			if slash && under && len(full) > len(prefix) {
				if full == after {
					continue // the prefix the last page ended on
				}
				if len(out) == max {
					return true, nil
				}
				out = append(out, listed{Key: full})
				continue
			}
			if stop, err := walk(c.n, full); err != nil || stop {
				return stop, err
			}
		}
		return false, nil
	}
	more, err = walk(b.root, "")
	return out, more, err
}

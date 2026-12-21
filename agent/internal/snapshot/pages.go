package snapshot

import (
	"bytes"
	"compress/flate"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sort"
	"sync"
	"sync/atomic"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// A folder with many names is stored in pages (RFC 0003, "Listings in
// pages"). A listing is immutable, so a folder kept as one listing is
// written again whole for every name that changes in it, and what it
// replaced counts against the member's allocation for as long as deleted
// data does. In pages, a change writes again the page the name is in and
// the listings of pages above it.
//
// A listing of pages has entry version 3 and nothing but pages in it.
// Each page names another listing, and the entries of that one stand in
// the page's place: it is a listing of version 1 or 2, as a folder with
// few names has alone, or a listing of pages again. A page carries the
// last name below it and how many entries are below it, and a reader
// holds every page to both.
//
// Where a writer cuts is its own affair, and no reader depends on it.
// This one cuts by the names themselves: a name ends a page when the
// first bits of its SHA-256 are zero, so the same names give the same
// pages whatever order they came in, and a name that comes or goes
// changes the page it is in and no other.
//
// A page is stored packed: deflated behind a mark (Pack). An entry is
// mostly the names of its fields and words that the next entry has too,
// and a packed page is about a quarter of it. The listing that stands for
// the folder is not packed, so that a version before the pages meets a
// listing it can say the version of. DecodeDirectory reads a listing in
// either form, wherever it is.

const (
	// PageEntryVersion is the entry version of a listing of pages. A
	// version before it stops at one and says which version it found.
	PageEntryVersion = 3
	// KindPage is the kind of the entries of a listing of pages, and of
	// no entry of another listing.
	KindPage = "page"
	// PageMax is the most entries WritePaged puts on a page.
	PageMax = 256
	// PageDepth is how many listings of pages a reader goes down through
	// before it finds the entries, and how many WritePaged makes at most.
	// A million names take three or four.
	PageDepth = 16
	// pageBits makes a page 64 names on average: a name ends a page of
	// level l when the first pageBits*(l+1) bits of its SHA-256 are zero.
	pageBits = 6
	// pageFetchers is how many pages Unpaged reads at the same time: the
	// pages of a folder of a thousand names, which are under twenty, in
	// one round. On a test network the first listing of 100,000 names in
	// folders of that size took 70 seconds at 8 and 38 at 32.
	pageFetchers = 32
)

// packMark begins a packed listing. A listing that is not packed begins
// with the first byte of its CBOR, which is none of these.
const (
	packFamily = "rnz"
	packMark   = packFamily + "1:"
)

// maxInflated is the most a packed listing inflates to. A page is far
// below it, and a listing that would pass it belongs in pages.
var maxInflated = 64 << 20

// Pack is a listing's bytes as a page is stored: deflated, behind the
// mark. It is read back before it is given out, as a listing is.
func Pack(listing []byte) ([]byte, error) {
	if len(listing) > maxInflated {
		return nil, fmt.Errorf("snapshot: a listing of %d bytes is not packed: one that large belongs in pages", len(listing))
	}
	z := bytes.NewBufferString(packMark)
	fw, err := flate.NewWriter(z, flate.DefaultCompression)
	if err != nil {
		return nil, err
	}
	if _, err := fw.Write(listing); err != nil {
		return nil, err
	}
	if err := fw.Close(); err != nil {
		return nil, err
	}
	if back, packed, err := Unpack(z.Bytes()); err != nil || !packed || !bytes.Equal(back, listing) {
		return nil, fmt.Errorf("snapshot: a packed listing of %d bytes would not read back: %v", len(listing), err)
	}
	return z.Bytes(), nil
}

// Unpack is a listing's own bytes: b itself when it is not packed, and
// what a packed one inflates to. Bytes after the deflated stream are an
// error, and so is a mark of a later version.
func Unpack(b []byte) (listing []byte, packed bool, err error) {
	if !bytes.HasPrefix(b, []byte(packFamily)) {
		return b, false, nil
	}
	if !bytes.HasPrefix(b, []byte(packMark)) {
		return nil, false, fmt.Errorf("snapshot: a packed listing begins with %q and this version reads %q: an agent newer than this one wrote it", b[:min(len(b), len(packMark))], packMark)
	}
	// The reader is read a byte at a time, so what is left in it after
	// the deflated stream ended is bytes that are not the listing's.
	zr := bytes.NewReader(b[len(packMark):])
	out, err := io.ReadAll(io.LimitReader(flate.NewReader(zr), int64(maxInflated)+1))
	if err != nil {
		return nil, false, fmt.Errorf("snapshot: a packed listing does not inflate: %w", err)
	}
	if len(out) > maxInflated {
		return nil, false, fmt.Errorf("snapshot: a packed listing inflates to more than %d bytes", maxInflated)
	}
	if zr.Len() != 0 {
		return nil, false, fmt.Errorf("snapshot: %d bytes follow a packed listing", zr.Len())
	}
	return out, true, nil
}

// The size of the pages WritePaged cuts: pageBits and PageMax, unless a
// test set others.
var cutBits, cutMax atomic.Int64

func init() {
	cutBits.Store(pageBits)
	cutMax.Store(PageMax)
}

// SetPageSize makes WritePaged cut pages of another size and answers
// what puts the size back. It is for the tests of what reads and writes
// pages, which make a page a few names long so that a small folder is in
// many. Nothing else calls it: a reader takes pages of any size, and a
// writer that cut elsewhere would store every folder again at its first
// change.
func SetPageSize(bits, max int) (back func()) {
	oldBits, oldMax := cutBits.Load(), cutMax.Load()
	cutBits.Store(int64(bits))
	cutMax.Store(int64(max))
	return func() { cutBits.Store(oldBits); cutMax.Store(oldMax) }
}

// endsPage says whether a name is the last of its page at a level, 0 for
// the pages of entries. Above the level a 64-bit number can decide, no
// name ends a page and only PageMax does.
func endsPage(name []byte, level int) bool {
	bits := int(cutBits.Load()) * (level + 1)
	if bits > 64 {
		return false
	}
	h := sha256.Sum256(name)
	return binary.BigEndian.Uint64(h[:8])>>(64-bits) == 0
}

// cut is the pages of one level: the entries in their order, each page
// ending with a name that ends one or at PageMax. No entries are one
// empty page.
func cut(entries []Entry, level int) [][]Entry {
	var pages [][]Entry
	start, most := 0, int(cutMax.Load())
	for i := range entries {
		if i-start+1 >= most || endsPage(entries[i].Name, level) {
			pages = append(pages, entries[start:i+1])
			start = i + 1
		}
	}
	if start < len(entries) || len(pages) == 0 {
		pages = append(pages, entries[start:])
	}
	return pages
}

// WritePaged stores a folder's listing and returns the capability of the
// listing that stands for the folder. Few entries are one listing of the
// version given, byte for byte what Directory.Encode makes of them. More
// are that many pages of the same version under listings of pages.
//
// store is given the listings of one level together and answers their
// capabilities in the same order. They are pages, to be stored packed
// (Pack), unless it is told otherwise of the one listing that stands for
// the folder. It may store them side by side, and may answer for a
// listing it knows to be stored without sending it again: the pages a
// change left alone come out the same bytes as before.
func WritePaged(version int, entries []Entry, store func(listings [][]byte, pages bool) ([]string, error)) (string, error) {
	if version != EntryVersion && version != BucketEntryVersion {
		return "", fmt.Errorf("snapshot: a folder's entries are of version %d or %d, not %d", EntryVersion, BucketEntryVersion, version)
	}
	if len(entries) > identity.MaxListed {
		return "", fmt.Errorf("snapshot: a folder of %d names is more than a reader takes (%d)", len(entries), identity.MaxListed)
	}
	sort.Slice(entries, func(i, j int) bool { return string(entries[i].Name) < string(entries[j].Name) })
	for i := 1; i < len(entries); i++ {
		if bytes.Equal(entries[i-1].Name, entries[i].Name) {
			return "", errors.New("snapshot: a folder lists a name twice")
		}
	}
	cur := entries
	for level := 0; level <= PageDepth; level++ {
		pages := cut(cur, level)
		listings := make([][]byte, len(pages))
		for i, p := range pages {
			b, err := (&Directory{Version: version, Entries: p}).Encode()
			if err != nil {
				return "", err
			}
			listings[i] = b
		}
		caps, err := store(listings, len(pages) > 1)
		if err != nil {
			return "", err
		}
		if len(caps) != len(listings) {
			return "", fmt.Errorf("snapshot: %d listings were stored and %d capabilities came back", len(listings), len(caps))
		}
		if len(pages) == 1 {
			return caps[0], nil
		}
		above := make([]Entry, len(pages))
		for i, p := range pages {
			last := &p[len(p)-1]
			n := int64(len(p))
			if level > 0 {
				n = 0
				for j := range p {
					n += p[j].Entries
				}
			}
			above[i] = Entry{Name: last.Name, UTF8: last.UTF8, Kind: KindPage, Cap: caps[i], Entries: n}
		}
		cur, version = above, PageEntryVersion
	}
	return "", errors.New("snapshot: a folder's pages are deeper than a reader goes")
}

// checkPages says whether a listing of pages is one: at least one page,
// nothing but pages, each with a capability, a count and nothing else,
// in the order of their names.
//
// A page is called by its number here and in Unpaged, never by the name
// it ends with: that name is a key of a bucket, and what stops a fold or
// a request is written to the agent's log, which names no key.
func (d *Directory) checkPages() error {
	if len(d.Entries) == 0 {
		return errors.New("snapshot: a listing of pages names no page")
	}
	for i := range d.Entries {
		e := &d.Entries[i]
		if e.Kind != KindPage {
			return fmt.Errorf("snapshot: a listing of pages holds pages only, and entry %d of %d is a %s", i+1, len(d.Entries), e.Kind)
		}
		if e.Cap == "" || e.Entries < 1 {
			return fmt.Errorf("snapshot: page %d of %d names no listing or no entries", i+1, len(d.Entries))
		}
		if e.Size != 0 || e.Mtime != 0 || e.Mode != 0 || len(e.Chunks) != 0 || len(e.Inline) != 0 || e.Target != "" || e.Reason != "" || e.Bytes != 0 || e.Object != nil {
			return fmt.Errorf("snapshot: page %d of %d carries what a page does not have", i+1, len(d.Entries))
		}
		if i > 0 && bytes.Compare(d.Entries[i-1].Name, e.Name) >= 0 {
			return fmt.Errorf("snapshot: page %d of %d is not after the page before it in the order of their names", i+1, len(d.Entries))
		}
	}
	return nil
}

// Fetch reads one listing by its capability. Unpaged calls it from
// several goroutines.
type Fetch func(ctx context.Context, capStr string) (*Directory, error)

// Unpaged is the listing of a folder whose own listing is top: top
// itself, or, when top is a listing of pages, one listing with the
// entries of every page in their order. A page that does not read is an
// error: a folder is listed whole or not at all. So is a page that is not
// what the listing above it says: one that ends on another name, holds
// another number of entries, or holds a name of the page before it. A
// folder has room for as many names as one listing has, and pages that
// say they hold more are not read.
func Unpaged(ctx context.Context, top *Directory, fetch Fetch) (*Directory, error) {
	if top.Version != PageEntryVersion {
		return top, nil
	}
	cur := top.Entries
	if len(cur) == 0 {
		return nil, errors.New("snapshot: a listing of pages names no page")
	}
	var said int64
	for i := range cur {
		if said += cur[i].Entries; cur[i].Entries < 1 || said > identity.MaxListed {
			return nil, fmt.Errorf("snapshot: a folder's pages say they hold more names than a folder has room for (%d)", identity.MaxListed)
		}
	}
	for depth := 1; depth <= PageDepth; depth++ {
		below, err := fetchPages(ctx, cur, fetch)
		if err != nil {
			return nil, err
		}
		pages := below[0].Version == PageEntryVersion
		total := 0
		for i, d := range below {
			p, at := &cur[i], fmt.Sprintf("page %d of %d, %d below the folder's listing,", i+1, len(cur), depth)
			if (d.Version == PageEntryVersion) != pages || (!pages && d.Version != below[0].Version) {
				return nil, fmt.Errorf("snapshot: the pages of a folder are of versions %d and %d", below[0].Version, d.Version)
			}
			if len(d.Entries) == 0 || !bytes.Equal(d.Entries[len(d.Entries)-1].Name, p.Name) {
				return nil, fmt.Errorf("snapshot: %s does not end with the name it is listed with", at)
			}
			if i > 0 && bytes.Compare(cur[i-1].Name, d.Entries[0].Name) >= 0 {
				return nil, fmt.Errorf("snapshot: %s holds a name of the page before it", at)
			}
			var n int64
			for j := range d.Entries {
				if j > 0 && bytes.Compare(d.Entries[j-1].Name, d.Entries[j].Name) >= 0 {
					return nil, fmt.Errorf("snapshot: %s is not in the order of its names", at)
				}
				if pages {
					n += d.Entries[j].Entries
				} else {
					n++
				}
			}
			if n != p.Entries {
				return nil, fmt.Errorf("snapshot: %s holds %d entries and is listed with %d", at, n, p.Entries)
			}
			total += len(d.Entries)
		}
		all := make([]Entry, 0, total)
		for _, d := range below {
			all = append(all, d.Entries...)
		}
		if !pages {
			return &Directory{Version: below[0].Version, Entries: all}, nil
		}
		cur = all
	}
	return nil, fmt.Errorf("snapshot: a folder's pages are more than %d listings deep", PageDepth)
}

// fetchPages reads the listings a level's pages name, several at a time,
// and stops at the first that does not read.
func fetchPages(ctx context.Context, pages []Entry, fetch Fetch) ([]*Directory, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	out := make([]*Directory, len(pages))
	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		first error
	)
	sem := make(chan struct{}, pageFetchers)
	for i := range pages {
		mu.Lock()
		stop := first != nil
		mu.Unlock()
		if stop {
			break
		}
		sem <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			d, err := fetch(ctx, pages[i].Cap)
			if err == nil && d == nil {
				err = errors.New("no listing came back")
			}
			if err != nil {
				mu.Lock()
				if first == nil {
					first = fmt.Errorf("page %d of %d of a folder: %w", i+1, len(pages), err)
					cancel()
				}
				mu.Unlock()
				return
			}
			out[i] = d
		}()
	}
	wg.Wait()
	if first != nil {
		return nil, first
	}
	return out, nil
}

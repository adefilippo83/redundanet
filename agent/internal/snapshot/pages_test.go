package snapshot

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"sync"
	"testing"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// shelf stores listings as a storage network does for this purpose: what
// names a listing is made from its bytes. They are the listing's own
// bytes here and not the packed ones, so that no name in these tests
// depends on how a version of Go deflates.
type shelf struct {
	mu     sync.Mutex
	m      map[string][]byte
	sent   int // listings that were not there before
	packed int // of them, stored packed
}

func newShelf() *shelf { return &shelf{m: map[string][]byte{}} }

func (s *shelf) store(listings [][]byte, pages bool) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	caps := make([]string, len(listings))
	for i, b := range listings {
		h := sha256.Sum256(b)
		caps[i] = "cap:" + hex.EncodeToString(h[:16])
		if _, ok := s.m[caps[i]]; ok {
			continue
		}
		if pages {
			var err error
			if b, err = Pack(b); err != nil {
				return nil, err
			}
			s.packed++
		}
		s.m[caps[i]] = b
		s.sent++
	}
	return caps, nil
}

func (s *shelf) fetch(_ context.Context, capStr string) (*Directory, error) {
	s.mu.Lock()
	b, ok := s.m[capStr]
	s.mu.Unlock()
	if !ok {
		return nil, errors.New("no such listing")
	}
	return DecodeDirectory(b)
}

func (s *shelf) put(t *testing.T, d *Directory) string {
	t.Helper()
	b, err := identity.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	caps, _ := s.store([][]byte{b}, false)
	return caps[0]
}

// objects is n objects of a bucket, named so that they sort as numbered.
func objects(from, to int) []Entry {
	out := make([]Entry, 0, to-from)
	for i := from; i < to; i++ {
		out = append(out, object(fmt.Sprintf("k%06d.txt", i)))
	}
	return out
}

func object(name string) Entry {
	return Entry{Name: []byte(name), UTF8: true, Kind: KindFile, Size: 5, Inline: []byte("hello"),
		Object: &ObjectMeta{ETag: "5d41402abc4b2a76b9719d911017c592", Modified: 1, Type: "text/plain"}}
}

func shuffled(entries []Entry, seed int64) []Entry {
	out := append([]Entry(nil), entries...)
	rand.New(rand.NewSource(seed)).Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	return out
}

func readFolder(t *testing.T, s *shelf, top string) *Directory {
	t.Helper()
	d, err := s.fetch(context.Background(), top)
	if err != nil {
		t.Fatal(err)
	}
	all, err := Unpaged(context.Background(), d, s.fetch)
	if err != nil {
		t.Fatal(err)
	}
	return all
}

func TestAFolderInPagesReadsBackWhole(t *testing.T) {
	for _, n := range []int{0, 1, 63, 64, 65, 255, 256, 257, 1000, 20000} {
		s := newShelf()
		want := objects(0, n)
		top, err := WritePaged(BucketEntryVersion, shuffled(want, int64(n)), s.store)
		if err != nil {
			t.Fatalf("%d names: %v", n, err)
		}
		got := readFolder(t, s, top)
		if got.Version != BucketEntryVersion || len(got.Entries) != n {
			t.Fatalf("%d names: version %d with %d entries came back", n, got.Version, len(got.Entries))
		}
		for i := range want {
			if !bytes.Equal(got.Entries[i].Name, want[i].Name) || got.Entries[i].Object == nil || got.Entries[i].Object.ETag != want[i].Object.ETag {
				t.Fatalf("%d names: entry %d is %s", n, i, got.Entries[i].NameString())
			}
		}
		// No listing holds more than a page does, and a folder that fits
		// one page is the listing it always was, byte for byte.
		for c, b := range s.m {
			d, err := DecodeDirectory(b)
			if err != nil || len(d.Entries) > PageMax {
				t.Fatalf("%d names: listing %s: %d entries, %v", n, c, len(d.Entries), err)
			}
		}
		if len(s.m) == 1 {
			whole, err := NewBucketDirectory(shuffled(want, 7)).Encode()
			if err != nil || !bytes.Equal(s.m[top], whole) {
				t.Fatalf("%d names: one page is not the listing a folder had before pages: %v", n, err)
			}
		}
		if n == 20000 && len(s.m) < 200 {
			t.Fatalf("20000 names are in %d listings", len(s.m))
		}
	}
	// A backup's entries are paged under their own version.
	s := newShelf()
	var files []Entry
	for i := 0; i < 3000; i++ {
		files = append(files, Entry{Name: []byte(fmt.Sprintf("f%05d", i)), UTF8: true, Kind: KindFile, Size: 1, Inline: []byte("x")})
	}
	top, err := WritePaged(EntryVersion, files, s.store)
	if err != nil {
		t.Fatal(err)
	}
	if got := readFolder(t, s, top); got.Version != EntryVersion || len(got.Entries) != 3000 {
		t.Fatalf("a backup's folder in pages: version %d, %d entries", got.Version, len(got.Entries))
	}
	if _, err := WritePaged(PageEntryVersion, files, s.store); err == nil {
		t.Fatal("entries were written under the version of a listing of pages")
	}
	if _, err := WritePaged(BucketEntryVersion, []Entry{object("a"), object("a")}, s.store); err == nil {
		t.Fatal("a folder with one name twice was written")
	}
}

func TestTheSameNamesGiveTheSamePages(t *testing.T) {
	s := newShelf()
	all := objects(0, 20000)
	top, err := WritePaged(BucketEntryVersion, shuffled(all, 1), s.store)
	if err != nil {
		t.Fatal(err)
	}
	listings := len(s.m)
	again, err := WritePaged(BucketEntryVersion, shuffled(all, 2), s.store)
	if err != nil || again != top || len(s.m) != listings {
		t.Fatalf("the same names in another order: %v, %d listings more", err, len(s.m)-listings)
	}
	// A name that comes, in the middle or at the end, and one that goes:
	// the page it is in and the listings of pages above it are stored,
	// and nothing else.
	change := func(what string, entries []Entry) {
		t.Helper()
		before := s.sent
		top, err := WritePaged(BucketEntryVersion, shuffled(entries, 3), s.store)
		if err != nil {
			t.Fatal(err)
		}
		if got := readFolder(t, s, top); len(got.Entries) != len(entries) {
			t.Fatalf("%s: %d entries came back of %d", what, len(got.Entries), len(entries))
		}
		if sent := s.sent - before; sent < 1 || sent > 5 {
			t.Fatalf("%s: %d listings were stored of the %d the folder is in", what, sent, listings)
		}
	}
	change("a name in the middle", append(append([]Entry(nil), all...), object("k010000a.txt")))
	change("a name at the end", append(append([]Entry(nil), all...), object("k999999.txt")))
	change("a name gone", append(append([]Entry(nil), all[:5000]...), all[5001:]...))
	// Fourteen names after the last, as a tool that sends a folder in
	// order adds them between two folds.
	change("names at the end", append(append([]Entry(nil), all...), objects(20000, 20014)...))
}

// TestWhereThePagesAreCut pins the rule: a later version that cut
// elsewhere would store every folder again at its first change.
func TestWhereThePagesAreCut(t *testing.T) {
	s := newShelf()
	top, err := WritePaged(BucketEntryVersion, objects(0, 1000), s.store)
	if err != nil {
		t.Fatal(err)
	}
	d, err := s.fetch(context.Background(), top)
	if err != nil || d.Version != PageEntryVersion {
		t.Fatalf("the listing of 1000 names: %+v %v", d, err)
	}
	var ends []string
	for _, e := range d.Entries {
		ends = append(ends, fmt.Sprintf("%s:%d", strings.TrimSuffix(strings.TrimPrefix(string(e.Name), "k"), ".txt"), e.Entries))
	}
	const want = "000133:134 000176:43 000184:8 000186:2 000214:28 000215:1 000231:16 000240:9 000273:33 000315:42 000323:8 000330:7 000355:25 000449:94 000503:54 000670:167 000712:42 000713:1 000772:59 000842:70 000849:7 000929:80 000931:2 000970:39 000979:9 000998:19 000999:1"
	if got := strings.Join(ends, " "); got != want {
		t.Fatalf("the pages end at\n%s\nand were to end at\n%s", got, want)
	}
	const sum = "5613d9b3141ee0edc7c11d148f9599f85567691bfde42a7081e96eaac654bf41"
	if h := sha256.Sum256(s.m[top]); hex.EncodeToString(h[:]) != sum {
		t.Fatalf("the listing of pages is %x", h)
	}
	// The level a name ends a page at, and the levels above which no
	// name ends one.
	for name, levels := range map[string]int{"k000000.txt": 0, "k000133.txt": 1, "k002602.txt": 2, "k061247.txt": 3} {
		for level := 0; level < 12; level++ {
			if got := endsPage([]byte(name), level); got != (level < levels) {
				t.Fatalf("%s ends a page of level %d: %v", name, level, got)
			}
		}
	}
	// So 20000 names are nine pages of pages under one listing.
	s = newShelf()
	if top, err = WritePaged(BucketEntryVersion, objects(0, 20000), s.store); err != nil {
		t.Fatal(err)
	}
	if d, err = s.fetch(context.Background(), top); err != nil || len(d.Entries) != 9 || string(d.Entries[0].Name) != "k002602.txt" || d.Entries[0].Entries != 2603 || len(s.m) != 336 {
		t.Fatalf("the listing of 20000 names: %d pages in %d listings, %v", len(d.Entries), len(s.m), err)
	}
}

func TestAListingOfPagesIsReadStrictly(t *testing.T) {
	page := func(name string, n int64) Entry {
		return Entry{Name: []byte(name), UTF8: true, Kind: KindPage, Cap: "cap:x", Entries: n}
	}
	decode := func(d *Directory) error {
		b, err := identity.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		_, err = DecodeDirectory(b)
		if _, eerr := d.Encode(); (eerr == nil) != (err == nil) {
			t.Fatalf("encoding says %v and decoding %v", eerr, err)
		}
		return err
	}
	if err := decode(&Directory{Version: PageEntryVersion, Entries: []Entry{page("b", 2), page("d", 1)}}); err != nil {
		t.Fatalf("a listing of two pages: %v", err)
	}
	with := func(change func(e *Entry)) *Directory {
		e := page("d", 1)
		change(&e)
		return &Directory{Version: PageEntryVersion, Entries: []Entry{page("b", 2), e}}
	}
	for what, d := range map[string]*Directory{
		"no page":                 {Version: PageEntryVersion, Entries: []Entry{}},
		"a file among the pages":  {Version: PageEntryVersion, Entries: []Entry{page("b", 2), object("d")}},
		"a folder among them":     with(func(e *Entry) { e.Kind = KindDir }),
		"a page without a cap":    with(func(e *Entry) { e.Cap = "" }),
		"a page of no entries":    with(func(e *Entry) { e.Entries = 0 }),
		"a page with a size":      with(func(e *Entry) { e.Size = 1 }),
		"a page with bytes below": with(func(e *Entry) { e.Bytes = 1 }),
		"a page with a time":      with(func(e *Entry) { e.Mtime = 1 }),
		"a page with content":     with(func(e *Entry) { e.Inline = []byte("x") }),
		"a page with chunks":      with(func(e *Entry) { e.Chunks = []string{"cap:y"} }),
		"a page with a record":    with(func(e *Entry) { e.Object = &ObjectMeta{ETag: "x"} }),
		"pages out of order":      with(func(e *Entry) { e.Name = []byte("a") }),
		"a page named twice":      with(func(e *Entry) { e.Name = []byte("b") }),
		"a page in version 2":     {Version: BucketEntryVersion, Entries: []Entry{page("b", 2)}},
		"a page in version 1":     {Version: EntryVersion, Entries: []Entry{page("b", 2)}},
	} {
		if err := decode(d); err == nil {
			t.Errorf("%s: the listing was read", what)
		}
	}

	// The pages against the listing above them.
	leaf := func(s *shelf, version int, names ...string) (string, Entry) {
		d := &Directory{Version: version}
		for _, n := range names {
			e := object(n)
			if version == EntryVersion {
				e.Object = nil
			}
			d.Entries = append(d.Entries, e)
		}
		c := s.put(t, d)
		return c, Entry{Name: []byte(names[len(names)-1]), UTF8: true, Kind: KindPage, Cap: c, Entries: int64(len(names))}
	}
	read := func(s *shelf, pages ...Entry) (*Directory, error) {
		return Unpaged(context.Background(), &Directory{Version: PageEntryVersion, Entries: pages}, s.fetch)
	}
	s := newShelf()
	_, ab := leaf(s, BucketEntryVersion, "a", "b")
	_, cd := leaf(s, BucketEntryVersion, "c", "d")
	if d, err := read(s, ab, cd); err != nil || len(d.Entries) != 4 || d.Version != BucketEntryVersion {
		t.Fatalf("two pages: %+v %v", d, err)
	}
	other := func(e Entry, change func(e *Entry)) Entry { change(&e); return e }
	_, bc := leaf(s, BucketEntryVersion, "b", "c")
	_, v1 := leaf(s, EntryVersion, "c", "d")
	unsorted := Entry{Name: []byte("a"), UTF8: true, Kind: KindPage, Cap: s.put(t, &Directory{Version: BucketEntryVersion, Entries: []Entry{object("b"), object("a")}}), Entries: 2}
	empty := Entry{Name: []byte("z"), UTF8: true, Kind: KindPage, Cap: s.put(t, &Directory{Version: BucketEntryVersion, Entries: []Entry{}}), Entries: 1}
	above := Entry{Name: []byte("d"), UTF8: true, Kind: KindPage, Cap: s.put(t, &Directory{Version: PageEntryVersion, Entries: []Entry{cd}}), Entries: 2}
	for what, pages := range map[string][]Entry{
		"a page that ends on another name": {ab, other(cd, func(e *Entry) { e.Name = []byte("e") })},
		"a page listed with another count": {ab, other(cd, func(e *Entry) { e.Entries = 3 })},
		"a name of the page before":        {ab, other(bc, func(e *Entry) {})},
		"a page out of order":              {unsorted, cd},
		"a page of another version":        {ab, v1},
		"a page that is not there":         {ab, other(cd, func(e *Entry) { e.Cap = "cap:none" })},
		"an empty page":                    {ab, empty},
		"pages of two depths":              {ab, above},
	} {
		if d, err := read(s, pages...); err == nil {
			t.Errorf("%s: the folder was read, %d entries", what, len(d.Entries))
		}
	}
	// Listings of pages over listings of pages, as deep as a reader goes
	// and one deeper.
	chain := func(depth int) Entry {
		_, e := leaf(s, BucketEntryVersion, "a")
		for i := 1; i < depth; i++ {
			e = Entry{Name: e.Name, UTF8: true, Kind: KindPage, Cap: s.put(t, &Directory{Version: PageEntryVersion, Entries: []Entry{e}}), Entries: 1}
		}
		return e
	}
	if d, err := read(s, chain(PageDepth)); err != nil || len(d.Entries) != 1 {
		t.Fatalf("%d listings of pages deep: %v", PageDepth, err)
	}
	if _, err := read(s, chain(PageDepth+1)); err == nil || !strings.Contains(err.Error(), "deep") {
		t.Fatalf("%d listings of pages deep: %v", PageDepth+1, err)
	}
	// A listing that is not one of pages is the folder's own, and nothing
	// is asked.
	plain := NewBucketDirectory([]Entry{object("a")})
	if d, err := Unpaged(context.Background(), plain, func(context.Context, string) (*Directory, error) {
		t.Fatal("a page was asked for")
		return nil, nil
	}); err != nil || d != plain {
		t.Fatalf("a plain listing: %v", err)
	}
}

func TestAPageIsStoredPacked(t *testing.T) {
	s := newShelf()
	top, err := WritePaged(BucketEntryVersion, objects(0, 1000), s.store)
	if err != nil {
		t.Fatal(err)
	}
	// Every page is packed, and the listing that stands for the folder
	// is not: a version before the pages can say what it met.
	if _, packed, err := Unpack(s.m[top]); err != nil || packed {
		t.Fatalf("the folder's own listing: packed %v, %v", packed, err)
	}
	if s.packed != len(s.m)-1 || s.packed < 10 {
		t.Fatalf("%d of %d listings are packed", s.packed, len(s.m))
	}
	var stored, own int
	for c, b := range s.m {
		if c == top {
			continue
		}
		listing, packed, err := Unpack(b)
		if err != nil || !packed {
			t.Fatalf("a page: packed %v, %v", packed, err)
		}
		stored, own = stored+len(b), own+len(listing)
		// Read and encoded again, as a conversion does with a page, it
		// is a packed listing of the same bytes.
		d, err := DecodeDirectory(b)
		if err != nil {
			t.Fatal(err)
		}
		again, err := d.Encode()
		if err != nil {
			t.Fatal(err)
		}
		if back, packed, err := Unpack(again); err != nil || !packed || !bytes.Equal(back, listing) {
			t.Fatalf("a page encoded again: packed %v, %v", packed, err)
		}
	}
	if stored*2 > own {
		t.Fatalf("the pages are %d bytes and are stored as %d", own, stored)
	}
	d, err := DecodeDirectory(s.m[top])
	if err != nil {
		t.Fatal(err)
	}
	if again, err := d.Encode(); err != nil || !bytes.Equal(again, s.m[top]) {
		t.Fatalf("the folder's own listing encoded again: %v", err)
	}

	// What is not a packed listing of this version is not read.
	plain, err := NewBucketDirectory(objects(0, 50)).Encode()
	if err != nil {
		t.Fatal(err)
	}
	packed, err := Pack(plain)
	if err != nil {
		t.Fatal(err)
	}
	if d, err := DecodeDirectory(packed); err != nil || len(d.Entries) != 50 {
		t.Fatalf("a packed listing: %v", err)
	}
	for what, b := range map[string][]byte{
		"bytes after it":      append(append([]byte(nil), packed...), 0),
		"a listing after it":  append(append([]byte(nil), packed...), packed...),
		"cut short":           packed[:len(packed)-3],
		"the mark alone":      []byte(packMark),
		"not deflated":        append([]byte(packMark), plain...),
		"packed twice":        func() []byte { b, _ := Pack(packed); return b }(),
		"a later form's mark": append([]byte(packFamily+"2:"), packed[len(packMark):]...),
	} {
		if _, err := DecodeDirectory(b); err == nil {
			t.Errorf("%s: the listing was read", what)
		}
	}
	if _, err := DecodeDirectory(append([]byte(packFamily+"2:"), packed[len(packMark):]...)); err == nil || !strings.Contains(err.Error(), "newer") {
		t.Fatalf("a later form's mark: %v", err)
	}
	// A listing inflates to no more than the bound, whatever it says.
	defer func(n int) { maxInflated = n }(maxInflated)
	maxInflated = len(plain) - 1
	if _, err := DecodeDirectory(packed); err == nil || !strings.Contains(err.Error(), "inflates to more") {
		t.Fatalf("a listing over the bound: %v", err)
	}
	if _, err := Pack(plain); err == nil {
		t.Fatal("a listing over the bound was packed")
	}
}

// What is wrong with a page is said by the page's number. The name a
// page ends with is a key of a bucket, and what stops a request or a
// fold goes into the agent's log, which names no key.
func TestWhatIsWrongWithAPageNamesNoKey(t *testing.T) {
	s := newShelf()
	names := func(from, to int) []Entry {
		var out []Entry
		for i := from; i < to; i++ {
			out = append(out, object(fmt.Sprintf("heron-%03d", i)))
		}
		return out
	}
	page := func(entries []Entry, change func(e *Entry)) Entry {
		e := Entry{Name: entries[len(entries)-1].Name, UTF8: true, Kind: KindPage, Entries: int64(len(entries)),
			Cap: s.put(t, &Directory{Version: BucketEntryVersion, Entries: entries})}
		if change != nil {
			change(&e)
		}
		return e
	}
	first, second := names(0, 5), names(5, 9)
	unsorted := append([]Entry(nil), second...)
	unsorted[0], unsorted[1] = unsorted[1], unsorted[0]
	unsortedPage := Entry{Name: unsorted[len(unsorted)-1].Name, UTF8: true, Kind: KindPage, Entries: int64(len(unsorted)),
		Cap: s.put(t, &Directory{Version: BucketEntryVersion, Entries: unsorted})}
	wrong := map[string][]Entry{
		"ends on another name":      {page(first, nil), page(second, func(e *Entry) { e.Name = []byte("heron-999") })},
		"another count":             {page(first, nil), page(second, func(e *Entry) { e.Entries = 7 })},
		"a name of the page before": {page(first, nil), page(names(4, 9), nil)},
		"out of order":              {page(first, nil), unsortedPage},
		"not there":                 {page(first, nil), page(second, func(e *Entry) { e.Cap = "cap:none" })},
		"two versions":              {page(first, nil), {Name: second[len(second)-1].Name, UTF8: true, Kind: KindPage, Entries: 1, Cap: s.put(t, &Directory{Version: PageEntryVersion, Entries: []Entry{page(second, nil)}})}},
	}
	for what, pages := range wrong {
		_, err := Unpaged(context.Background(), &Directory{Version: PageEntryVersion, Entries: pages}, s.fetch)
		if err == nil {
			t.Errorf("%s: the folder was read", what)
		} else if strings.Contains(err.Error(), "heron") {
			t.Errorf("%s: the error names a key: %v", what, err)
		} else if !strings.Contains(err.Error(), "page") {
			t.Errorf("%s: the error does not say it is a page's: %v", what, err)
		}
	}
	// And a listing of pages that is not one, where it is decoded.
	for what, d := range map[string]*Directory{
		"a file among the pages": {Version: PageEntryVersion, Entries: []Entry{page(first, nil), second[3]}},
		"no capability":          {Version: PageEntryVersion, Entries: []Entry{page(first, nil), page(second, func(e *Entry) { e.Cap = "" })}},
		"something else on it":   {Version: PageEntryVersion, Entries: []Entry{page(first, nil), page(second, func(e *Entry) { e.Size = 1 })}},
		"out of order":           {Version: PageEntryVersion, Entries: []Entry{page(second, nil), page(first, nil)}},
	} {
		if _, err := d.Encode(); err == nil {
			t.Errorf("%s: the listing was encoded", what)
		} else if strings.Contains(err.Error(), "heron") {
			t.Errorf("%s: the error names a key: %v", what, err)
		}
	}
	if _, err := WritePaged(BucketEntryVersion, append(names(0, 3), names(2, 4)...), s.store); err == nil || strings.Contains(err.Error(), "heron") {
		t.Errorf("a name twice: %v", err)
	}
	// Pages that say they hold more names than a folder has room for are
	// not asked for.
	big := []Entry{page(first, func(e *Entry) { e.Entries = identity.MaxListed }), page(second, nil)}
	if _, err := Unpaged(context.Background(), &Directory{Version: PageEntryVersion, Entries: big}, func(context.Context, string) (*Directory, error) {
		t.Error("a page was asked for")
		return nil, errors.New("asked")
	}); err == nil || !strings.Contains(err.Error(), "room") {
		t.Errorf("pages that say they hold too many names: %v", err)
	}
	if _, err := Unpaged(context.Background(), &Directory{Version: PageEntryVersion}, s.fetch); err == nil {
		t.Error("a listing of no pages was read")
	}
}

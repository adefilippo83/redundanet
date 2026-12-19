package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/adefilippo83/redundanet/agent/internal/object"
)

// whole is the census as one reading of each table makes it: what a page
// at a time must add up to.
func whole(t *testing.T, s *Store, since uint64) *CensusDelta {
	t.Helper()
	d := &CensusDelta{Since: since, Added: []CensusEntry{}, Removed: []CensusKey{}, Tombstones: []TombstoneEntry{}}
	var err error
	if d.Generation, err = s.Generation(); err != nil {
		t.Fatal(err)
	}
	rows, err := s.db.Query(`SELECT si, n, owner, size, k, nn, dhash FROM shares WHERE +state = 'complete' AND gen > ? ORDER BY gen`, since)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var e CensusEntry
		var si, owner, dhash []byte
		var n, k, nn int
		if err := rows.Scan(&si, &n, &owner, &e.Size, &k, &nn, &dhash); err != nil {
			t.Fatal(err)
		}
		copy(e.StorageIndex[:], si)
		copy(e.Owner[:], owner)
		copy(e.DescriptorHash[:], dhash)
		e.Number, e.K, e.N = uint8(n), uint8(k), uint8(nn)
		d.Added = append(d.Added, e)
	}
	rows.Close()
	if since > 0 {
		rows, err = s.db.Query(`SELECT si, n, owner FROM removed WHERE gen > ? ORDER BY gen`, since)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var k CensusKey
			var si, owner []byte
			var n int
			if err := rows.Scan(&si, &n, &owner); err != nil {
				t.Fatal(err)
			}
			copy(k.StorageIndex[:], si)
			copy(k.Owner[:], owner)
			k.Number = uint8(n)
			d.Removed = append(d.Removed, k)
		}
		rows.Close()
	}
	rows, err = s.db.Query(`SELECT si, owner, dhash, purged IS NOT NULL FROM tombstones ORDER BY owner, si`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var tb TombstoneEntry
		var si, owner, dhash []byte
		if err := rows.Scan(&si, &owner, &dhash, &tb.Purged); err != nil {
			t.Fatal(err)
		}
		copy(tb.StorageIndex[:], si)
		copy(tb.Owner[:], owner)
		copy(tb.DescriptorHash[:], dhash)
		d.Tombstones = append(d.Tombstones, tb)
	}
	return d
}

// TestTheCensusAPageAtATime: the pages of a census add up to the census,
// in its order, none is larger than asked, none is empty but the only one,
// and every one carries the generation the census is of.
func TestTheCensusAPageAtATime(t *testing.T) {
	s, _ := newStore(t)
	inPages := func(since uint64, limit int) (*CensusDelta, []int) {
		t.Helper()
		got := &CensusDelta{Since: since, Added: []CensusEntry{}, Removed: []CensusKey{}, Tombstones: []TombstoneEntry{}}
		var sizes []int
		gen, err := s.CensusPages(since, limit, func(p *CensusDelta) error {
			n := len(p.Added) + len(p.Removed) + len(p.Tombstones)
			if n > limit {
				t.Fatalf("a page of %d entries, %d asked", n, limit)
			}
			if p.Since != since {
				t.Fatalf("a page since %d of a census since %d", p.Since, since)
			}
			if got.Generation != 0 && p.Generation != got.Generation {
				t.Fatalf("pages of one census under generations %d and %d", got.Generation, p.Generation)
			}
			got.Generation = p.Generation
			sizes = append(sizes, n)
			got.Added = append(got.Added, p.Added...)
			got.Removed = append(got.Removed, p.Removed...)
			got.Tombstones = append(got.Tombstones, p.Tombstones...)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if gen != got.Generation {
			t.Fatalf("the census is of generation %d, its pages say %d", gen, got.Generation)
		}
		for i, n := range sizes {
			if n == 0 && len(sizes) > 1 {
				t.Fatalf("page %d of %d is empty: %v", i+1, len(sizes), sizes)
			}
			if n < limit && i < len(sizes)-1 {
				t.Fatalf("page %d of %d is not full: %v", i+1, len(sizes), sizes)
			}
		}
		return got, sizes
	}

	// A store that holds nothing says so in one page.
	if got, sizes := inPages(0, 400); len(sizes) != 1 || sizes[0] != 0 || got.Generation != 0 {
		t.Fatalf("an empty store: pages %v, generation %d", sizes, got.Generation)
	}

	// 1,000 shares, 20 removals, 20 tombstones.
	fillRows(t, s, 1000, 3, 50)
	for _, since := range []uint64{0, 500, 777, 1019, 1020} {
		for _, limit := range []int{1, 7, 400, 1000, 5000} {
			if limit == 1 && since < 777 {
				continue // a thousand pages of one entry say what three hundred do
			}
			want := whole(t, s, since)
			got, sizes := inPages(since, limit)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("since %d in pages of %d (%v): %d added, %d removed, %d tombstones; one reading has %d, %d, %d",
					since, limit, sizes, len(got.Added), len(got.Removed), len(got.Tombstones), len(want.Added), len(want.Removed), len(want.Tombstones))
			}
		}
	}
	// What it adds up to is what Census answers.
	for _, since := range []uint64{0, 600} {
		d, err := s.Census(since)
		if err != nil || !reflect.DeepEqual(d, whole(t, s, since)) {
			t.Fatalf("Census(%d) is not the census of one reading (%v)", since, err)
		}
	}
	if d, _ := s.Census(0); len(d.Added) != 1000 || len(d.Removed) != 0 || len(d.Tombstones) != 20 {
		t.Fatalf("the whole census: %d added, %d removed, %d tombstones", len(d.Added), len(d.Removed), len(d.Tombstones))
	}

	// Entries that fill the last page leave no empty one after it.
	if _, err := s.db.Exec(`DELETE FROM tombstones`); err != nil {
		t.Fatal(err)
	}
	if _, sizes := inPages(0, 250); !reflect.DeepEqual(sizes, []int{250, 250, 250, 250}) {
		t.Fatalf("1,000 entries in pages of 250: %v", sizes)
	}

	// The reading stops when the caller cannot take a page.
	stop := errors.New("the channel is gone")
	pages := 0
	if _, err := s.CensusPages(0, 100, func(*CensusDelta) error { pages++; return stop }); !errors.Is(err, stop) || pages != 1 {
		t.Fatalf("after a page that was refused: %d pages, %v", pages, err)
	}

	// Shares under one generation, which no version writes: none is lost
	// where a page ends between two of them.
	res, err := s.db.Exec(`UPDATE shares SET gen = 5 WHERE gen <= 300`)
	if err != nil {
		t.Fatal(err)
	}
	same, _ := res.RowsAffected()
	if same < 200 {
		t.Fatalf("%d shares under one generation: the test proves nothing", same)
	}
	if got, _ := inPages(0, 64); len(got.Added) != 1000 {
		t.Fatalf("%d of 1,000 shares listed when %d share a generation", len(got.Added), same)
	}
	if got, _ := inPages(5, 64); len(got.Added) != 1000-int(same) {
		t.Fatalf("%d of the %d shares after generation 5 listed", len(got.Added), 1000-int(same))
	}
}

// TestALookAtEveryFileAPageAtATime: the daily look for rows without a
// file reads an index longer than a page to its end, drops the few that
// have none, and leaves an index mostly without files alone.
func TestALookAtEveryFileAPageAtATime(t *testing.T) {
	s, _ := newStore(t)
	const rows = 2*placedPage + 300
	members := fillRows(t, s, rows, 3, rows+1)
	file := func(i int) string {
		var si object.StorageIndex
		obj := i / 4
		si[0], si[1], si[2], si[3] = byte(obj>>24), byte(obj>>16), byte(obj>>8), byte(obj)
		si[15] = byte(obj * 7)
		return s.sharePath(members[obj%len(members)], si, uint8(i%4), placeIndex)
	}
	for i := 0; i < rows; i++ {
		p := file(i)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	count := func() (n int) {
		t.Helper()
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM shares`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	ctx := context.Background()
	if checked, dropped, err := s.DropMissing(ctx); err != nil || checked != rows || dropped != 0 {
		t.Fatalf("every file there: checked %d of %d, dropped %d, %v", checked, rows, dropped, err)
	}

	// A few are gone, one on each page.
	lost := []int{3, placedPage - 1, placedPage, placedPage + 500, 2 * placedPage, rows - 1}
	for _, i := range lost {
		if err := os.Remove(file(i)); err != nil {
			t.Fatal(err)
		}
	}
	gen, _ := s.Generation()
	if checked, dropped, err := s.DropMissing(ctx); err != nil || checked != rows || dropped != len(lost) {
		t.Fatalf("%d files gone: checked %d of %d, dropped %d, %v", len(lost), checked, rows, dropped, err)
	}
	if n := count(); n != rows-len(lost) {
		t.Fatalf("%d rows left of %d after %d were dropped", n, rows, len(lost))
	}
	if d, _ := s.Census(gen); len(d.Removed) != len(lost) {
		t.Fatalf("the census names %d removals, %d rows were dropped", len(d.Removed), len(lost))
	}
	if differed, err := s.CheckHeld(); err != nil || differed {
		t.Fatalf("what the index kept after the drop did not match the shares (%v)", err)
	}

	// More than a quarter gone: nothing is dropped, however many pages.
	left := count()
	for i := 0; i < rows; i += 3 {
		_ = os.Remove(file(i))
	}
	if _, dropped, err := s.DropMissing(ctx); !errors.Is(err, ErrManyMissing) || dropped != 0 {
		t.Fatalf("a third of the files gone: dropped %d, %v", dropped, err)
	}
	if n := count(); n != left {
		t.Fatalf("%d rows left of %d on an index mostly without files", n, left)
	}

	// A look that is stopped drops nothing and says so.
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if _, dropped, err := s.DropMissing(stopped); !errors.Is(err, context.Canceled) || dropped != 0 {
		t.Fatalf("a look that was stopped: dropped %d, %v", dropped, err)
	}
}

// TestALookDropsNoMoreThanItCounted: the look decides on what its first
// pass counted. Files that go missing after it are left for the next
// day's look, which counts them against the quarter first.
func TestALookDropsNoMoreThanItCounted(t *testing.T) {
	s, _ := newStore(t)
	const rows = 40
	fillRows(t, s, rows, 1, rows+1)
	// No file was made: every row is without one, as on a disk that
	// failed after the count found two missing.
	dropped, err := s.dropAbsent(context.Background(), 2)
	if err != nil || dropped != 2 {
		t.Fatalf("told to drop two at most: dropped %d, %v", dropped, err)
	}
	var left int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM shares`).Scan(&left); err != nil || left != rows-2 {
		t.Fatalf("%d rows left of %d (%v)", left, rows, err)
	}
}

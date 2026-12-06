package store

import (
	"context"
	"crypto/sha256"
	"os"
	"sort"
	"testing"
	"time"
)

// The scrub's counts are kept day by day, UTC, and a day that has ended
// is closed once, with what the store holds then.
func TestScrubDays(t *testing.T) {
	s, c := newStore(t)
	c.t = time.Date(2026, 12, 6, 22, 0, 0, 0, time.UTC)
	o := newOwner(t, 1)
	good, bad, gone := encode(t, o, data(7000, 4)), encode(t, o, data(7000, 5)), encode(t, o, data(7000, 6))
	for _, e := range []*obj{good, bad, gone} {
		putAll(t, s, e, 0)
	}
	// Nothing has ended yet, and nothing was scrubbed.
	if days, err := s.CloseDays(); err != nil || len(days) != 0 {
		t.Fatalf("before any day ended: %+v, %v", days, err)
	}
	// One share is damaged and one cannot be read.
	f, err := os.OpenFile(s.sharePath(o.member, bad.sd.Descriptor.StorageIndex, 0, placeIndex), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := f.Stat()
	var b [1]byte
	_, _ = f.ReadAt(b[:], st.Size()-100)
	b[0] ^= 1
	_, _ = f.WriteAt(b[:], st.Size()-100)
	f.Close()
	if err := os.Truncate(s.sharePath(o.member, gone.sd.Descriptor.StorageIndex, 0, placeIndex), 10); err != nil {
		t.Fatal(err)
	}
	total, _, _ := s.Totals()
	if _, _, err := s.Scrub(context.Background(), 1000); err != nil {
		t.Fatal(err)
	}
	// The day has not ended: still nothing to close.
	if days, err := s.CloseDays(); err != nil || len(days) != 0 {
		t.Fatalf("the day the scrub ran on, before it ended: %+v, %v", days, err)
	}
	// Past midnight, UTC, the day is closed with its counts and with what
	// the store holds now: two shares fewer than it had.
	c.t = time.Date(2026, 12, 7, 0, 5, 0, 0, time.UTC)
	days, err := s.CloseDays()
	if err != nil || len(days) != 1 {
		t.Fatalf("after the day ended: %+v, %v", days, err)
	}
	held, bytes, _ := s.Totals()
	d := days[0]
	if d.Day != "2026-12-06" || d.Checked != total-1 || d.Failed != 1 || d.Unreadable != 1 || d.Shares != held || d.Bytes != bytes || held != total-2 ||
		!d.AllSince.Equal(time.Date(2026, 12, 6, 22, 0, 0, 0, time.UTC)) {
		t.Fatalf("the day: %+v; the store had %d shares and has %d", d, total, held)
	}
	// It is answered once.
	if days, err := s.CloseDays(); err != nil || len(days) != 0 {
		t.Fatalf("the same day again: %+v, %v", days, err)
	}
	// The scrub runs again on the 8th. Two days later that day is closed;
	// the 7th and the 9th, on which the device did not run, are not made
	// up.
	c.t = time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	if _, _, err := s.Scrub(context.Background(), 1000); err != nil {
		t.Fatal(err)
	}
	c.t = time.Date(2026, 12, 10, 3, 0, 0, 0, time.UTC)
	days, err = s.CloseDays()
	if err != nil || len(days) != 1 || days[0].Day != "2026-12-08" || days[0].Checked != held || days[0].Failed != 0 || days[0].Shares != held ||
		!days[0].AllSince.Equal(time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)) {
		t.Fatalf("after three days: %+v, %v", days, err)
	}
	// A day with a share no scrub has read yet: nothing can be said of
	// "all".
	if _, _, err := s.Scrub(context.Background(), 1000); err != nil {
		t.Fatal(err)
	}
	putAll(t, s, encode(t, o, data(7000, 7)), 0)
	c.t = time.Date(2026, 12, 11, 3, 0, 0, 0, time.UTC)
	if days, err := s.CloseDays(); err != nil || len(days) != 1 || days[0].Day != "2026-12-10" || !days[0].AllSince.IsZero() || days[0].Shares != held+1 {
		t.Fatalf("with a share no scrub has read: %+v, %v", days, err)
	}
	// Counts older than a hundred days go.
	c.t = time.Date(2027, 6, 1, 3, 0, 0, 0, time.UTC)
	if _, err := s.CloseDays(); err != nil {
		t.Fatal(err)
	}
	var kept int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM scrub_days WHERE day < '2027-01-01'`).Scan(&kept); err != nil || kept != 0 {
		t.Fatalf("%d days of last year kept, %v", kept, err)
	}
	// An empty store has no day to speak of, though its scrub ran.
	empty, ec := newStore(t)
	if _, _, err := empty.Scrub(context.Background(), 1000); err != nil {
		t.Fatal(err)
	}
	ec.t = ec.t.Add(48 * time.Hour)
	if days, err := empty.CloseDays(); err != nil || len(days) != 0 {
		t.Fatalf("an empty store: %+v, %v", days, err)
	}
}

// What the store holds, member by member, with a hash over each list
// that anyone holding the same list makes again.
func TestInventory(t *testing.T) {
	s, _ := newStore(t)
	a, b := newOwner(t, 1), newOwner(t, 2)
	first, second, other := encode(t, a, data(7000, 4)), encode(t, a, data(9000, 5)), encode(t, b, data(7000, 6))
	// Two shares of the first object, one of each of the others.
	type held struct {
		o *obj
		n uint8
	}
	for _, h := range []held{{first, 0}, {first, 3}, {second, 1}, {other, 2}} {
		putAll(t, s, h.o, h.n)
	}
	gen, owners, err := s.Inventory()
	if err != nil || len(owners) != 2 {
		t.Fatalf("the inventory: %+v, %v", owners, err)
	}
	if want, _ := s.Generation(); gen != want || gen == 0 {
		t.Fatalf("the generation is %d, the census counts %d", gen, want)
	}
	// The same hash, made from what the test knows was stored.
	list := func(hs ...held) [32]byte {
		type share struct {
			si    [16]byte
			n     uint8
			dhash [32]byte
		}
		var all []share
		for _, h := range hs {
			dhash, err := h.o.sd.Descriptor.Hash()
			if err != nil {
				t.Fatal(err)
			}
			all = append(all, share{h.o.sd.Descriptor.StorageIndex, h.n, dhash})
		}
		sort.Slice(all, func(i, j int) bool {
			if all[i].si != all[j].si {
				return string(all[i].si[:]) < string(all[j].si[:])
			}
			return all[i].n < all[j].n
		})
		h := sha256.New()
		for _, sh := range all {
			h.Write(sh.si[:])
			h.Write([]byte{sh.n})
			h.Write(sh.dhash[:])
		}
		var out [32]byte
		copy(out[:], h.Sum(nil))
		return out
	}
	byOwner := map[string]OwnerInventory{}
	for _, o := range owners {
		byOwner[o.Owner.String()] = o
	}
	if owners[0].Owner.String() > owners[1].Owner.String() {
		t.Error("the owners are not in the order of their keys")
	}
	if got, want := byOwner[a.member.String()], list(held{first, 0}, held{first, 3}, held{second, 1}); got.Shares != 3 || got.Bytes == 0 || got.List != want {
		t.Errorf("the first member: %d shares, %d bytes, the hash agrees: %v", got.Shares, got.Bytes, got.List == want)
	}
	if got, want := byOwner[b.member.String()], list(held{other, 2}); got.Shares != 1 || got.List != want {
		t.Errorf("the second member: %d shares, the hash agrees: %v", got.Shares, got.List == want)
	}
	// A share that goes changes the member's hash and the generation, and
	// leaves the other member's as it was.
	if err := s.Remove(a.member, first.sd.Descriptor.StorageIndex, 0, "test"); err != nil {
		t.Fatal(err)
	}
	gen2, owners2, err := s.Inventory()
	if err != nil || gen2 <= gen || len(owners2) != 2 {
		t.Fatalf("after a share went: generation %d after %d, %v", gen2, gen, err)
	}
	for _, o := range owners2 {
		was := byOwner[o.Owner.String()]
		if (o.Owner == a.member) == (o.List == was.List) {
			t.Errorf("%s: the hash changed: %v", o.Owner.Short(), o.List != was.List)
		}
	}
}

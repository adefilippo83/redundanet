package store

import (
	"bytes"
	"testing"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// A member's roots are answered in pages: the devices in the order of
// their keys, as many as fit, always one, and the highest root of each.
func TestRootsInPages(t *testing.T) {
	s, _ := newStore(t)
	var member, other identity.Key
	member[0], other[0] = 1, 9
	dev := func(b byte) identity.Key {
		var k identity.Key
		k[0], k[31] = b, b
		return k
	}
	// Seven devices with a root of 1000 bytes, put in no order, each with
	// an older root that is not the answer.
	for _, b := range []byte{5, 2, 7, 1, 6, 3, 4} {
		for v := uint64(1); v <= 2; v++ {
			if err := s.PutRoot(RootRecord{Member: member, Device: dev(b), Version: v, Envelope: bytes.Repeat([]byte{b * byte(v)}, 1000)}); err != nil {
				t.Fatal(err)
			}
		}
	}
	// Another member's root is in no page of this one.
	if err := s.PutRoot(RootRecord{Member: other, Device: dev(3), Version: 1, Envelope: []byte{1}}); err != nil {
		t.Fatal(err)
	}
	var got []byte
	var pages []int
	var after identity.Key
	for {
		page, more, err := s.RootsPage(member, after, 2500)
		if err != nil {
			t.Fatal(err)
		}
		pages = append(pages, len(page))
		for _, r := range page {
			if r.Member != member || r.Version != 2 || len(r.Envelope) != 1000 || r.Envelope[0] != r.Device[0]*2 {
				t.Fatalf("a root in a page: %+v", r)
			}
			got = append(got, r.Device[0])
		}
		if !more {
			break
		}
		if len(page) == 0 {
			t.Fatal("an empty page with more to follow")
		}
		after = page[len(page)-1].Device
	}
	if !bytes.Equal(got, []byte{1, 2, 3, 4, 5, 6, 7}) || len(pages) != 4 || pages[0] != 2 || pages[3] != 1 {
		t.Fatalf("devices %v in pages of %v", got, pages)
	}
	// A root larger than a page is a page by itself.
	if err := s.PutRoot(RootRecord{Member: member, Device: dev(3), Version: 3, Envelope: bytes.Repeat([]byte{6}, 9000)}); err != nil {
		t.Fatal(err)
	}
	page, more, err := s.RootsPage(member, dev(2), 2500)
	if err != nil || len(page) != 1 || page[0].Device != dev(3) || page[0].Version != 3 || len(page[0].Envelope) != 9000 || !more {
		t.Fatalf("a root larger than a page: %d roots, more %v, %v", len(page), more, err)
	}
	// Everything fits a page that is large enough, as Roots answers it.
	page, more, err = s.RootsPage(member, identity.Key{}, 1<<20)
	all, err2 := s.Roots(member)
	if err != nil || err2 != nil || more || len(page) != 7 || len(all) != 7 {
		t.Fatalf("one page: %d and %d roots, more %v, %v %v", len(page), len(all), more, err, err2)
	}
	for i := range page {
		if page[i].Device != all[i].Device || page[i].Version != all[i].Version || !bytes.Equal(page[i].Envelope, all[i].Envelope) {
			t.Fatalf("root %d differs between the page and the whole", i)
		}
	}
	// After the last device, and for a member with none: nothing, and no more.
	for name, q := range map[string][2]identity.Key{"after the last": {member, dev(7)}, "a member with none": {dev(50), {}}} {
		if page, more, err := s.RootsPage(q[0], q[1], 2500); err != nil || len(page) != 0 || more {
			t.Fatalf("%s: %d roots, more %v, %v", name, len(page), more, err)
		}
	}
}

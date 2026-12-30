package collector

import (
	"encoding/json"
	"math/rand"
	"reflect"
	"strings"
	"testing"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// held is an object's holders: a device for each list of share numbers.
func held(sets ...[]uint8) map[identity.Key][]uint8 {
	m := map[identity.Key][]uint8{}
	for i, s := range sets {
		m[key(byte(100+i))] = s
	}
	return m
}

// How safe an object is is how many of the devices that hold it can go,
// whichever they are, and not how many shares of it there are.
func TestWhatAnObjectCanLose(t *testing.T) {
	ten := make([][]uint8, 10)
	for i := range ten {
		ten[i] = []uint8{uint8(i)}
	}
	for _, c := range []struct {
		name string
		k    int
		held map[identity.Key][]uint8
		want int
	}{
		{"2-of-4 on four devices", 2, held([]uint8{0}, []uint8{1}, []uint8{2}, []uint8{3}), 2},
		{"2-of-4 with two shares on one device", 2, held([]uint8{0, 1}, []uint8{2}, []uint8{3}), 1},
		{"2-of-4 short of a share", 2, held([]uint8{0}, []uint8{1}, []uint8{2}), 1},
		{"one share on two devices and one more", 2, held([]uint8{0}, []uint8{0}, []uint8{1}), 0},
		{"one share on two devices and two more", 2, held([]uint8{0}, []uint8{0}, []uint8{1}, []uint8{2}), 1},
		{"as many shares as it takes", 2, held([]uint8{0}, []uint8{1}), 0},
		{"fewer shares than it takes", 2, held([]uint8{0}), -1},
		{"no share", 2, held(), -1},
		{"3-of-10 on ten devices", 3, held(ten...), 7},
		{"3-of-10 on five devices, two shares each", 3, held([]uint8{0, 1}, []uint8{2, 3}, []uint8{4, 5}, []uint8{6, 7}, []uint8{8, 9}), 3},
	} {
		if got := canLose(c.held, c.k); got != c.want {
			t.Errorf("%s: can lose %d, want %d", c.name, got, c.want)
		}
	}
	// Without the devices of one member: what its loss would leave.
	four := held([]uint8{0}, []uint8{1}, []uint8{2}, []uint8{3})
	if got := canLoseWithout(four, 2, map[identity.Key]bool{key(100): true, key(101): true}); got != 0 {
		t.Fatalf("2-of-4 without two of its devices can lose %d, want 0", got)
	}
	if got := canLoseWithout(four, 2, map[identity.Key]bool{key(100): true, key(101): true, key(102): true}); got != -1 {
		t.Fatalf("2-of-4 without three of its devices: %d, want -1", got)
	}
}

// The counts are made for the objects sorted by who holds them, which is
// what makes them quick; they are what asking every object by itself
// gives, for the plain objects and for the ones that are not, on a few
// servers and on more than a word has bits for.
func TestTheCountsAreThoseOfEveryObjectByItself(t *testing.T) {
	for _, servers := range []int{7, 70} {
		rng := rand.New(rand.NewSource(int64(servers)))
		members := map[identity.Key]string{}
		var devs []identity.Key
		for i := 0; i < servers; i++ {
			var k identity.Key
			k[0], k[1], k[31] = 200, byte(i), 1
			devs = append(devs, k)
			members[k] = []string{"north", "south", "east", "west"}[i%4]
		}
		var unlisted identity.Key // a holder the manifest does not list
		unlisted[0] = 250
		var objects []Object
		for i := 0; i < 4000; i++ {
			o := Object{K: 2 + rng.Intn(2), N: 4 + rng.Intn(3), Size: int64(1000 + rng.Intn(5000)), Holders: map[identity.Key][]uint8{}, Tombstoned: rng.Intn(9) == 0}
			shares := rng.Intn(o.N + 2)
			for n := 0; n < shares; n++ {
				dev := devs[rng.Intn(len(devs))]
				if rng.Intn(40) == 0 {
					dev = unlisted
				}
				number := uint8(n)
				if rng.Intn(12) == 0 {
					number = uint8(rng.Intn(o.N)) // a share held twice, or two on one device
				}
				if !containsShare(o.Holders[dev], number) {
					o.Holders[dev] = append(o.Holders[dev], number)
				}
			}
			objects = append(objects, o)
		}
		got := countSafety(objects, members)

		bySpare := map[int]int{}
		sums := map[string]*Without{}
		devices := map[string]map[identity.Key]bool{}
		for dev, m := range members {
			if devices[m] == nil {
				devices[m] = map[identity.Key]bool{}
				sums[m] = &Without{Member: m}
			}
			devices[m][dev] = true
			sums[m].Devices++
		}
		var deleted int64
		for _, o := range objects {
			if o.Tombstoned {
				for _, ns := range o.Holders {
					deleted += o.Size * int64(len(ns))
				}
				continue
			}
			if s := canLose(o.Holders, o.K); s >= 0 {
				bySpare[s]++
			}
			for m, devs := range devices {
				there := false
				for dev := range o.Holders {
					there = there || devs[dev]
				}
				if !there {
					continue
				}
				sums[m].Objects++
				switch canLoseWithout(o.Holders, o.K, devs) {
				case -1:
					sums[m].Unreadable++
				case 0:
					sums[m].NoSpare++
				}
			}
		}
		if !reflect.DeepEqual(got.bySpare, bySpare) {
			t.Fatalf("%d servers: by what they can lose %v, one by one %v", servers, got.bySpare, bySpare)
		}
		if len(got.without) != 4 {
			t.Fatalf("%d servers: %d members, want 4", servers, len(got.without))
		}
		for _, w := range got.without {
			if w != *sums[w.Member] {
				t.Fatalf("%d servers: without %s %+v, one by one %+v", servers, w.Member, w, *sums[w.Member])
			}
			if w.Objects == 0 || w.NoSpare == 0 || w.Unreadable == 0 {
				t.Fatalf("%d servers: the trial has nothing of a kind for %s: %+v", servers, w.Member, w)
			}
		}
		if got.deletedBytes != deleted || deleted == 0 {
			t.Fatalf("%d servers: %d bytes of deleted objects, one by one %d", servers, got.deletedBytes, deleted)
		}
	}
}

func containsShare(ns []uint8, n uint8) bool {
	for _, x := range ns {
		if x == n {
			return true
		}
	}
	return false
}

// twoHomes is the demo network with a storage device of bob's beside
// alice's two.
func twoHomes() (*manifest.Manifest, identity.Key) {
	m := demoManifest()
	nas := key(14)
	m.Storage = append(m.Storage, manifest.StorageDevice{Member: "bob", Device: nas, Name: "nas"})
	return m, nas
}

// The status and the page say how many devices the objects can lose, and
// what the loss of one member's devices would leave. With the storage
// devices of one member only there is nobody to be left with, and the
// page asks no such question.
func TestThePageSaysWhatTheObjectsCanLose(t *testing.T) {
	m, nas := twoHomes()
	w := newWorldWith(t, m, "", "")
	for _, dev := range []identity.Key{falcon, spare, nas} {
		w.heartbeat(dev)
	}
	// Object 1 has a share on each device and its fourth on falcon;
	// object 2 has its three on alice's two devices; object 3 is deleted.
	w.c.RecordShares(identity.Peer{Device: falcon, Member: alice}, &wire.ShareCensus{Generation: 1,
		Added:      []wire.ShareEntry{share(1, 0, alice), share(1, 3, alice), share(2, 0, alice), share(2, 1, alice), share(3, 0, alice)},
		Tombstones: []wire.TombstoneEntry{tombstone(3, alice)}})
	w.report(spare, 1, share(1, 1, alice), share(2, 2, alice))
	w.report(nas, 1, share(1, 2, alice))
	// Object 2 has no safety to count while its shares are still coming
	// in: only object 1 is counted until arriving has passed.
	if g := w.c.Status().Grid; g == nil || g.Arriving != 1 || !reflect.DeepEqual(g.Spare, map[string]int{"1": 1}) ||
		!reflect.DeepEqual(g.Without, []Without{{Member: "alice", Devices: 2, Objects: 1, Unreadable: 1}, {Member: "bob", Devices: 1, Objects: 1, NoSpare: 1}}) {
		t.Fatalf("what the objects can lose while one arrives: %+v", g)
	}
	w.advance(arriving)
	for _, dev := range []identity.Key{falcon, spare, nas} {
		w.heartbeat(dev)
	}
	st := w.c.Status()
	g := st.Grid
	// Object 1: falcon has two of its four shares, so one device may go.
	// Object 2: three shares on two devices, and losing falcon leaves one.
	if g == nil || !reflect.DeepEqual(g.Spare, map[string]int{"1": 1, "0": 1}) {
		t.Fatalf("what the objects can lose: %+v", g)
	}
	// Without alice's two devices one share of object 1 is left and none
	// of object 2. Without bob's, object 1 has three shares on two
	// devices, two of them on falcon: it is read, and can lose no device.
	want := []Without{{Member: "alice", Devices: 2, Objects: 2, Unreadable: 2}, {Member: "bob", Devices: 1, Objects: 1, NoSpare: 1}}
	if !reflect.DeepEqual(g.Without, want) {
		t.Fatalf("without a member: %+v, want %+v", g.Without, want)
	}
	if g.TombstonedBytes != 4096 {
		t.Fatalf("deleted objects still take %d bytes, want 4096", g.TombstonedBytes)
	}
	js, _ := json.Marshal(st)
	for _, s := range []string{`"spare":{"0":1,"1":1}`, `"without":[{"member":"alice","devices":2,"objects":2,"no_spare":0,"unreadable":2}`, `"tombstoned_bytes":4096`} {
		if !strings.Contains(string(js), s) {
			t.Fatalf("status.json lacks %s:\n%s", s, js)
		}
	}
	page, err := w.c.render(st)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"can lose any 1 storage device and still be read", "Can lose none", "If every storage device of one member were lost at once", `<span class="bad">2</span>`} {
		if !strings.Contains(string(page), s) {
			t.Fatalf("the page lacks %q", s)
		}
	}
	if strings.Contains(string(page), " style=") || strings.Contains(string(page), "<script") || strings.Contains(string(page), "%!") {
		t.Fatal("the page has an inline style, a script or a formatting error")
	}

	// One member's storage devices: the same counts, and no question.
	w = newWorld(t, "")
	w.heartbeat(falcon)
	w.heartbeat(spare)
	w.report(falcon, 1, share(1, 0, alice), share(1, 1, alice))
	w.report(spare, 1, share(1, 2, alice), share(1, 3, alice))
	st = w.c.Status()
	if st.Grid == nil || st.Grid.Spare["1"] != 1 || len(st.Grid.Without) != 0 {
		t.Fatalf("one member's devices: %+v", st.Grid)
	}
	if page, err = w.c.render(st); err != nil || strings.Contains(string(page), "of one member were lost") {
		t.Fatalf("the page asks what the loss of the only member with storage would leave: %v", err)
	}
}

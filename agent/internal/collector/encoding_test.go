package collector

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// as is a share entry that says another k and n than share's 2-of-4.
func as(e wire.ShareEntry, k, n uint8) wire.ShareEntry {
	e.K, e.N = k, n
	return e
}

// threeServers is the demo manifest with 2-of-4 and a third server.
func threeServers(from *manifest.Encoding) *manifest.Manifest {
	m := demoManifest()
	m.Network.Encoding = manifest.Encoding{K: 2, N: 4}
	if from != nil {
		m.Network.EncodingTransition = &manifest.Transition{From: *from, To: m.Network.Encoding, Deadline: "2026-12-01"}
	}
	m.Storage = append(m.Storage, manifest.StorageDevice{Member: "bob", Device: third, Name: "third"})
	return m
}

// The k and the n of an object are what most of the servers that hold
// it say, a vote a server: a row that says another pair, or a share
// number the pair has no room for, is left out and the object is counted
// with the conflicts. Where no majority says one pair the object is not
// counted as placed.
func TestTheServersSayAnObjectsEncoding(t *testing.T) {
	w := newWorldWith(t, threeServers(nil), "", "")
	for _, dev := range []identity.Key{falcon, spare, third} {
		w.heartbeat(dev)
	}
	// Object 1: one server of three says another pair on its rows.
	// Object 2: one server reports a share number the pair has no room
	// for, beside one that it has.
	// Object 3: every row says the same pair, which is not the
	// network's: it is taken as said.
	// Object 4: two of three servers each say two pairs, and so have no
	// vote: no majority says one.
	// Object 5: as object 1, and the rows of the server that says
	// another pair would have completed it.
	odd := share(2, 3, alice)
	odd.Number = 9
	w.report(falcon, 1,
		share(1, 0, alice), share(1, 1, alice),
		share(2, 0, alice), share(2, 1, alice),
		as(share(3, 0, alice), 2, 3), as(share(3, 1, alice), 2, 3),
		share(4, 0, alice), share(4, 1, alice),
		share(5, 0, alice), share(5, 1, alice))
	w.report(spare, 1,
		share(1, 2, alice), share(1, 3, alice),
		share(2, 2, alice),
		as(share(3, 2, alice), 2, 3),
		share(4, 2, alice), as(share(4, 3, alice), 1, 4),
		share(5, 2, alice))
	w.report(third, 1,
		as(share(1, 0, alice), 1, 4), as(share(1, 1, alice), 1, 4),
		share(2, 3, alice), odd,
		share(4, 3, alice), as(share(4, 0, alice), 1, 4),
		as(share(5, 3, alice), 1, 4))
	objs, grid := objectsBySI(t, w)

	o := objs[1]
	if o.K != 2 || o.N != 4 || !o.Conflict || len(o.Holders[third]) != 0 || len(o.Shares) != 4 || o.Spread != 2 || o.Placed {
		t.Fatalf("an object one server of three says another pair for: %+v", o)
	}
	o = objs[2]
	if o.K != 2 || o.N != 4 || !o.Conflict || len(o.Holders[third]) != 1 || len(o.Shares) != 4 || !o.Placed {
		t.Fatalf("an object with a share number its pair has no room for: %+v", o)
	}
	o = objs[3]
	if o.K != 2 || o.N != 3 || o.Conflict || len(o.Shares) != 3 || len(o.Missing) != 0 {
		t.Fatalf("an object every row says the same pair for: %+v", o)
	}
	o = objs[4]
	if o.K != 2 || o.N != 4 || !o.Conflict || len(o.Shares) != 4 || o.Spread != 3 || o.Placed {
		t.Fatalf("an object no majority says one pair for: %+v", o)
	}
	o = objs[5]
	if o.K != 2 || o.N != 4 || !o.Conflict || len(o.Shares) != 3 || len(o.Missing) != 1 || o.Missing[0] != 3 || o.Placed {
		t.Fatalf("an object a row under another pair would have completed: %+v", o)
	}
	if grid.Conflicts != 4 {
		t.Fatalf("the conflicts counted: %+v", grid)
	}
}

// Where as many servers say one pair as another, the network's own
// encoding comes first, then the one a transition retires, then any
// that is an encoding at all, the one with more shares and then the one
// read from fewer.
func TestWhichEncodingWhereTheServersAreSplit(t *testing.T) {
	for _, c := range []struct {
		name   string
		from   *manifest.Encoding
		a, b   [2]uint8
		wantK  int
		wantN  int
		placed bool
	}{
		{"the network's against another", nil, [2]uint8{3, 10}, [2]uint8{2, 4}, 2, 4, false},
		{"the network's against the one a transition retires", &manifest.Encoding{K: 2, N: 3}, [2]uint8{2, 3}, [2]uint8{2, 4}, 2, 4, false},
		{"the one a transition retires against another", &manifest.Encoding{K: 2, N: 3}, [2]uint8{1, 200}, [2]uint8{2, 3}, 2, 3, false},
		{"more shares", nil, [2]uint8{1, 3}, [2]uint8{1, 5}, 1, 5, false},
		{"read from fewer", nil, [2]uint8{2, 5}, [2]uint8{1, 5}, 1, 5, false},
		{"an encoding against none", nil, [2]uint8{0, 9}, [2]uint8{1, 2}, 1, 2, false},
	} {
		for _, turned := range []bool{false, true} {
			w := newWorldWith(t, threeServers(c.from), "", "")
			w.heartbeat(falcon)
			w.heartbeat(spare)
			a, b := c.a, c.b
			if turned {
				a, b = b, a
			}
			w.report(falcon, 1, as(share(1, 0, alice), a[0], a[1]))
			w.report(spare, 1, as(share(1, 1, alice), b[0], b[1]))
			objs, _ := objectsBySI(t, w)
			if o := objs[1]; o.K != c.wantK || o.N != c.wantN || !o.Conflict || o.Placed != c.placed || len(o.Shares) != 1 {
				t.Errorf("%s (turned %v): %+v", c.name, turned, o)
			}
		}
	}
}

// The size of an object's share is what the servers say, and where they
// say different sizes the middle one of each server's largest, the
// lower of two: one server does not make an object too large to place.
func TestOneServerDoesNotSayHowLargeAnObjectIs(t *testing.T) {
	w := newWorldWith(t, threeServers(nil), "", "")
	for _, dev := range []identity.Key{falcon, spare, third} {
		w.heartbeat(dev)
	}
	large := func(e wire.ShareEntry) wire.ShareEntry { e.Size = 1 << 40; return e }
	w.report(falcon, 1, share(1, 0, alice), share(2, 0, alice))
	w.report(spare, 1, share(1, 1, alice), large(share(2, 1, alice)))
	w.report(third, 1, large(share(1, 2, alice)), large(share(1, 3, alice)))
	objs, _ := objectsBySI(t, w)
	if o := objs[1]; o.Size != 4096 || len(o.Shares) != 4 {
		t.Fatalf("an object one server of three says is large: %+v", o)
	}
	if o := objs[2]; o.Size != 4096 {
		t.Fatalf("an object one server of two says is large: %+v", o)
	}
}

// An object under an encoding the network does not repair is planned
// nothing, and the hub's log says how many there are when that number
// changes, not at every look.
func TestNoRepairUnderAnEncodingTheNetworkDoesNotRepair(t *testing.T) {
	sw := newSchedulerWorld(t, []manifest.Hub{{Name: "hub"}}, nil)
	var log bytes.Buffer
	sw.c.log = slog.New(slog.NewTextHandler(&log, nil))
	sw.online(100<<30, falcon, spare, third)
	// Object 1 under 1-of-3, which stores more for each byte than the
	// network's 2-of-4; object 2 under 2-of-3, which asks no more of it;
	// object 3 under the network's own.
	sw.report(falcon, 1,
		as(share(1, 0, alice), 1, 3),
		as(share(2, 0, alice), 2, 3), as(share(2, 1, alice), 2, 3),
		share(3, 0, alice), share(3, 1, alice))
	sw.advance(25 * time.Hour)
	sw.online(100<<30, falcon, spare, third)
	ctx := context.Background()
	sw.c.Schedule(ctx)
	got := map[byte]bool{}
	for _, tk := range sw.tasks() {
		got[tk.StorageIndex[0]] = true
	}
	if len(got) != 2 || !got[2] || !got[3] {
		t.Fatalf("the objects that were planned a repair: %v", got)
	}
	const line = "under an encoding this network does not repair"
	if n := strings.Count(log.String(), line); n != 1 || !strings.Contains(log.String(), "objects=1") {
		t.Fatalf("the log after the first look says it %d times:\n%s", n, log.String())
	}
	for range 3 {
		sw.advance(time.Minute)
		sw.online(100<<30, falcon, spare, third)
		sw.c.Schedule(ctx)
	}
	if n := strings.Count(log.String(), line); n != 1 {
		t.Fatalf("the log after more looks says it %d times:\n%s", n, log.String())
	}
	if len(sw.tasks()) != 2 {
		t.Fatalf("tasks after more looks: %d", len(sw.tasks()))
	}
}

// A repair plan gives a server no more share numbers of an object than
// the server that stores takes from a repair.
func TestAPlanGivesAServerWhatItTakes(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	devs := []identity.Key{key(31), key(32), key(33), key(34), key(35), key(36), key(37)}
	var si [16]byte
	si[0] = 7
	// A 2-of-4 object of which two servers are left with a share each,
	// on a network that lists seven and has three more on line.
	o := Object{StorageIndex: si, Owner: alice, K: 2, N: 4, Size: 4096, Need: "repair", Readable: true, Target: 4,
		Shares: []uint8{0, 1}, Missing: []uint8{2, 3}, Holders: map[identity.Key][]uint8{devs[0]: {0}, devs[1]: {1}}}
	input := func(live int, per func(k, n int) int) planInput {
		in := planInput{now: now, objects: []Object{o}, servers: live, listed: len(devs), perServer: per,
			targets: map[identity.Key]*target{}, running: map[objectKey]bool{}, perWorker: map[identity.Key]int{}, notBefore: map[objectKey]time.Time{}, failed: map[objectKey]int{}}
		for _, d := range devs[:live] {
			in.targets[d] = &target{dev: d, room: 1 << 40}
			in.workers = append(in.workers, d)
		}
		return in
	}
	seven := &manifest.Manifest{Network: manifest.Network{Encoding: manifest.Encoding{K: 2, N: 4}}, Storage: make([]manifest.StorageDevice, 7)}
	// Three servers on line, of which two hold a share: by the servers
	// on line alone a server would take two, and one of the missing
	// numbers would go to a server that holds one already.
	out := plan(input(3, nil))
	second := func(p planOutput) bool {
		for _, s := range p.tasks[0].shares {
			if len(o.Holders[s.Server]) > 0 {
				return true
			}
		}
		return false
	}
	if len(out.tasks) != 1 || len(out.tasks[0].shares) != 2 || !second(out) {
		t.Fatalf("the plan by the servers on line alone: %+v", out)
	}
	// With the network's word a server takes one: one number goes to
	// the server that holds nothing, and the other has no place yet.
	out = plan(input(3, seven.PerServer))
	if len(out.tasks) != 1 || len(out.tasks[0].shares) != 1 || out.tasks[0].shares[0].Server != devs[2] {
		t.Fatalf("the plan with what a server takes: %+v", out)
	}
	// With five on line both numbers have a server of their own.
	out = plan(input(5, seven.PerServer))
	if len(out.tasks) != 1 || len(out.tasks[0].shares) != 2 || out.tasks[0].shares[0].Server == out.tasks[0].shares[1].Server || second(out) {
		t.Fatalf("the plan with five servers on line: %+v", out)
	}
}

// An object waits after a task that failed, twice as long for each one
// that failed before it in the last hours and never longer than
// retryAtMost; and the objects none of whose tasks failed are planned
// before the others, so a worker is free for what can be repaired.
func TestAnObjectWhoseTasksFailWaitsLongerAndComesLast(t *testing.T) {
	for failed, want := range map[int]time.Duration{0: 10 * time.Minute, 1: 10 * time.Minute, 2: 20 * time.Minute, 3: 40 * time.Minute,
		4: 80 * time.Minute, 5: 160 * time.Minute, 6: 3 * time.Hour, 7: 3 * time.Hour, 60: 3 * time.Hour, 1 << 30: 3 * time.Hour} {
		if got := retryWait(failed); got != want {
			t.Errorf("the wait after %d failed tasks: %v, want %v", failed, got, want)
		}
	}
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	devs := []identity.Key{key(31), key(32), key(33), key(34)}
	object := func(b byte) Object {
		var si [16]byte
		si[0] = b
		return Object{StorageIndex: si, Owner: alice, K: 2, N: 4, Size: 4096, Need: "repair", Readable: true, Target: 4,
			Shares: []uint8{0, 1, 2}, Missing: []uint8{3}, Holders: map[identity.Key][]uint8{devs[0]: {0}, devs[1]: {1}, devs[2]: {2}}}
	}
	// One worker with room for one more task, and two objects due: the
	// first in the table is one whose tasks failed.
	again, fresh := object(1), object(2)
	in := planInput{now: now, objects: []Object{again, fresh}, servers: 4, listed: 4,
		targets: map[identity.Key]*target{}, workers: []identity.Key{devs[3]}, running: map[objectKey]bool{},
		perWorker: map[identity.Key]int{devs[3]: tasksPerWorker - 1}, notBefore: map[objectKey]time.Time{again.key(): now.Add(-time.Minute)}, failed: map[objectKey]int{again.key(): 2}}
	for _, d := range devs {
		in.targets[d] = &target{dev: d, room: 1 << 40}
	}
	out := plan(in)
	if len(out.tasks) != 1 || out.tasks[0].obj.StorageIndex != fresh.StorageIndex {
		t.Fatalf("the object that was planned with one worker free: %+v", out.tasks)
	}

	// On a hub: the wait after each failure is the one above.
	sw := newSchedulerWorld(t, []manifest.Hub{{Name: "hub"}}, nil)
	sw.online(100<<30, falcon, spare, third)
	sw.report(falcon, 1, share(3, 0, alice), share(3, 1, alice))
	sw.advance(25 * time.Hour)
	ctx := context.Background()
	look := func() int {
		sw.online(100<<30, falcon, spare, third)
		sw.c.Schedule(ctx)
		return len(sw.tasks())
	}
	fail := func() {
		tasks := sw.tasks()
		sw.c.RecordTaskReport(identity.Peer{Device: tasks[len(tasks)-1].Worker, Member: alice}, &wire.TaskReport{ID: tasks[len(tasks)-1].ID, Failed: "a server refused the share"})
	}
	if look() != 1 {
		t.Fatalf("the first task: %d", len(sw.tasks()))
	}
	for i, wait := range []time.Duration{10 * time.Minute, 20 * time.Minute, 40 * time.Minute} {
		fail()
		sw.advance(wait - time.Minute)
		if n := look(); n != i+1 {
			t.Fatalf("after %d failed tasks the object was tried again within %v: %d tasks", i+1, wait-time.Minute, n)
		}
		sw.advance(2 * time.Minute)
		if n := look(); n != i+2 {
			t.Fatalf("after %d failed tasks the object was not tried again after %v: %d tasks", i+1, wait+time.Minute, n)
		}
	}
}

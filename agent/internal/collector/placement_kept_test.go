package collector

import (
	"database/sql"
	"fmt"
	"math/rand"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// keyOf is a key made of a label and a number, for tables made at random.
func keyOf(label byte, i int) identity.Key {
	var k identity.Key
	k[0], k[1], k[31] = label, byte(i), byte(i*7+1)
	return k
}

// randomTable fills a table at random from a seed: a few servers and
// owners, objects under a small pool of storage indexes so that two
// owners meet under one, shares held once, twice or not at all, servers
// that disagree on a descriptor or on the encoding, tombstones that fit
// an object and ones that do not, and a history for most objects. It
// answers the servers it made.
func randomTable(t *testing.T, p *placement, seed int64, now time.Time) []identity.Key {
	t.Helper()
	rng := rand.New(rand.NewSource(seed))
	var devices, owners []identity.Key
	for i := 0; i < 2+rng.Intn(6); i++ {
		devices = append(devices, keyOf('d', i))
	}
	for i := 0; i < 1+rng.Intn(4); i++ {
		owners = append(owners, keyOf('o', i))
	}
	encodings := [][2]int{{2, 4}, {2, 4}, {2, 4}, {1, 2}, {2, 3}, {3, 5}}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := p.db.Exec(q, args...); err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
	}
	for o := 0; o < rng.Intn(60); o++ {
		var si [16]byte
		si[0], si[15] = byte(rng.Intn(24)), byte(rng.Intn(2))
		owner := owners[rng.Intn(len(owners))]
		enc := encodings[rng.Intn(len(encodings))]
		var dhash [32]byte
		dhash[0], dhash[1] = si[0], owner[1]
		for n := 0; n < enc[1]+rng.Intn(2); n++ {
			// A share number on no server, on one, or on two.
			for copies := rng.Intn(3); copies > 0; copies-- {
				dev := devices[rng.Intn(len(devices))]
				h, k, nn := dhash, enc[0], enc[1]
				if rng.Intn(12) == 0 {
					h[2] = byte(1 + rng.Intn(2)) // a server that names another descriptor
				}
				if rng.Intn(30) == 0 {
					k, nn = 1, 2 // or another encoding
				}
				exec(`INSERT OR REPLACE INTO shares (device, si, n, owner, size, k, nn, dhash) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
					dev[:], si[:], n%256, owner[:], 100+rng.Intn(9000), k, nn, h[:])
			}
		}
		for _, dev := range devices {
			if rng.Intn(9) == 0 {
				h := dhash
				if rng.Intn(4) == 0 {
					h[2] = 9 // a tombstone for a descriptor nobody holds
				}
				exec(`INSERT OR REPLACE INTO tombstones (device, si, owner, dhash, purged) VALUES (?, ?, ?, ?, ?)`, dev[:], si[:], owner[:], h[:], rng.Intn(2))
			}
		}
		if rng.Intn(8) != 0 {
			// Changed between a minute and two days ago: still arriving
			// or at the edge of it, within the quiescence window, at its
			// edge, or out of it.
			ago := []time.Duration{time.Minute, arriving - time.Second, arriving, 23 * time.Hour, quiescence - time.Second, quiescence, quiescence + time.Second, 47 * time.Hour}[rng.Intn(8)]
			exec(`INSERT OR REPLACE INTO objects_owned (owner, si, first_seen, last_change, reached) VALUES (?, ?, ?, ?, ?)`,
				owner[:], si[:], now.Add(-72*time.Hour).Unix(), now.Add(-ago).Unix(), rng.Intn(3) == 0)
		}
	}
	return devices
}

// reached is the history's word on which objects were once fully placed,
// in the table's order.
func reached(t *testing.T, p *placement) []string {
	t.Helper()
	rows, err := p.db.Query(`SELECT hex(owner), hex(si), reached FROM objects_owned ORDER BY owner, si`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var owner, si string
		var r int
		if err := rows.Scan(&owner, &si, &r); err != nil {
			t.Fatal(err)
		}
		out = append(out, fmt.Sprint(owner, " ", si, " ", r))
	}
	return out
}

// The computation that reads the table once says of every table what the
// one before it said: the same objects in the same order with the same
// shares, holders, needs and history, the same summary, the same usage,
// and it notes the same objects as placed for the first time. Held to
// that on tables made at random, with servers that count and servers
// that do not, with and without a change of encoding, before and after
// its deadline.
func TestOneReadingSaysWhatTwoSaid(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	tables, objects, withConflicts, withTombstones, quiescing, repairs, conversions := 0, 0, 0, 0, 0, 0, 0
	for seed := int64(1); seed <= 800; seed++ {
		was, is := openOrFail(t), openOrFail(t)
		devices := randomTable(t, was, seed, now)
		randomTable(t, is, seed, now)
		rng := rand.New(rand.NewSource(seed * 7919))
		alive := map[identity.Key]bool{}
		for _, d := range devices {
			if rng.Intn(5) != 0 {
				alive[d] = true
			}
		}
		if rng.Intn(10) == 0 {
			alive[keyOf('d', 99)] = true // a server that counts and reported nothing
		}
		servers := len(alive)
		enc := manifest.Encoding{K: 2, N: 4}
		var conv *manifest.Transition
		var old *manifest.Encoding
		counting := false
		if rng.Intn(3) == 0 {
			deadline := now.AddDate(0, 0, []int{-3, -1, 0, 5}[rng.Intn(4)])
			conv = &manifest.Transition{From: manifest.Encoding{K: 1, N: 2}, To: enc, Deadline: deadline.Format("2006-01-02")}
			from := conv.From
			old = &from
			// The deadline is the end of its day.
			if d, err := conv.DeadlineTime(); err == nil && !now.Before(d) {
				counting = true
			}
			conversions++
		}

		wantObjects, wantGrid, err := was.computeReference(now, alive, servers, enc, conv)
		if err != nil {
			t.Fatal(err)
		}
		gotObjects, gotGrid, err := is.compute(now, alive, servers, enc, conv)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(gotObjects, wantObjects) {
			t.Fatalf("seed %d: the objects differ.\nwas: %+v\nis:  %+v", seed, wantObjects, gotObjects)
		}
		if !reflect.DeepEqual(gotGrid, wantGrid) {
			t.Fatalf("seed %d: the summary differs.\nwas: %+v\nis:  %+v", seed, wantGrid, gotGrid)
		}
		if got, want := reached(t, is), reached(t, was); !reflect.DeepEqual(got, want) {
			t.Fatalf("seed %d: what was noted as placed for the first time differs.\nwas: %v\nis:  %v", seed, want, got)
		}
		// The usage: from the same reading, and asked of the database.
		wb, wo, wn, won, err := was.usageReference(old, counting)
		if err != nil {
			t.Fatal(err)
		}
		for _, how := range []string{"from the reading", "from the database"} {
			if how == "from the database" {
				is.last = nil
			}
			b, o, n, on, err := is.usage(old, counting)
			if err != nil || !reflect.DeepEqual(b, wb) || !reflect.DeepEqual(o, wo) || !reflect.DeepEqual(n, wn) || !reflect.DeepEqual(on, won) {
				t.Fatalf("seed %d: the usage %s differs (%v).\nwas: %v %v %v %v\nis:  %v %v %v %v", seed, how, err, wb, wo, wn, won, b, o, n, on)
			}
		}
		// And again, which now reads the table a second time since the
		// kept one was dropped above, and then not at all.
		for i := 0; i < 2; i++ {
			again, grid, err := is.compute(now, alive, servers, enc, conv)
			wantAgain, wantGridAgain, _ := was.computeReference(now, alive, servers, enc, conv)
			if err != nil || !reflect.DeepEqual(again, wantAgain) || !reflect.DeepEqual(grid, wantGridAgain) {
				t.Fatalf("seed %d: asked again, time %d, it says something else (%v)", seed, i+1, err)
			}
		}
		if is.passes != 2 {
			t.Fatalf("seed %d: the table was read %d times for three computations of which the last two are of the same table", seed, is.passes)
		}
		tables++
		objects += len(wantObjects)
		for _, o := range wantObjects {
			if o.Conflict {
				withConflicts++
			}
			if o.Tombstoned {
				withTombstones++
			}
			switch o.Need {
			case "quiescing":
				quiescing++
			case "repair":
				repairs++
			}
		}
		_ = was.close()
		_ = is.close()
	}
	// The tables were worth the comparing.
	if objects < 5000 || withConflicts < 100 || withTombstones < 100 || quiescing < 100 || repairs < 500 || conversions < 100 {
		t.Errorf("%d tables: %d objects, %d with a conflict, %d deleted, %d quiescing, %d to repair, %d tables with a change of encoding", tables, objects, withConflicts, withTombstones, quiescing, repairs, conversions)
	}
	t.Logf("%d tables: %d objects, %d with a conflict, %d deleted, %d quiescing, %d to repair, %d tables with a change of encoding", tables, objects, withConflicts, withTombstones, quiescing, repairs, conversions)
}

func openOrFail(t *testing.T) *placement {
	t.Helper()
	p, err := openPlacement("")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// A computation is kept and answered again while nothing it was made of
// has changed, and made anew as soon as anything has: the table, the
// servers that count, the manifest's encoding, or the clock where an
// object grows out of its quiescence window.
func TestAComputationIsKeptWhileItStands(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	p := openOrFail(t)
	defer p.close()
	a, b, c := keyOf('d', 1), keyOf('d', 2), keyOf('d', 3)
	owner := keyOf('o', 1)
	alive := map[identity.Key]bool{a: true, b: true}
	enc := manifest.Encoding{K: 2, N: 4}
	report := func(dev identity.Key, gen uint64, at time.Time, entries ...wire.ShareEntry) {
		t.Helper()
		if err := p.apply(dev, &wire.ShareCensus{Since: gen - 1, Generation: gen, Added: entries}, at); err != nil {
			t.Fatal(err)
		}
	}
	// Object 1 is fully placed; object 2 has three of four numbers and
	// was last changed 23 hours ago: it quiesces for another hour. Object
	// 3 has one share and was changed an hour after it: it quiesces for
	// two.
	report(a, 1, now.Add(-23*time.Hour), share(1, 0, owner), share(1, 1, owner), share(2, 0, owner), share(2, 1, owner))
	report(b, 1, now.Add(-23*time.Hour), share(1, 2, owner), share(1, 3, owner), share(2, 2, owner))
	report(c, 1, now.Add(-22*time.Hour), share(3, 0, owner))
	alive[c] = true
	ask := func(at time.Time, alive map[identity.Key]bool, servers int, enc manifest.Encoding, conv *manifest.Transition) (map[byte]Object, *Grid) {
		t.Helper()
		objs, grid, err := p.compute(at, alive, servers, enc, conv)
		if err != nil {
			t.Fatal(err)
		}
		out := map[byte]Object{}
		for _, o := range objs {
			out[o.StorageIndex[0]] = o
		}
		return out, grid
	}
	read := func(what string, want int) {
		t.Helper()
		if p.passes != want {
			t.Fatalf("%s: the table was read %d times, and it should have been %d", what, p.passes, want)
		}
	}

	objs, grid := ask(now, alive, 2, enc, nil)
	read("the first computation", 1)
	if !objs[1].Placed || objs[2].Need != "quiescing" || objs[3].Need != "quiescing" || grid.Placed != 1 || grid.Quiescing != 2 || grid.Objects != 3 {
		t.Fatalf("the first computation: %+v, %+v", objs, grid)
	}
	// It noted object 1 as placed for the first time, which is a write of
	// its own and does not undo it.
	objs, again := ask(now.Add(time.Minute), alive, 2, enc, nil)
	read("asked again a minute later", 1)
	if !objs[1].Reached || objs[2].Need != "quiescing" || !reflect.DeepEqual(again, grid) {
		t.Fatalf("the kept computation: %+v, %+v", objs, again)
	}
	// What is handed out of it is the caller's to add to: the next one is
	// as it was.
	again.Placed, again.RepairRunning, again.Copies["4"], again.Copies["9"] = 99, 7, 99, 1
	if _, third := ask(now.Add(2*time.Minute), alive, 2, enc, nil); third.Placed != 1 || third.RepairRunning != 0 || third.Copies["4"] != 1 || third.Copies["3"] != 1 || third.Copies["1"] != 1 || len(third.Copies) != 3 {
		t.Fatalf("a summary a caller changed changed the kept one: %+v", third)
	}
	read("asked a third time", 1)
	// The usage comes from the same reading while the table is as it was.
	if bytes, _, objects, _, err := p.usage(nil, false); err != nil || bytes[owner] != 8*4096 || objects[owner] != 3 {
		t.Fatalf("the usage of the kept computation: %v %v %v", bytes, objects, err)
	}

	// The clock: a second before object 2 is due it stands, and at the
	// moment it is due it is made anew, and the object needs repair.
	due := now.Add(time.Hour)
	if objs, _ := ask(due.Add(-time.Second), alive, 2, enc, nil); objs[2].Need != "quiescing" {
		t.Fatalf("a second before it is due: %+v", objs[2])
	}
	read("a second before an object is due", 1)
	objs, grid = ask(due, alive, 2, enc, nil)
	read("when the first object is due", 2)
	if objs[2].Need != "repair" || objs[3].Need != "quiescing" || grid.Repair != 1 || grid.Quiescing != 1 {
		t.Fatalf("when the first is due: %+v, %+v, %+v", objs[2], objs[3], grid)
	}
	// The other is due an hour later, and not before. It has one share of
	// a 2-of-4 object: nothing can rebuild it.
	if objs, _ := ask(due.Add(time.Hour-time.Second), alive, 2, enc, nil); objs[3].Need != "quiescing" {
		t.Fatalf("a second before the second is due: %+v", objs[3])
	}
	read("a second before the second object is due", 2)
	if objs, grid := ask(due.Add(time.Hour), alive, 2, enc, nil); objs[3].Need != "repair" || grid.Quiescing != 0 || grid.Repair != 1 || grid.BeyondRepair != 1 {
		t.Fatalf("when the second is due: %+v, %+v", objs[3], grid)
	}
	read("when the second object is due", 3)
	// Nothing quiesces any more: time alone changes nothing from here.
	ask(due.Add(100*24*time.Hour), alive, 2, enc, nil)
	read("a hundred days later with nothing written", 3)
	// A clock that went back is not trusted with what was kept.
	ask(due.Add(-time.Hour), alive, 2, enc, nil)
	read("with the clock an hour back", 4)
	later := due.Add(2 * time.Hour)
	ask(later, alive, 2, enc, nil)
	read("with the clock forward again", 5)
	// From here on the tests of what counts go by two servers.
	delete(alive, c)
	ask(later, alive, 2, enc, nil)
	read("without the third server", 6)

	// From here on what counts is whether the table is read again: once
	// more, or not.
	seen := p.passes
	step := func(what string, reads int) {
		t.Helper()
		if p.passes != seen+reads {
			t.Fatalf("%s: the table was read %d more times, and it should have been %d", what, p.passes-seen, reads)
		}
		seen = p.passes
	}

	// The servers that count: another one, one fewer, and as many under
	// another number.
	ask(later, map[identity.Key]bool{a: true, b: true, c: true}, 3, enc, nil)
	step("with a third server that counts", 1)
	if objs, _ := ask(later, map[identity.Key]bool{a: true}, 1, enc, nil); len(objs[1].Shares) != 2 || objs[1].Placed {
		t.Fatalf("with one server that counts: %+v", objs[1])
	}
	step("with one server that counts", 1)
	ask(later, map[identity.Key]bool{a: true, b: false}, 1, enc, nil)
	step("with a server named as not counting", 0)
	ask(later, map[identity.Key]bool{a: true}, 2, enc, nil)
	step("with the same servers and another number of them", 1)
	ask(later, alive, 2, enc, nil)
	step("back to the two", 1)

	// The manifest: another encoding, a transition, another transition,
	// and its deadline passing. The clock only goes forward here, so that
	// nothing but what is named makes a reading.
	ask(later, alive, 2, manifest.Encoding{K: 2, N: 3}, nil)
	step("with another encoding", 1)
	conv := &manifest.Transition{From: manifest.Encoding{K: 1, N: 2}, To: enc, Deadline: "2026-12-09"}
	_, grid = ask(later, alive, 2, enc, conv)
	step("with a transition", 1)
	if grid.Conversion == nil || grid.Conversion.Counting || grid.Conversion.Deadline != "2026-12-09" {
		t.Fatalf("a transition before its deadline: %+v", grid.Conversion)
	}
	// The collector takes the old copies out of the conversion's count:
	// that is its own copy.
	grid.Conversion.Objects, grid.Conversion.OldCopies = 0, 5
	if _, next := ask(later.Add(time.Hour), alive, 2, enc, conv); next.Conversion.Objects != 2 || next.Conversion.OldCopies != 0 {
		t.Fatalf("a conversion a caller changed changed the kept one: %+v", next.Conversion)
	}
	step("the same transition an hour later", 0)
	// The same transition, written again, is the same.
	same := *conv
	ask(later.Add(time.Hour), alive, 2, enc, &same)
	step("the same transition from another copy of the manifest", 0)
	other := *conv
	other.Deadline = "2026-12-20"
	if _, grid = ask(later.Add(time.Hour), alive, 2, enc, &other); grid.Conversion.Deadline != "2026-12-20" {
		t.Fatalf("a transition with another deadline: %+v", grid.Conversion)
	}
	step("with another deadline", 1)
	other = *conv
	other.From = manifest.Encoding{K: 2, N: 3}
	if _, grid = ask(later.Add(time.Hour), alive, 2, enc, &other); grid.Conversion.From != "2-of-3" {
		t.Fatalf("a transition from another encoding: %+v", grid.Conversion)
	}
	step("with another encoding to leave", 1)
	other = *conv
	other.To = manifest.Encoding{K: 3, N: 5}
	if _, grid = ask(later.Add(time.Hour), alive, 2, enc, &other); grid.Conversion.To != "3-of-5" {
		t.Fatalf("a transition to another encoding: %+v", grid.Conversion)
	}
	step("with another encoding to reach", 1)
	ask(later.Add(time.Hour), alive, 2, enc, conv)
	step("with the transition as it was", 1)
	// The deadline is the end of its day: a second before that the kept
	// one stands, and at it the old encoding's shares count again.
	if _, grid = ask(time.Date(2026, 12, 9, 23, 59, 59, 0, time.UTC), alive, 2, enc, conv); grid.Conversion.Counting {
		t.Fatalf("a transition a second before its deadline: %+v", grid.Conversion)
	}
	step("a second before the transition's deadline", 0)
	end := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	if _, grid = ask(end, alive, 2, enc, conv); !grid.Conversion.Counting {
		t.Fatalf("a transition at its deadline: %+v", grid.Conversion)
	}
	step("when the transition's deadline has passed", 1)
	ask(end, alive, 2, enc, nil)
	step("without the transition", 1)

	// The table: a share that arrives, a census that changes nothing but
	// is one, a server forgotten, and a write past this program's own
	// functions.
	report(b, 2, end, share(2, 3, owner))
	objs, _ = ask(end, alive, 2, enc, nil)
	step("after a share arrived", 1)
	if !objs[2].Placed {
		t.Fatalf("after its last share arrived: %+v", objs[2])
	}
	ask(end, alive, 2, enc, nil)
	step("asked again", 0)
	// Nine shares on three servers, of which one does not count for the
	// placement and counts for the usage: its bytes are on its disk.
	if bytes, _, objects, _, err := p.usage(nil, false); err != nil || bytes[owner] != 9*4096 || objects[owner] != 3 {
		t.Fatalf("the usage after a share arrived: %v %v %v", bytes, objects, err)
	}
	if err := p.apply(a, &wire.ShareCensus{Since: 1, Generation: 2}, end); err != nil {
		t.Fatal(err)
	}
	ask(end, alive, 2, enc, nil)
	step("after a census with nothing in it", 1)
	if err := p.forget(b); err != nil {
		t.Fatal(err)
	}
	if objs, _ := ask(end, alive, 2, enc, nil); len(objs[1].Shares) != 2 {
		t.Fatalf("after a server was forgotten: %+v", objs[1])
	}
	step("after a server was forgotten", 1)
	if _, err := p.db.Exec(`DELETE FROM shares WHERE n = 1`); err != nil {
		t.Fatal(err)
	}
	if objs, _ := ask(end, alive, 2, enc, nil); len(objs[1].Shares) != 1 {
		t.Fatalf("after a write past the program's own functions: %+v", objs[1])
	}
	step("after a write past the program's own functions", 1)
	// The usage of a table that changed since the kept computation is
	// asked of the database, not taken from what was kept: one share of
	// object 1 is left, and the one of object 3.
	two := [16]byte{2}
	if _, err := p.db.Exec(`DELETE FROM shares WHERE n = 0 AND si = ?`, two[:]); err != nil {
		t.Fatal(err)
	}
	if bytes, _, objects, _, err := p.usage(nil, false); err != nil || bytes[owner] != 2*4096 || objects[owner] != 2 {
		t.Fatalf("the usage of a table that changed since: %v %v %v", bytes, objects, err)
	}
	step("the usage of a table that changed", 0)
	// A census that cannot be written is no write of this program's.
	writes := p.writes
	_ = p.db.Close()
	if err := p.apply(a, &wire.ShareCensus{Since: 2, Generation: 3, Added: []wire.ShareEntry{share(5, 0, owner)}}, end); err == nil || p.writes != writes {
		t.Fatalf("a census applied to a table that is closed: %v, counted as %d writes", err, p.writes-writes)
	}
}

// What somebody else writes into the table's file, past this program
// altogether, ends what was kept too: a person mending the table by hand
// while the hub runs.
func TestAnotherWriterEndsWhatWasKept(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "placement.sqlite")
	p, err := openPlacement(path)
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	a, owner := keyOf('d', 1), keyOf('o', 1)
	alive := map[identity.Key]bool{a: true}
	enc := manifest.Encoding{K: 2, N: 4}
	if err := p.apply(a, &wire.ShareCensus{Generation: 1, Added: []wire.ShareEntry{share(1, 0, owner), share(1, 1, owner)}}, now); err != nil {
		t.Fatal(err)
	}
	shares := func() int {
		t.Helper()
		objs, _, err := p.compute(now, alive, 1, enc, nil)
		if err != nil || len(objs) != 1 {
			t.Fatalf("%d objects, %v", len(objs), err)
		}
		return len(objs[0].Shares)
	}
	if shares() != 2 || shares() != 2 || p.passes != 1 {
		t.Fatalf("before anybody else wrote: %d readings", p.passes)
	}
	other, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	// Reading changes nothing.
	var n int
	if err := other.QueryRow(`SELECT COUNT(*) FROM shares`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("the other reader counts %d shares: %v", n, err)
	}
	if shares() != 2 || p.passes != 1 {
		t.Fatalf("after another connection read the table: %d readings", p.passes)
	}
	if _, err := other.Exec(`DELETE FROM shares WHERE n = 1`); err != nil {
		t.Fatal(err)
	}
	if got := shares(); got != 1 || p.passes != 2 {
		t.Fatalf("after another connection took a share out: %d shares, %d readings", got, p.passes)
	}
	if bytes, _, _, _, err := p.usage(nil, false); err != nil || bytes[owner] != 4096 {
		t.Fatalf("the usage after it: %v %v", bytes, err)
	}
	// And the usage alone, of a table somebody else wrote to since.
	if _, err := other.Exec(`UPDATE shares SET size = 5000`); err != nil {
		t.Fatal(err)
	}
	if bytes, _, _, _, err := p.usage(nil, false); err != nil || bytes[owner] != 5000 {
		t.Fatalf("the usage after another connection changed a size: %v %v", bytes, err)
	}
}

// The page and the repair scheduler ask for the same computation, a
// status for the page and a round every minute for the repairs. While
// nothing changes they share one reading of the table, and what a
// status says of the usage comes from that same reading.
func TestThePageAndTheSchedulerShareOneReading(t *testing.T) {
	w := newWorld(t, "")
	w.heartbeat(falcon)
	w.heartbeat(spare)
	w.report(falcon, 1, share(1, 0, alice), share(1, 1, alice), share(2, 0, bob))
	w.report(spare, 1, share(1, 2, alice), share(1, 3, alice))
	read := func(what string, want int) {
		t.Helper()
		if w.c.pl.passes != want {
			t.Fatalf("%s: the table was read %d times, and it should have been %d", what, w.c.pl.passes, want)
		}
	}
	usage := func(st Status) map[string]int64 {
		out := map[string]int64{}
		for _, m := range st.Members {
			out[m.Name] = m.StoredBytes
		}
		return out
	}
	first := w.c.Status()
	read("the first status", 1)
	if first.Grid == nil || first.Grid.Objects != 2 || first.Grid.Placed != 1 || usage(first)["alice"] != 4*4096 || usage(first)["bob"] != 4096 {
		t.Fatalf("the first status: %+v, usage %v", first.Grid, usage(first))
	}
	for i := 0; i < 3; i++ {
		w.c.Schedule(t.Context())
		if st := w.c.Status(); st.Grid.Objects != 2 || st.Grid.Placed != 1 || usage(st)["alice"] != 4*4096 {
			t.Fatalf("a later status: %+v, usage %v", st.Grid, usage(st))
		}
		if objs, _, err := w.c.Objects(); err != nil || len(objs) != 2 {
			t.Fatalf("the objects: %d, %v", len(objs), err)
		}
	}
	read("three rounds and three statuses of a table nothing was written to", 1)
	// A heartbeat is no change to the table.
	w.heartbeat(falcon)
	w.c.Status()
	read("after a heartbeat", 1)
	// A share that arrives is, and the next status has it.
	w.c.RecordShares(identity.Peer{Device: spare, Member: alice}, &wire.ShareCensus{Since: 1, Generation: 2, Added: []wire.ShareEntry{share(2, 1, bob)}})
	if st := w.c.Status(); usage(st)["bob"] != 2*4096 {
		t.Fatalf("the status after a share arrived: usage %v", usage(st))
	}
	read("after a share arrived", 2)
	w.c.Schedule(t.Context())
	read("the round after it", 2)
}

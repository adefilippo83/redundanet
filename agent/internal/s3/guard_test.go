package s3

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// states is the states of a bucket in the device's index, in the order
// they were made, and befores what it held before a removal.
func (r *rig) states(bucket string) []snapshot.Snapshot { return r.of(setOf(bucket)) }

func (r *rig) befores(bucket string) []snapshot.Snapshot { return r.of(beforeSetOf(bucket)) }

func (r *rig) of(set string) []snapshot.Snapshot {
	r.t.Helper()
	var out []snapshot.Snapshot
	for _, s := range r.index().Snapshots {
		if s.Set == set {
			out = append(out, s)
		}
	}
	return out
}

func (r *rig) want(bucket, keys string) {
	r.t.Helper()
	if got := fmt.Sprint(r.keys(bucket, "", 1000)); got != keys {
		r.t.Fatalf("%s: keys %s, want %s", bucket, got, keys)
	}
}

// turn stores a key and takes it away again: what a program does that
// deletes as it stores.
func (r *rig) turn(bucket, key string) {
	r.t.Helper()
	r.put(bucket, key, []byte("of "+key))
	r.must(r.do("DELETE", "/"+bucket+"/"+key, nil, nil, nil), 204)
}

// A key is taken away, or given other content, only after what the
// bucket held until then is an entry of its own, with the changes that
// waited in it. A removal that follows another with nothing stored
// between has none made: the one there is has all the bucket held. And
// none is made for a change that takes nothing away.
func TestAStateBeforeARemoval(t *testing.T) {
	ck := &clock{still: true}
	r := start(t, nil, "", func(c *Config) { c.Now = ck.now })
	a, c := random(3000, 1), random(2000, 3)
	r.must(r.do("PUT", "/bkt", nil, nil, nil), 200)
	r.put("bkt", "a", a)
	r.put("bkt", "dir/b", []byte("b"))
	r.fold()
	folds := func() int { return r.g.Stats().Folds }
	// The bucket's states are thinned as they always were, to the last
	// of an hour: of what follows, the entries are what stays.

	// A key is stored: it waits, in no state yet.
	r.put("bkt", "c", c)
	// Nothing of these takes a key away: a key that is not there, a new
	// key, and a folder made a second time.
	n := folds()
	r.must(r.do("DELETE", "/bkt/nothing", nil, nil, nil), 204)
	r.must(r.do("DELETE", "/bkt/dir/nothing", nil, nil, nil), 204)
	r.put("bkt", "d", []byte("d"))
	r.must(r.do("PUT", "/bkt/e/", nil, nil, nil), 200)
	r.must(r.do("PUT", "/bkt/e/", nil, nil, nil), 200)
	if folds() != n || len(r.befores("bkt")) != 0 {
		t.Fatalf("changes that take nothing away made %d folds and %d entries", folds()-n, len(r.befores("bkt")))
	}

	// A key is taken away: what the bucket held is folded first, and the
	// state it is folded into is an entry too, of the same tree.
	r.must(r.do("DELETE", "/bkt/a", nil, nil, nil), 204)
	st, be := r.states("bkt"), r.befores("bkt")
	if folds() != n+1 || len(be) != 1 || be[0].Top != st[len(st)-1].Top || be[0].Files != 4 || be[0].Started.Sub(ck.now()) > time.Second {
		t.Fatalf("after a key was taken away: %d folds, states %+v, entries %+v", folds()-n, st, be)
	}
	mustBe(t, r.point("before", PointFrom{Bucket: "bkt", At: be[0].ID}), 200)
	r.want("before", "[a c d dir/b e/]")
	if !bytes.Equal(r.get("before", "a"), a) || !bytes.Equal(r.get("before", "c"), c) {
		t.Fatal("the entry before the removal has other bytes")
	}
	r.want("bkt", "[c d dir/b e/]")

	// More is taken away and nothing was stored since: the entry has it
	// all, and nothing is folded.
	n = folds()
	r.must(r.do("DELETE", "/bkt/dir/b", nil, nil, nil), 204)
	r.put("bkt", "c", []byte("other")) // other content for a key that is there: a removal too
	if folds() != n || len(r.befores("bkt")) != 1 {
		t.Fatalf("removals with nothing stored since the entry: %d folds, %d entries", folds()-n, len(r.befores("bkt")))
	}
	// Something was stored now, the other content. The next removal has
	// its entry, with that in it.
	r.must(r.do("DELETE", "/bkt/e/", nil, nil, nil), 204)
	if be = r.befores("bkt"); folds() != n+1 || len(be) != 2 || be[1].Files != 2 {
		t.Fatalf("a removal after something was stored: %d folds, entries %+v", folds()-n, be)
	}
	mustBe(t, r.point("then", PointFrom{Bucket: "bkt", At: be[1].ID}), 200)
	r.want("then", "[c d e/]")
	if string(r.get("then", "c")) != "other" || !bytes.Equal(r.get("before", "c"), c) {
		t.Fatal("the entries do not have what the key held at each removal")
	}
	r.want("bkt", "[c d]")

	// A bucket in which nothing waits, and something was stored since
	// the last entry: the entry is of the state the bucket has, and no
	// state is made.
	r.put("bkt", "x", []byte("x"))
	r.fold()
	ck.add(10 * time.Minute)
	n, st = folds(), r.states("bkt")
	r.must(r.do("DELETE", "/bkt/c", nil, nil, nil), 204)
	be = r.befores("bkt")
	if folds() != n+1 || len(r.states("bkt")) != len(st) || len(be) != 3 || be[2].Top != st[len(st)-1].Top || be[2].Started.Before(ck.now()) {
		t.Fatalf("a removal from a bucket in which nothing waited: %d folds, %d states more, entries %+v", folds()-n, len(r.states("bkt"))-len(st), be)
	}

	// Changes read again from the root at a start fold nothing: they were
	// made already. What was stored among them is not in an entry yet.
	r.put("bkt", "y", []byte("y"))
	r.put("bkt", "z", []byte("z"))
	r.stop()
	ck.add(5 * time.Minute)
	r2 := start(t, r.e, r.dir, func(c *Config) { c.Now = ck.now })
	r2.want("bkt", "[d x y z]")
	if len(r2.befores("bkt")) != 3 || r2.g.Stats().Folds != 0 {
		t.Fatalf("after a restart: %d entries, %d folds", len(r2.befores("bkt")), r2.g.Stats().Folds)
	}
	r2.must(r2.do("DELETE", "/bkt/y", nil, nil, nil), 204)
	if be = r2.befores("bkt"); len(be) != 4 || be[3].Files != 4 || r2.g.Stats().Folds != 1 {
		t.Fatalf("the first removal after a restart: entries %+v, %d folds", be, r2.g.Stats().Folds)
	}
	r2.stop()
	// A start reads from the index that the bucket has its entry: a
	// removal with nothing stored since folds nothing.
	r3 := start(t, r.e, r.dir, func(c *Config) { c.Now = ck.now })
	r3.must(r3.do("DELETE", "/bkt/z", nil, nil, nil), 204)
	r3.want("bkt", "[d x]")
	if len(r3.befores("bkt")) != 4 || r3.g.Stats().Folds != 0 {
		t.Fatalf("a removal after a start, with nothing stored since the entry: %d entries, %d folds", len(r3.befores("bkt")), r3.g.Stats().Folds)
	}
	// And that it does not: something was stored and folded before the
	// start, and is in no entry.
	r3.put("bkt", "w", []byte("w"))
	r3.fold()
	r3.stop()
	r4 := start(t, r.e, r.dir, func(c *Config) { c.Now = ck.now })
	r4.must(r4.do("DELETE", "/bkt/d", nil, nil, nil), 204)
	if be = r4.befores("bkt"); len(be) != 5 || be[4].Files != 3 || r4.g.Stats().Folds != 1 {
		t.Fatalf("a removal after a start, with something stored since the entry: entries %+v, %d folds", be, r4.g.Stats().Folds)
	}
	mustBe(t, r4.point("last", PointFrom{Bucket: "bkt", At: be[4].ID}), 200)
	r4.want("last", "[d w x]")
}

// A key whose content no entry holds is never taken away without one:
// a program that stores a key and deletes it at once, time and again,
// has an entry made each time. The entries a bucket could go without,
// of keys the last entry holds while others were stored since, are five
// at once and then one every ten seconds: writing over many keys does
// not cost a fold for each.
func TestTheEntriesABucketCouldGoWithout(t *testing.T) {
	ck := &clock{still: true}
	r := start(t, nil, "", func(c *Config) { c.Now = ck.now })
	r.must(r.do("PUT", "/bkt", nil, nil, nil), 200)
	for i := 0; i < 40; i++ {
		r.put("bkt", fmt.Sprintf("old%02d", i), []byte("old"))
	}
	entries := func() int { return len(r.befores("bkt")) }
	// Stored and taken away at once: an entry each time, however many.
	for i := 0; i < 2*guardBurst; i++ {
		r.turn("bkt", fmt.Sprintf("t%d", i))
	}
	if entries() != 2*guardBurst {
		t.Fatalf("%d entries of %d keys stored and taken away at once", entries(), 2*guardBurst)
	}
	// Keys the last entry holds, written over one after another. The
	// first has nothing stored before it; the five after it have an
	// entry each, and the rest none.
	n, folds := entries(), r.g.Stats().Folds
	over := func(i int) {
		t.Helper()
		r.put("bkt", fmt.Sprintf("old%02d", i), []byte(fmt.Sprintf("new %d", i)))
	}
	for i := 0; i < guardBurst+10; i++ {
		over(i)
	}
	if entries() != n+guardBurst || r.g.Stats().Folds != folds+guardBurst {
		t.Fatalf("%d entries and %d folds of %d keys written over at once, want %d", entries()-n, r.g.Stats().Folds-folds, guardBurst+10, guardBurst)
	}
	// One of them is written over a second time: what it held since the
	// first is in no entry, and so one is made, whatever the count says.
	r.put("bkt", "old14", []byte("newer"))
	be := r.befores("bkt")
	if len(be) != n+guardBurst+1 {
		t.Fatalf("a key written over twice since the last entry: %d entries more, want 1", len(be)-n-guardBurst)
	}
	mustBe(t, r.point("was", PointFrom{Bucket: "bkt", At: be[len(be)-1].ID}), 200)
	if string(r.get("was", "old14")) != "new 14" || string(r.get("was", "old13")) != "new 13" || string(r.get("bkt", "old14")) != "newer" {
		t.Fatal("the entry does not have what the key held before it was written over the second time")
	}
	// Ten seconds after the first of the five, one more is the bucket's.
	ck.add(guardEvery - time.Second)
	over(20)
	if entries() != n+guardBurst+1 {
		t.Fatalf("within ten seconds: %d entries more, want none", entries()-n-guardBurst-1)
	}
	ck.add(time.Second)
	over(21)
	over(22)
	if entries() != n+guardBurst+2 {
		t.Fatalf("ten seconds later: %d entries more, want 1", entries()-n-guardBurst-1)
	}
	// A bucket left alone has the five again.
	ck.add(guardBurst * guardEvery)
	for i := 23; i < 23+guardBurst+3; i++ {
		over(i)
	}
	want := n + 2*guardBurst + 2
	if entries() != want {
		t.Fatalf("after the bucket was left alone: %d entries more, want %d", entries()-want+guardBurst, guardBurst)
	}
	// A clock set back ten minutes: the count begins again, and the
	// bucket does not go ten minutes without one.
	ck.add(-10 * time.Minute)
	over(31)
	if want++; entries() != want {
		t.Fatal("no entry after the clock was set back ten minutes")
	}
	// An entry holds what the bucket held for an hour. After that a
	// removal has one of its own, though nothing was stored since: the
	// old one would be gone before the hour after this removal is over.
	ck.add(guardBurst * guardEvery)
	r.must(r.do("DELETE", "/bkt/old39", nil, nil, nil), 204)
	r.must(r.do("DELETE", "/bkt/old38", nil, nil, nil), 204)
	if want++; entries() != want {
		t.Fatalf("two removals, the second with nothing stored since: %d entries, want %d", entries(), want)
	}
	ck.add(beforeFresh)
	r.must(r.do("DELETE", "/bkt/old37", nil, nil, nil), 204)
	if entries() != want {
		t.Fatal("an entry was made for a removal an hour after the last, which holds what was taken away")
	}
	ck.add(time.Second)
	r.must(r.do("DELETE", "/bkt/old36", nil, nil, nil), 204)
	r.must(r.do("DELETE", "/bkt/old34", nil, nil, nil), 204)
	if want++; entries() != want {
		t.Fatalf("removals more than an hour after the last entry: %d entries, want %d", entries(), want)
	}
	// An entry of a time two hours on is of a clock that was set back
	// since: it holds nothing, and the next removal has its own.
	ck.add(-2 * time.Hour)
	over(35)
	be = r.befores("bkt")
	if want++; len(be) != want {
		t.Fatal("no entry after the clock was set back two hours")
	}
	mustBe(t, r.point("then", PointFrom{Bucket: "bkt", At: be[len(be)-1].ID}), 200)
	if string(r.get("then", "old35")) != "old" || string(r.get("then", "old30")) != "new 30" {
		t.Fatal("the entry after the clock was set back does not have what the bucket held")
	}
}

// What the trial of a cluster that was taken found, twice. A backup
// told OK seconds before the bucket was emptied was in no state; and a
// state made for a removal 47 seconds before, the program's own upkeep,
// did not have it either. The entry of the moment before the bucket was
// emptied has it, whatever was deleted before and whatever the one who
// emptied it goes on to do.
func TestABucketEmptiedJustAfterABackup(t *testing.T) {
	ck := &clock{still: true}
	r := start(t, nil, "", func(c *Config) { c.Now = ck.now })
	r.must(r.do("PUT", "/repo", nil, nil, nil), 200)
	for i := 0; i < 5; i++ {
		r.put("repo", fmt.Sprintf("data/%d", i), random(1000, uint64(i)))
	}
	r.put("repo", "index/0", []byte("index 0"))
	r.fold()

	// The night's backup, at ten past eight the next morning. The
	// program's upkeep takes a key away as it begins.
	ck.add(20*time.Hour + 10*time.Minute)
	r.put("repo", "index/1", []byte("index 1"))
	r.must(r.do("DELETE", "/repo/index/0", nil, nil, nil), 204)
	night := random(1500, 77)
	r.put("repo", "data/5", night)
	r.put("repo", "snapshots/tonight", []byte("tonight"))
	// Forty-seven seconds later it is told its backup is complete, and a
	// second after that somebody with the key pair empties the bucket,
	// and for ten minutes stores and deletes in it. The bucket is folded
	// three times a minute, as a full tail folds it.
	ck.add(48 * time.Second)
	taken := ck.now()
	for _, k := range r.keys("repo", "", 100) {
		r.must(r.do("DELETE", "/repo/"+k, nil, nil, nil), 204)
	}
	r.want("repo", "[]")
	for i := 0; i < 30; i++ {
		r.put("repo", fmt.Sprintf("theirs/%02d", i), []byte("theirs"))
		r.put("repo", "data/0", []byte(fmt.Sprintf("theirs %d", i)))
		if i > 0 {
			r.must(r.do("DELETE", fmt.Sprintf("/repo/theirs/%02d", i-1), nil, nil, nil), 204)
		}
		r.fold()
		ck.add(20 * time.Second)
	}

	// The entry of the moment before the first key was taken away is
	// there, with the night's backup in it.
	before := func() *snapshot.Snapshot {
		for _, s := range r.befores("repo") {
			if !s.Started.Before(taken) && s.Started.Sub(taken) < time.Second {
				return &s
			}
		}
		return nil
	}
	b, all := before(), r.befores("repo")
	if b == nil || b.Files != 8 || !all[0].Started.Before(taken) || all[0].Files != 7 {
		t.Fatalf("no entry of the moment before the bucket was emptied: %+v", all)
	}
	// One who stores and deletes for ten minutes has an entry made each
	// time something just stored is taken away: there is no number past
	// which it is not.
	if len(all) < 2+29 || len(all) > 2+2*30 {
		t.Fatalf("%d entries of ten minutes", len(all))
	}
	// Fifty minutes later it is there still, though the hour turned.
	ck.add(40 * time.Minute)
	r.put("repo", "theirs/later", []byte("theirs"))
	r.fold()
	if b = before(); b == nil {
		t.Fatal("the entry before the bucket was emptied is gone within the hour")
	}
	mustBe(t, r.point("repo", PointFrom{Bucket: "repo", At: b.ID, Replace: true}), 200)
	r.want("repo", "[data/0 data/1 data/2 data/3 data/4 data/5 index/1 snapshots/tonight]")
	if !bytes.Equal(r.get("repo", "data/5"), night) || !bytes.Equal(r.get("repo", "data/0"), random(1000, 0)) || string(r.get("repo", "snapshots/tonight")) != "tonight" {
		t.Fatal("the bucket set back does not have the night's backup")
	}
	// What the bucket was when it was set back is kept as it always was,
	// for the bucket's days.
	if sets := r.sets(); sets["s3:.kept.repo"] != 1 {
		t.Fatalf("after the set-back: %v", sets)
	}
	// The bucket that was set back begins again: the first key taken
	// away from it has an entry made.
	n := len(r.befores("repo"))
	r.must(r.do("DELETE", "/repo/index/1", nil, nil, nil), 204)
	if all = r.befores("repo"); len(all) != n+1 || all[n].Files != 8 {
		t.Fatalf("a removal after the set-back: %d entries more", len(all)-n)
	}
	r.put("repo", "index/1", []byte("index 1"))

	// Two hours after it was made, and for a day after the removal that
	// went by it, the entry is there with every other.
	ck.add(71 * time.Minute)
	r.put("repo", "data/6", []byte("six"))
	r.fold()
	if b = before(); b == nil || b.Files != 8 {
		t.Fatalf("two hours and a minute later the entry of before the bucket was emptied is gone: %+v", r.befores("repo"))
	}
	ck.add(22 * time.Hour)
	r.put("repo", "data/6a", []byte("six a"))
	r.fold()
	if b = before(); b == nil || b.Files != 8 {
		t.Fatalf("a day later the entry of before the bucket was emptied is gone: %+v", r.befores("repo"))
	}
	// The limit: a day and an hour after it was made an entry stays only
	// where it is the first of its day. Here that is the one the upkeep
	// made, without the backup that came after it.
	ck.add(time.Hour)
	r.put("repo", "data/6b", []byte("six b"))
	r.fold()
	if all = r.befores("repo"); before() != nil || len(all) == 0 || !all[0].Started.Before(taken) || all[0].Files != 7 {
		t.Fatalf("a day and an hour later: %+v", all)
	}
	// It stays for the bucket's days.
	ck.add(5 * 24 * time.Hour)
	r.put("repo", "data/7", []byte("seven"))
	r.fold()
	if all = r.befores("repo"); len(all) != 1 || all[0].Files != 7 {
		t.Fatalf("five days later: %+v", all)
	}
	ck.add(2 * 24 * time.Hour)
	r.put("repo", "data/8", []byte("eight"))
	r.fold()
	if all = r.befores("repo"); len(all) != 0 {
		t.Fatalf("after the bucket's days: %+v", all)
	}
}

// A removal whose entry cannot be made is not made: the program is told
// to ask again, and the key is there. What takes nothing away goes on,
// and a removal that was refused used none of the bucket's five.
func TestARemovalWaitsForItsState(t *testing.T) {
	ck := &clock{still: true}
	m, d := ids()
	ue := &unstorable{Fake: engine.NewFake(m, d, 2, 4)}
	r := start(t, ue.Fake, "", func(c *Config) { c.Engine, c.Now = ue, ck.now })
	r.must(r.do("PUT", "/bkt", nil, nil, nil), 200)
	for i := 0; i < 8; i++ {
		r.put("bkt", fmt.Sprintf("old%d", i), []byte("old"))
	}
	r.put("bkt", "a", []byte("a"))
	r.fold()
	r.put("bkt", "b", []byte("b"))

	// No listing can be stored: a fold fails.
	ue.set(true)
	slow := func(rp reply, what string) {
		t.Helper()
		if rp.Status != 503 || !strings.Contains(string(rp.Body), "<Code>SlowDown</Code>") {
			t.Fatalf("%s while no state can be made: %d %s", what, rp.Status, rp.Body)
		}
	}
	slow(r.do("DELETE", "/bkt/a", nil, nil, nil), "a removal")
	slow(r.do("PUT", "/bkt/a", nil, nil, []byte("other")), "a replacement")
	if string(r.get("bkt", "a")) != "a" {
		t.Fatal("a removal that was refused was made")
	}
	r.put("bkt", "c", []byte("c")) // a small object is in its entry, and takes nothing away
	r.must(r.do("DELETE", "/bkt/nothing", nil, nil, nil), 204)
	was := r.states("bkt")
	if e := len(r.befores("bkt")); len(was) != 1 || was[0].Files != 9 || e != 0 {
		t.Fatalf("states %+v and %d entries while none can be made, want the state there was", was, e)
	}

	// The servers are back: the removal is made, after its entry.
	ue.set(false)
	r.must(r.do("DELETE", "/bkt/a", nil, nil, nil), 204)
	st, be := r.states("bkt"), r.befores("bkt")
	if len(st) != 1 || st[0].Files != 11 || len(be) != 1 || be[0].Top != st[0].Top {
		t.Fatalf("after the servers were back: states %+v, entries %+v", st, be)
	}
	r.want("bkt", "[b c old0 old1 old2 old3 old4 old5 old6 old7]")

	// A removal the bucket could go without an entry for, of a key the
	// entry holds while another was stored since, is refused as well
	// when its fold fails: it is one of the five, and is given back.
	r.put("bkt", "d", []byte("d"))
	ue.set(true)
	for i := 0; i < guardBurst+2; i++ {
		slow(r.do("DELETE", "/bkt/old0", nil, nil, nil), "a removal that is one of the five")
	}
	ue.set(false)
	for i := 0; i < guardBurst; i++ {
		r.must(r.do("DELETE", fmt.Sprintf("/bkt/old%d", i), nil, nil, nil), 204)
		r.put("bkt", fmt.Sprintf("n%d", i), []byte("n"))
	}
	if e := len(r.befores("bkt")); e != 1+guardBurst {
		t.Fatalf("%d entries after the refused removals, want %d: the refused ones used the bucket's five", e-1, guardBurst)
	}
}

// An object an upload in parts makes over a key that is there is a
// replacement as any other.
func TestAnUploadInPartsOverAKey(t *testing.T) {
	ck := &clock{still: true}
	r := start(t, nil, "", func(c *Config) { c.Now = ck.now })
	r.must(r.do("PUT", "/bkt", nil, nil, nil), 200)
	r.put("bkt", "big", []byte("the first"))
	n := r.g.Stats().Folds
	if e := r.g.commit(context.Background(), record{Op: opPut, Bucket: "bkt", Key: "big", Upload: "none", At: ck.now().UnixNano(),
		Entry: entryOf(nil, []byte("the second"), 10, &meta{ETag: strings.Repeat("0", 32) + "-1"}, ck.now().Unix())}); e != nil {
		t.Fatal(e)
	}
	be := r.befores("bkt")
	if r.g.Stats().Folds != n+1 || len(be) != 1 {
		t.Fatalf("an upload in parts over a key: %d folds, %d entries", r.g.Stats().Folds-n, len(be))
	}
	mustBe(t, r.point("was", PointFrom{Bucket: "bkt", At: be[0].ID}), 200)
	if string(r.get("was", "big")) != "the first" || string(r.get("bkt", "big")) != "the second" {
		t.Fatal("the entry before the upload was completed does not have the object there was")
	}
}

// A key taken away through a device that is attached to the bucket is
// taken away by the device that keeps it, which has the entries: the one
// before the removal is there, with what the attached device had stored.
func TestARemovalThroughAnAttachedDevice(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	k := n.device(own, nil)
	a := n.device(deviceKey(7), nil)
	k.must(k.do("PUT", "/shared", nil, nil, nil), 200)
	k.put("shared", "one", []byte("one"))
	if _, err := k.s.Share(ctx, "shared", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.Attach(ctx, "shared", identity.Key{}); err != nil {
		t.Fatal(err)
	}
	a.put("shared", "two", []byte("two"))
	a.must(a.do("DELETE", "/shared/one", nil, nil, nil), 204)
	be := k.befores("shared")
	if len(be) != 1 || be[0].Files != 2 {
		t.Fatalf("the keeping device's entries after a removal through the attached one: %+v", be)
	}
	if got := fmt.Sprint(a.keys("shared", "", 10)); got != "[two]" {
		t.Fatalf("the attached device lists %s", got)
	}
	mustBe(t, k.point("was", PointFrom{Bucket: "shared", At: be[0].ID}), 200)
	k.want("was", "[one two]")
}

// A removal that comes while a fold is at work waits for that fold, and
// is made after an entry that has what the bucket held: of the fold's
// own state, when nothing was changed since it began.
func TestARemovalWhileAFoldIsAtWork(t *testing.T) {
	ck := &clock{still: true}
	m, d := ids()
	ge := &gated{Fake: engine.NewFake(m, d, 2, 4)}
	r := start(t, ge.Fake, "", func(c *Config) { c.Engine, c.Now = ge, ck.now })
	r.must(r.do("PUT", "/bkt", nil, nil, nil), 200)
	r.put("bkt", "a", []byte("a"))
	r.fold()
	r.put("bkt", "b", []byte("b"))

	arrived, open := ge.arm()
	folded := make(chan error, 1)
	go func() { folded <- r.g.Fold(context.Background()) }()
	<-arrived // the fold is at its first listing
	removed := make(chan reply, 1)
	go func() { removed <- r.do("DELETE", "/bkt/a", nil, nil, nil) }()
	select {
	case rp := <-removed:
		t.Fatalf("a removal was answered while the fold before it was at work: %d %s", rp.Status, rp.Body)
	case <-time.After(200 * time.Millisecond):
	}
	open()
	if err := <-folded; err != nil {
		t.Fatal(err)
	}
	r.must(<-removed, 204)
	st, be := r.states("bkt"), r.befores("bkt")
	if len(st) != 1 || st[0].Files != 2 || len(be) != 1 || be[0].Top != st[0].Top {
		t.Fatalf("after a removal that waited for a fold: states %+v, entries %+v", st, be)
	}
	r.want("bkt", "[b]")
	mustBe(t, r.point("was", PointFrom{Bucket: "bkt", At: be[0].ID}), 200)
	r.want("was", "[a b]")
}

// A removal goes on only where the bucket it was guarded in is still the
// one in memory, with its entry made. Where the buckets are to be read
// again, which another part of the agent can ask for while the fold is at
// work, the removal is refused and nothing is taken away. Asked again, it
// is made, and it goes by the entry the first asking made.
func TestARemovalIsRefusedWhereTheBucketsAreToBeReadAgain(t *testing.T) {
	ck := &clock{still: true}
	m, d := ids()
	ge := &gated{Fake: engine.NewFake(m, d, 2, 4)}
	r := start(t, ge.Fake, "", func(c *Config) { c.Engine, c.Now = ge, ck.now })
	r.must(r.do("PUT", "/bkt", nil, nil, nil), 200)
	r.put("bkt", "a", []byte("a"))
	r.put("bkt", "b", []byte("b"))

	arrived, open := ge.arm()
	removed := make(chan reply, 1)
	go func() { removed <- r.do("DELETE", "/bkt/a", nil, nil, nil) }()
	<-arrived // the fold the removal waits for is at its first listing
	r.g.mu.Lock()
	r.g.stale = true
	r.g.mu.Unlock()
	open()
	if rp := <-removed; rp.Status != 503 || !strings.Contains(string(rp.Body), "SlowDown") {
		t.Fatalf("a removal where the buckets are to be read again: %d %s", rp.Status, rp.Body)
	}
	r.want("bkt", "[a b]")
	r.must(r.do("DELETE", "/bkt/a", nil, nil, nil), 204)
	r.want("bkt", "[b]")
	if be := r.befores("bkt"); len(be) != 1 || be[0].Files != 2 {
		t.Fatalf("the entries after a removal that was asked twice: %+v", be)
	}
}

// The keys stored since a bucket's last entry are known by name up to a
// number, and past it any key may be one of them: a removal has an entry
// made, and the names are no longer kept.
func TestTheKeysStoredSinceAnEntryAreBounded(t *testing.T) {
	b := &bucket{}
	for i := 0; i < freshMost; i++ {
		b.stored(fmt.Sprintf("k%d", i))
	}
	if b.every || len(b.fresh) != freshMost {
		t.Fatalf("%d keys known by name of %d stored, every key is one: %v", len(b.fresh), freshMost, b.every)
	}
	b.stored("k0")
	b.stored("one more")
	b.stored("and another")
	if !b.every || b.fresh != nil {
		t.Fatalf("past the number: %d keys known by name, every key is one: %v", len(b.fresh), b.every)
	}
}

// The set of a bucket's entries is one an agent before this one leaves
// as it is: a name that is no bucket's, which it does not read as one
// and does not thin. That holds while the name is this one.
func TestTheSetOfTheEntriesIsNoBucketOfAnEarlierAgent(t *testing.T) {
	set := beforeSetOf("abc")
	name := strings.TrimPrefix(set, snapshot.BucketSetPrefix)
	if set != "s3:.before.abc" || !snapshot.IsHiddenSet(set) || bucketName.MatchString(name) || name == uploadsName || strings.HasPrefix(name, keptPrefix) {
		t.Fatalf("the set of a bucket's entries is %q", set)
	}
}

package s3

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// Whose word about a bucket counts (RFC 0007, step 5).

// A device goes by what a root says of a bucket only when the root is
// of the bucket's circle: the devices the keeping device shares it
// with, and for an attached device the one it is attached to and the
// devices that one's root names. What the root of any other device of
// the member says of the bucket counts for nothing: the keeping device
// does not give the bucket up for it, a device that takes the bucket
// does not take it from there, and an attached device does not follow
// it.
func TestWhoseWordAboutABucketCounts(t *testing.T) {
	readsOften(t)
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	never := SwitchTimes{Every: time.Hour, After: time.Hour, Each: time.Hour, Ask: time.Second, Silent: time.Millisecond}
	k, a, c := n.device(own, withSwitch(never, nil)), n.device(deviceKey(7), withSwitch(never, nil)), n.device(deviceKey(8), withSwitch(never, nil))
	k.must(k.do("PUT", "/kept", nil, nil, nil), 200)
	if _, err := k.s.Share(ctx, "kept", []identity.Key{a.key, c.key}); err != nil {
		t.Fatal(err)
	}
	for _, d := range []*sharer{a, c} {
		if _, err := d.s.Attach(ctx, "kept", own); err != nil {
			t.Fatal(err)
		}
	}
	standsBy(t, a, "kept")
	k.put("kept", "first", []byte("first"))

	// A device the bucket is not shared with says that it claims it, as
	// a device that knows the rule writes a claim.
	other := deviceKey(11)
	rootSaying(t, n, other, claimOf("kept", 40))
	k.put("kept", "second", []byte("second"))
	if s := k.of("kept"); !s.Keeps || s.Given || s.Number != 1 {
		t.Fatalf("the keeping device beside the claim of a device the bucket is not shared with: %+v", s)
	}
	// And that it keeps it, at a number far above, shared with every
	// device.
	rootSaying(t, n, other,
		record{Op: opKeeps, Bucket: "kept", Part: 50}, mark("kept", true),
		record{Op: opLent, Bucket: "kept", Flags: flagEvery})
	k.put("kept", "third", []byte("third"))
	if s := k.of("kept"); !s.Keeps || s.Given || s.Number != 1 {
		t.Fatalf("the keeping device beside the keeping of a device the bucket is not shared with: %+v", s)
	}
	// The reading holds that root, and the circle does not.
	see, err := a.g.see(ctx)
	if err != nil {
		t.Fatal(err)
	}
	of := see.circle("kept", own)
	if top, _ := see.most("kept", a.key, counted{}); top != 50 {
		t.Fatalf("the highest number in the reading: %d", top)
	}
	if top, _ := see.most("kept", a.key, of); top != 1 {
		t.Fatalf("the highest number in the circle: %d", top)
	}
	if dev, num, _, ok := see.keeper("kept", a.key, of); !ok || dev != own || num != 1 {
		t.Fatalf("who keeps the bucket, by the circle: %s %d %v", dev.Short(), num, ok)
	}
	if !of.strict || !of.has(own) || !of.has(a.key) || !of.has(c.key) || of.has(other) {
		t.Fatal("the circle is not the device the bucket is attached to and the devices its root names")
	}

	// The attached device does not follow the bucket there, while the
	// device it is attached to gives no answer. It reads the roots for
	// it: a look that found the bucket with no other device puts the
	// next one off, and one that did not read them puts nothing off.
	n.set(own, true, false)
	c.s.look(ctx, c.g)
	read := false
	for range 3 {
		time.Sleep(2 * never.Silent)
		c.s.fmu.Lock()
		c.s.followOf("kept").wait = time.Time{}
		c.s.fmu.Unlock()
		c.s.look(ctx, c.g)
		c.s.fmu.Lock()
		read = read || !c.s.followOf("kept").wait.IsZero()
		c.s.fmu.Unlock()
	}
	if got := c.keptBy("kept"); got != own {
		t.Fatalf("the attached device follows the bucket to %s", got.Short())
	}
	if !read {
		t.Fatal("the attached device did not read the roots while the device it is attached to gave no answer")
	}
	// The device that stands by takes it from the device that kept it,
	// at the number after that one's.
	took, err := a.s.Take(ctx, "kept")
	if err != nil || took.Number != 2 {
		t.Fatalf("taking the bucket beside the other root: %+v %v", took, err)
	}
	for key, want := range map[string]string{"first": "first", "second": "second", "third": "third"} {
		if got := string(a.get("kept", key)); got != want {
			t.Fatalf("the bucket on the device that took it holds %q under %s", got, key)
		}
	}
	// And the attached device follows the bucket to it, at a look that
	// is due: the one before put the next off by an hour here.
	soon(t, "the attached device follows the bucket to the device that took it", func() bool {
		c.s.fmu.Lock()
		c.s.followOf("kept").wait = time.Time{}
		c.s.fmu.Unlock()
		c.s.look(ctx, c.g)
		return c.keptBy("kept") == a.key
	}, func() string { return c.keptBy("kept").Short() })
	// The device that took it shares it with the devices it was shared
	// with, and with the one it took it from, and goes by those.
	a.put("kept", "fourth", []byte("fourth"))
	if s := a.of("kept"); !s.Keeps || s.Given || s.Number != 2 {
		t.Fatalf("the device that took the bucket beside the other root: %+v", s)
	}
}

// The circle of a bucket, as a reading gives it.
func TestTheCircleOfABucket(t *testing.T) {
	anchor, b, c, x := deviceKey(1), deviceKey(2), deviceKey(3), deviceKey(4)
	var issuer identity.Key
	issuer[0] = 0xa1
	reading := func(stand map[identity.Key][]record) *seen { return &seen{stand: stand} }
	in := func(of counted, devs ...identity.Key) string {
		var out []string
		for _, d := range devs {
			if of.has(d) {
				out = append(out, d.Short())
			}
		}
		return strings.Join(out, " ")
	}
	all := []identity.Key{anchor, b, c, x}
	short := func(devs ...identity.Key) string { return in(counted{}, devs...) }
	kps := func(n int, flags uint64) record { return record{Op: opKeeps, Bucket: "kept", Part: n, Flags: flags} }
	lnd := func(k identity.Key) record { return record{Op: opLent, Bucket: "kept", Key: k.String()} }
	held := mark("kept", true)

	// The device the bucket is attached to, alone.
	s := reading(map[identity.Key][]record{
		anchor: {kps(1, 0), held},
		x:      {kps(9, 0), held, lnd(anchor)},
	})
	of := s.circle("kept", anchor)
	if got := in(of, all...); got != short(anchor) || !of.strict {
		t.Fatalf("a bucket shared with no device: %s %v", got, of.strict)
	}
	// The devices its root names, and those the root of each names.
	s = reading(map[identity.Key][]record{
		anchor: {kps(1, flagGiven), held, lnd(b), {Op: opLent, Bucket: "other", Key: x.String()}},
		b:      {kps(2, 0), held, lnd(c), {Op: opLent, Bucket: "kept", Key: issuer.String(), Flags: flagIssuer}},
		x:      {claimOf("kept", 9)},
	})
	of = s.circle("kept", anchor)
	if got := in(of, all...); got != short(anchor, b, c) || !of.strict {
		t.Fatalf("the devices the roots name: %s %v", got, of.strict)
	}
	if of.has(issuer) {
		t.Fatal("an issuer the bucket is lent to is a device of its circle")
	}
	if !s.names("kept", anchor, b) || s.names("kept", anchor, c) || s.names("kept", anchor, x) || !s.names("kept", b, c) || s.names("kept", b, issuer) {
		t.Fatal("whom a root names")
	}
	// The mark names nobody.
	if s.names("kept", anchor, identity.Key{}) || len(s.carried(anchor, "kept")) != 1 {
		t.Fatalf("the mark of a bucket is read as a lending: %v", s.carried(anchor, "kept"))
	}
	// A device that let the bucket go says where it stands by.
	s = reading(map[identity.Key][]record{
		anchor: {{Op: opStands, Bucket: "kept", Part: 90, Key: b.String()}},
		b:      {kps(2, 0), held, lnd(anchor)},
		x:      {kps(9, 0), held, {Op: opStands, Bucket: "kept", Part: 90, Key: anchor.String()}},
	})
	of = s.circle("kept", anchor)
	if got := in(of, all...); got != short(anchor, b) || !of.strict {
		t.Fatalf("the device a root stands by for: %s %v", got, of.strict)
	}
	// One that says nothing of the bucket: no root of another device
	// counts, whatever it says.
	s = reading(map[identity.Key][]record{
		b: {kps(2, 0), held},
		x: {kps(9, 0)},
	})
	of = s.circle("kept", anchor)
	if _, _, _, ok := s.keeper("kept", c, of); ok || in(of, all...) != short(anchor) {
		t.Fatalf("beside a device that says nothing of the bucket: %s", in(of, all...))
	}
	// The word is that of the device that keeps the bucket at the
	// highest number. A device that was put back to an earlier release
	// keeps it without the mark, above one that kept it with the mark
	// and is gone: every device counts, as that device counts them.
	s = reading(map[identity.Key][]record{
		anchor: {kps(4, 0), held, lnd(b)},
		b:      {kps(5, 0), lnd(anchor)},
		x:      {{Op: opClaims, Bucket: "kept", Part: 6}},
	})
	of = s.circle("kept", anchor)
	if dev, num, _, ok := s.keeper("kept", c, of); of.in != nil || of.strict || !ok || dev != b || num != 5 || !s.notBelow("kept", 6, c, of) {
		t.Fatalf("beside a keeping device that was put back to an earlier release: %+v %s %d", of, dev.Short(), num)
	}
	// And the other way: the one that keeps it now says the mark, above
	// one from before.
	s = reading(map[identity.Key][]record{
		anchor: {kps(4, flagGiven), lnd(b)},
		b:      {kps(5, 0), held, lnd(anchor)},
		x:      {claimOf("kept", 6)},
	})
	of = s.circle("kept", anchor)
	if got := in(of, all...); !of.strict || got != short(anchor, b) || s.notBelow("kept", 6, c, of) {
		t.Fatalf("beside a keeping device that says the mark, above one from before: %+v %s", of, got)
	}
	// Two that say the same number are not one word.
	s = reading(map[identity.Key][]record{
		anchor: {kps(5, 0), held, lnd(b)},
		b:      {kps(5, 0)},
	})
	if of = s.circle("kept", anchor); of.in != nil || of.strict {
		t.Fatalf("two devices that keep the bucket at one number, one of them without the mark: %+v", of)
	}

	// A device from before the rule. It keeps the bucket and its root
	// has no mark: every device counts, and all they say, as it did.
	s = reading(map[identity.Key][]record{
		anchor: {kps(3, 0), lnd(b)},
		x:      {{Op: opClaims, Bucket: "kept", Part: 9}},
	})
	of = s.circle("kept", anchor)
	if of.in != nil || of.strict || !s.ahead("kept", 3, anchor, of) {
		t.Fatalf("beside a keeping device from before the rule: %+v", of)
	}
	// One that has just updated itself says the mark, and that it is
	// not in force yet: the same.
	s = reading(map[identity.Key][]record{
		anchor: {kps(3, 0), mark("kept", false), lnd(b)},
		x:      {{Op: opKeeps, Bucket: "kept", Part: 9}},
	})
	of = s.circle("kept", anchor)
	if dev, num, _, ok := s.keeper("kept", c, of); of.in != nil || of.strict || !ok || dev != x || num != 9 {
		t.Fatalf("beside a keeping device whose rule is not in force yet: %+v %s %d", of, dev.Short(), num)
	}
	// One that let the bucket go and stands by for it in the form from
	// before the rule: it does not say where the bucket went, and the
	// device that keeps it is found as it was before.
	s = reading(map[identity.Key][]record{
		anchor: {{Op: opStands, Bucket: "kept", Part: 90}},
		b:      {kps(2, 0), held},
	})
	of = s.circle("kept", anchor)
	if dev, num, _, ok := s.keeper("kept", c, of); of.in != nil || of.strict || !ok || dev != b || num != 2 {
		t.Fatalf("beside a device from before the rule that let the bucket go: %+v %s %d", of, dev.Short(), num)
	}

	// A bucket shared with every device has every device in its circle.
	s = reading(map[identity.Key][]record{
		anchor: {kps(1, 0), held, {Op: opLent, Bucket: "kept", Flags: flagEvery}},
		x:      {claimOf("kept", 5)},
		c:      {{Op: opClaims, Bucket: "kept", Part: 8}},
	})
	of = s.circle("kept", anchor)
	if of.in != nil || !of.strict || !s.names("kept", anchor, x) {
		t.Fatal("a bucket shared with every device")
	}
	// And there too a claim only as a device that knows the rule writes
	// it.
	if top, _ := s.most("kept", anchor, of); top != 5 {
		t.Fatalf("the highest number of a bucket shared with every device: %d", top)
	}

	// In force: what a device outside says counts for nothing, and of a
	// device inside a claim only as a device that knows the rule writes
	// it. An agent from before the rule writes a claim and takes no
	// bucket that carries the mark.
	s = reading(map[identity.Key][]record{
		anchor: {kps(3, 0), held, lnd(b), lnd(c)},
		b:      {claimOf("kept", 4)},
		c:      {{Op: opClaims, Bucket: "kept", Part: 8}},
		x:      {claimOf("kept", 9)},
	})
	of = s.circle("kept", anchor)
	if got := s.outside("kept", 3, anchor, of); len(got) != 1 || got[0] != x {
		t.Fatalf("the devices outside that claim the bucket: %v", got)
	}
	if !of.strict || !s.ahead("kept", 3, anchor, of) || s.ahead("kept", 4, anchor, of) || !s.ahead("kept", 4, anchor, counted{}) {
		t.Fatal("a claim counts within the circle and not outside it, and only as a device that knows the rule writes it")
	}
	// The keeping device's own list, in force: a keeping of a device it
	// shares the bucket with counts as it is written, with the mark or
	// without it.
	own := counted{in: func(d identity.Key) bool { return d == b || d == c }, strict: true}
	s = reading(map[identity.Key][]record{
		c: {kps(7, 0)},
		x: {kps(9, 0), held},
	})
	if dev, num, _, ok := s.keeper("kept", anchor, own); !ok || dev != c || num != 7 || !s.ahead("kept", 3, anchor, own) {
		t.Fatalf("a keeping of a device the bucket is shared with, without the mark: %s %d", dev.Short(), num)
	}
}

// A bucket is taken only by a device that the root of the device that
// keeps it names: another writes no claim. And a device that is
// attached to no bucket of the name takes none.
func TestABucketIsTakenOnlyByADeviceItsRootNames(t *testing.T) {
	readsOften(t)
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	never := SwitchTimes{Every: time.Hour, After: time.Hour, Each: time.Hour, Ask: time.Second, Silent: time.Hour}
	k, a, c := n.device(own, withSwitch(never, nil)), n.device(deviceKey(7), withSwitch(never, nil)), n.device(deviceKey(8), withSwitch(never, nil))
	k.must(k.do("PUT", "/kept", nil, nil, nil), 200)
	if _, err := k.s.Share(ctx, "kept", []identity.Key{a.key}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.Attach(ctx, "kept", own); err != nil {
		t.Fatal(err)
	}
	standsBy(t, a, "kept")
	k.put("kept", "first", []byte("first"))
	said := "sby kept 3600 " + own.Short()
	if got := n.stood(a.key); got != said {
		t.Fatalf("the root of the device that stands by says: %s", got)
	}

	// A device that is attached to no bucket of the name.
	if _, err := c.s.Take(ctx, "kept"); !errors.Is(err, ErrNotAttached) {
		t.Fatalf("a device that is not attached takes the bucket: %v", err)
	}
	if got := n.stood(c.key); got != "" {
		t.Fatalf("the root of a device that is not attached says: %s", got)
	}

	// The bucket is taken back from the device that stands by. Its root
	// claims nothing, so it is counted no longer, and nothing is kept
	// of it.
	if _, err := k.s.Unshare("kept", []identity.Key{a.key}); err != nil {
		t.Fatal(err)
	}
	if got := n.stood(own); got != "kps kept 1|"+markInForce {
		t.Fatalf("the root of the keeping device says: %s", got)
	}
	if s := k.of("kept"); len(s.Counted) != 0 || s.CountedEvery {
		t.Fatalf("a device that claims nothing is counted still: %+v", s)
	}
	if _, err := os.Stat(UnsharingFile(k.dir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the file of the devices that are counted still: %v", err)
	}
	// That device takes the bucket no longer, and writes no claim.
	if _, err := a.s.Take(ctx, "kept"); !errors.Is(err, ErrNotNamed) {
		t.Fatalf("a device the bucket is not shared with takes it: %v", err)
	}
	if got := n.stood(a.key); got != said {
		t.Fatalf("the root of a device that was refused the bucket says: %s", got)
	}
	// Nor does it by itself, when the keeping device gives no answer:
	// it stands by, and the bucket stays where it is.
	n.set(own, true, false)
	a.s.fmu.Lock()
	a.s.followOf("kept").silent = time.Now().Add(-2 * time.Hour)
	a.s.fmu.Unlock()
	a.s.look(ctx, a.g)
	if got := n.stood(a.key); got != said {
		t.Fatalf("the root of a device that stands by for a bucket that is not shared with it says: %s", got)
	}
	n.set(own, false, false)
	k.put("kept", "second", []byte("second"))
	if s := k.of("kept"); !s.Keeps || s.Given || s.Number != 1 {
		t.Fatalf("the keeping device: %+v", s)
	}

	// A device that keeps the bucket on a release before this rule, and
	// gave it up, says in its root whom it is shared with no longer:
	// the bucket is not taken from that root, and no claim is written.
	before := deviceKey(20)
	rootSaying(t, n, before, record{Op: opKeeps, Bucket: "older", Part: 3, Flags: flagGiven})
	if _, err := c.s.Attach(ctx, "older", before); err != nil {
		t.Fatal(err)
	}
	if _, err := c.s.Take(ctx, "older"); !errors.Is(err, ErrNotNamed) {
		t.Fatalf("a bucket is taken from a root that names nobody: %v", err)
	}
	if got := n.stood(c.key); got != "" {
		t.Fatalf("the root of the device that was refused says: %s", got)
	}
}

// Taking a bucket back from a device is to write and then to read. The
// device is counted until a root that names it no longer is confirmed
// and a reading that began after it shows that the device does not
// claim the bucket: a claim that the reading shows is one of a device
// that may have read the root before.
func TestABucketIsTakenBackByWritingAndThenReading(t *testing.T) {
	readsOften(t)
	was := regainAfter
	regainAfter = 50 * time.Millisecond
	t.Cleanup(func() { regainAfter = was })
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	never := SwitchTimes{Every: time.Hour, After: time.Hour, Each: time.Hour, Ask: time.Second, Silent: time.Hour}
	k, a := n.device(own, withSwitch(never, nil)), n.device(deviceKey(7), withSwitch(never, nil))
	// Two devices that only say what a test has them say.
	b, old := deviceKey(12), deviceKey(13)
	k.must(k.do("PUT", "/kept", nil, nil, nil), 200)
	if _, err := k.s.Share(ctx, "kept", []identity.Key{a.key, b, old}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.Attach(ctx, "kept", own); err != nil {
		t.Fatal(err)
	}
	standsBy(t, a, "kept")
	k.put("kept", "first", []byte("first"))

	// One of them claims the bucket as it is taken back from it: it may
	// have read that the bucket is shared with it. The claim counts.
	rootSaying(t, n, b, claimOf("kept", 2))
	left, err := k.s.Unshare("kept", []identity.Key{b})
	if err != nil || len(left) != 2 {
		t.Fatalf("unshare: %v %v", left, err)
	}
	if s := k.of("kept"); len(s.Counted) != 1 || s.Counted[0] != b.String() || s.CountedEvery {
		t.Fatalf("the device that claims the bucket is not counted still: %+v", s)
	}
	raw, err := os.ReadFile(UnsharingFile(k.dir))
	if err != nil || !bytes.Contains(raw, []byte(b.String())) || bytes.Contains(raw, []byte(a.key.String())) {
		t.Fatalf("the file of the devices that are counted still: %s %v", raw, err)
	}
	if r := k.do("PUT", "/kept/second", nil, nil, []byte("second")); r.Status != 503 {
		t.Fatalf("a change beside the claim of a device that is counted still: %d %s", r.Status, r.Body)
	}
	if s := k.of("kept"); !s.Given {
		t.Fatalf("the keeping device beside that claim: %+v", s)
	}
	// A bucket that was given up says whom it is shared with still: a
	// device named there is one that can take it. And it says the
	// device that waits, which every device that reads the root counts
	// and which takes nothing.
	if got := n.stood(own); got != "kps kept 1 f4|"+markInForce+"|lnd kept 0 "+a.key.Short()+"|lnd kept 0 "+old.Short()+"|lnd kept 0 f64 "+b.Short() {
		t.Fatalf("the root of a device that gave a bucket up says: %s", got)
	}
	// The agent starts again, and counts the device as it did.
	k.restart()
	if s := k.of("kept"); len(s.Counted) != 1 || s.Counted[0] != b.String() {
		t.Fatalf("after a start: %+v", s)
	}
	// The claim is given up, as by a device that read the later root.
	// The keeping device has its bucket again, and reads that the
	// device claims nothing: it is counted no longer.
	rootSaying(t, n, b)
	soon(t, "the keeping device keeps its bucket again and counts the device no longer", func() bool {
		k.s.look(ctx, k.g)
		s := k.of("kept")
		return s.Keeps && !s.Given && len(s.Counted) == 0
	}, func() string { return n.stood(own) })
	if _, err := os.Stat(UnsharingFile(k.dir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the file once no device is counted beyond the lists: %v", err)
	}
	// What that device claims from now on counts for nothing.
	rootSaying(t, n, b, claimOf("kept", 30))
	k.put("kept", "second", []byte("second"))
	if s := k.of("kept"); !s.Keeps || s.Given {
		t.Fatalf("the keeping device beside the claim of a device that is counted no longer: %+v", s)
	}

	// A device from before the rule takes no bucket that carries the
	// mark, so what its root says holds nothing up: neither that it
	// stands by, in the form from before, nor a claim as it writes one.
	rootSaying(t, n, old,
		record{Op: opStands, Bucket: "kept", Part: 90},
		record{Op: opClaims, Bucket: "kept", Part: 33})
	if _, err := k.s.Unshare("kept", []identity.Key{old}); err != nil {
		t.Fatal(err)
	}
	if s := k.of("kept"); len(s.Counted) != 0 || !s.Keeps || s.Given {
		t.Fatalf("a device from before the rule is waited for: %+v", s)
	}
	k.put("kept", "beside", []byte("beside"))
	rootSaying(t, n, old)

	// The bucket is taken back from every device at once.
	rootSaying(t, n, b)
	if _, err := k.s.Share(ctx, "kept", nil); err != nil {
		t.Fatal(err)
	}
	rootSaying(t, n, b, claimOf("kept", 31))
	if left, err := k.s.Unshare("kept", nil); err != nil || len(left) != 0 {
		t.Fatalf("unshare from every device: %v %v", left, err)
	}
	if s := k.of("kept"); len(s.Counted) != 1 || s.Counted[0] != b.String() || s.CountedEvery {
		t.Fatalf("of every device, the one that claims the bucket is counted still: %+v", s)
	}
	rootSaying(t, n, b)
	soon(t, "the keeping device keeps its bucket again, shared with no device", func() bool {
		k.s.look(ctx, k.g)
		s := k.of("kept")
		return s.Keeps && !s.Given && len(s.Counted) == 0
	}, func() string { return n.stood(own) })
	if got := string(k.get("kept", "first")); got != "first" {
		t.Fatalf("what the bucket held: %q", got)
	}
}

// Sharing a bucket that has a number is to write and then to read. The
// device waits, in a root that is confirmed, and the bucket is shared
// with it only when a reading that began after that root shows no
// device that claims the bucket: a device that claimed before read the
// root before, and does not count the new one.
func TestABucketIsSharedByWritingAndThenReading(t *testing.T) {
	readsOften(t)
	was := regainAfter
	regainAfter = 50 * time.Millisecond
	t.Cleanup(func() { regainAfter = was })
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	never := SwitchTimes{Every: time.Hour, After: time.Hour, Each: time.Hour, Ask: time.Second, Silent: time.Hour}
	k, a, c := n.device(own, withSwitch(never, nil)), n.device(deviceKey(7), withSwitch(never, nil)), n.device(deviceKey(8), withSwitch(never, nil))
	b := deviceKey(12)
	k.must(k.do("PUT", "/kept", nil, nil, nil), 200)
	if _, err := k.s.Share(ctx, "kept", []identity.Key{a.key}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.Attach(ctx, "kept", own); err != nil {
		t.Fatal(err)
	}
	standsBy(t, a, "kept")
	k.put("kept", "first", []byte("first"))

	// With a device that claims nothing: shared, and the root says so
	// with no device that waits.
	with, err := k.s.Share(ctx, "kept", []identity.Key{c.key})
	if err != nil || len(with) != 2 {
		t.Fatalf("share: %v %v", with, err)
	}
	if got := n.stood(own); got != "kps kept 1|"+markInForce+"|lnd kept 0 "+a.key.Short()+"|lnd kept 0 "+c.key.Short() {
		t.Fatalf("the root of the keeping device after a share: %s", got)
	}
	if _, err := c.s.Attach(ctx, "kept", own); err != nil {
		t.Fatal(err)
	}
	if got := string(c.get("kept", "first")); got != "first" {
		t.Fatalf("the device the bucket is shared with reads %q", got)
	}

	// A device that claims the bucket, and that the bucket is not
	// shared with: its claim counts for nothing.
	rootSaying(t, n, b, claimOf("kept", 9))
	k.put("kept", "second", []byte("second"))
	// Beside that claim the bucket is not shared with it: the device
	// waited, was counted, and its claim was read.
	if with, err := k.s.Share(ctx, "kept", []identity.Key{b}); err == nil {
		t.Fatalf("a bucket was shared with a device that claims it: %v", with)
	}
	raw, err := os.ReadFile(SharingFile(k.dir))
	if err != nil || bytes.Contains(raw, []byte(b.String())) {
		t.Fatalf("the list of the shared buckets after a share that was refused: %s %v", raw, err)
	}
	if s := k.of("kept"); len(s.Counted) != 0 || s.CountedEvery {
		t.Fatalf("a device that was not shared with is counted: %+v", s)
	}
	// The root names that device no longer, and the keeping device has
	// its bucket again, which it gave up while it counted the claim.
	soon(t, "the keeping device keeps its bucket again, beside a claim that counts for nothing", func() bool {
		k.s.look(ctx, k.g)
		s := k.of("kept")
		return s.Keeps && !s.Given && !strings.Contains(n.stood(own), b.Short())
	}, func() string { return n.stood(own) })
	k.put("kept", "third", []byte("third"))

	// The claim is gone: the bucket is shared with the device.
	rootSaying(t, n, b)
	if _, err := k.s.Share(ctx, "kept", []identity.Key{b}); err != nil {
		t.Fatal(err)
	}
	want := []string{markInForce, "lnd kept 0 " + a.key.Short(), "lnd kept 0 " + b.Short(), "lnd kept 0 " + c.key.Short()}
	got := strings.Split(n.stood(own), "|")
	if len(got) != 5 || !strings.HasPrefix(got[0], "kps kept ") || strings.Contains(got[0], " f") {
		t.Fatalf("the root of the keeping device: %v", got)
	}
	for _, line := range want {
		if !strings.Contains("|"+strings.Join(got[1:], "|")+"|", "|"+line+"|") {
			t.Fatalf("the root of the keeping device does not say %q: %v", line, got)
		}
	}

	// With every device, beside a claim of one of them: not shared.
	other := deviceKey(14)
	rootSaying(t, n, other, claimOf("kept", 40))
	if _, err := k.s.Share(ctx, "kept", nil); err == nil {
		t.Fatal("a bucket was shared with every device beside the claim of one")
	}
	rootSaying(t, n, other)
	soon(t, "the keeping device keeps its bucket again", func() bool {
		k.s.look(ctx, k.g)
		s := k.of("kept")
		return s.Keeps && !s.Given
	}, func() string { return n.stood(own) })
	if with, err := k.s.Share(ctx, "kept", nil); err != nil || with != nil {
		t.Fatalf("share with every device: %v %v", with, err)
	}
	if got := n.stood(own); !strings.HasSuffix(got, "|lnd kept 0 f16") || strings.Contains(got, "f80") {
		t.Fatalf("the root of a bucket shared with every device: %s", got)
	}

	// And from every device to the ones named: the others wait until it
	// is read that none of them claims the bucket.
	rootSaying(t, n, other, claimOf("kept", 1))
	if with, err := k.s.Share(ctx, "kept", []identity.Key{a.key, c.key}); err != nil || len(with) != 2 {
		t.Fatalf("share by name after every device: %v %v", with, err)
	}
	if s := k.of("kept"); len(s.Counted) != 1 || s.Counted[0] != other.String() || s.CountedEvery {
		t.Fatalf("of every device, the one that claims the bucket waits: %+v", s)
	}
	if got := n.stood(own); !strings.HasSuffix(got, "|lnd kept 0 f64 "+other.Short()) {
		t.Fatalf("the root says that device waits: %s", got)
	}
	rootSaying(t, n, other)
	soon(t, "no device waits", func() bool {
		k.s.look(ctx, k.g)
		return len(k.of("kept").Counted) == 0 && !strings.Contains(n.stood(own), "f64")
	}, func() string { return n.stood(own) })
	for key, want := range map[string]string{"first": "first", "second": "second", "third": "third"} {
		if got := string(k.get("kept", key)); got != want {
			t.Fatalf("the bucket holds %q under %s", got, key)
		}
	}
}

// A device that waits is counted and takes nothing. One that wrote its
// claim as the bucket was taken back from it gives the claim up when
// the root it reads after it says that it waits, and a device that
// takes the bucket takes the ones that wait along as they are.
func TestADeviceThatWaitsTakesNothing(t *testing.T) {
	readsOften(t)
	was := regainAfter
	regainAfter = time.Hour
	t.Cleanup(func() { regainAfter = was })
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	never := SwitchTimes{Every: time.Hour, After: time.Hour, Each: time.Hour, Ask: time.Second, Silent: time.Hour}
	k, a, c := n.device(own, withSwitch(never, nil)), n.device(deviceKey(7), withSwitch(never, nil)), n.device(deviceKey(8), withSwitch(never, nil))
	k.must(k.do("PUT", "/kept", nil, nil, nil), 200)
	if _, err := k.s.Share(ctx, "kept", []identity.Key{a.key, c.key}); err != nil {
		t.Fatal(err)
	}
	for _, d := range []*sharer{a, c} {
		if _, err := d.s.Attach(ctx, "kept", own); err != nil {
			t.Fatal(err)
		}
		standsBy(t, d, "kept")
	}
	k.put("kept", "first", []byte("first"))

	// One of them writes its claim, as a device does that read that the
	// bucket is shared with it, and the bucket is taken back from it
	// before it reads again.
	if err := c.g.ready(ctx); err != nil {
		t.Fatal(err)
	}
	c.g.mu.Lock()
	c.g.claims["kept"] = 2
	c.g.standGen++
	c.g.mu.Unlock()
	if err := c.g.publish(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := k.s.Unshare("kept", []identity.Key{c.key}); err != nil {
		t.Fatal(err)
	}
	// It claims the bucket: it waits, and every device that reads the
	// root of the keeping device counts it. So does the keeping device,
	// which gives the bucket up for that claim.
	if s := k.of("kept"); len(s.Counted) != 1 || s.Counted[0] != c.key.String() {
		t.Fatalf("the device that claims the bucket does not wait: %+v", s)
	}
	if r := k.do("PUT", "/kept/second", nil, nil, []byte("second")); r.Status != 503 {
		t.Fatalf("a change beside the claim of a device that waits: %d %s", r.Status, r.Body)
	}
	if s := k.of("kept"); !s.Given {
		t.Fatalf("the keeping device beside that claim: %+v", s)
	}
	if got := n.stood(own); got != "kps kept 1 f4|"+markInForce+"|lnd kept 0 "+a.key.Short()+"|lnd kept 0 f64 "+c.key.Short() {
		t.Fatalf("the root of the keeping device: %s", got)
	}
	see, err := a.g.see(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if of := see.circle("kept", own); !of.has(c.key) || !of.has(a.key) {
		t.Fatal("a device that waits is not of the circle")
	}
	if see.names("kept", own, c.key) || !see.names("kept", own, a.key) {
		t.Fatal("a device that waits is named as one that can take the bucket")
	}
	// The reading after its claim says that it waits: the claim is
	// given up, and nothing of the bucket is this device's.
	if _, err := c.g.decide(ctx, "kept"); !errors.Is(err, ErrNotNamed) {
		t.Fatalf("a device that waits goes on with a taking: %v", err)
	}
	if got := n.stood(c.key); strings.Contains(got, "clm") || strings.Contains(got, "kps") {
		t.Fatalf("the root of the device that gave its claim up says: %s", got)
	}
	// And it writes no other while it waits.
	if _, err := c.s.Take(ctx, "kept"); !errors.Is(err, ErrNotNamed) {
		t.Fatalf("a device that waits writes a claim: %v", err)
	}

	// The other device claims the bucket again, as a device does that
	// read the root before, and the device that stands by takes the
	// bucket meanwhile: the one that waits goes with it, waiting.
	c.g.mu.Lock()
	c.g.claims["kept"] = 2
	c.g.standGen++
	c.g.mu.Unlock()
	if err := c.g.publish(ctx); err != nil {
		t.Fatal(err)
	}
	took, err := a.s.Take(ctx, "kept")
	if err != nil || took.Number != 3 {
		t.Fatalf("taking the bucket beside a device that waits: %+v %v", took, err)
	}
	if s := a.of("kept"); !s.Keeps || len(s.Counted) != 1 || s.Counted[0] != c.key.String() {
		t.Fatalf("the device that took the bucket does not count the one that waits: %+v", s)
	}
	raw, err := os.ReadFile(SharingFile(a.dir))
	if err != nil || bytes.Contains(raw, []byte(c.key.String())) || !bytes.Contains(raw, []byte(own.String())) {
		t.Fatalf("whom the bucket is shared with on the device that took it: %s %v", raw, err)
	}
	if got := n.stood(a.key); !strings.Contains(got, "kps kept 3") || !strings.Contains(got, "lnd kept 0 "+own.Short()) || !strings.Contains(got, "lnd kept 0 f64 "+c.key.Short()) {
		t.Fatalf("the root of the device that took the bucket: %s", got)
	}
	// The device that waits is answered nothing for the bucket there,
	// and its claim is given up once it reads: the device that took
	// the bucket reads that, and names it no longer.
	if _, err := c.g.decide(ctx, "kept"); err == nil {
		t.Fatal("a device that waits took the bucket from the device that took it along")
	}
	soon(t, "the device that took the bucket names the one that waited no longer", func() bool {
		a.s.look(ctx, a.g)
		return len(a.of("kept").Counted) == 0 && !strings.Contains(n.stood(a.key), "f64")
	}, func() string { return n.stood(a.key) + " / " + n.stood(c.key) })
	a.put("kept", "second", []byte("second"))
	for key, want := range map[string]string{"first": "first", "second": "second"} {
		if got := string(a.get("kept", key)); got != want {
			t.Fatalf("the bucket on the device that took it holds %q under %s", got, key)
		}
	}
}

// A device that let a bucket go and stands by for it no longer says
// nothing of where the bucket went: a device attached to it stays where
// it is, and a person attaches it again. From then on it follows the
// bucket as any attached device does, at its next look: what it knew of
// the device it was attached to before is not kept.
func TestADeviceAttachedAgainByHandLooksAnew(t *testing.T) {
	readsOften(t)
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	never := SwitchTimes{Every: time.Hour, After: time.Hour, Each: time.Hour, Ask: time.Second, Silent: time.Millisecond}
	k, a, c := n.device(own, withSwitch(never, nil)), n.device(deviceKey(7), withSwitch(never, nil)), n.device(deviceKey(8), withSwitch(never, nil))
	k.must(k.do("PUT", "/kept", nil, nil, nil), 200)
	if _, err := k.s.Share(ctx, "kept", []identity.Key{a.key, c.key}); err != nil {
		t.Fatal(err)
	}
	for _, d := range []*sharer{a, c} {
		if _, err := d.s.Attach(ctx, "kept", own); err != nil {
			t.Fatal(err)
		}
	}
	standsBy(t, a, "kept")
	k.put("kept", "first", []byte("first"))
	// The bucket goes to the device that stands by. The device that
	// kept it lets it go, and a person has it stand by no longer.
	if _, err := a.s.Take(ctx, "kept"); err != nil {
		t.Fatal(err)
	}
	soon(t, "the device that kept the bucket lets it go", func() bool {
		k.s.look(ctx, k.g)
		return k.keptBy("kept") == a.key
	}, func() string { return n.stood(own) })
	if _, err := k.s.Standby(ctx, "kept", false, 0); err != nil {
		t.Fatal(err)
	}
	soon(t, "its root says nothing of the bucket", func() bool {
		k.s.look(ctx, k.g)
		return n.stood(own) == ""
	}, func() string { return n.stood(own) })
	// The attached device looks, and finds the bucket with no device it
	// goes by: it stays where it is.
	for range 3 {
		c.s.look(ctx, c.g)
	}
	if got := c.keptBy("kept"); got != own {
		t.Fatalf("the attached device moved to %s by no word of the device it is attached to", got.Short())
	}
	// A person attaches it to the device that keeps the bucket.
	if err := c.s.Detach("kept"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.s.Attach(ctx, "kept", a.key); err != nil {
		t.Fatal(err)
	}
	if got := string(c.get("kept", "first")); got != "first" {
		t.Fatalf("the device that was attached again reads %q", got)
	}
	// The bucket goes back, and the device it is attached to now says
	// where: the attached device follows at its next look, and does not
	// wait out a look it made for the device it was attached to before.
	if _, err := k.s.Attach(ctx, "kept", a.key); err != nil {
		t.Fatal(err)
	}
	if _, err := k.s.Take(ctx, "kept"); err != nil {
		t.Fatal(err)
	}
	soon(t, "the device that kept the bucket lets it go, and says where it went", func() bool {
		a.s.look(ctx, a.g)
		return strings.Contains(n.stood(a.key), "sby kept") && strings.HasSuffix(n.stood(a.key), " "+own.Short())
	}, func() string { return n.stood(a.key) })
	soon(t, "the attached device follows the bucket", func() bool {
		c.s.look(ctx, c.g)
		return c.keptBy("kept") == own
	}, func() string { return c.keptBy("kept").Short() })
	if got := string(c.get("kept", "first")); got != "first" {
		t.Fatalf("the attached device reads %q where the bucket went", got)
	}
}

// The file of the devices that are counted still is read strictly. One
// the agent does not read is not written over, and while it is there
// the device goes by every device of the member, as an agent from
// before the file does, and takes a bucket back from none.
func TestTheDevicesCountedStillAreReadStrictly(t *testing.T) {
	readsOften(t)
	ctx := context.Background()
	b := deviceKey(12)
	for name, text := range map[string]string{
		"another version":           `{"version":2,"unsharing":{}}`,
		"an unknown field":          `{"version":1,"unsharing":{},"more":1}`,
		"a name that is no bucket":  `{"version":1,"unsharing":{"No":{"all":true}}}`,
		"a device that is no key":   `{"version":1,"unsharing":{"kept":{"devices":["nokey"]}}}`,
		"a bucket with no device":   `{"version":1,"unsharing":{"kept":{}}}`,
		"every device and one":      `{"version":1,"unsharing":{"kept":{"all":true,"devices":["` + b.String() + `"]}}}`,
		"an unknown field of a row": `{"version":1,"unsharing":{"kept":{"all":true,"since":1}}}`,
		"no object":                 `[]`,
	} {
		dir := t.TempDir()
		if err := os.WriteFile(UnsharingFile(dir), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadUnsharing(dir); err == nil {
			t.Errorf("a file with %s was read", name)
		}
	}
	dir := t.TempDir()
	want := map[string]*unsharedFrom{"kept": {Devices: []string{b.String()}}, "other": {All: true}}
	if err := saveUnsharing(dir, want); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(UnsharingFile(dir))
	if err != nil {
		t.Fatal(err)
	}
	if got := string(raw); got != "{\n  \"version\": 1,\n  \"unsharing\": {\n    \"kept\": {\n      \"devices\": [\n        \""+b.String()+"\"\n      ]\n    },\n    \"other\": {\n      \"all\": true\n    }\n  }\n}\n" {
		t.Fatalf("the file: %s", got)
	}
	got, err := loadUnsharing(dir)
	if err != nil || len(got) != 2 || !got["other"].All || len(got["kept"].Devices) != 1 {
		t.Fatalf("the file read back: %+v %v", got, err)
	}

	// A device whose file does not read.
	n := newShareNet(t, nil)
	_, own := ids()
	never := SwitchTimes{Every: time.Hour, After: time.Hour, Each: time.Hour, Ask: time.Second, Silent: time.Hour}
	k := n.device(own, withSwitch(never, nil))
	k.must(k.do("PUT", "/kept", nil, nil, nil), 200)
	a := n.device(deviceKey(7), withSwitch(never, nil))
	if _, err := k.s.Share(ctx, "kept", []identity.Key{a.key}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.Attach(ctx, "kept", own); err != nil {
		t.Fatal(err)
	}
	standsBy(t, a, "kept")
	k.put("kept", "first", []byte("first"))
	const broken = `{"version":7}`
	if err := os.WriteFile(UnsharingFile(k.dir), []byte(broken), 0o600); err != nil {
		t.Fatal(err)
	}
	k.restart()
	if _, err := k.s.Unshare("kept", []identity.Key{a.key}); err == nil || !strings.Contains(err.Error(), "s3-unsharing.json") {
		t.Fatalf("a bucket is taken back beside a file that does not read: %v", err)
	}
	// Every device is counted: the claim of one the bucket is not
	// shared with too.
	rootSaying(t, n, b, claimOf("kept", 9))
	if r := k.do("PUT", "/kept/second", nil, nil, []byte("second")); r.Status != 503 {
		t.Fatalf("a change beside a claim, on a device whose file does not read: %d %s", r.Status, r.Body)
	}
	for range 3 {
		k.s.look(ctx, k.g)
	}
	if raw, err := os.ReadFile(UnsharingFile(k.dir)); err != nil || string(raw) != broken {
		t.Fatalf("the file that did not read was written over: %s %v", raw, err)
	}
}

// fromBefore sets a bucket a device keeps to what the device finds at
// its start when its root was written by an agent from before the rule
// (place): not held to its circle yet, and a root that says the mark
// still to write.
func fromBefore(d *sharer, bucket string) {
	d.g.mu.Lock()
	k := d.g.numbers[bucket]
	k.inForce = false
	d.g.standGen++
	k.mark = d.g.standGen
	d.g.mu.Unlock()
}

// The rule is in force for a bucket once the root of the device that
// keeps it has said the mark and a reading after that root showed
// nobody ahead. Until then the device goes by every device of the
// member and by all they say, as an agent from before the rule does:
// one of those may be taking the bucket. From then on a claim counts
// only as a device that knows the rule writes it.
func TestTheRuleIsInForceAfterARootAndAReading(t *testing.T) {
	readsOften(t)
	was := regainAfter
	regainAfter = 50 * time.Millisecond
	t.Cleanup(func() { regainAfter = was })
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	never := SwitchTimes{Every: time.Hour, After: time.Hour, Each: time.Hour, Ask: time.Second, Silent: time.Hour}
	k, a := n.device(own, withSwitch(never, nil)), n.device(deviceKey(7), withSwitch(never, nil))
	old := deviceKey(12)
	k.must(k.do("PUT", "/kept", nil, nil, nil), 200)
	if _, err := k.s.Share(ctx, "kept", []identity.Key{a.key, old}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.Attach(ctx, "kept", own); err != nil {
		t.Fatal(err)
	}
	standsBy(t, a, "kept")
	k.put("kept", "first", []byte("first"))
	lent := "lnd kept 0 " + a.key.Short() + "|lnd kept 0 " + old.Short()
	// A bucket that is given its first number is held to its circle
	// from the root that says the number: nothing took it before.
	if got := n.stood(own); got != "kps kept 1|"+markInForce+"|"+lent {
		t.Fatalf("the root of the keeping device says: %s", got)
	}
	mode := func() counted {
		t.Helper()
		see, err := a.g.see(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return see.circle("kept", own)
	}
	if of := mode(); !of.strict || of.in == nil {
		t.Fatalf("what the attached device goes by, in force: %+v", of)
	}
	if k.of("kept").EveryCounts {
		t.Fatal("the status says that every device counts, in force")
	}

	// A device whose root was written by an agent from before. A
	// reading before a root that says the mark is confirmed puts
	// nothing in force.
	fromBefore(k, "kept")
	if _, err := k.g.checked(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if k.g.keepingOf("kept").inForce {
		t.Fatal("the rule is in force before a root said the mark")
	}
	if err := k.g.publish(ctx); err != nil {
		t.Fatal(err)
	}
	if got := n.stood(own); got != "kps kept 1|lnd kept 0 f128|"+lent {
		t.Fatalf("the root of a device that has just read a root from before says: %s", got)
	}
	// The device that is attached goes by every device meanwhile, and
	// the status says so.
	if of := mode(); of.strict || of.in != nil {
		t.Fatalf("what the attached device goes by, not in force yet: %+v", of)
	}
	if !k.of("kept").EveryCounts {
		t.Fatal("the status does not say that every device counts still")
	}
	// A device the bucket is not shared with claims it, as an agent
	// from before writes a claim: the keeping device gives the bucket
	// up, as before the rule.
	other := deviceKey(11)
	rootSaying(t, n, other, record{Op: opClaims, Bucket: "kept", Part: 2})
	if r := k.do("PUT", "/kept/second", nil, nil, []byte("second")); r.Status != 503 {
		t.Fatalf("a change beside the claim of an agent from before, where the rule is not in force: %d %s", r.Status, r.Body)
	}
	if s := k.of("kept"); !s.Given || k.g.keepingOf("kept").inForce {
		t.Fatalf("the keeping device beside the claim of an agent from before: %+v", s)
	}
	// That claim is given up. The device keeps the bucket again, and
	// the rule is in force once a reading after that root shows nobody
	// ahead.
	rootSaying(t, n, other)
	soon(t, "the device keeps the bucket again", func() bool {
		k.g.tick(ctx)
		s := k.of("kept")
		return s.Keeps && !s.Given
	}, func() string { return n.stood(own) })
	soon(t, "the rule is in force", func() bool {
		k.g.tick(ctx)
		return n.stood(own) == "kps kept 2|"+markInForce+"|"+lent
	}, func() string { return n.stood(own) })
	if of := mode(); !of.strict || of.in == nil {
		t.Fatalf("what the attached device goes by, in force again: %+v", of)
	}
	if k.of("kept").EveryCounts {
		t.Fatal("the status says that every device counts, in force again")
	}

	// In force. A claim as an agent from before writes it counts for
	// nothing, of a device the bucket is not shared with and of one it
	// is shared with: such an agent takes no bucket whose root carries
	// the mark.
	rootSaying(t, n, other, record{Op: opClaims, Bucket: "kept", Part: 40})
	rootSaying(t, n, old, record{Op: opClaims, Bucket: "kept", Part: 41}, record{Op: opStands, Bucket: "kept", Part: 90})
	k.put("kept", "third", []byte("third"))
	if s := k.of("kept"); !s.Keeps || s.Given || s.Number != 2 {
		t.Fatalf("the keeping device beside the claims of agents from before, in force: %+v", s)
	}
	// One as a device that knows the rule writes it, of a device the
	// bucket is shared with, counts.
	rootSaying(t, n, old, claimOf("kept", 42))
	if r := k.do("PUT", "/kept/fourth", nil, nil, []byte("fourth")); r.Status != 503 {
		t.Fatalf("a change beside the claim of a device the bucket is shared with: %d %s", r.Status, r.Body)
	}
	if s := k.of("kept"); !s.Given {
		t.Fatalf("the keeping device beside the claim of a device the bucket is shared with: %+v", s)
	}
}

// A bucket that is taken is held to its circle from its first root
// where the device it is taken from held it so, and after a reading
// where that device did not.
func TestABucketTakenFromADeviceWhoseRuleIsNotInForce(t *testing.T) {
	readsOften(t)
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	never := SwitchTimes{Every: time.Hour, After: time.Hour, Each: time.Hour, Ask: time.Second, Silent: time.Millisecond}
	k, a := n.device(own, withSwitch(never, nil)), n.device(deviceKey(7), withSwitch(never, nil))
	k.must(k.do("PUT", "/kept", nil, nil, nil), 200)
	if _, err := k.s.Share(ctx, "kept", []identity.Key{a.key}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.Attach(ctx, "kept", own); err != nil {
		t.Fatal(err)
	}
	standsBy(t, a, "kept")
	k.put("kept", "first", []byte("first"))
	fromBefore(k, "kept")
	if err := k.g.publish(ctx); err != nil {
		t.Fatal(err)
	}
	n.set(own, true, false)
	took, err := a.s.Take(ctx, "kept")
	if err != nil || took.Number != 2 {
		t.Fatalf("taking the bucket: %+v %v", took, err)
	}
	if got := n.stood(a.key); !strings.HasPrefix(got, "kps kept 2|") || !strings.Contains(got, "|lnd kept 0 f128|") {
		t.Fatalf("the root of a device that took the bucket from one whose rule was not in force says: %s", got)
	}
	soon(t, "the rule is in force on the device that took the bucket", func() bool {
		a.g.tick(ctx)
		return strings.Contains(n.stood(a.key), "|"+markInForce+"|")
	}, func() string { return n.stood(a.key) })
	if string(a.get("kept", "first")) != "first" {
		t.Fatal("the bucket on the device that took it")
	}
}

// A device from before the rule that let a bucket go says in its root
// that it stands by for it and not for which device: it does not say
// where the bucket went. A device attached to it finds the bucket as it
// did before the rule, by every device of the member. Beside a root
// that says nothing of the bucket it goes by no other root.
func TestADeviceAttachedToOneFromBeforeThatLetTheBucketGo(t *testing.T) {
	readsOften(t)
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	never := SwitchTimes{Every: time.Hour, After: time.Hour, Each: time.Hour, Ask: time.Second, Silent: time.Millisecond}
	k, a, c := n.device(own, withSwitch(never, nil)), n.device(deviceKey(7), withSwitch(never, nil)), n.device(deviceKey(8), withSwitch(never, nil))
	k.must(k.do("PUT", "/kept", nil, nil, nil), 200)
	if _, err := k.s.Share(ctx, "kept", []identity.Key{a.key, c.key}); err != nil {
		t.Fatal(err)
	}
	for _, d := range []*sharer{a, c} {
		if _, err := d.s.Attach(ctx, "kept", own); err != nil {
			t.Fatal(err)
		}
	}
	standsBy(t, a, "kept")
	k.put("kept", "first", []byte("first"))
	n.set(own, true, false)
	if took, err := a.s.Take(ctx, "kept"); err != nil || took.Number != 2 {
		t.Fatalf("taking the bucket: %+v %v", took, err)
	}
	// The root of the device it is attached to says nothing of the
	// bucket: the attached device stays where it is.
	rootSaying(t, n, own)
	for range 3 {
		c.s.look(ctx, c.g)
		time.Sleep(2 * time.Millisecond)
	}
	if got := c.keptBy("kept"); got != own {
		t.Fatalf("beside a root that says nothing of the bucket the attached device went to %s", got.Short())
	}
	// It says that it stands by, as an agent from before does.
	rootSaying(t, n, own, record{Op: opStands, Bucket: "kept", Part: 90})
	soon(t, "the attached device finds the bucket", func() bool {
		// The look that is due, which is hours away here.
		c.s.fmu.Lock()
		c.s.followOf("kept").wait = time.Time{}
		c.s.fmu.Unlock()
		c.s.look(ctx, c.g)
		return c.keptBy("kept") == a.key
	}, func() string { return c.keptBy("kept").Short() })
}

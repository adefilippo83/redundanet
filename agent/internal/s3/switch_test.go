package s3

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/seat"
	"github.com/adefilippo83/redundanet/agent/internal/tail"
)

// Several devices that can keep one bucket, one at a time (RFC 0007).

// brisk is the waits of a device that stands by, for a test: it looks
// often and takes soon.
var brisk = SwitchTimes{Every: 15 * time.Millisecond, After: 250 * time.Millisecond, Each: 200 * time.Millisecond, Ask: time.Second, Silent: 100 * time.Millisecond}

// slow is the waits of a device that takes nothing by itself while a
// test runs.
var slow = SwitchTimes{Every: 15 * time.Millisecond, After: time.Hour, Each: time.Hour, Ask: time.Second, Silent: 100 * time.Millisecond}

// readsOften has a device that keeps a bucket read the roots often
// while nothing asks, for a test that waits for it to see a taking.
func readsOften(t *testing.T) {
	was := readFresh
	readFresh = 150 * time.Millisecond
	t.Cleanup(func() { readFresh = was })
}

// standsBy has a device stand by for a bucket whose device is there. A
// test that gives a question a short time, for the questions a device
// that is gone leaves unanswered, gives this one the same short time:
// on a machine with much else to do it is asked again, since how soon a
// device that is there answers is not what such a test is about.
func standsBy(t *testing.T, d *sharer, bucket string) {
	t.Helper()
	standsByWith(t, d, bucket, 0)
}

// standsByWith is standsBy with a wait, and gives what the device was
// told.
func standsByWith(t *testing.T, d *sharer, bucket string, after time.Duration) *Standing {
	t.Helper()
	var st *Standing
	var err error
	for range 100 {
		if st, err = d.s.Standby(context.Background(), bucket, true, after); err == nil || !strings.Contains(err.Error(), "did not answer") {
			break
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func withSwitch(times SwitchTimes, more func(*ServiceConfig)) func(*ServiceConfig) {
	return func(c *ServiceConfig) {
		c.Switch = times
		if more != nil {
			more(c)
		}
	}
}

// stood is what stands in a device's root, a line a record.
func (n *shareNet) stood(key identity.Key) string {
	n.t.Helper()
	stand, _ := split(n.waits(key))
	var out []string
	for _, r := range stand {
		line := fmt.Sprintf("%s %s %d", r.Op, r.Bucket, r.Part)
		if r.Flags != 0 {
			line += fmt.Sprintf(" f%d", r.Flags)
		}
		if r.Key != "" {
			k, err := identity.ParseKey(r.Key)
			if err != nil {
				n.t.Fatalf("a record that stands names %q", r.Key)
			}
			line += " " + k.Short()
		}
		out = append(out, line)
	}
	return strings.Join(out, "|")
}

// markInForce is how stood prints the mark of the bucket "kept" once
// the rule is in force for it.
const markInForce = "lnd kept 1 f128"

// of is the bucket's line in a device's status of the switch.
func (d *sharer) of(bucket string) SwitchStatus {
	d.t.Helper()
	for _, s := range d.s.Status(context.Background()).Switch {
		if s.Bucket == bucket {
			return s
		}
	}
	return SwitchStatus{}
}

func (d *sharer) owns(bucket string) bool {
	for _, b := range d.s.Status(context.Background()).Buckets {
		if b.Name == bucket {
			return true
		}
	}
	return false
}

// A bucket has no number until a device stands by for it, and the
// device that keeps it reads no root for it until then: its tail is
// what it was. From then on the keeping device answers OK only after a
// reading of the roots that began once its own was confirmed, and a
// reading that is not sure is no reading.
func TestABucketHasANumberOnceADeviceStandsBy(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	k, a := n.device(own, withSwitch(slow, nil)), n.device(deviceKey(7), withSwitch(slow, nil))
	k.must(k.do("PUT", "/kept", nil, nil, nil), 200)
	k.must(k.do("PUT", "/plain", nil, nil, nil), 200)
	k.put("kept", "one", []byte("one"))
	if _, err := k.s.Share(ctx, "kept", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.Attach(ctx, "kept", own); err != nil {
		t.Fatal(err)
	}

	// No number: nothing stands, the tail is the changes alone, and a
	// change reads no root.
	if got := n.stood(own); got != "" {
		t.Fatalf("before a device stands by, the keeping device's root says: %s", got)
	}
	_, changes := split(n.waits(own))
	if want, err := tail.Encode(changes); err != nil || want != n.root(own).Note {
		t.Fatalf("the tail of a device none of whose buckets has a number is not its changes alone (%v)", err)
	}
	reads := n.e.Readings()
	k.put("kept", "two", []byte("two"))
	if n.e.Readings() != reads {
		t.Fatalf("a change to a bucket without a number read the roots %d times", n.e.Readings()-reads)
	}
	if _, err := a.s.Take(ctx, "kept"); !errors.Is(err, ErrNoNumber) {
		t.Fatalf("a bucket without a number was taken: %v", err)
	}
	if got := n.stood(a.key); got != "" {
		t.Fatalf("a taking that was refused left in the root: %s", got)
	}
	if _, err := a.s.Standby(ctx, "plain", true, 0); err == nil || !strings.Contains(err.Error(), "attached to no bucket") {
		t.Fatalf("standing by for a bucket the device is not attached to: %v", err)
	}
	if _, err := k.s.Standby(ctx, "kept", true, 0); err == nil || !strings.Contains(err.Error(), "itself") {
		t.Fatalf("standing by for a bucket of the device's own: %v", err)
	}

	// A device stands by: the bucket has the number 1, in the root of
	// the device that keeps it, with whom it is shared with; the device
	// that stands by says so in its own.
	st, err := a.s.Standby(ctx, "kept", true, 90*time.Second)
	if err != nil || !st.On || st.Number != 1 || st.After != 90 || st.Device != own.String() || st.Warning != "" {
		t.Fatalf("standby: %+v %v", st, err)
	}
	if got := n.stood(own); got != fmt.Sprintf("kps kept 1|%s|lnd kept 0 f%d", markInForce, flagEvery) {
		t.Fatalf("the keeping device's root says: %s", got)
	}
	if got := n.stood(a.key); got != "sby kept 90 "+own.Short() {
		t.Fatalf("the root of the device that stands by says: %s", got)
	}
	if s := k.of("kept"); !s.Keeps || s.Number != 1 || s.Given || s.StandsBy {
		t.Fatalf("the keeping device's status: %+v", s)
	}
	if s := a.of("kept"); !s.StandsBy || s.After != 90 || s.Keeps {
		t.Fatalf("the status of the device that stands by: %+v", s)
	}
	// The other bucket has none.
	if s := k.of("plain"); s.Number != 0 {
		t.Fatalf("a bucket nobody stands by for has a number: %+v", s)
	}

	// From now on a change is answered after a reading that began once
	// the root was confirmed.
	reads = n.e.Readings()
	k.put("kept", "three", []byte("three"))
	if n.e.Readings() == reads {
		t.Fatal("a change to a bucket with a number was answered OK without a reading of the roots")
	}
	a.put("kept", "from-a", []byte("through the keeping device"))
	// A reading that too few servers answered is no reading: the change
	// is in the root, and the program is not told OK.
	n.e.RootsAnswered = 1
	if r := k.do("PUT", "/kept/unsure", nil, nil, []byte("x")); r.Status != 503 || !strings.Contains(string(r.Body), "SlowDown") {
		t.Fatalf("a change answered after a reading that was not sure: %d %s", r.Status, r.Body)
	}
	// A change to the bucket that has no number is answered as before.
	k.put("plain", "p", []byte("p"))
	n.e.RootsAnswered = -1
	k.put("kept", "four", []byte("four"))
	if got := strings.Join(k.keys("kept", "", 100), " "); got != "four from-a one three two unsure" {
		t.Fatalf("the bucket holds: %s", got)
	}

	// Who the bucket is shared with stands in the root as it changes.
	if _, err := k.s.Share(ctx, "kept", []identity.Key{a.key, deviceKey(9)}); err != nil {
		t.Fatal(err)
	}
	if got := n.stood(own); got != "kps kept 1|"+markInForce+"|lnd kept 0 "+a.key.Short()+"|lnd kept 0 "+deviceKey(9).Short() {
		t.Fatalf("after the sharing changed, the keeping device's root says: %s", got)
	}

	// It stands by no longer: its root says so, and the bucket keeps its
	// number.
	if _, err := a.s.Standby(ctx, "kept", false, 0); err != nil {
		t.Fatal(err)
	}
	if got := n.stood(a.key); got != "" {
		t.Fatalf("the root of a device that stands by no longer says: %s", got)
	}
	if s := k.of("kept"); !s.Keeps || s.Number != 1 {
		t.Fatalf("the bucket lost its number: %+v", s)
	}
	// A bucket that is deleted loses it.
	for _, key := range k.keys("kept", "", 100) {
		k.must(k.do("DELETE", "/kept/"+key, nil, nil, nil), 204)
	}
	k.must(k.do("DELETE", "/kept", nil, nil, nil), 204)
	k.put("plain", "q", []byte("q"))
	if got := n.stood(own); got != "" {
		t.Fatalf("after the bucket was deleted, the root says: %s", got)
	}
}

// The device that keeps a bucket is lost, and the device that stands by
// takes it by itself: with what was told OK and not folded, with whom
// it was shared with and with the issuer it was lent to. A third device
// follows it there, and so does a device on a seat that the issuer
// signed, without a person. The first device, when it is back, gives
// the bucket up, is attached to the one that has it and stands by for
// the bucket in its turn.
func TestADeviceThatStandsByTakesTheBucket(t *testing.T) {
	readsOften(t)
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	k := newLender(t, n, withSwitch(slow, nil))
	// The device that stands by has a book of seats of its own.
	aBook := seat.Open(seat.Config{Dir: t.TempDir(), Self: seat.Self{Network: "testnet", Member: k.seed.MemberKey(), Device: deviceKey(7)}, Log: n.log})
	a := n.device(deviceKey(7), withSwitch(brisk, func(c *ServiceConfig) { c.Seats = aBook }))
	aBook.SetBuckets(a.s)
	c := n.device(deviceKey(8), withSwitch(brisk, nil))

	folded, big := random(5000, 3), random(9<<10, 4)
	k.must(k.do("PUT", "/kept", nil, nil, nil), 200)
	k.put("kept", "folded", folded)
	k.fold()
	k.put("kept", "waits/big", big)
	k.put("kept", "waits/small", []byte("small"))
	k.put("kept", "gone", []byte("gone"))
	k.must(k.do("DELETE", "/kept/gone", nil, nil, nil), 204)
	if _, err := k.s.Share(ctx, "kept", nil); err != nil {
		t.Fatal(err)
	}
	is, err := seat.Appoint(k.seed, "testnet", own, 900, time.Now().Add(-time.Minute), 6, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if err := k.book.Appoint(ctx, "pods", []string{"kept"}, false, &is.Appointment); err != nil {
		t.Fatal(err)
	}
	for _, d := range []*sharer{a, c} {
		if _, err := d.s.Attach(ctx, "kept", own); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.s.Standby(ctx, "kept", true, 0); err != nil {
		t.Fatal(err)
	}
	// The lending was made before the bucket had a number: the root
	// says it once it has one.
	if got := n.stood(own); got != fmt.Sprintf("kps kept 1|%s|lnd kept 0 f%d|lnd kept 0 f%d %s", markInForce, flagEvery, flagIssuer, is.Key().Short()) {
		t.Fatalf("the keeping device's root says: %s", got)
	}
	// A lending made afterwards is in the root when the command that
	// made it asks, and by itself within a look when nothing asks; one
	// that is ended leaves it the same way.
	other, err := seat.Appoint(k.seed, "testnet", own, 901, time.Now().Add(-time.Minute), 6, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if err := k.book.Appoint(ctx, "more", []string{"kept"}, true, &other.Appointment); err != nil {
		t.Fatal(err)
	}
	if err := k.s.Told(ctx); err != nil {
		t.Fatal(err)
	}
	if got := n.stood(own); !strings.Contains(got, fmt.Sprintf("lnd kept 0 f%d %s", flagIssuer|flagReadOnly, other.Key().Short())) {
		t.Fatalf("after another issuer was appointed, the keeping device's root says: %s", got)
	}
	if _, err := k.book.End("more"); err != nil {
		t.Fatal(err)
	}
	soon(t, "the root says the lending was ended", func() bool { return !strings.Contains(n.stood(own), other.Key().Short()) }, func() string { return n.stood(own) })
	// A device on a seat the issuer signed, which knows who stands by.
	pod := n.onSeatThatFollows(endingPeer(t, is), own, []identity.Key{a.key}, "kept")
	pod.ready(ctx)
	pod.put("kept", "from-pod", []byte("through the first device"))
	c.put("kept", "from-c", []byte("c"))
	want := "folded from-c from-pod waits/big waits/small"
	if got := strings.Join(k.keys("kept", "", 100), " "); got != want {
		t.Fatalf("the bucket holds: %s", got)
	}

	// The first device is lost, with changes it never folded.
	k.end()
	n.set(own, true, false)
	// While it takes the bucket it answers nothing for it: the first
	// answer it gives holds the last change the first device told OK,
	// which waited in that device's root behind a change that takes a
	// key away.
	soon(t, "the device that stands by keeps the bucket and answers for it", func() bool {
		switch r := a.do("GET", "/kept/from-c", nil, nil, nil); r.Status {
		case 200:
			return a.of("kept").Keeps
		case 503:
		default:
			t.Errorf("a request for a bucket that is being taken: %d", r.Status)
		}
		return false
	}, func() string { return fmt.Sprintf("%+v", a.of("kept")) })
	if s := a.of("kept"); s.Number != 2 || s.Claims != 0 || s.StandsBy {
		t.Fatalf("the status of the device that took the bucket: %+v", s)
	}
	if got := strings.Join(a.keys("kept", "", 100), " "); got != want {
		t.Fatalf("the bucket holds on the device that took it: %s", got)
	}
	if !bytes.Equal(a.get("kept", "folded"), folded) || !bytes.Equal(a.get("kept", "waits/big"), big) {
		t.Fatal("an object differs on the device that took the bucket")
	}
	a.must(a.do("GET", "/kept/gone", nil, nil, nil), 404)
	// Its root says it keeps the bucket at the next number, with whom
	// it is shared with and lent to; its claim and its standing by are
	// over.
	soon(t, "the root of the device that took the bucket", func() bool {
		return n.stood(a.key) == fmt.Sprintf("kps kept 2|%s|lnd kept 0 f%d|lnd kept 0 f%d %s", markInForce, flagEvery, flagIssuer, is.Key().Short())
	}, func() string { return n.stood(a.key) })
	// The lending came with it, under its name, and the list of the
	// shared buckets says the bucket is its own.
	if got := aBook.Issued("kept"); len(got) != 1 || got[0].Issuer != is.Key() || got[0].Name != "pods" || got[0].Serial != 900 || got[0].Hours != 6 || got[0].ReadOnly {
		t.Fatalf("the book of the device that took the bucket: %+v", got)
	}
	if a.keptBy("kept") != (identity.Key{}) {
		t.Fatal("the device that took the bucket is still attached to it")
	}
	// The third device and the seat follow by themselves, and both
	// store through the device that has the bucket now.
	soon(t, "the third device follows", func() bool { return c.keptBy("kept") == a.key }, func() string { return "" })
	soon(t, "the seat follows", func() bool { return pod.keptBy("kept") == a.key }, func() string { return "" })
	c.put("kept", "after-c", []byte("after"))
	pod.put("kept", "after-pod", []byte("after"))
	if got := string(pod.get("kept", "waits/small")); got != "small" {
		t.Fatalf("the seat reads through the device that took the bucket: %q", got)
	}
	want = "after-c after-pod " + want
	if got := strings.Join(a.keys("kept", "", 100), " "); got != want {
		t.Fatalf("the bucket holds after the others followed: %s", got)
	}

	// The first device is back with what it had: it gives the bucket
	// up, forgets whom it lent it to, and is attached to the other. Of
	// the bucket its root says that it stands by for it, and nothing
	// else: with its own wait, an hour here, since the device that took
	// the bucket stood by with one of its own that no root says.
	n.set(own, false, false)
	k.up()
	k.book.SetBuckets(k.s)
	soon(t, "the first device is attached to the one that took the bucket", func() bool { return !k.owns("kept") && k.keptBy("kept") == a.key }, func() string { return n.stood(own) })
	soon(t, "the root of the device that gave the bucket up says that it stands by, and nothing else", func() bool { return n.stood(own) == "sby kept 3600 "+a.key.Short() }, func() string { return n.stood(own) })
	if s := k.of("kept"); !s.StandsBy || s.After != 3600 || s.Keeps || s.Given || s.Number != 0 {
		t.Fatalf("the status of the device that gave the bucket up: %+v", s)
	}
	if got := k.book.Issued("kept"); len(got) != 0 {
		t.Fatalf("the device that gave the bucket up still lends it: %+v", got)
	}
	if sh := k.s.Status(ctx).Shared; len(sh) != 0 {
		t.Fatalf("the device that gave the bucket up still shares it: %+v", sh)
	}
	k.put("kept", "back", []byte("through the other device"))
	want = "after-c after-pod back " + strings.TrimPrefix(want, "after-c after-pod ")
	for _, d := range []*sharer{k.sharer, a, c, pod} {
		if got := strings.Join(d.keys("kept", "", 100), " "); got != want {
			t.Fatalf("the bucket as %s lists it: %s", d.key.Short(), got)
		}
	}
	// The seat does not go back to the device that made it, which
	// answers again and keeps the bucket no longer.
	time.Sleep(10 * brisk.Every)
	if pod.keptBy("kept") != a.key {
		t.Fatal("the seat went back to a device that keeps the bucket no longer")
	}
}

// onSeatThatFollows starts a device on a seat an issuer signed, whose
// issuer named the devices that stand by for the one that made it.
func (n *shareNet) onSeatThatFollows(p identity.Peer, keeper identity.Key, standbys []identity.Key, buckets ...string) *sharer {
	n.t.Helper()
	return n.onSeatThatFollowsWith(p, keeper, standbys, brisk, buckets...)
}

// The device that keeps a bucket answers and another takes the bucket
// all the same, as when the two cannot reach each other: the first
// gives the bucket up at its next change, which is not told OK, and
// every change it did tell OK is in the bucket.
func TestTheKeepingDeviceGivesTheBucketUp(t *testing.T) {
	readsOften(t)
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	// The first device looks when the test says, so that what it says
	// between a change that is refused and its next look can be read.
	never := SwitchTimes{Every: time.Hour, After: time.Hour, Each: time.Hour, Ask: time.Second, Silent: time.Hour}
	k, a := n.device(own, withSwitch(never, nil)), n.device(deviceKey(7), withSwitch(slow, nil))
	k.must(k.do("PUT", "/kept", nil, nil, nil), 200)
	if _, err := k.s.Share(ctx, "kept", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.Attach(ctx, "kept", own); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.Standby(ctx, "kept", true, 0); err != nil {
		t.Fatal(err)
	}
	k.put("kept", "told-ok", []byte("told OK"))

	took, err := a.s.Take(ctx, "kept")
	if err != nil || took.Number != 2 || took.Warning != "" {
		t.Fatalf("take: %+v %v", took, err)
	}
	if got := string(a.get("kept", "told-ok")); got != "told OK" {
		t.Fatalf("what the first device told OK, on the one that took the bucket: %q", got)
	}
	// The first device has not looked yet: it reads what it has for a
	// while, and its next change is not told OK.
	if r := k.do("PUT", "/kept/late", nil, nil, []byte("late")); r.Status != 503 || !strings.Contains(string(r.Body), "another device") {
		t.Fatalf("a change on the device the bucket was taken from: %d %s", r.Status, r.Body)
	}
	if s := k.of("kept"); !s.Given || s.Keeps || s.Number != 1 {
		t.Fatalf("the status of the device that gave the bucket up: %+v", s)
	}
	if r := k.do("GET", "/kept/told-ok", nil, nil, nil); r.Status != 503 {
		t.Fatalf("a read of a bucket that was given up: %d", r.Status)
	}
	// It lets go of the bucket, and its requests go to the other.
	soon(t, "the first device is attached to the one that took the bucket", func() bool {
		k.s.look(ctx, k.g)
		return !k.owns("kept") && k.keptBy("kept") == a.key
	}, func() string { return "" })
	a.must(a.do("GET", "/kept/late", nil, nil, nil), 404)
	k.put("kept", "late", []byte("through the other"))
	if got := string(a.get("kept", "late")); got != "through the other" {
		t.Fatalf("stored through the device that took the bucket: %q", got)
	}
	// And the first can take it back, at the next number.
	if _, err := k.s.Standby(ctx, "kept", true, 0); err != nil {
		t.Fatal(err)
	}
	back, err := k.s.Take(ctx, "kept")
	if err != nil || back.Number != 3 {
		t.Fatalf("taking the bucket back: %+v %v", back, err)
	}
	if got := strings.Join(k.keys("kept", "", 100), " "); got != "late told-ok" {
		t.Fatalf("the bucket on the device that took it back: %s", got)
	}
	soon(t, "the other device is attached to the first again", func() bool { return !a.owns("kept") && a.keptBy("kept") == own }, func() string { return "" })
}

// A read is answered from a reading of the roots that is not old, and a
// device that reads them again and sees its bucket taken answers no
// read more.
func TestAReadOfABucketThatWasTaken(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	never := SwitchTimes{Every: time.Hour, After: time.Hour, Each: time.Hour, Ask: time.Second, Silent: time.Hour}
	k, a := n.device(own, withSwitch(never, nil)), n.device(deviceKey(7), withSwitch(never, nil))
	k.must(k.do("PUT", "/kept", nil, nil, nil), 200)
	k.put("kept", "one", []byte("one"))
	if _, err := k.s.Share(ctx, "kept", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.Attach(ctx, "kept", own); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.Standby(ctx, "kept", true, 0); err != nil {
		t.Fatal(err)
	}
	k.put("kept", "two", []byte("two"))
	if _, err := a.s.Take(ctx, "kept"); err != nil {
		t.Fatal(err)
	}
	// Within the time a reading counts for, the first device reads what
	// it has and reads no root.
	reads := n.e.Readings()
	if got := string(k.get("kept", "one")); got != "one" {
		t.Fatalf("a read while the last reading counts: %q", got)
	}
	if n.e.Readings() != reads {
		t.Fatal("a read within the time of the last reading read the roots")
	}
	// Past it, the read reads the roots, and is refused.
	k.g.mu.Lock()
	k.g.sureAt = k.g.sureAt.Add(-2 * readFresh)
	k.g.mu.Unlock()
	if r := k.do("GET", "/kept/one", nil, nil, nil); r.Status != 503 || !strings.Contains(string(r.Body), "another device") {
		t.Fatalf("a read once the roots were read again: %d %s", r.Status, r.Body)
	}
	// And one whose reading is not sure is refused too, on the device
	// that has the bucket.
	a.g.mu.Lock()
	a.g.sureAt = a.g.sureAt.Add(-2 * readFresh)
	a.g.mu.Unlock()
	n.e.RootsAnswered = 1
	if r := a.do("GET", "/kept/one", nil, nil, nil); r.Status != 503 || !strings.Contains(string(r.Body), "could not be read surely") {
		t.Fatalf("a read after a reading that was not sure: %d %s", r.Status, r.Body)
	}
	n.e.RootsAnswered = -1
	if got := string(a.get("kept", "two")); got != "two" {
		t.Fatalf("a read on the device that has the bucket: %q", got)
	}
}

// Two devices claim one bucket at one number: each reads the other's
// claim, and neither has the bucket. The one that tries again, alone,
// has it. A claim that stood when the agent stopped is decided when it
// starts.
func TestTwoDevicesThatClaimTogether(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	never := SwitchTimes{Every: time.Hour, After: time.Hour, Each: time.Hour, Ask: time.Second, Silent: time.Hour}
	k := n.device(own, withSwitch(never, nil))
	a, b := n.device(deviceKey(7), withSwitch(never, nil)), n.device(deviceKey(8), withSwitch(never, nil))
	k.must(k.do("PUT", "/kept", nil, nil, nil), 200)
	k.put("kept", "one", []byte("one"))
	if _, err := k.s.Share(ctx, "kept", nil); err != nil {
		t.Fatal(err)
	}
	for _, d := range []*sharer{a, b} {
		if _, err := d.s.Attach(ctx, "kept", own); err != nil {
			t.Fatal(err)
		}
		if _, err := d.s.Standby(ctx, "kept", true, 0); err != nil {
			t.Fatal(err)
		}
	}
	k.end()
	n.set(own, true, false)
	// Both wrote their claim before either read.
	claim := func(d *sharer, e int) {
		t.Helper()
		d.g.mu.Lock()
		d.g.claims["kept"] = e
		d.g.standGen++
		d.g.mu.Unlock()
		if err := d.g.publish(ctx); err != nil {
			t.Fatal(err)
		}
	}
	claim(a, 2)
	claim(b, 2)
	for _, d := range []*sharer{a, b} {
		s, err := d.g.see(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !s.notBelow("kept", 2, d.key, counted{}) {
			t.Fatalf("%s read no claim of the other", d.key.Short())
		}
	}
	// The first to decide gives way; a claim is never settled by a key.
	a.g.taking.Lock()
	_, err := a.g.decide(ctx, "kept")
	a.g.taking.Unlock()
	if !errors.Is(err, ErrOutrun) || a.owns("kept") {
		t.Fatalf("a device that read another's claim at its number: %v", err)
	}
	if got := n.stood(a.key); got != "sby kept 3600 "+own.Short() {
		t.Fatalf("the root of the device that gave way says: %s", got)
	}
	// The other's claim stood while its agent was stopped: it is decided
	// at the start, and it is alone now.
	b.restart()
	if s := b.of("kept"); s.Claims != 2 || s.Keeps {
		t.Fatalf("the claim after the agent started again: %+v", s)
	}
	// What the agent does every few seconds while it runs.
	b.g.tick(ctx)
	soon(t, "the device whose claim stood has the bucket", func() bool { return b.owns("kept") && b.of("kept").Keeps }, func() string { return n.stood(b.key) })
	if s := b.of("kept"); s.Number != 2 || s.Claims != 0 {
		t.Fatalf("the status of the device that took the bucket: %+v", s)
	}
	if got := string(b.get("kept", "one")); got != "one" {
		t.Fatalf("the bucket on the device that took it: %q", got)
	}
	// A device that claims later claims a later number, and the one
	// that has the bucket gives it up at its next change.
	took, err := a.s.Take(ctx, "kept")
	if err != nil || took.Number != 3 {
		t.Fatalf("a later taking: %+v %v", took, err)
	}
	if r := b.do("PUT", "/kept/late", nil, nil, []byte("late")); r.Status != 503 {
		t.Fatalf("a change on the device the bucket was taken from: %d", r.Status)
	}
}

// A device from before the switch keeps a bucket: it answers that it
// does not read the question, no device stands by for its bucket, and
// its bucket has no number.
func TestADeviceFromBeforeGivesNoNumber(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	k, a := n.device(own, nil), n.device(deviceKey(7), nil)
	k.must(k.do("PUT", "/kept", nil, nil, nil), 200)
	if _, err := k.s.Share(ctx, "kept", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.Attach(ctx, "kept", own); err != nil {
		t.Fatal(err)
	}
	// What an agent from before answers to a version it does not know.
	for _, op := range []string{askWho, askNumber} {
		q := question{V: 3, Op: op, Bucket: "kept"}
		if h := hearRaw(t, k.s, a.key, mustMarshal(t, &q)); h.Status != errNewer.Status || h.Code != errNewer.Code {
			t.Errorf("a question of a version no agent knows: %+v", h)
		}
		// One of the two versions with the other's question is none.
		q = question{V: askVersion, Op: op, Bucket: "kept"}
		if h := hearRaw(t, k.s, a.key, mustMarshal(t, &q)); h.Status != errNewer.Status {
			t.Errorf("%s asked in version 1: %+v", op, h)
		}
		q = question{V: askSwitch, Op: askList, Bucket: "kept"}
		if h := hearRaw(t, k.s, a.key, mustMarshal(t, &q)); h.Status != errNewer.Status {
			t.Errorf("a listing asked in version 2: %+v", h)
		}
	}
	// A guard that says the device could be put back to an agent from
	// before: it gives no number, and stands by for nothing.
	guarded := errors.New("an earlier agent is kept beside this one")
	k.s.cfg.GuardSwitch = func() error { return guarded }
	if _, err := a.s.Standby(ctx, "kept", true, 0); err == nil || !strings.Contains(err.Error(), guarded.Error()) {
		t.Fatalf("standing by for a bucket of a device that gives no number: %v", err)
	}
	if got := n.stood(own) + n.stood(a.key); got != "" {
		t.Fatalf("a standing by that was refused left in a root: %s", got)
	}
	k.s.cfg.GuardSwitch = nil
	a.s.cfg.GuardSwitch = func() error { return guarded }
	if _, err := a.s.Standby(ctx, "kept", true, 0); !errors.Is(err, guarded) {
		t.Fatalf("standing by on a device that could be put back: %v", err)
	}
	if _, err := a.s.Take(ctx, "kept"); !errors.Is(err, guarded) {
		t.Fatalf("taking on a device that could be put back: %v", err)
	}
	// A seat stands by for nothing, and gives no bucket a number.
	h := hearPeerV(t, k.s, identity.Peer{Device: deviceKey(9), Member: n.e.Member, Certificate: seatCert(deviceKey(9))}, question{Op: askNumber, Bucket: "kept"})
	if h.Status == 0 {
		t.Fatalf("a seat was answered a number: %+v", h)
	}
}

// hearPeerV is hearPeer for a question in the version its kind has.
func hearPeerV(t *testing.T, s *Service, from identity.Peer, q question) *heard {
	t.Helper()
	q.V = versionOf(q.Op)
	out, err := s.Kept(context.Background(), from, mustMarshal(t, &q))
	if err != nil {
		t.Fatal(err)
	}
	var h heard
	if err := identity.Unmarshal(out, &h); err != nil {
		t.Fatalf("an answer that does not read: %v", err)
	}
	return &h
}

// The records that stand in a tail and the two questions of a switch
// are pinned: a change to one is a change of format.
func TestTheRecordsOfASwitchArePinned(t *testing.T) {
	var issuer identity.Key
	issuer[0], issuer[31] = 0xa1, 0x07
	c := Carried{Issuer: issuer, Name: "pods", Serial: 900, Hours: 24, Made: time.Unix(1798675200, 0).UTC(), Lent: time.Unix(1798675260, 0).UTC(), ReadOnly: true}
	rec, err := lentRecord("kept", c)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Flags != flagIssuer|flagReadOnly || rec.Op != "lnd" || rec.Bucket != "kept" || rec.Key != issuer.String() || rec.Part != 0 || rec.At != 0 {
		t.Fatalf("the record of a lending: %+v", rec)
	}
	if got := hex.EncodeToString(rec.Entry.Inline); got != "a661681818616c1a6b359b3c616d1a6b359b00616e64706f64736173190384617601" {
		t.Fatalf("the form of a lending: %s", got)
	}
	back, err := carriedOf(&rec)
	if err != nil || back != c {
		t.Fatalf("a lending read back: %+v %v", back, err)
	}
	// One that ends says when.
	c.Ends, c.ReadOnly = time.Unix(1800000000, 0).UTC(), false
	if rec, err = lentRecord("kept", c); err != nil {
		t.Fatal(err)
	}
	if back, err = carriedOf(&rec); err != nil || back != c {
		t.Fatalf("a lending that ends read back: %+v %v", back, err)
	}
	// A form of another version, or with a field this one does not
	// know, is not read.
	for name, raw := range map[string][]byte{
		"another version":  mustMarshal(t, &lentForm{V: 2, Name: "pods", Serial: 1, Hours: 1}),
		"an unknown field": mustMarshal(t, map[string]any{"v": 1, "n": "pods", "s": 1, "h": 1, "m": 1, "l": 1, "x": 1}),
		"nothing":          nil,
	} {
		bad := rec
		e := *rec.Entry
		e.Inline = raw
		bad.Entry = &e
		if _, err := carriedOf(&bad); err == nil {
			t.Errorf("a lending with %s was read", name)
		}
	}
	// The names of the records, the flags and the questions.
	if got := strings.Join([]string{opKeeps, opClaims, opStands, opLent, opWaited, opGiven, askWho, askNumber}, " "); got != "kps clm sby lnd wtd gvn who num" {
		t.Fatalf("the names: %s", got)
	}
	if flagGiven != 4 || flagReadOnly != 8 || flagEvery != 16 || flagIssuer != 32 || flagWaits != 64 || flagCircle != 128 {
		t.Fatalf("the flags: %d %d %d %d %d %d", flagGiven, flagReadOnly, flagEvery, flagIssuer, flagWaits, flagCircle)
	}
	// The mark of a bucket that is held to its circle is a lending that
	// names nobody. An agent from before the rule reads a lending with
	// the flags of an issuer, of one that only reads and of every
	// device, and takes no bucket whose root has a lending with
	// another: that is what keeps it from a bucket with the mark, in
	// force or not yet, so the mark's flag is none of those.
	m, not := mark("kept", true), mark("kept", false)
	if m.Op != "lnd" || m.Bucket != "kept" || m.Key != "" || m.Part != 1 || m.Flags != 128 || m.At != 0 || m.Entry != nil || not.Part != 0 || not.Flags != 128 {
		t.Fatalf("the mark: %+v %+v", m, not)
	}
	if flagCircle&(flagIssuer|flagReadOnly|flagEvery) != 0 || !isMark(&m) || !isMark(&not) || isMark(&rec) || isMark(&record{Op: opClaims, Bucket: "kept", Flags: flagCircle}) {
		t.Fatal("the mark is read as a lending an agent from before takes, or a lending as the mark")
	}
	// And a claim as a device that knows the rule writes it.
	if c := claimOf("kept", 3); c.Op != "clm" || c.Part != 3 || c.Flags != 128 || c.Key != "" {
		t.Fatalf("the claim: %+v", c)
	}
	var stand []string
	for _, op := range []string{opPut, opDelete, opMake, opRemove, opPoint, opUpload, opPart, opAbort, opGiven, opKeeps, opClaims, opStands, opLent, opWaited} {
		if stands(op) {
			stand = append(stand, op)
		}
	}
	sort.Strings(stand)
	if got := strings.Join(stand, " "); got != "clm kps lnd sby wtd" {
		t.Fatalf("the records that stand: %s", got)
	}
	// The questions: version 2 for the two of a switch, version 1 for
	// every other, and the answer's two fields.
	q := question{V: askSwitch, Op: askWho, Bucket: "kept"}
	if got := hex.EncodeToString(mustMarshal(t, &q)); got != "a36162646b657074616f6377686f617602" {
		t.Fatalf("the question of who keeps a bucket: %s", got)
	}
	h := heard{V: askSwitch, Keeps: true, Number: 3}
	raw := mustMarshal(t, &h)
	var again heard
	if err := identity.Unmarshal(raw, &again); err != nil || !again.Keeps || again.Number != 3 || again.V != 2 {
		t.Fatalf("the answer read back: %+v %v", again, err)
	}
	if got := hex.EncodeToString(raw); got != "a3617602626b70f5636e756d03" {
		t.Fatalf("the answer of a switch: %s", got)
	}
	for _, op := range []string{askChange, askEntry, askList, askUpload} {
		if versionOf(op) != 1 {
			t.Errorf("%s is asked in version %d", op, versionOf(op))
		}
	}
	if versionOf(askWho) != 2 || versionOf(askNumber) != 2 {
		t.Error("a question of a switch is not asked in version 2")
	}
	// A reading for the rule: a root that does not open, or whose tail
	// this version does not read, is no reading.
	n := newShareNet(t, nil)
	_, own := ids()
	k := n.device(own, nil)
	k.must(k.do("PUT", "/kept", nil, nil, nil), 200)
	if _, err := k.g.see(context.Background()); err != nil {
		t.Fatalf("a reading: %v", err)
	}
	n.e.AddRoot(deviceKey(9), engine.Root{WrittenAt: time.Now(), Note: "s3t9:newer"})
	if _, err := k.g.see(context.Background()); !errors.Is(err, engine.ErrRootsUnsure) {
		t.Fatalf("a reading with a root whose tail is not read: %v", err)
	}
	n.e.DropRoot(deviceKey(9))
	n.e.AddRoot(deviceKey(9), engine.Root{WrittenAt: time.Now()})
	n.e.SetUnopenable(deviceKey(9))
	if _, err := k.g.see(context.Background()); !errors.Is(err, engine.ErrRootsUnsure) {
		t.Fatalf("a reading with a root that does not open: %v", err)
	}
}

// breaks is a device's engine whose roots stop reaching the storage
// servers when a test says: left is how many still do, and all do while
// it is negative.
type breaks struct {
	engine.Engine
	left atomic.Int64
	// blind says the device reaches too few storage servers to read
	// the member's roots.
	blind atomic.Bool
}

func (b *breaks) GetRoots(ctx context.Context, member identity.Key) (*engine.Roots, error) {
	if b.blind.Load() {
		return nil, fmt.Errorf("%w: 1 of 4 answered", engine.ErrRootsUnsure)
	}
	return b.Engine.GetRoots(ctx, member)
}

func (b *breaks) PutRoot(ctx context.Context, root engine.Root) (uint64, error) {
	if b.left.Load() >= 0 && b.left.Add(-1) < 0 {
		b.left.Store(0)
		return 0, errors.New("the storage servers are away")
	}
	return b.Engine.PutRoot(ctx, root)
}

// halfTaken sets up a bucket whose taking stopped halfway: the first
// device kept it and is lost, and the second wrote its claim, made the
// bucket here from the first root of the taking and then lost the
// storage servers, before the change that takes a key away and the one
// after it were here. It answers the device that took half, whose roots
// reach no server until its agent starts again, and a third device that
// stands by too.
func halfTaken(t *testing.T) (n *shareNet, a *sharer, b *sharer) {
	t.Helper()
	ctx := context.Background()
	n = newShareNet(t, nil)
	_, own := ids()
	never := SwitchTimes{Every: time.Hour, After: time.Hour, Each: time.Hour, Ask: time.Second, Silent: time.Hour}
	k := n.device(own, withSwitch(never, nil))
	var wraps []*breaks
	a = n.device(deviceKey(7), withSwitch(never, func(c *ServiceConfig) {
		w := &breaks{Engine: c.Engine}
		w.left.Store(-1)
		wraps = append(wraps, w)
		c.Engine = w
	}))
	b = n.device(deviceKey(8), withSwitch(never, nil))
	k.must(k.do("PUT", "/kept", nil, nil, nil), 200)
	k.put("kept", "one", []byte("one"))
	k.fold()
	k.put("kept", "two", []byte("two"))
	k.must(k.do("DELETE", "/kept/one", nil, nil, nil), 204)
	k.put("kept", "three", []byte("three"))
	if _, err := k.s.Share(ctx, "kept", nil); err != nil {
		t.Fatal(err)
	}
	for _, d := range []*sharer{a, b} {
		if _, err := d.s.Attach(ctx, "kept", own); err != nil {
			t.Fatal(err)
		}
		if _, err := d.s.Standby(ctx, "kept", true, 0); err != nil {
			t.Fatal(err)
		}
	}
	k.end()
	n.set(own, true, false)

	a.g.mu.Lock()
	a.g.claims["kept"] = 2
	a.g.standGen++
	a.g.mu.Unlock()
	if err := a.g.publish(ctx); err != nil {
		t.Fatal(err)
	}
	wraps[len(wraps)-1].left.Store(1)
	a.g.taking.Lock()
	_, err := a.g.decide(ctx, "kept")
	a.g.taking.Unlock()
	if err == nil || errors.Is(err, ErrOutrun) || !strings.Contains(err.Error(), "not all here yet") {
		t.Fatalf("a taking that lost the storage servers halfway: %v", err)
	}
	// Half of it is here and in this device's root, under its claim.
	if !a.owns("kept") {
		t.Fatal("the taking stopped before anything of the bucket was here: the test tries nothing")
	}
	if s := a.of("kept"); s.Claims != 2 || s.Keeps || s.Number != 0 {
		t.Fatalf("the status of a device that took half of a bucket: %+v", s)
	}
	if got := n.stood(a.key); !strings.Contains(got, "clm kept 2") || strings.Contains(got, "kps kept") {
		t.Fatalf("the root of a device that took half of a bucket says: %s", got)
	}
	return n, a, b
}

// answersNothing holds a device to answering nothing for a bucket it
// took half of: no read, no change, no question of another device, no
// number for a device that would stand by, and no lending.
func answersNothing(t *testing.T, n *shareNet, a *sharer) {
	t.Helper()
	ctx := context.Background()
	for _, req := range [][2]string{{"GET", "/kept/two"}, {"GET", "/kept/one"}, {"HEAD", "/kept"}, {"PUT", "/kept/late"}, {"DELETE", "/kept/two"}} {
		if r := a.do(req[0], req[1], nil, nil, []byte("x")); r.Status != 503 {
			t.Fatalf("%s %s on a bucket that is half here: %d %s", req[0], req[1], r.Status, r.Body)
		}
	}
	if keeps, num := a.g.who("kept"); keeps || num != 0 {
		t.Fatalf("a device that took half of a bucket says it keeps it: %v %d", keeps, num)
	}
	if _, ae := a.g.number(ctx, "kept"); ae == nil || ae.Status != 503 {
		t.Fatalf("a number for a bucket that is half here: %+v", ae)
	}
	if ae := a.g.may(ctx, "kept"); ae == nil || !strings.Contains(ae.Message, "not all of it is here") {
		t.Fatalf("a bucket that is half here may be answered: %+v", ae)
	}
	if err := a.s.Keeps(ctx, "kept"); err == nil {
		t.Fatal("a bucket that is half here can be lent with a seat")
	}
}

// A taking that stops halfway leaves the claim: the device answers
// nothing for the bucket, an agent that starts again does not either,
// and the bucket is made again from the root of the device that kept
// it. The first root that says this device keeps it carries all of it.
func TestATakingThatStopsHalfway(t *testing.T) {
	ctx := context.Background()
	n, a, _ := halfTaken(t)
	answersNothing(t, n, a)
	// The agent stops and starts: its root says what it did.
	a.restart()
	if !a.owns("kept") {
		t.Fatal("the half of the bucket left the device at a restart")
	}
	if s := a.of("kept"); s.Claims != 2 || s.Keeps {
		t.Fatalf("the status after the agent started again: %+v", s)
	}
	answersNothing(t, n, a)
	// What the agent does every few seconds while it runs: the claim is
	// decided again, and the bucket made again whole.
	a.g.tick(ctx)
	soon(t, "the device has the bucket", func() bool { return a.of("kept").Keeps }, func() string { return n.stood(a.key) })
	if s := a.of("kept"); s.Number != 2 || s.Claims != 0 {
		t.Fatalf("the status of the device that took the bucket: %+v", s)
	}
	if got := strings.Join(a.keys("kept", "", 100), " "); got != "three two" {
		t.Fatalf("the bucket holds on the device that took it: %s", got)
	}
	if got := string(a.get("kept", "three")); got != "three" {
		t.Fatalf("the last change the first device told OK: %q", got)
	}
	a.must(a.do("GET", "/kept/one", nil, nil, nil), 404)
	if got := n.stood(a.key); !strings.Contains(got, "kps kept 2") || strings.Contains(got, "clm kept") {
		t.Fatalf("the root of the device that took the bucket says: %s", got)
	}
	a.put("kept", "four", []byte("four"))
}

// A device that took half of a bucket and then gives way removes what
// it made of it: a bucket listed with no number and no claim would be
// answered as one of its own, a second bucket of the name. The device
// that takes the bucket instead has all of it.
func TestATakingThatIsGivenUpHalfway(t *testing.T) {
	ctx := context.Background()
	n, a, b := halfTaken(t)
	// Another device claims a later number.
	b.g.mu.Lock()
	b.g.claims["kept"] = 3
	b.g.standGen++
	b.g.mu.Unlock()
	if err := b.g.publish(ctx); err != nil {
		t.Fatal(err)
	}
	// While the servers are away the half cannot be removed for good:
	// the claim stands, and nothing is answered.
	a.g.tick(ctx)
	if s := a.of("kept"); s.Claims != 2 || s.Keeps {
		t.Fatalf("a claim was given up before what was made under it was removed: %+v", s)
	}
	if r := a.do("GET", "/kept/two", nil, nil, nil); r.Status != 503 {
		t.Fatalf("a read of a bucket whose taking was given up: %d", r.Status)
	}
	// The agent stops and starts, and reaches the servers: its root
	// still says the claim and the half, and it finishes there.
	a.restart()
	if !a.owns("kept") || a.of("kept").Claims != 2 {
		t.Fatalf("after the agent started again: %+v", a.of("kept"))
	}
	answersNothing(t, n, a)
	a.g.tick(ctx)
	soon(t, "the device that gave way has nothing of the bucket", func() bool { return !a.owns("kept") && a.of("kept").Claims == 0 }, func() string { return n.stood(a.key) })
	if got := n.stood(a.key); strings.Contains(got, "clm kept") || strings.Contains(got, "kps kept") {
		t.Fatalf("the root of the device that gave way says: %s", got)
	}
	if sh := a.s.Status(ctx).Shared; len(sh) != 0 {
		t.Fatalf("the device that gave way still shares the bucket: %+v", sh)
	}
	// The other takes it from the device that kept it, whole.
	b.g.taking.Lock()
	num, err := b.g.decide(ctx, "kept")
	b.g.taking.Unlock()
	if err != nil || num != 3 {
		t.Fatalf("the device that claimed later: %d %v", num, err)
	}
	if got := strings.Join(b.keys("kept", "", 100), " "); got != "three two" {
		t.Fatalf("the bucket holds on the device that took it: %s", got)
	}
}

// A device that keeps a bucket does not stand by for it, whatever its
// root said: one that gave the bucket up may.
func TestADeviceDoesNotStandByForABucketItKeeps(t *testing.T) {
	g := &Gateway{}
	g.cfg.Now = time.Now
	g.place([]record{
		{Op: opKeeps, Bucket: "mine", Part: 3},
		{Op: opStands, Bucket: "mine", Part: 20},
		{Op: opKeeps, Bucket: "given", Part: 2, Flags: flagGiven},
		{Op: opStands, Bucket: "given", Part: 30},
		{Op: opStands, Bucket: "theirs", Part: 40},
	}, nil)
	if _, ok := g.standby["mine"]; ok {
		t.Fatal("the device stands by for a bucket it keeps")
	}
	if g.standby["given"] != 30 || g.standby["theirs"] != 40 || len(g.standby) != 2 {
		t.Fatalf("what the device stands by for: %v", g.standby)
	}
	if k := g.numbers["mine"]; k == nil || k.n != 3 || k.given {
		t.Fatalf("the bucket it keeps: %+v", k)
	}
}

// A device that keeps a bucket and cannot read the roots tells its
// programs nothing for it, and tells a device that asks whether it
// keeps the bucket nothing either: the one that stands by counts that
// as no answer, and takes the bucket when it reads the roots itself.
// The first device gives the bucket up at its next reading.
func TestAKeepingDeviceThatCannotReadTheRoots(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	never := SwitchTimes{Every: time.Hour, After: time.Hour, Each: time.Hour, Ask: time.Second, Silent: time.Hour}
	var cut *breaks
	k := n.device(own, withSwitch(never, func(c *ServiceConfig) {
		cut = &breaks{Engine: c.Engine}
		cut.left.Store(-1)
		c.Engine = cut
	}))
	a := n.device(deviceKey(7), withSwitch(never, nil))
	k.must(k.do("PUT", "/kept", nil, nil, nil), 200)
	k.put("kept", "one", []byte("one"))
	if _, err := k.s.Share(ctx, "kept", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.Attach(ctx, "kept", own); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.Standby(ctx, "kept", true, 0); err != nil {
		t.Fatal(err)
	}
	asked := func() (bool, int, *apiError) {
		t.Helper()
		at := a.s.attachments()["kept"]
		if at == nil {
			t.Fatal("the second device is attached to the bucket no longer")
		}
		return a.s.whoKeeps(ctx, at.asker, "kept")
	}
	if keeps, num, ae := asked(); ae != nil || !keeps || num != 1 {
		t.Fatalf("the device that keeps the bucket, asked: %v %d %+v", keeps, num, ae)
	}
	// Cut off from the storage servers, it says for a while what it
	// last read, and reads no root for the question.
	cut.blind.Store(true)
	if keeps, num, ae := asked(); ae != nil || !keeps || num != 1 {
		t.Fatalf("a device whose last reading counts, asked: %v %d %+v", keeps, num, ae)
	}
	if st := k.of("kept"); !st.Keeps || st.Unsure {
		t.Fatalf("the status of a device whose last reading counts: %+v", st)
	}
	// Past that it says nothing: not that it keeps the bucket, and not
	// that it does not.
	k.g.mu.Lock()
	k.g.sureAt = k.g.sureAt.Add(-2 * whoFresh)
	k.g.mu.Unlock()
	if _, _, ae := asked(); ae == nil || ae.Status != 503 {
		t.Fatalf("a device that cannot read the roots, asked whether it keeps the bucket: %+v", ae)
	}
	// Its own status says that it goes by its own root alone.
	if st := k.of("kept"); !st.Keeps || !st.Unsure || st.Read.IsZero() {
		t.Fatalf("the status of a device that cannot read the roots: %+v", st)
	}
	for _, req := range [][2]string{{"GET", "/kept/one"}, {"PUT", "/kept/late"}} {
		if r := k.do(req[0], req[1], nil, nil, []byte("x")); r.Status != 503 {
			t.Fatalf("%s %s on a device that cannot read the roots: %d %s", req[0], req[1], r.Status, r.Body)
		}
	}
	// The device that stands by reads the roots, and takes the bucket.
	took, err := a.s.Take(ctx, "kept")
	if err != nil || took.Number != 2 {
		t.Fatalf("the bucket of a device that cannot read the roots is not taken: %+v %v", took, err)
	}
	a.put("kept", "two", []byte("two"))
	// The first device still says nothing, and with the storage servers
	// back the question makes it read: it gave the bucket up.
	if ae := k.g.sure(ctx, "kept"); ae == nil {
		t.Fatal("a device that cannot read the roots is sure of its bucket")
	}
	cut.blind.Store(false)
	if ae := k.g.sure(ctx, "kept"); ae != nil {
		t.Fatalf("a device that reads the roots again: %+v", ae)
	}
	if keeps, num := k.g.who("kept"); keeps || num != 1 {
		t.Fatalf("the device that kept the bucket, once it read the roots: %v %d", keeps, num)
	}
	if r := k.do("PUT", "/kept/late", nil, nil, []byte("x")); r.Status != 503 {
		t.Fatalf("a change on the device that gave the bucket up: %d %s", r.Status, r.Body)
	}
	if got := strings.Join(a.keys("kept", "", 100), " "); got != "one two" {
		t.Fatalf("the bucket on the device that took it: %s", got)
	}
}

// A device attached to a bucket whose keeping device gives no answer
// looks in the roots for the device that keeps it now. When it looks
// before any device took the bucket it looks again soon, and follows:
// it does not wait as it does for a device that answers, and not for
// the bucket.
func TestAnAttachedDeviceLooksAgainSoon(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	never := SwitchTimes{Every: time.Hour, After: time.Hour, Each: time.Hour, Ask: time.Second, Silent: time.Hour}
	slow := SwitchTimes{Every: time.Minute, After: time.Hour, Each: time.Hour, Ask: time.Second, Silent: time.Millisecond}
	var ahead atomic.Int64
	k, a := n.device(own, withSwitch(never, nil)), n.device(deviceKey(7), withSwitch(never, nil))
	c := n.device(deviceKey(8), withSwitch(slow, func(cfg *ServiceConfig) {
		cfg.Now = func() time.Time { return time.Now().Add(time.Duration(ahead.Load())) }
	}))
	k.must(k.do("PUT", "/kept", nil, nil, nil), 200)
	k.put("kept", "one", []byte("one"))
	if _, err := k.s.Share(ctx, "kept", nil); err != nil {
		t.Fatal(err)
	}
	for _, d := range []*sharer{a, c} {
		if _, err := d.s.Attach(ctx, "kept", own); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.s.Standby(ctx, "kept", true, 0); err != nil {
		t.Fatal(err)
	}
	k.end()
	n.set(own, true, false)
	// The device that keeps the bucket is gone, and nobody took it yet:
	// the third device finds it silent, reads the roots, and finds the
	// bucket where it was.
	c.s.follow(ctx, c.g, nil)
	time.Sleep(5 * time.Millisecond)
	c.s.follow(ctx, c.g, nil)
	c.s.fmu.Lock()
	wait := time.Until(c.s.followOf("kept").wait)
	c.s.fmu.Unlock()
	if wait <= slow.Every/2 || wait > slow.Every {
		t.Fatalf("a device whose keeping device gives no answer looks again in %s, and not at its next look", wait)
	}
	if c.keptBy("kept") != own {
		t.Fatal("the third device moved before any device took the bucket")
	}
	// The second device takes it. The third looks again once its short
	// wait is over, and not before.
	if _, err := a.s.Take(ctx, "kept"); err != nil {
		t.Fatal(err)
	}
	c.s.follow(ctx, c.g, nil)
	if c.keptBy("kept") != own {
		t.Fatal("the third device looked again before its wait was over")
	}
	// Its next look comes round a moment before the minute is up.
	ahead.Store(int64(slow.Every - time.Second))
	c.s.follow(ctx, c.g, nil)
	if c.keptBy("kept") != a.key {
		t.Fatal("the third device did not follow the bucket to the device that took it")
	}
}

// A device that has been away for longer is looked for at every other
// look, and after ten minutes once in a while.
func TestAnAttachedDeviceLooksLessOftenForOneLongAway(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	never := SwitchTimes{Every: time.Hour, After: time.Hour, Each: time.Hour, Ask: time.Second, Silent: time.Hour}
	slow := SwitchTimes{Every: time.Minute, After: time.Hour, Each: time.Hour, Ask: time.Second, Silent: time.Millisecond}
	var ahead atomic.Int64
	k, a := n.device(own, withSwitch(never, nil)), n.device(deviceKey(7), withSwitch(never, nil))
	c := n.device(deviceKey(8), withSwitch(slow, func(cfg *ServiceConfig) {
		cfg.Now = func() time.Time { return time.Now().Add(time.Duration(ahead.Load())) }
	}))
	k.must(k.do("PUT", "/kept", nil, nil, nil), 200)
	if _, err := k.s.Share(ctx, "kept", nil); err != nil {
		t.Fatal(err)
	}
	for _, d := range []*sharer{a, c} {
		if _, err := d.s.Attach(ctx, "kept", own); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.s.Standby(ctx, "kept", true, 0); err != nil {
		t.Fatal(err)
	}
	k.end()
	n.set(own, true, false)
	next := func() time.Duration {
		t.Helper()
		c.s.follow(ctx, c.g, nil)
		c.s.fmu.Lock()
		defer c.s.fmu.Unlock()
		return c.s.followOf("kept").wait.Sub(c.s.cfg.Now())
	}
	c.s.follow(ctx, c.g, nil)
	time.Sleep(5 * time.Millisecond)
	for _, at := range []struct {
		away     time.Duration
		min, max time.Duration
	}{
		{0, slow.Every / 2, slow.Every},
		{8 * slow.Every, slow.Every / 2, slow.Every},
		{10 * slow.Every, slow.Every + time.Second, 2 * slow.Every},
		{59 * slow.Every, slow.Every + time.Second, 2 * slow.Every},
		{100 * slow.Every, 29 * slow.Every, 30 * slow.Every},
	} {
		ahead.Store(int64(at.away))
		if got := next(); got <= at.min || got > at.max {
			t.Fatalf("a device that has been away for %s is looked for again in %s", at.away, got.Round(time.Second))
		}
	}
	if c.keptBy("kept") != own {
		t.Fatal("the third device moved though no device took the bucket")
	}
}

// The log of a switch names no bucket and no key, on any of the
// devices: what it says is counts, numbers and the short names of
// devices.
func TestTheLogOfASwitchNamesNoBucketAndNoKey(t *testing.T) {
	ctx := context.Background()
	const bucket, name, word = "zebra-vault", "heron-object", "pelican-value"
	out := &written{}
	n := newShareNet(t, out)
	_, own := ids()
	never := SwitchTimes{Every: time.Hour, After: time.Hour, Each: time.Hour, Ask: time.Second, Silent: time.Millisecond}
	k, a, c := n.device(own, withSwitch(never, nil)), n.device(deviceKey(7), withSwitch(never, nil)), n.device(deviceKey(8), withSwitch(never, nil))
	k.must(k.do("PUT", "/"+bucket, nil, nil, nil), 200)
	k.put(bucket, name, []byte(word))
	if _, err := k.s.Share(ctx, bucket, nil); err != nil {
		t.Fatal(err)
	}
	for _, d := range []*sharer{a, c} {
		if _, err := d.s.Attach(ctx, bucket, own); err != nil {
			t.Fatal(err)
		}
	}
	// Refused, with names in them: a bucket nobody stands by for, and
	// one the device is not attached to.
	if _, err := c.s.Take(ctx, bucket); err == nil {
		t.Fatal("a bucket that has no number was taken")
	}
	if _, err := a.s.Standby(ctx, "lemur-vault", true, 0); err == nil {
		t.Fatal("a device stands by for a bucket it is not attached to")
	}
	for _, d := range []*sharer{a, c} {
		if _, err := d.s.Standby(ctx, bucket, true, time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	k.put(bucket, name+"-two", []byte(word))
	// The second device takes the bucket, the first gives it up at its
	// next change and leaves it, and the third moves.
	hand := func(from, to *sharer, others ...*sharer) {
		t.Helper()
		if _, err := to.s.Take(ctx, bucket); err != nil {
			t.Fatal(err)
		}
		if r := from.do("PUT", "/"+bucket+"/"+name+"-late", nil, nil, []byte(word)); r.Status != 503 {
			t.Fatalf("a change on the device whose bucket was taken: %d %s", r.Status, r.Body)
		}
		for i := 0; i < 2; i++ {
			from.s.look(ctx, from.g)
			for _, o := range others {
				// A program's request that the device it is attached to
				// does not answer for is what makes it look at once.
				o.do("GET", "/"+bucket+"/"+name, nil, nil, nil)
				time.Sleep(5 * time.Millisecond)
				o.s.look(ctx, o.g)
			}
		}
		for _, d := range append(others, from) {
			if d.keptBy(bucket) != to.key {
				t.Fatalf("a device did not move to the device that took the bucket: it is attached to %s", d.keptBy(bucket).Short())
			}
		}
		to.put(bucket, name+"-after", []byte(word))
	}
	hand(k, a, c)
	hand(a, c, k)
	if _, err := a.s.Standby(ctx, bucket, true, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.Standby(ctx, bucket, false, 0); err != nil {
		t.Fatal(err)
	}
	for _, d := range []*sharer{k, a, c} {
		d.s.Status(ctx)
		d.end()
	}

	log := out.String()
	for _, line := range []string{"this device claims a bucket", "a device stands by for a bucket of this device", "this device gave it up and answers nothing more for it",
		"the attachment moved", "this one is attached to it, and stands by for the bucket"} {
		if !strings.Contains(log, line) {
			t.Fatalf("the log has no line %q, so this test does not read what it thinks", line)
		}
	}
	for _, secret := range []string{bucket, name, word, "zebra", "heron", "pelican", "lemur"} {
		if i := strings.Index(log, secret); i >= 0 {
			from := strings.LastIndexByte(log[:i], '\n') + 1
			to := i + strings.IndexByte(log[i:]+"\n", '\n')
			t.Fatalf("the log names %q: %s", secret, log[from:to])
		}
	}
	// A device is named by its short name where a line is about a
	// bucket.
	for _, line := range strings.Split(log, "\n") {
		if !strings.Contains(line, "bucket") {
			continue
		}
		for _, d := range []*sharer{k, a, c} {
			if strings.Contains(line, d.key.String()) {
				t.Fatalf("a line about a bucket names a device by its whole key: %s", line)
			}
		}
	}
}

// A device that is gone is asked once in a look, however many of its
// buckets this device stands by for or is attached to. A question to it
// waits as long as a question may, and one bucket after the other made
// a look that many times longer: a device that kept ten buckets was
// taken from in minutes. The device that stands by takes them all in
// the look it would have taken one in, and the others follow them all.
func TestADeviceThatIsGoneIsAskedOnceInALook(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	// Every device looks when the test says. The wait is several times
	// a question's, so that the first look, which waits one question
	// out, is far from taking anything on a machine with much else to
	// do too.
	byHand := SwitchTimes{Every: time.Hour, After: time.Second, Each: time.Hour, Ask: 150 * time.Millisecond, Silent: time.Millisecond}
	k := newLender(t, n, withSwitch(byHand, nil))
	aBook := seat.Open(seat.Config{Dir: t.TempDir(), Self: seat.Self{Network: "testnet", Member: k.seed.MemberKey(), Device: deviceKey(7)}, Log: n.log})
	a := n.device(deviceKey(7), withSwitch(byHand, func(c *ServiceConfig) { c.Seats = aBook }))
	aBook.SetBuckets(a.s)
	c := n.device(deviceKey(8), withSwitch(byHand, nil))
	buckets := []string{"four", "one", "three", "two"}
	for _, b := range buckets {
		k.must(k.do("PUT", "/"+b, nil, nil, nil), 200)
		k.put(b, "key", []byte(b))
		if _, err := k.s.Share(ctx, b, nil); err != nil {
			t.Fatal(err)
		}
		for _, d := range []*sharer{a, c} {
			if _, err := d.s.Attach(ctx, b, own); err != nil {
				t.Fatal(err)
			}
		}
		standsBy(t, a, b)
	}
	is, err := seat.Appoint(k.seed, "testnet", own, 900, time.Now().Add(-time.Minute), 6, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if err := k.book.Appoint(ctx, "pods", []string{"one", "two"}, false, &is.Appointment); err != nil {
		t.Fatal(err)
	}
	// As the command that lends does: the root says the lending.
	if err := k.s.Told(ctx); err != nil {
		t.Fatal(err)
	}
	pod := n.onSeatThatFollowsWith(endingPeer(t, is), own, []identity.Key{a.key}, byHand, "one", "two")
	pod.ready(ctx)

	// The device that keeps them takes a question and never answers it.
	// Neither of the attached devices has asked it yet whether it keeps
	// the buckets, so each asks at its next look.
	n.hush(own, true)
	look := func(d *sharer, when string) {
		t.Helper()
		before := n.askedOf(own)
		d.s.look(ctx, d.g)
		if got := n.askedOf(own) - before; got != 1 {
			t.Fatalf("%s: the device that is gone was asked %d times in one look", when, got)
		}
	}
	look(a, "the device that stands by for four buckets")
	look(c, "the device that is attached to four")
	look(pod, "the pod that is attached to two")
	for _, b := range buckets {
		if a.owns(b) {
			t.Fatalf("%s was taken before the device was silent for long enough", b)
		}
	}
	time.Sleep(byHand.After)
	// Every bucket has been without an answer since the same look, so
	// one look takes them all.
	look(a, "the look that takes the buckets")
	for _, b := range buckets {
		if !a.owns(b) {
			t.Fatalf("%s was not taken in the look that took the others: %+v", b, a.of(b))
		}
	}
	// And one look of each of the others finds them all, with one
	// question to the device that is gone: the pod asks the device its
	// issuer named, the other reads the roots.
	look(pod, "the pod that follows two buckets")
	look(c, "the device that follows four")
	for _, b := range []string{"one", "two"} {
		if pod.keptBy(b) != a.key {
			t.Fatalf("the pod did not follow %s: it is attached to %s", b, pod.keptBy(b).Short())
		}
	}
	for _, b := range buckets {
		if c.keptBy(b) != a.key {
			t.Fatalf("the third device did not follow %s: it is attached to %s", b, c.keptBy(b).Short())
		}
	}
	for _, d := range []*sharer{c, pod} {
		if r := d.do("GET", "/one/key", nil, nil, nil); r.Status != 200 || string(r.Body) != "one" {
			t.Fatalf("read through a device that followed: %d %s", r.Status, r.Body)
		}
	}
}

// A device has given no answer since the question it did not answer was
// asked, not since the device that asked stopped waiting for one. With
// a wait of three questions' time, the third question that is not
// answered takes the bucket. Counted from the end of the first, a look
// that came round as the time was up found the device a moment short of
// it, and the bucket was taken a look later.
func TestSilenceIsCountedFromTheQuestionThatWasNotAnswered(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	// The device looks when the test says.
	byHand := SwitchTimes{Every: time.Hour, After: 600 * time.Millisecond, Each: time.Hour, Ask: 200 * time.Millisecond, Silent: time.Hour}
	k := n.device(own, withSwitch(byHand, nil))
	a := n.device(deviceKey(7), withSwitch(byHand, nil))
	k.must(k.do("PUT", "/kept", nil, nil, nil), 200)
	k.put("kept", "key", []byte("value"))
	if _, err := k.s.Share(ctx, "kept", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.Attach(ctx, "kept", own); err != nil {
		t.Fatal(err)
	}
	standsBy(t, a, "kept")
	n.hush(own, true)
	// Each look waits a question's time for an answer that does not
	// come, so the third ends no sooner than the wait after the first
	// question was asked.
	for range 3 {
		a.s.look(ctx, a.g)
	}
	if !a.owns("kept") {
		t.Fatalf("three questions were not answered, which is the time the device waits, and the bucket was not taken: %+v", a.of("kept"))
	}
}

// A look comes round as the time a device waits is up, a moment before
// it or after. A device that is short of the time by that moment takes
// the bucket at that look, and one that is short by more does not.
func TestALookThatComesRoundAMomentEarlyTakesTheBucket(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	// The device looks when the test says. A twentieth of its wait is
	// the moment, three seconds: more than a question takes, so that a
	// device two seconds short is short by more than the look itself
	// makes up, on a machine with much else to do too.
	byHand := SwitchTimes{Every: time.Hour, After: time.Minute, Each: time.Hour, Ask: 250 * time.Millisecond, Silent: time.Hour}
	k := n.device(own, withSwitch(byHand, nil))
	a := n.device(deviceKey(7), withSwitch(byHand, nil))
	k.must(k.do("PUT", "/kept", nil, nil, nil), 200)
	if _, err := k.s.Share(ctx, "kept", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.Attach(ctx, "kept", own); err != nil {
		t.Fatal(err)
	}
	standsBy(t, a, "kept")
	n.hush(own, true)
	a.s.look(ctx, a.g)
	since := func(ago time.Duration) {
		a.s.fmu.Lock()
		a.s.followOf("kept").silent = time.Now().Add(-ago)
		a.s.fmu.Unlock()
	}
	since(byHand.After / 2)
	a.s.look(ctx, a.g)
	if a.owns("kept") {
		t.Fatal("the bucket was taken at half the time the device waits")
	}
	since(byHand.After - 2*time.Second)
	a.s.look(ctx, a.g)
	if !a.owns("kept") {
		t.Fatalf("the bucket was not taken by a look that came round a moment before the time was up: %+v", a.of("kept"))
	}
}

// What a program waits for from the device that kept a bucket is ended
// when this device takes the bucket itself, as it is when the bucket is
// attached to another: the program asks again and is answered with this
// device's own, and not after as long as a question may take.
func TestAProgramThatWaitsIsReleasedWhenItsDeviceTakesTheBucket(t *testing.T) {
	readsOften(t)
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	never := SwitchTimes{Every: time.Hour, After: time.Hour, Each: time.Hour, Ask: time.Second, Silent: time.Hour}
	k, a := n.device(own, withSwitch(never, nil)), n.device(deviceKey(7), withSwitch(never, nil))
	k.must(k.do("PUT", "/kept", nil, nil, nil), 200)
	k.put("kept", "one", []byte("one"))
	if _, err := k.s.Share(ctx, "kept", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.Attach(ctx, "kept", own); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.Standby(ctx, "kept", true, 0); err != nil {
		t.Fatal(err)
	}
	// The first device takes every question and answers none.
	n.hush(own, true)
	asked := make(chan int, 2)
	for _, req := range [][2]string{{"GET", "/kept/one"}, {"PUT", "/kept/two"}} {
		go func() {
			asked <- a.do(req[0], req[1], nil, nil, []byte("two")).Status
		}()
	}
	soon(t, "both requests wait for the first device", func() bool {
		a.s.fmu.Lock()
		defer a.s.fmu.Unlock()
		return len(a.s.waiting["kept"]) == 2
	}, func() string { return "" })
	// The device takes the bucket itself.
	if _, err := a.s.Take(ctx, "kept"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		select {
		case got := <-asked:
			if got != 503 {
				t.Fatalf("a request that waited for the device the bucket was taken from was answered %d", got)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("a request still waits for the device the bucket was taken from")
		}
	}
	a.s.fmu.Lock()
	left := len(a.s.waiting)
	a.s.fmu.Unlock()
	if left != 0 {
		t.Fatalf("%d buckets still have requests noted as waiting", left)
	}
	// Asked again, the program is answered with the device's own.
	a.put("kept", "two", []byte("two"))
	if got := strings.Join(a.keys("kept", "", 100), " "); got != "one two" {
		t.Fatalf("the bucket on the device that took it: %s", got)
	}
}

// A device whose time is up as a look begins is asked once more and
// not waited for as long as a question may take: the bucket would be
// taken that much after its time.
func TestTheLastQuestionIsShort(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	// The device looks when the test says, and a question may take
	// five seconds.
	byHand := SwitchTimes{Every: time.Hour, After: 300 * time.Millisecond, Each: time.Hour, Ask: 5 * time.Second, Silent: time.Hour}
	k := n.device(own, withSwitch(byHand, nil))
	a := n.device(deviceKey(7), withSwitch(byHand, nil))
	k.must(k.do("PUT", "/kept", nil, nil, nil), 200)
	if _, err := k.s.Share(ctx, "kept", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.Attach(ctx, "kept", own); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.Standby(ctx, "kept", true, 0); err != nil {
		t.Fatal(err)
	}
	// The device has given no answer for longer than this one waits.
	n.hush(own, true)
	a.s.fmu.Lock()
	a.s.followOf("kept").silent = time.Now().Add(-time.Second)
	a.s.fmu.Unlock()
	start := time.Now()
	a.s.look(ctx, a.g)
	if took := time.Since(start); took >= 4*time.Second {
		t.Fatalf("the look waited %s for a device whose time was up", took.Round(time.Millisecond))
	}
	if !a.owns("kept") {
		t.Fatalf("the bucket was not taken: %+v", a.of("kept"))
	}
}

// A device that gave a program of this device no answer has been
// waited for once: when it does not answer the question whether it
// keeps the bucket either, this device looks for the one that does at
// once, and does not wait a second time. One that only failed that
// question is waited for, since it may be back the next moment.
func TestADeviceThatGaveAProgramNoAnswerIsNotWaitedForTwice(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	// Every device looks when the test says, and waits an hour for a
	// device that gives no answer.
	never := SwitchTimes{Every: time.Hour, After: time.Hour, Each: time.Hour, Ask: time.Second, Silent: time.Hour}
	k, a := n.device(own, withSwitch(never, nil)), n.device(deviceKey(7), withSwitch(never, nil))
	c, idle := n.device(deviceKey(8), withSwitch(never, nil)), n.device(deviceKey(9), withSwitch(never, nil))
	k.must(k.do("PUT", "/kept", nil, nil, nil), 200)
	k.put("kept", "one", []byte("one"))
	if _, err := k.s.Share(ctx, "kept", nil); err != nil {
		t.Fatal(err)
	}
	for _, d := range []*sharer{a, c, idle} {
		if _, err := d.s.Attach(ctx, "kept", own); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.s.Standby(ctx, "kept", true, 0); err != nil {
		t.Fatal(err)
	}
	if r := c.do("GET", "/kept/one", nil, nil, nil); r.Status != 200 {
		t.Fatalf("before the device is gone: %d %s", r.Status, r.Body)
	}
	// The device that keeps the bucket is gone, and the second takes it.
	k.end()
	n.set(own, true, false)
	if _, err := a.s.Take(ctx, "kept"); err != nil {
		t.Fatal(err)
	}
	// A program of the third device is not answered. Its next look
	// finds the bucket with the second device.
	if r := c.do("GET", "/kept/one", nil, nil, nil); r.Status != 503 {
		t.Fatalf("a program's request to a device that is gone: %d %s", r.Status, r.Body)
	}
	c.s.follow(ctx, c.g, nil)
	if c.keptBy("kept") != a.key {
		t.Fatalf("the device waited a second time for one that gave its program no answer: it is attached to %s", c.keptBy("kept").Short())
	}
	if r := c.do("GET", "/kept/one", nil, nil, nil); r.Status != 200 || string(r.Body) != "one" {
		t.Fatalf("read through the device that followed: %d %s", r.Status, r.Body)
	}
	// The fourth device had no program that asked: it waits.
	idle.s.follow(ctx, idle.g, nil)
	if idle.keptBy("kept") != own {
		t.Fatal("a device none of whose programs asked did not wait for the device that gave one question no answer")
	}
	// Then a program of it is not answered either. It had asked the
	// device before that, and does not wait from that question.
	if r := idle.do("GET", "/kept/one", nil, nil, nil); r.Status != 503 {
		t.Fatalf("a program's request to a device that is gone: %d %s", r.Status, r.Body)
	}
	idle.s.follow(ctx, idle.g, nil)
	if idle.keptBy("kept") != a.key {
		t.Fatalf("a device that had asked before its program was left without an answer waited on: it is attached to %s", idle.keptBy("kept").Short())
	}
}

// An attached device asks a device whose time is up once more and does
// not wait for it as long as a question may take.
func TestAnAttachedDevicesLastQuestionIsShort(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	byHand := SwitchTimes{Every: time.Hour, After: time.Hour, Each: time.Hour, Ask: 5 * time.Second, Silent: 300 * time.Millisecond}
	k, a, c := n.device(own, withSwitch(byHand, nil)), n.device(deviceKey(7), withSwitch(byHand, nil)), n.device(deviceKey(8), withSwitch(byHand, nil))
	k.must(k.do("PUT", "/kept", nil, nil, nil), 200)
	if _, err := k.s.Share(ctx, "kept", nil); err != nil {
		t.Fatal(err)
	}
	for _, d := range []*sharer{a, c} {
		if _, err := d.s.Attach(ctx, "kept", own); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.s.Standby(ctx, "kept", true, 0); err != nil {
		t.Fatal(err)
	}
	// The first device takes every question and answers none, and the
	// second has taken the bucket.
	n.hush(own, true)
	if _, err := a.s.Take(ctx, "kept"); err != nil {
		t.Fatal(err)
	}
	c.s.fmu.Lock()
	c.s.followOf("kept").silent = time.Now().Add(-time.Second)
	c.s.fmu.Unlock()
	start := time.Now()
	c.s.follow(ctx, c.g, nil)
	if took := time.Since(start); took >= 4*time.Second {
		t.Fatalf("the look waited %s for a device whose time was up", took.Round(time.Millisecond))
	}
	if c.keptBy("kept") != a.key {
		t.Fatalf("the device did not follow the bucket: it is attached to %s", c.keptBy("kept").Short())
	}
}

// raced is an engine whose next reading of the roots ends after a root
// of this device was confirmed that the reading did not see: what a fold
// does to a reading that a change waits for.
type raced struct {
	engine.Engine
	next  atomic.Bool
	reads atomic.Int32
	// gone says the servers that hold the newer root stay away.
	gone atomic.Bool
}

func (r *raced) GetRoots(ctx context.Context, member identity.Key) (*engine.Roots, error) {
	roots, err := r.Engine.GetRoots(ctx, member)
	r.reads.Add(1)
	if err != nil || roots.Own == 0 {
		return roots, err
	}
	if r.gone.Load() || r.next.CompareAndSwap(true, false) {
		older := *roots
		older.Own = roots.Confirmed - 1
		return &older, nil
	}
	return roots, nil
}

// A reading that ended after another root of this device was confirmed
// says that the servers gave an older root than the device confirmed.
// It is read once more, and the change it was read for is told OK: only
// a reading that says so twice is one the device cannot be sure of.
func TestAReadingBesideARootOfTheDevicesOwn(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	never := SwitchTimes{Every: time.Hour, After: time.Hour, Each: time.Hour, Ask: time.Second, Silent: time.Hour}
	var beside *raced
	k := n.device(own, withSwitch(never, func(c *ServiceConfig) {
		beside = &raced{Engine: c.Engine}
		c.Engine = beside
	}))
	a := n.device(deviceKey(7), withSwitch(never, nil))
	k.must(k.do("PUT", "/kept", nil, nil, nil), 200)
	if _, err := k.s.Share(ctx, "kept", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.Attach(ctx, "kept", own); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.Standby(ctx, "kept", true, 0); err != nil {
		t.Fatal(err)
	}
	k.put("kept", "one", []byte("one"))
	before := beside.reads.Load()
	beside.next.Store(true)
	if r := k.do("PUT", "/kept/two", nil, nil, []byte("two")); r.Status != 200 {
		t.Fatalf("a change whose reading ended beside a root of the device's own: %d %s", r.Status, r.Body)
	}
	if got := beside.reads.Load() - before; got != 2 {
		t.Fatalf("the roots were read %d times for the change, and twice was what it took", got)
	}
	if beside.next.Load() {
		t.Fatal("the reading that was to be raced was not made")
	}
	// Where the newer root stays away, the change is not told OK.
	beside.gone.Store(true)
	before = beside.reads.Load()
	if r := k.do("PUT", "/kept/three", nil, nil, []byte("three")); r.Status != 503 {
		t.Fatalf("a change on a device that cannot be sure of the roots: %d %s", r.Status, r.Body)
	}
	if got := beside.reads.Load() - before; got != 2 {
		t.Fatalf("the roots were read %d times for a change that was not told OK", got)
	}
	beside.gone.Store(false)
	if got := strings.Join(a.keys("kept", "", 100), " "); got != "one three two" {
		t.Fatalf("the bucket holds: %s", got)
	}
}

// A device attached to a bucket whose keeping device answers that it
// keeps the bucket no longer looks for the device that does at once: it
// waits only for a device that gives no answer, which may be back.
func TestAnAttachedDeviceIsToldThatTheBucketWent(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	never := SwitchTimes{Every: time.Hour, After: time.Hour, Each: time.Hour, Ask: time.Second, Silent: time.Hour}
	k, a, c := n.device(own, withSwitch(never, nil)), n.device(deviceKey(7), withSwitch(never, nil)), n.device(deviceKey(8), withSwitch(never, nil))
	k.must(k.do("PUT", "/kept", nil, nil, nil), 200)
	k.put("kept", "one", []byte("one"))
	if _, err := k.s.Share(ctx, "kept", nil); err != nil {
		t.Fatal(err)
	}
	for _, d := range []*sharer{a, c} {
		if _, err := d.s.Attach(ctx, "kept", own); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.s.Standby(ctx, "kept", true, 0); err != nil {
		t.Fatal(err)
	}
	// While the device answers for the bucket, the third asks it nothing
	// more than once in a while.
	if got := string(c.get("kept", "one")); got != "one" {
		t.Fatalf("the bucket reads %q through the third device", got)
	}
	c.s.follow(ctx, c.g, nil)
	c.s.follow(ctx, c.g, nil)
	if c.keptBy("kept") != own {
		t.Fatal("the third device moved from a device that keeps the bucket")
	}
	// The second device takes the bucket, and the first gives it up at
	// its next change. A program's request through the third is refused
	// by the first, which answers: the third looks at once, a silence of
	// an hour or not.
	if _, err := a.s.Take(ctx, "kept"); err != nil {
		t.Fatal(err)
	}
	if r := k.do("PUT", "/kept/late", nil, nil, []byte("late")); r.Status != 503 {
		t.Fatalf("a change on the device whose bucket was taken: %d %s", r.Status, r.Body)
	}
	if r := c.do("GET", "/kept/one", nil, nil, nil); r.Status != 503 {
		t.Fatalf("a read through a device whose bucket was taken: %d %s", r.Status, r.Body)
	}
	c.s.follow(ctx, c.g, nil)
	if c.keptBy("kept") != a.key {
		t.Fatal("the third device was told that the bucket went, and did not follow it")
	}
	if got := string(c.get("kept", "one")); got != "one" {
		t.Fatalf("the bucket reads %q through the third device, from the device that took it", got)
	}
}

// A device that let go of a bucket answers for it as for one that is
// not there or not shared. A program of a device that is still attached
// to it is not told that: it is told to ask again, the device looks at
// once, and the next request is answered by the device that keeps the
// bucket. That is so for a device of the member and for one on a seat
// whose issuer named a device that stands by. A bucket that cannot be
// another device's, and one that was shared no longer and went nowhere,
// are refused as before.
func TestAProgramIsToldToAskAgainWhileItsBucketMoves(t *testing.T) {
	readsOften(t)
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	// Every device looks when the test says, or when it is woken.
	never := SwitchTimes{Every: time.Hour, After: time.Hour, Each: time.Hour, Ask: time.Second, Silent: time.Hour}
	k := newLender(t, n, withSwitch(never, nil))
	aBook := seat.Open(seat.Config{Dir: t.TempDir(), Self: seat.Self{Network: "testnet", Member: k.seed.MemberKey(), Device: deviceKey(7)}, Log: n.log})
	a := n.device(deviceKey(7), withSwitch(never, func(c *ServiceConfig) { c.Seats = aBook }))
	aBook.SetBuckets(a.s)
	c := n.device(deviceKey(8), withSwitch(never, nil))
	for _, b := range []string{"kept", "plain", "stays"} {
		k.must(k.do("PUT", "/"+b, nil, nil, nil), 200)
		k.put(b, "one", []byte("one"))
		if _, err := k.s.Share(ctx, b, []identity.Key{a.key, c.key}); err != nil {
			t.Fatal(err)
		}
		for _, d := range []*sharer{a, c} {
			if _, err := d.s.Attach(ctx, b, own); err != nil {
				t.Fatal(err)
			}
		}
	}
	is, err := seat.Appoint(k.seed, "testnet", own, 900, time.Now().Add(-time.Minute), 6, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if err := k.book.Appoint(ctx, "pods", []string{"kept"}, false, &is.Appointment); err != nil {
		t.Fatal(err)
	}
	for _, b := range []string{"kept", "stays"} {
		if _, err := a.s.Standby(ctx, b, true, 0); err != nil {
			t.Fatal(err)
		}
	}
	pod := n.onSeatThatFollowsWith(endingPeer(t, is), own, []identity.Key{a.key}, never, "kept")
	pod.ready(ctx)
	// The third device has seen that the buckets have a number.
	c.s.follow(ctx, c.g, nil)
	asks := func(d *sharer, bucket string) (int, string) {
		r := d.do("GET", "/"+bucket+"/one", nil, nil, nil)
		return r.Status, string(r.Body)
	}
	for _, d := range []*sharer{c, pod} {
		if st, body := asks(d, "kept"); st != 200 {
			t.Fatalf("before the bucket moves: %d %s", st, body)
		}
	}

	// The second device takes the bucket, and the first gives it up and
	// lets go of it: it answers for it no longer.
	if _, err := a.s.Take(ctx, "kept"); err != nil {
		t.Fatal(err)
	}
	soon(t, "the first device is attached to the one that took the bucket", func() bool {
		k.s.look(ctx, k.g)
		return !k.owns("kept") && k.keptBy("kept") == a.key
	}, func() string { return "" })
	for _, d := range []*sharer{c, pod} {
		st, body := asks(d, "kept")
		if st != 503 || !strings.Contains(body, "is looking for the one that does") {
			t.Fatalf("a program of a device whose bucket went to another: %d %s", st, body)
		}
		soon(t, "the device follows the bucket without waiting for its time to look", func() bool { return d.keptBy("kept") == a.key }, func() string { return "" })
		if st, body := asks(d, "kept"); st != 200 {
			t.Fatalf("after the device followed the bucket: %d %s", st, body)
		}
	}

	// A bucket no device stands by for cannot be another device's: once
	// it is shared with the third device no longer, the program is told
	// so at once.
	if _, err := k.s.Unshare("plain", []identity.Key{c.key}); err != nil {
		t.Fatal(err)
	}
	if st, body := asks(c, "plain"); st != 403 {
		t.Fatalf("a bucket that has no number and is shared no longer: %d %s", st, body)
	}
	// One that could be, and is not: the program is told to ask again
	// while the device looks, and then what the keeping device says.
	if _, err := k.s.Unshare("stays", []identity.Key{c.key}); err != nil {
		t.Fatal(err)
	}
	if st, body := asks(c, "stays"); st != 503 || !strings.Contains(body, "is looking for the one that does") {
		t.Fatalf("a bucket that has a number and is shared no longer, at first: %d %s", st, body)
	}
	soon(t, "the device looked, found the bucket where it was, and passes the refusal on", func() bool {
		st, _ := asks(c, "stays")
		return st == 403
	}, func() string { return "" })
	if c.keptBy("stays") != own {
		t.Fatal("the device moved from a bucket that went nowhere")
	}
}

// A program that waits for the device its bucket is attached to is not
// kept waiting once the bucket is attached to another: a device that is
// gone would answer nothing for as long as a question may take. It is
// told to ask again, and the next request goes to the device that keeps
// the bucket.
func TestAProgramThatWaitsIsReleasedWhenItsBucketMoves(t *testing.T) {
	readsOften(t)
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	never := SwitchTimes{Every: time.Hour, After: time.Hour, Each: time.Hour, Ask: time.Second, Silent: time.Hour}
	looks := SwitchTimes{Every: time.Hour, After: time.Hour, Each: time.Hour, Ask: 50 * time.Millisecond, Silent: time.Millisecond}
	k, a, c := n.device(own, withSwitch(never, nil)), n.device(deviceKey(7), withSwitch(never, nil)), n.device(deviceKey(8), withSwitch(looks, nil))
	k.must(k.do("PUT", "/kept", nil, nil, nil), 200)
	k.put("kept", "one", []byte("one"))
	if _, err := k.s.Share(ctx, "kept", nil); err != nil {
		t.Fatal(err)
	}
	for _, d := range []*sharer{a, c} {
		if _, err := d.s.Attach(ctx, "kept", own); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.s.Standby(ctx, "kept", true, 0); err != nil {
		t.Fatal(err)
	}
	// The first device takes every question and answers none.
	n.hush(own, true)
	type answer struct {
		status int
		after  time.Duration
	}
	asked := make(chan answer, 2)
	for _, req := range [][2]string{{"GET", "/kept/one"}, {"PUT", "/kept/two"}} {
		go func() {
			began := time.Now()
			r := c.do(req[0], req[1], nil, nil, []byte("two"))
			asked <- answer{r.Status, time.Since(began)}
		}()
	}
	soon(t, "both requests wait for the first device", func() bool {
		c.s.fmu.Lock()
		defer c.s.fmu.Unlock()
		return len(c.s.waiting["kept"]) == 2
	}, func() string { return "" })
	select {
	case got := <-asked:
		t.Fatalf("a request was answered while the first device was silent and the bucket was where it was: %+v", got)
	case <-time.After(100 * time.Millisecond):
	}
	// The second device takes the bucket, and the third finds it there.
	if _, err := a.s.Take(ctx, "kept"); err != nil {
		t.Fatal(err)
	}
	soon(t, "the third device follows the bucket", func() bool {
		c.s.follow(ctx, c.g, nil)
		return c.keptBy("kept") == a.key
	}, func() string { return "" })
	for i := 0; i < 2; i++ {
		select {
		case got := <-asked:
			if got.status != 503 {
				t.Fatalf("a request that waited for a device the bucket left was answered %d", got.status)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("a request still waits for the device the bucket left")
		}
	}
	c.s.fmu.Lock()
	left := len(c.s.waiting)
	c.s.fmu.Unlock()
	if left != 0 {
		t.Fatalf("%d buckets still have requests noted as waiting", left)
	}
	c.put("kept", "two", []byte("two"))
	if got := strings.Join(a.keys("kept", "", 100), " "); got != "one two" {
		t.Fatalf("the bucket on the device that took it: %s", got)
	}
}

// onSeatThatFollowsWith is onSeatThatFollows with the times given.
func (n *shareNet) onSeatThatFollowsWith(p identity.Peer, keeper identity.Key, standbys []identity.Key, times SwitchTimes, buckets ...string) *sharer {
	n.t.Helper()
	n.mu.Lock()
	if n.certs == nil {
		n.certs = map[identity.Key]*identity.SignedCertificate{}
	}
	n.certs[p.Device] = p.Certificate
	n.mu.Unlock()
	var names []AutoAttach
	for _, b := range buckets {
		names = append(names, AutoAttach{Bucket: b})
	}
	return n.device(p.Device, func(c *ServiceConfig) {
		c.Engine, c.Keeper, c.Standbys, c.AttachAtStart, c.times, c.Switch = &rootless{Fake: n.e}, keeper, standbys, names, quick, times
	})
}

// What a device's root says of the buckets that several devices can
// keep is in every root and no fold takes it away, so it has a bound:
// a part of the tail's hard limit. Past it a bucket is given no
// number, shared with no further device and lent to no further issuer,
// and the root is written as before.
func TestWhatStandsInARootIsBounded(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	never := SwitchTimes{Every: time.Hour, After: time.Hour, Each: time.Hour, Ask: time.Second, Silent: time.Hour}
	const hard = 4 << 10
	small := func(c *ServiceConfig) {
		tune := c.Tune
		c.Tune = func(cc *Config) {
			tune(cc)
			cc.SoftTail, cc.HardTail = hard/2, hard
		}
	}
	// A third device has a tail an eighth of that.
	tiny := func(c *ServiceConfig) {
		tune := c.Tune
		c.Tune = func(cc *Config) {
			tune(cc)
			cc.SoftTail, cc.HardTail = hard/16, hard/8
		}
	}
	k, a, c := n.device(own, withSwitch(never, small)), n.device(deviceKey(7), withSwitch(never, small)), n.device(deviceKey(8), withSwitch(never, tiny))
	for _, b := range []string{"kept", "second"} {
		k.must(k.do("PUT", "/"+b, nil, nil, nil), 200)
		if _, err := k.s.Share(ctx, b, []identity.Key{a.key, c.key}); err != nil {
			t.Fatal(err)
		}
		for _, d := range []*sharer{a, c} {
			if _, err := d.s.Attach(ctx, b, own); err != nil {
				t.Fatal(err)
			}
		}
	}
	k.put("kept", "one", []byte("one"))
	if _, err := a.s.Standby(ctx, "kept", true, 0); err != nil {
		t.Fatal(err)
	}
	// The second bucket is shared with four more by name: nothing of
	// that stands while it has no number.
	var named []identity.Key
	for i := 0; i < 4; i++ {
		dev, err := identity.NewDeviceKey()
		if err != nil {
			t.Fatal(err)
		}
		named = append(named, dev.ID())
	}
	if _, err := k.s.Share(ctx, "second", named); err != nil {
		t.Fatal(err)
	}
	within := func() int {
		t.Helper()
		stand, _ := k.g.standing()
		note, err := tail.Encode(stand)
		if err != nil {
			t.Fatal(err)
		}
		if len(note) > k.g.standRoom() || k.g.standRoom() != hard/standShare {
			t.Fatalf("what stands takes %d bytes of a tail of %d, more than its part", len(note), hard)
		}
		return len(note)
	}
	// The bucket is shared with one device after another, each a
	// record that stands, until there is no room for the next.
	shared, full := 0, false
	var with []identity.Key
	for i := 0; i < 200 && !full; i++ {
		dev, err := identity.NewDeviceKey()
		if err != nil {
			t.Fatal(err)
		}
		_, err = k.s.Share(ctx, "kept", []identity.Key{dev.ID()})
		switch {
		case err == nil:
			shared++
			with = append(with, dev.ID())
			within()
		case strings.Contains(err.Error(), "no room in its root"):
			full = true
		default:
			t.Fatal(err)
		}
	}
	if !full || shared < 9 {
		t.Fatalf("the bucket was shared with %d devices, and the root was full: %v", shared, full)
	}
	took := within()
	k.s.smu.Lock()
	listed := len(k.s.shr.Shared["kept"].Devices)
	k.s.smu.Unlock()
	// With the two devices it was shared with at first.
	if listed != shared+2 {
		t.Fatalf("the list of the shared buckets names %d devices, and %d were taken", listed, shared+2)
	}
	// It is lent to no issuer either, and a second bucket is given no
	// number: the device that would stand by is told why.
	if err := k.s.Room(ctx, "kept"); err == nil || !strings.Contains(err.Error(), "no room in its root") {
		t.Fatalf("a full root has room for a lending: %v", err)
	}
	if err := k.s.Room(ctx, "second"); err != nil {
		t.Fatalf("a bucket that has no number says nothing of its lendings: %v", err)
	}
	if _, err := a.s.Standby(ctx, "second", true, 0); err == nil || !strings.Contains(err.Error(), "the device that keeps the bucket has no room in its root") {
		t.Fatalf("a second bucket of a device whose root is full: %v", err)
	}
	if s := k.of("second"); s.Number != 0 {
		t.Fatalf("the second bucket was given a number: %+v", s)
	}
	if within() != took {
		t.Fatal("what was refused changed what stands")
	}
	// The root is written as before, with room for the changes.
	k.put("kept", "two", random(1<<10, 3))
	k.put("second", "three", []byte("three"))
	if got := string(k.get("kept", "one")); got != "one" {
		t.Fatalf("the bucket reads %q", got)
	}
	// Taken back from the devices it is shared with, each record says
	// that its device waits, which is a little longer: that has half as
	// much room again, and a full root has none for more devices that
	// wait. (A few of them: how long a note is depends a little on the
	// keys in it, and the root was full by a few bytes.)
	if !k.g.fitsWaiting("kept", nil, true) {
		t.Fatal("a bucket of a full root cannot be taken back from the devices it is shared with")
	}
	var more []record
	for range 4 {
		one, err := identity.NewDeviceKey()
		if err != nil {
			t.Fatal(err)
		}
		more = append(more, record{Op: opLent, Bucket: "kept", Key: one.ID().String(), Flags: flagWaits})
	}
	if k.g.fitsWaiting("kept", nil, false, more...) {
		t.Fatal("a full root has room for more devices that wait")
	}
	// Shared with fewer, there is room again.
	if _, err := k.s.Unshare("kept", with[:8]); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.Standby(ctx, "second", true, 0); err != nil {
		t.Fatalf("a second bucket once there is room: %v", err)
	}
	within()

	// A device whose own root has no room for what comes with the
	// bucket does not take it: its claim is given up, and the bucket
	// is where it was.
	_, err := c.s.Take(ctx, "kept")
	if err == nil || !strings.Contains(err.Error(), "no room in its root") || !strings.Contains(err.Error(), "the bucket was not taken") {
		t.Fatalf("a device with no room took the bucket: %v", err)
	}
	if st := c.of("kept"); st.Claims != 0 || st.Keeps {
		t.Fatalf("the device that did not take the bucket says %+v", st)
	}
	k.put("kept", "four", []byte("four"))
	// One that has room takes it, with all that the root of the device
	// that kept it says: it is given half as much again for that.
	for full := false; !full; {
		dev, err := identity.NewDeviceKey()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := k.s.Share(ctx, "kept", []identity.Key{dev.ID()}); err != nil {
			full = true
		}
	}
	if _, err := a.s.Take(ctx, "kept"); err != nil {
		t.Fatalf("a device took no bucket of a device that was at its bound: %v", err)
	}
	stand, _ := a.g.standing()
	note, err := tail.Encode(stand)
	if err != nil || len(note) > a.g.standRoom()*3/2 {
		t.Fatalf("what stands on the device that took the bucket takes %d bytes, and it has %d: %v", len(note), a.g.standRoom()*3/2, err)
	}
	if got := string(a.get("kept", "four")); got != "four" {
		t.Fatalf("the bucket reads %q on the device that took it", got)
	}
}

// A device that lets a bucket go to the device that took it stands by
// for it from then on, without a person: the root that says the bucket
// left it says so. It stands by with the seconds the device that took
// the bucket stood by with, which that device's root says while it
// keeps the bucket, and with its own where that device says none: it
// took the bucket by hand, and never stood by. A person who has the
// device stand by no longer is not overruled.
func TestADeviceThatLetABucketGoStandsByForIt(t *testing.T) {
	readsOften(t)
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	// Each device looks when the test says.
	never := SwitchTimes{Every: time.Hour, After: time.Hour, Each: time.Hour, Ask: time.Second, Silent: time.Hour}
	k, a, c := n.device(own, withSwitch(never, nil)), n.device(deviceKey(7), withSwitch(never, nil)), n.device(deviceKey(8), withSwitch(never, nil))
	k.must(k.do("PUT", "/kept", nil, nil, nil), 200)
	k.put("kept", "one", []byte("one"))
	if _, err := k.s.Share(ctx, "kept", nil); err != nil {
		t.Fatal(err)
	}
	for _, d := range []*sharer{a, c} {
		if _, err := d.s.Attach(ctx, "kept", own); err != nil {
			t.Fatal(err)
		}
	}
	standsByWith(t, a, "kept", 90*time.Second)
	lent := fmt.Sprintf("lnd kept 0 f%d", flagEvery)
	letsGo := func(d, to *sharer) {
		t.Helper()
		soon(t, "the device the bucket was taken from is attached to the one that took it", func() bool {
			d.s.look(ctx, d.g)
			return !d.owns("kept") && d.keptBy("kept") == to.key
		}, func() string { return n.stood(d.key) })
	}

	// The second device takes the bucket: its root says the wait it
	// stood by with, beside the number.
	if took, err := a.s.Take(ctx, "kept"); err != nil || took.Number != 2 || took.Warning != "" {
		t.Fatalf("take: %+v %v", took, err)
	}
	if got := n.stood(a.key); got != "kps kept 2|wtd kept 90|"+markInForce+"|"+lent {
		t.Fatalf("the root of the device that took the bucket says: %s", got)
	}
	// Until the first device has let the bucket go, a person who asks it
	// to stand by is told that it will by itself.
	if r := k.do("PUT", "/kept/late", nil, nil, []byte("late")); r.Status != 503 {
		t.Fatalf("a change on the device the bucket was taken from: %d %s", r.Status, r.Body)
	}
	if _, err := k.s.Standby(ctx, "kept", true, 0); err == nil || !strings.Contains(err.Error(), "by itself") {
		t.Fatalf("standing by for a bucket the device has not let go yet: %v", err)
	}
	// It lets it go, and the one root says both: the bucket is here no
	// longer, and this device stands by for it with the other's wait.
	letsGo(k, a)
	if got := n.stood(own); got != "sby kept 90 "+a.key.Short() {
		t.Fatalf("the root of the device that let the bucket go says: %s", got)
	}
	if s := k.of("kept"); !s.StandsBy || s.After != 90 || s.Keeps || s.Given {
		t.Fatalf("the status of the device that let the bucket go: %+v", s)
	}
	// Asked to stand by with no wait named, it keeps the one it has.
	if st := standsByWith(t, k, "kept", 0); st.After != 90 || st.Number != 2 {
		t.Fatalf("standing by again, with no wait named: %+v", st)
	}

	// It takes the bucket back, and its root says the wait in its turn:
	// also after a start, when the root is all the device knows.
	if back, err := k.s.Take(ctx, "kept"); err != nil || back.Number != 3 {
		t.Fatalf("taking the bucket back: %+v %v", back, err)
	}
	if got := n.stood(own); got != "kps kept 3|wtd kept 90|"+markInForce+"|"+lent {
		t.Fatalf("the root of the device that took the bucket back says: %s", got)
	}
	k.end()
	k.up()
	k.s.look(ctx, k.g)
	k.put("kept", "two", []byte("two"))
	if got := n.stood(own); got != "kps kept 3|wtd kept 90|"+markInForce+"|"+lent {
		t.Fatalf("after a start, the root of the device that keeps the bucket says: %s", got)
	}
	letsGo(a, k)
	if got := n.stood(a.key); got != "sby kept 90 "+own.Short() {
		t.Fatalf("the root of the second device, which let the bucket go in its turn, says: %s", got)
	}

	// A device that never stood by takes the bucket by hand. Its root
	// says no wait, and the device it took the bucket from stands by
	// with its own, an hour here.
	if took, err := c.s.Take(ctx, "kept"); err != nil || took.Number != 4 {
		t.Fatalf("a take by a device that did not stand by: %+v %v", took, err)
	}
	if got := n.stood(c.key); got != "kps kept 4|"+markInForce+"|"+lent {
		t.Fatalf("the root of a device that took the bucket by hand says: %s", got)
	}
	if r := k.do("PUT", "/kept/late", nil, nil, []byte("late")); r.Status != 503 {
		t.Fatalf("a change on the device the bucket was taken from: %d %s", r.Status, r.Body)
	}
	letsGo(k, c)
	if got := n.stood(own); got != "sby kept 3600 "+c.key.Short() {
		t.Fatalf("the root of a device whose bucket was taken by hand says: %s", got)
	}
	// The second device stands by still, and follows the bucket.
	soon(t, "the second device follows the bucket", func() bool {
		a.s.look(ctx, a.g)
		return a.keptBy("kept") == c.key
	}, func() string { return a.keptBy("kept").Short() })
	// Its root says where it stands by now, once it has looked again.
	soon(t, "the root of the second device says which device it stands by for", func() bool {
		a.s.look(ctx, a.g)
		return n.stood(a.key) == "sby kept 90 "+c.key.Short()
	}, func() string { return n.stood(a.key) })
	if s := c.of("kept"); len(s.Standbys) != 2 {
		c.put("kept", "three", []byte("three"))
		if s = c.of("kept"); len(s.Standbys) != 2 {
			t.Fatalf("the devices that stand by, as the device that keeps the bucket reads them: %+v", s)
		}
	}

	// A person has the first device stand by no longer, and nothing has
	// it stand by again.
	if _, err := k.s.Standby(ctx, "kept", false, 0); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		k.s.look(ctx, k.g)
	}
	if got := n.stood(own); got != "" {
		t.Fatalf("the root of a device that was told to stand by no longer says: %s", got)
	}
	if got := strings.Join(c.keys("kept", "", 100), " "); got != "one two" && got != "one three two" {
		t.Fatalf("the bucket holds: %s", got)
	}
	// A device that is detached from the bucket stands by for it no
	// longer: it stood by without a person having asked.
	if err := a.s.Detach("kept"); err != nil {
		t.Fatal(err)
	}
	if got := n.stood(a.key); got != "" {
		t.Fatalf("the root of a device that was detached from the bucket says: %s", got)
	}
	if s := a.of("kept"); s.StandsBy {
		t.Fatalf("the status of a device that was detached from the bucket: %+v", s)
	}
}

// Two devices that reach the storage servers and not each other do not
// take a bucket from one another in turns. The one that stands by takes
// it, as it must: the other gave it no answer. The one it was taken
// from lets it go and stands by in its turn, and takes nothing from a
// device that has not answered it once, however long that device is
// silent to it. When that device has answered and is lost after that,
// the first takes the bucket back by itself, and the other, when it is
// back, stands by.
func TestADeviceTakesABucketBackOnlyFromOneItHeard(t *testing.T) {
	readsOften(t)
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	quick := SwitchTimes{Every: 15 * time.Millisecond, After: 100 * time.Millisecond, Each: 50 * time.Millisecond, Ask: time.Second, Silent: 100 * time.Millisecond}
	k, a := n.device(own, withSwitch(quick, nil)), n.device(deviceKey(7), withSwitch(quick, nil))
	k.must(k.do("PUT", "/kept", nil, nil, nil), 200)
	k.put("kept", "one", []byte("one"))
	if _, err := k.s.Share(ctx, "kept", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.Attach(ctx, "kept", own); err != nil {
		t.Fatal(err)
	}
	standsBy(t, a, "kept")
	heard := func(d *sharer) (unheard bool, high int) {
		d.s.fmu.Lock()
		defer d.s.fmu.Unlock()
		if f := d.s.follows["kept"]; f != nil {
			return f.unheard, f.high
		}
		return false, 0
	}

	// Neither reaches the other from here on, and both read the roots.
	n.set(own, true, false)
	n.set(a.key, true, false)
	soon(t, "the device that stands by takes the bucket", func() bool { s := a.of("kept"); return s.Keeps && s.Number == 2 }, func() string { return n.stood(a.key) })
	soon(t, "the first device lets the bucket go and stands by", func() bool {
		return !k.owns("kept") && k.keptBy("kept") == a.key && n.stood(own) == "sby kept 0 "+a.key.Short()
	}, func() string { return n.stood(own) })
	if unheard, _ := heard(k); !unheard {
		t.Fatal("the first device counts the device that took its bucket as one it heard")
	}
	// Ten times its wait, with no answer of the device that took the
	// bucket: it takes nothing.
	time.Sleep(10 * quick.After)
	if s := k.of("kept"); s.Keeps || s.Claims != 0 || !s.StandsBy || k.owns("kept") {
		t.Fatalf("a device took a bucket back from a device it never heard: %+v", s)
	} else if !s.Unheard {
		t.Fatalf("the status does not say that the device waits for a first answer: %+v", s)
	}
	if s := a.of("kept"); !s.Keeps || s.Number != 2 {
		t.Fatalf("the device that took the bucket: %+v", s)
	}
	if got := n.stood(own); got != "sby kept 0 "+a.key.Short() {
		t.Fatalf("the root of the first device says: %s", got)
	}

	// They reach each other again, and the first has its answer.
	n.set(own, false, false)
	n.set(a.key, false, false)
	soon(t, "the first device has an answer of the one that took the bucket", func() bool {
		unheard, high := heard(k)
		return !unheard && high == 2
	}, func() string { return "" })
	if s := k.of("kept"); !s.StandsBy || s.Unheard {
		t.Fatalf("the status of a device that has its answer: %+v", s)
	}
	k.put("kept", "two", []byte("through the other device"))
	// That one is lost: the first takes the bucket back by itself.
	a.end()
	n.set(a.key, true, false)
	soon(t, "the first device keeps the bucket again", func() bool { s := k.of("kept"); return s.Keeps && s.Number == 3 }, func() string { return n.stood(own) })
	// It answers for the bucket once the root that says so is confirmed.
	soon(t, "the first device answers for the bucket again", func() bool {
		switch r := k.do("GET", "/kept/two", nil, nil, nil); r.Status {
		case 200:
			return true
		case 503:
		default:
			t.Errorf("a request for a bucket that was just taken: %d", r.Status)
		}
		return false
	}, func() string { return fmt.Sprintf("%+v", k.of("kept")) })
	if got := strings.Join(k.keys("kept", "", 100), " "); got != "one two" {
		t.Fatalf("the bucket on the device that took it back: %s", got)
	}
	// And the other, when it is back, stands by in its turn.
	n.set(a.key, false, false)
	a.up()
	soon(t, "the second device lets the bucket go and stands by", func() bool {
		return !a.owns("kept") && a.keptBy("kept") == own && n.stood(a.key) == "sby kept 0 "+own.Short()
	}, func() string { return n.stood(a.key) })
}

// The wait a device took a bucket with stands in its root beside the
// number, for as long as it keeps the bucket, and is read from there at
// a start. It is of a bucket the device keeps, and of no other.
func TestTheWaitADeviceTookABucketWith(t *testing.T) {
	g := &Gateway{}
	g.cfg.Now = time.Now
	g.place([]record{
		{Op: opKeeps, Bucket: "mine", Part: 3},
		{Op: opWaited, Bucket: "mine", Part: 20},
		{Op: opKeeps, Bucket: "plain", Part: 1},
		{Op: opKeeps, Bucket: "given", Part: 2, Flags: flagGiven},
		{Op: opWaited, Bucket: "given", Part: 30},
		{Op: opWaited, Bucket: "theirs", Part: 40},
		{Op: opStands, Bucket: "theirs", Part: 50},
	}, nil)
	if g.waited["mine"] != 20 || len(g.waited) != 1 {
		t.Fatalf("the waits the device took its buckets with: %v", g.waited)
	}
	stand, _ := g.standing()
	var lines []string
	for _, r := range stand {
		lines = append(lines, fmt.Sprintf("%s %s %d f%d", r.Op, r.Bucket, r.Part, r.Flags))
	}
	if got := strings.Join(lines, "|"); got != "kps given 2 f4|lnd given 0 f128|kps mine 3 f0|wtd mine 20 f0|lnd mine 0 f128|kps plain 1 f0|lnd plain 0 f128|sby theirs 50 f0" {
		t.Fatalf("what stands: %s", got)
	}
	// What another device's root says of it.
	var dev identity.Key
	dev[0] = 9
	s := &seen{stand: map[identity.Key][]record{dev: stand}}
	if s.waited(dev, "mine") != 20 || s.waited(dev, "plain") != 0 || s.waited(dev, "given") != 0 || s.waited(identity.Key{}, "mine") != 0 {
		t.Fatal("the wait a device's root says it took a bucket with is not read as it stands")
	}
}

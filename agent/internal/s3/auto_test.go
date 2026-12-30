package s3

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// A device that attaches by itself (RFC 0005): the names are given when
// its agent starts, and nobody types.

// quick is the waits of the attaching for a test: a device that does not
// answer is waited for a second, and the rest is asked again at once.
var quick = autoTimes{probe: time.Second, first: 10 * time.Millisecond, most: 40 * time.Millisecond, fresh: time.Minute, move: 400 * time.Millisecond}

// attaching starts a device whose agent was given names at start.
func (n *shareNet) attaching(key identity.Key, names ...AutoAttach) *sharer {
	n.t.Helper()
	return n.device(key, func(c *ServiceConfig) { c.AttachAtStart, c.times = names, quick })
}

func (n *shareNet) hush(key identity.Key, silent bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.silent == nil {
		n.silent = map[identity.Key]bool{}
	}
	n.silent[key] = silent
}

// soon waits for what the agent does by itself. It fails with what the
// caller says was last seen.
func soon(t *testing.T, what string, ok func() bool, seen func() string) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); ; {
		if ok() {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("%s did not come: %s", what, seen())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (d *sharer) ready(ctx context.Context) {
	d.t.Helper()
	var last *Ready
	soon(d.t, "a ready device", func() bool { last = d.s.Ready(ctx); return last.Ready }, func() string { return last.Missing })
}

// keptBy is the device a bucket is attached to, the zero key when it is
// not attached.
func (d *sharer) keptBy(bucket string) identity.Key {
	if a := d.s.attachments()[bucket]; a != nil {
		return a.device
	}
	return identity.Key{}
}

func (d *sharer) awaited(ctx context.Context) string {
	var out []string
	for _, a := range d.s.Status(ctx).Awaited {
		out = append(out, a.Bucket+": "+a.Why)
	}
	return strings.Join(out, "\n")
}

// keeps makes a bucket on a device and shares it with every device of
// the member.
func (d *sharer) keeps(ctx context.Context, bucket string) {
	d.t.Helper()
	d.must(d.do("PUT", "/"+bucket, nil, nil, nil), 200)
	if _, err := d.s.Share(ctx, bucket, nil); err != nil {
		d.t.Fatal(err)
	}
}

func TestParseAutoAttach(t *testing.T) {
	k := deviceKey(7)
	for word, want := range map[string]AutoAttach{
		"velero":                 {Bucket: "velero"},
		"velero=" + k.String():   {Bucket: "velero", Device: k},
		"a.b-c=" + k.String():    {Bucket: "a.b-c", Device: k},
		"velero= " + k.String():  {Bucket: "velero", Device: k},
		"my-bucket-of-63-letter": {Bucket: "my-bucket-of-63-letter"},
	} {
		if got, err := ParseAutoAttach(word); err != nil || got != want {
			t.Errorf("%q: %+v %v", word, got, err)
		}
	}
	for _, word := range []string{"", "ab", "Velero", "velero=", "velero=notakey", "velero=" + identity.Key{}.String(), "=" + k.String(), "velero/x", "-velero"} {
		if got, err := ParseAutoAttach(word); err == nil {
			t.Errorf("%q was taken: %+v", word, got)
		}
	}
}

// The agent finds the device that keeps the bucket and attaches to it.
// From then on the bucket is as one a person attached to, and the
// attachment is not a person's to take away while the agent is started
// that way.
func TestADeviceAttachesByItself(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	k := n.device(own, nil)
	k.keeps(ctx, "shared")
	k.put("shared", "from-k", []byte("k"))

	a := n.attaching(deviceKey(7), AutoAttach{Bucket: "shared"})
	a.ready(ctx)
	if got := a.keptBy("shared"); got != own {
		t.Fatalf("attached to %s", got.Short())
	}
	a.must(a.do("HEAD", "/shared", nil, nil, nil), 200)
	a.must(a.do("PUT", "/shared", nil, nil, nil), 409) // it is there
	a.put("shared", "from-a", []byte("a"))
	if got := string(k.get("shared", "from-a")); got != "a" {
		t.Fatalf("the keeping device reads %q", got)
	}
	var keys []string
	for _, r := range n.waits(own) {
		keys = append(keys, r.Op+" "+r.Key)
	}
	if got := strings.Join(keys, "|"); got != "put from-k|put from-a" {
		t.Fatalf("the keeping device's root carries: %s", got)
	}
	if r := n.root(a.key); r != nil && (r.Note != "" || r.IndexCap != "") {
		t.Fatalf("the attached device's root carries something: %+v", r)
	}
	st := a.s.Status(ctx)
	if len(st.Attached) != 1 || st.Attached[0].Bucket != "shared" || !st.Attached[0].Answers || len(st.Awaited) != 0 {
		t.Fatalf("status: attached %+v, awaited %+v", st.Attached, st.Awaited)
	}
	if err := a.s.Detach("shared"); err == nil || !strings.Contains(err.Error(), "--s3-attach") {
		t.Fatalf("a detach of a name given at start: %v", err)
	}
	if got := a.keptBy("shared"); got != own {
		t.Fatalf("after the refused detach it is attached to %s", got.Short())
	}
	// Its data directory has the attachment, and a start finds it there.
	a.restart()
	if got := a.keptBy("shared"); got != own {
		t.Fatalf("after a restart it is attached to %s", got.Short())
	}
	a.ready(ctx)
	if got := string(a.get("shared", "from-k")); got != "k" {
		t.Fatalf("after a restart it reads %q", got)
	}
}

// Until the bucket is attached the name is not this device's to make: a
// tool that makes the bucket it does not find is told to ask again, and
// so is every other request for it. Any other name is as before.
func TestANameGivenAtStartIsNotThisDevicesToMake(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	k := n.device(own, nil)
	a := n.attaching(deviceKey(7), AutoAttach{Bucket: "zebra-vault"})

	soon(t, "why it is not attached", func() bool { return strings.Contains(a.awaited(ctx), "no other device of yours") }, func() string { return a.awaited(ctx) })
	for _, rp := range []reply{
		a.do("HEAD", "/zebra-vault", nil, nil, nil),
		a.do("PUT", "/zebra-vault", nil, nil, nil),
		a.do("GET", "/zebra-vault", map[string][]string{"list-type": {"2"}}, nil, nil),
		a.do("PUT", "/zebra-vault/key", nil, nil, []byte("v")),
		a.do("GET", "/zebra-vault/key", nil, nil, nil),
		a.do("DELETE", "/zebra-vault", nil, nil, nil),
	} {
		a.must(rp, 503)
		if rp.Header.Get("Content-Length") != "0" && !strings.Contains(string(rp.Body), "<Code>SlowDown</Code>") && len(rp.Body) > 0 {
			t.Fatalf("a request for the name was refused with: %s", rp.Body)
		}
	}
	if made, err := a.s.Make(ctx, "zebra-vault"); err == nil || made || !strings.Contains(err.Error(), "--s3-attach") {
		t.Fatalf("a bucket made under a name given at start: %v %v", made, err)
	}
	a.must(a.do("PUT", "/own", nil, nil, nil), 200)
	if err := a.s.Copy(ctx, "own", "zebra-vault", "", identity.Key{}); err == nil || !strings.Contains(err.Error(), "--s3-attach") {
		t.Fatalf("a copy to a name given at start: %v", err)
	}
	if e := a.g.MakeBucket(ctx, "zebra-vault"); e != errAwaited {
		t.Fatalf("the gateway made a bucket of a name given at start: %v", e)
	}
	if e := a.g.Point(ctx, "zebra-vault", PointFrom{Bucket: "own"}); e != errAwaited {
		t.Fatalf("the gateway pointed a bucket of a name given at start: %v", e)
	}
	if names := a.names(); strings.Contains(names, "zebra") || !strings.Contains(names, "<Name>own</Name>") {
		t.Fatalf("the buckets it lists: %s", names)
	}
	for _, r := range n.waits(a.key) {
		if r.Bucket != "own" {
			t.Fatalf("its root carries a change of another bucket than its own: %+v", r)
		}
	}
	// A name that was not given is a bucket like any other.
	a.must(a.do("HEAD", "/other", nil, nil, nil), 404)
	a.must(a.do("PUT", "/own/key", nil, nil, []byte("v")), 200)

	r := a.s.Ready(ctx)
	if r.Ready || !strings.Contains(r.Missing, "not attached yet") || strings.Contains(r.Missing, "zebra") {
		t.Fatalf("ready before the bucket is attached: %+v", r)
	}

	// The device that keeps it comes: nothing is done on this one.
	k.keeps(ctx, "zebra-vault")
	a.ready(ctx)
	a.must(a.do("HEAD", "/zebra-vault", nil, nil, nil), 200)
	a.put("zebra-vault", "key", []byte("v"))
	if got := a.awaited(ctx); got != "" {
		t.Fatalf("still awaited: %s", got)
	}
}

// The roots of lost devices still name the bucket, as after every
// take-over. A device that is asked and does not answer counts as away,
// and the one that answers is attached to. By hand that takes the
// device's name.
func TestItAttachesToTheOneThatAnswers(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	k, lost, mute := n.device(own, nil), n.device(deviceKey(8), nil), n.device(deviceKey(9), nil)
	for _, d := range []*sharer{k, lost, mute} {
		d.keeps(ctx, "shared")
	}
	n.set(lost.key, true, false)
	n.hush(mute.key, true)

	byHand := n.device(deviceKey(6), nil)
	if _, err := byHand.s.Attach(ctx, "shared", identity.Key{}); err == nil || !strings.Contains(err.Error(), "3 of your devices") {
		t.Fatalf("an attach by the name alone: %v", err)
	}

	start := time.Now()
	a := n.attaching(deviceKey(7), AutoAttach{Bucket: "shared"})
	a.ready(ctx)
	if got := a.keptBy("shared"); got != own {
		t.Fatalf("attached to %s", got.Short())
	}
	// It waited for the one that never answers, and no longer.
	if took := time.Since(start); took < quick.probe {
		t.Fatalf("attached after %s, before the device that does not answer counted as away", took)
	}
	a.put("shared", "from-a", []byte("a"))
}

// Two devices that answer for one name are two buckets. The agent
// attaches to neither, and to the one that is left when a person has
// taken the bucket back on the other.
func TestTwoDevicesAnswerForOneName(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	k, k2 := n.device(own, nil), n.device(deviceKey(8), nil)
	k.keeps(ctx, "shared")
	k2.keeps(ctx, "shared")

	a := n.attaching(deviceKey(7), AutoAttach{Bucket: "shared"})
	soon(t, "the refusal", func() bool { return strings.Contains(a.awaited(ctx), "attaches to neither") }, func() string { return a.awaited(ctx) })
	// It stays so, round after round.
	time.Sleep(10 * quick.most)
	if got := a.keptBy("shared"); !got.IsZero() {
		t.Fatalf("attached to %s", got.Short())
	}
	a.must(a.do("PUT", "/shared/key", nil, nil, []byte("v")), 503)
	if r := a.s.Ready(ctx); r.Ready || !strings.Contains(r.Missing, "attaches to neither") {
		t.Fatalf("ready with two that answer: %+v", r)
	}
	// One whose interface is off still says the bucket is its to keep.
	if err := k2.s.Off(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * quick.most)
	if got := a.keptBy("shared"); !got.IsZero() {
		t.Fatalf("with the other's interface off it attached to %s", got.Short())
	}

	if _, err := k2.s.Unshare("shared", nil); err != nil {
		t.Fatal(err)
	}
	a.ready(ctx)
	if got := a.keptBy("shared"); got != own {
		t.Fatalf("attached to %s", got.Short())
	}
}

// A person takes the bucket over on another device. The attached device
// follows by itself, and stays where it is when the old device is back.
func TestItFollowsATakeOver(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	k, k2 := n.device(own, nil), n.device(deviceKey(8), nil)
	k.keeps(ctx, "shared")
	k.put("shared", "before", []byte("before"))
	a := n.attaching(deviceKey(7), AutoAttach{Bucket: "shared"})
	a.ready(ctx)

	// The keeping device is lost. For a while no device answers for the
	// name: the attachment stays where it was.
	n.set(own, true, false)
	gone := time.Now()
	a.must(a.do("PUT", "/shared/lost", nil, nil, []byte("v")), 503)
	time.Sleep(10 * quick.most)
	if got := a.keptBy("shared"); got != own {
		t.Fatalf("with no other device answering it moved to %s", got.Short())
	}

	if err := k2.s.Copy(ctx, "shared", "shared", "", own); err != nil {
		t.Fatal(err)
	}
	if _, err := k2.s.Share(ctx, "shared", nil); err != nil {
		t.Fatal(err)
	}
	soon(t, "the move", func() bool { return a.keptBy("shared") == k2.key }, func() string { return a.keptBy("shared").Short() })
	if silent := time.Since(gone); silent < quick.move {
		t.Fatalf("it moved %s after the keeping device went away, sooner than it may", silent)
	}
	a.ready(ctx)
	if got := string(a.get("shared", "before")); got != "before" {
		t.Fatalf("after the take-over it reads %q", got)
	}
	a.put("shared", "after", []byte("after"))
	found := false
	for _, r := range n.waits(k2.key) {
		found = found || r.Op == opPut && r.Key == "after"
	}
	if !found {
		t.Fatalf("the new keeping device's root does not carry the change: %+v", n.waits(k2.key))
	}

	// The old device is back and still shares its bucket. The attached
	// device asks the one it has, which answers.
	n.set(own, false, false)
	time.Sleep(10 * quick.most)
	if got := a.keptBy("shared"); got != k2.key {
		t.Fatalf("with the old device back it moved to %s", got.Short())
	}
	a.put("shared", "later", []byte("later"))
}

// One answer that does not come is no take-over. A second device that
// shares a bucket of the same name is not moved to while the device the
// bucket is attached to answers anything at all, a program's request
// too: that would be another bucket. It is moved to when the first has
// answered nothing for long enough. The agent's own loop sleeps here,
// and the test takes its steps.
func TestALateAnswerIsNoTakeOver(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	k, k2 := n.device(own, nil), n.device(deviceKey(8), nil)
	k.keeps(ctx, "shared")
	const move = 1500 * time.Millisecond
	asleep := autoTimes{probe: time.Second, first: time.Hour, most: time.Hour, fresh: time.Minute, move: move}
	a := n.device(deviceKey(7), func(c *ServiceConfig) { c.AttachAtStart, c.times = []AutoAttach{{Bucket: "shared"}}, asleep })
	soon(t, "the attachment", func() bool { return a.keptBy("shared") == own }, func() string { return a.awaited(ctx) })
	name := a.s.auto["shared"]
	step := func(when string, want identity.Key, settled bool) {
		t.Helper()
		if got := a.s.attachRound(ctx, name); got != settled || a.keptBy("shared") != want {
			t.Fatalf("%s: settled=%v, attached to %s", when, got, a.keptBy("shared").Short())
		}
	}
	// Another bucket of the name comes, on another device.
	k2.keeps(ctx, "shared")
	step("a second device shares the name", own, true)

	n.set(own, true, false)
	step("the first answer that does not come", own, false)
	time.Sleep(move + 100*time.Millisecond)
	// It is back, and answers a program's request, which is its word:
	// the silence that ends an attachment begins after it.
	n.set(own, false, false)
	a.put("shared", "kept", []byte("kept"))
	n.set(own, true, false)
	step("away again, just after it answered a program", own, false)
	time.Sleep(move + 100*time.Millisecond)
	step("silent for long enough", k2.key, true)
	if got := a.do("GET", "/shared/kept", nil, nil, nil); got.Status != 404 {
		t.Fatalf("the other device's bucket has what was put into the first: %d", got.Status)
	}
}

// unsure is the network as a device sees it that has just started: while
// off is set no storage server answers for the roots.
type unsure struct {
	engine.Engine
	off atomic.Bool
}

func (u *unsure) GetRoots(ctx context.Context, member identity.Key) (*engine.Roots, error) {
	if u.off.Load() {
		return nil, errors.New("0 of 4 answered")
	}
	return u.Engine.GetRoots(ctx, member)
}

// An agent that has just started reaches no storage server for a moment.
// It asks again, attaches, and says nothing of it in its log; one that
// reaches none for longer says so, and says it once. The agent's own
// loop sleeps here after its start, and the test takes the steps.
func TestAStartThatReachesNoServerYet(t *testing.T) {
	ctx := context.Background()
	const line = "a bucket named at start (--s3-attach) is not attached"
	asleep := autoTimes{probe: time.Second, first: time.Hour, most: time.Hour, fresh: time.Minute}
	for _, lasts := range []bool{false, true} {
		out := &written{}
		n := newShareNet(t, out)
		_, own := ids()
		k := n.device(own, nil)
		k.keeps(ctx, "held-apart")
		u := &unsure{}
		u.off.Store(true)
		a := n.device(deviceKey(7), func(cfg *ServiceConfig) {
			u.Engine = cfg.Engine
			cfg.Engine, cfg.AttachAtStart, cfg.times = u, []AutoAttach{{Bucket: "held-apart"}}, asleep
		})
		soon(t, "the interface", func() bool { return a.s.live.Load() != nil }, func() string { return "off" })
		name := a.s.auto["held-apart"]
		said := func() int { return strings.Count(out.String(), line) }
		// The loop took two steps at most by itself, at its start and
		// when the interface came on. One more is within what is quiet.
		if a.s.attachRound(ctx, name) || said() != 0 {
			t.Fatalf("after a step that read no bucket the log says it %d times:\n%s", said(), out.String())
		}
		if r := a.s.Ready(ctx); r.Ready || strings.Contains(r.Missing, "held-apart") {
			t.Fatalf("ready with no bucket read, or it names the bucket: %+v", r)
		}
		if lasts {
			for i := 0; i < unreadQuiet+3; i++ {
				a.s.attachRound(ctx, name)
			}
			if said() != 1 {
				t.Fatalf("after %d steps that read no bucket the log says it %d times:\n%s", unreadQuiet+4, said(), out.String())
			}
			if strings.Contains(out.String(), "held-apart") {
				t.Fatalf("the log names the bucket:\n%s", out.String())
			}
		}
		u.off.Store(false)
		if !a.s.attachRound(ctx, name) || a.keptBy("held-apart") != own {
			t.Fatalf("with the servers back it is attached to %s: %s", a.keptBy("held-apart").Short(), a.awaited(ctx))
		}
		a.ready(ctx)
		a.put("held-apart", "key", []byte("v"))
		if want := map[bool]int{false: 0, true: 1}[lasts]; said() != want {
			t.Fatalf("in the end the log says it %d times, not %d:\n%s", said(), want, out.String())
		}
	}
}

// A device named at start is attached to, and no other is asked.
func TestADeviceNamedAtStartIsNotLookedFor(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	k, k2 := n.device(own, nil), n.device(deviceKey(8), nil)
	k.keeps(ctx, "shared")
	k2.keeps(ctx, "shared")
	k2.put("shared", "of-k2", []byte("k2"))

	a := n.attaching(deviceKey(7), AutoAttach{Bucket: "shared", Device: k2.key})
	a.ready(ctx)
	if got := a.keptBy("shared"); got != k2.key {
		t.Fatalf("attached to %s", got.Short())
	}
	if got := string(a.get("shared", "of-k2")); got != "k2" {
		t.Fatalf("it reads %q", got)
	}
	time.Sleep(10 * quick.most)
	for _, sh := range k.s.Status(ctx).Shared {
		for _, d := range sh.Devices {
			if d.Device == a.key.String() {
				t.Fatalf("the other device was asked: %+v", d)
			}
		}
	}
	// It is not moved from, whoever else answers.
	n.set(k2.key, true, false)
	time.Sleep(10 * quick.most)
	if got := a.keptBy("shared"); got != k2.key {
		t.Fatalf("with the named device away it moved to %s", got.Short())
	}
}

// A device that has a bucket of its own of the name attaches to none of
// that name, and is not ready.
func TestANameGivenAtStartThatIsABucketOfItsOwn(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	k := n.device(own, nil)
	k.keeps(ctx, "shared")
	a := n.device(deviceKey(7), nil)
	a.must(a.do("PUT", "/shared", nil, nil, nil), 200)
	a.put("shared", "mine", []byte("mine"))

	a.change = func(c *ServiceConfig) { c.AttachAtStart, c.times = []AutoAttach{{Bucket: "shared"}}, quick }
	a.restart()
	var last *Ready
	soon(t, "the refusal", func() bool { last = a.s.Ready(ctx); return strings.Contains(last.Missing, "of its own") }, func() string { return last.Missing })
	time.Sleep(10 * quick.most)
	if got := a.keptBy("shared"); !got.IsZero() {
		t.Fatalf("attached to %s", got.Short())
	}
	if got := string(a.get("shared", "mine")); got != "mine" {
		t.Fatalf("its own bucket reads %q", got)
	}
}

// Ready says the first thing that is in the way, and yes when nothing
// is.
func TestReady(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	k := n.device(own, nil)
	k.keeps(ctx, "shared")

	// A device with no name given at start: its interface and its key
	// file.
	file := filepath.Join(t.TempDir(), "none", "credentials")
	plain := n.device(deviceKey(6), func(c *ServiceConfig) { c.Credentials = file })
	if r := plain.s.Ready(ctx); r.Ready {
		// The first question finds the buckets not read, or the file
		// not written: its folder is not there.
		t.Fatalf("ready at once: %+v", r)
	}
	var last *Ready
	soon(t, "the file missed", func() bool { last = plain.s.Ready(ctx); return strings.Contains(last.Missing, "--s3-credentials") }, func() string { return last.Missing })
	plain.change = func(c *ServiceConfig) { c.Credentials = filepath.Join(plain.dir, "credentials") }
	plain.restart()
	plain.ready(ctx)
	if err := plain.s.Off(); err != nil {
		t.Fatal(err)
	}
	if r := plain.s.Ready(ctx); r.Ready || !strings.Contains(r.Missing, "is off") {
		t.Fatalf("ready with the interface off: %+v", r)
	}
	plain.on()
	plain.ready(ctx)

	// A device with a name: the keeping device's word, and how old it
	// is.
	short := quick
	short.fresh = 300 * time.Millisecond
	a := n.device(deviceKey(7), func(c *ServiceConfig) { c.AttachAtStart, c.times = []AutoAttach{{Bucket: "shared"}}, short })
	a.ready(ctx)
	n.set(own, true, false)
	soon(t, "the keeping device missed", func() bool { last = a.s.Ready(ctx); return strings.Contains(last.Missing, "does not answer") }, func() string { return last.Missing })
	n.set(own, false, false)
	a.ready(ctx)
	// One that takes the question and says nothing: its last word grows
	// old.
	n.hush(own, true)
	soon(t, "the old word", func() bool { last = a.s.Ready(ctx); return strings.Contains(last.Missing, "has not answered") }, func() string { return last.Missing })
	n.hush(own, false)
	a.ready(ctx)
	if err := a.s.Off(); err != nil {
		t.Fatal(err)
	}
	if r := a.s.Ready(ctx); r.Ready || !strings.Contains(r.Missing, "is off") {
		t.Fatalf("ready with the interface off: %+v", r)
	}
}

// What the agent logs of all this names no bucket.
func TestTheLogNamesNoBucketGivenAtStart(t *testing.T) {
	ctx := context.Background()
	const bucket = "zebra-vault"
	out := &written{}
	n := newShareNet(t, out)
	_, own := ids()
	k, k2 := n.device(own, nil), n.device(deviceKey(8), nil)
	a := n.attaching(deviceKey(7), AutoAttach{Bucket: bucket})
	soon(t, "no device", func() bool { return strings.Contains(a.awaited(ctx), "no other device") }, func() string { return a.awaited(ctx) })
	a.must(a.do("PUT", "/"+bucket, nil, nil, nil), 503)
	a.must(a.do("PUT", "/"+bucket+"/heron-object", nil, nil, []byte("v")), 503)
	a.s.Ready(ctx)
	k.keeps(ctx, bucket)
	k2.keeps(ctx, bucket)
	soon(t, "two devices", func() bool {
		return strings.Contains(a.awaited(ctx), "attaches to neither") || !a.keptBy(bucket).IsZero()
	}, func() string { return a.awaited(ctx) })
	if _, err := k2.s.Unshare(bucket, nil); err != nil {
		t.Fatal(err)
	}
	a.ready(ctx)
	_ = a.s.Detach(bucket)
	n.set(own, true, false)
	if _, err := k2.s.Share(ctx, bucket, nil); err != nil {
		t.Fatal(err)
	}
	soon(t, "the move", func() bool { return a.keptBy(bucket) == k2.key }, func() string { return a.keptBy(bucket).Short() })
	// The line that says the attachment moved is written after the
	// attachment is: it is waited for, and the log is read after it.
	soon(t, "the line of the move", func() bool { return strings.Contains(out.String(), "the attachment moved") }, func() string { return "the log does not have it" })
	a.s.Status(ctx)
	a.end()
	k.end()
	k2.end()

	log := out.String()
	for _, line := range []string{"the agent attaches by itself to the buckets named at start", "a bucket named at start (--s3-attach) is not attached",
		"attached by itself to a bucket another device of the member keeps", "the attachment moved", "op=awaited"} {
		if !strings.Contains(log, line) {
			t.Fatalf("the log has no line %q, so this test does not read what it thinks", line)
		}
	}
	for _, secret := range []string{bucket, "zebra", "heron"} {
		if i := strings.Index(log, secret); i >= 0 {
			from := strings.LastIndexByte(log[:i], '\n') + 1
			to := i + strings.IndexByte(log[i:]+"\n", '\n')
			t.Fatalf("the log names %q:\n%s", secret, log[from:to])
		}
	}
}

// The names given at start are no part of the file of the device: a
// start without them leaves the attachment a person can detach.
func TestWithoutTheFlagTheAttachmentIsAPersons(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	k := n.device(own, nil)
	k.keeps(ctx, "shared")
	a := n.attaching(deviceKey(7), AutoAttach{Bucket: "shared"})
	a.ready(ctx)
	a.change = nil
	a.restart()
	if got := a.keptBy("shared"); got != own {
		t.Fatalf("after a start without the flag it is attached to %s", got.Short())
	}
	if err := a.s.Detach("shared"); err != nil {
		t.Fatal(err)
	}
	a.must(a.do("HEAD", "/shared", nil, nil, nil), 404)
}

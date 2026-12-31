package s3

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/tail"
)

// revokes is the devices the member revoked, as a test says them.
type revokes struct {
	mu   sync.Mutex
	devs map[identity.Key]bool
}

func (r *revokes) revoke(k identity.Key) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.devs == nil {
		r.devs = map[identity.Key]bool{}
	}
	r.devs[k] = true
}

func (r *revokes) has(k identity.Key) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.devs[k]
}

// known gives a device the revocations.
func (r *revokes) known(more func(*ServiceConfig)) func(*ServiceConfig) {
	return func(c *ServiceConfig) {
		c.Revoked = r.has
		if more != nil {
			more(c)
		}
	}
}

// claimOf is a claim as a device that knows the rule writes it (RFC
// 0007, "Whose word about a bucket counts"). A claim without the flag
// is one of an agent from before.
func claimOf(bucket string, n int) record {
	return record{Op: opClaims, Bucket: bucket, Part: n, Flags: flagCircle}
}

// rootSaying writes a root of a device whose tail holds recs.
func rootSaying(t *testing.T, n *shareNet, dev identity.Key, recs ...record) {
	t.Helper()
	note, err := tail.Encode(recs)
	if err != nil {
		t.Fatal(err)
	}
	n.e.AddRoot(dev, engine.Root{WrittenAt: time.Now(), Note: note})
}

// The root of a device the member revoked is no part of a reading of
// who keeps a bucket: it does not make the reading unsure when it does
// not read, what it claims and keeps counts for nothing, and no device
// takes a bucket from it by itself. Until the device is revoked its
// root counts as any other of the member's.
func TestTheRootOfARevokedDeviceSaysNothingOfABucket(t *testing.T) {
	readsOften(t)
	was := regainAfter
	regainAfter = 50 * time.Millisecond
	t.Cleanup(func() { regainAfter = was })
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	var gone revokes
	// Both devices look when the test says.
	never := SwitchTimes{Every: time.Hour, After: time.Hour, Each: time.Hour, Ask: time.Second, Silent: time.Hour}
	k, a := n.device(own, withSwitch(never, gone.known(nil))), n.device(deviceKey(7), withSwitch(never, gone.known(nil)))
	k.must(k.do("PUT", "/kept", nil, nil, nil), 200)
	if _, err := k.s.Share(ctx, "kept", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.Attach(ctx, "kept", own); err != nil {
		t.Fatal(err)
	}
	standsBy(t, a, "kept")
	k.put("kept", "first", []byte("first"))

	// A root that does not open.
	closed := deviceKey(9)
	n.e.AddRoot(closed, engine.Root{WrittenAt: time.Now()})
	n.e.SetUnopenable(closed)
	if _, err := k.g.see(ctx); !errors.Is(err, engine.ErrRootsUnsure) {
		t.Fatalf("a reading beside a root that does not open, of a device that is the member's: %v", err)
	}
	gone.revoke(closed)
	if _, err := k.g.see(ctx); err != nil {
		t.Fatalf("a reading beside a root that does not open, of a device that was revoked: %v", err)
	}
	// A root whose tail this version does not read.
	newer := deviceKey(10)
	n.e.AddRoot(newer, engine.Root{WrittenAt: time.Now(), Note: "s3t9:newer"})
	if _, err := a.g.see(ctx); !errors.Is(err, engine.ErrRootsUnsure) {
		t.Fatalf("a reading beside a tail that is not read, of a device that is the member's: %v", err)
	}
	gone.revoke(newer)
	if _, err := a.g.see(ctx); err != nil {
		t.Fatalf("a reading beside a tail that is not read, of a device that was revoked: %v", err)
	}

	// A root that claims the bucket, and keeps another. While its device
	// is the member's the claim counts, as any device's does: the
	// keeping device gives the bucket up.
	other := deviceKey(11)
	rootSaying(t, n, other,
		claimOf("kept", 40),
		record{Op: opKeeps, Bucket: "elsewhere", Part: 3})
	if r := k.do("PUT", "/kept/second", nil, nil, []byte("second")); r.Status != 503 {
		t.Fatalf("a change beside the claim of a device that is the member's: %d %s", r.Status, r.Body)
	}
	if s := k.of("kept"); !s.Given {
		t.Fatalf("the keeping device beside the claim of a device that is the member's: %+v", s)
	}
	// Once it is revoked the claim is nothing: the keeping device, which
	// no device took the bucket from, keeps it again, at the number
	// after its own and not after the claim's.
	gone.revoke(other)
	soon(t, "the keeping device keeps its bucket again", func() bool {
		k.s.look(ctx, k.g)
		s := k.of("kept")
		return s.Keeps && !s.Given
	}, func() string { return "" })
	if s := k.of("kept"); s.Number != 2 {
		t.Fatalf("the number of a bucket kept again beside the claim of a revoked device: %+v", s)
	}
	k.put("kept", "second", []byte("second"))
	if got := string(k.get("kept", "first")); got != "first" {
		t.Fatalf("what the bucket held before: %q", got)
	}
	// The reading itself: nothing of that device is in it.
	s, err := a.g.see(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, in := s.stand[other]; in {
		t.Fatal("what stands in the root of a revoked device is in the reading")
	}
	if _, in := s.views[other]; in {
		t.Fatal("the root of a revoked device is in the reading")
	}
	if top, _ := s.most("kept", a.key, counted{}); top != 2 {
		t.Fatalf("the highest number of the bucket beside a revoked device's claim: %d", top)
	}
	if dev, _, _, ok := s.keeper("elsewhere", a.key, counted{}); ok {
		t.Fatalf("a bucket is kept by a revoked device: %s", dev.Short())
	}
	// A bucket whose only keeper is a revoked device is taken by no
	// device by itself, and the refusal says what a person does.
	if _, err := a.s.Take(ctx, "elsewhere"); !errors.Is(err, ErrKeeperRevoked) {
		t.Fatalf("taking a bucket that only a revoked device keeps: %v", err)
	}
	// A bucket this device is attached to nowhere is none it takes.
	if _, err := a.s.Take(ctx, "nowhere"); !errors.Is(err, ErrNotAttached) {
		t.Fatalf("taking a bucket that no device keeps: %v", err)
	}
	// The device that stands by still takes the bucket from the one
	// that keeps it, at the next number.
	took, err := a.s.Take(ctx, "kept")
	if err != nil || took.Number != 3 {
		t.Fatalf("taking the bucket beside revoked devices: %+v %v", took, err)
	}
	if got := string(a.get("kept", "second")); got != "second" {
		t.Fatalf("the bucket on the device that took it: %q", got)
	}
}

// A device's own root is part of its reading whatever the revocations
// say: a device that is revoked reaches nobody, and one that is not is
// never left out of its own reading by a list it was handed.
func TestADevicesOwnRootIsInItsReading(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	var gone revokes
	gone.revoke(own)
	k := n.device(own, gone.known(nil))
	k.must(k.do("PUT", "/kept", nil, nil, nil), 200)
	s, err := k.g.see(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, in := s.views[own]; !in {
		t.Fatal("the device's own root is not in its reading")
	}
}

// A device the member revoked is none a bucket is attached to by
// itself: it is not among the devices whose root names the bucket.
func TestNoBucketIsLookedForOnARevokedDevice(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	var gone revokes
	a := n.device(own, gone.known(nil))
	a.must(a.do("PUT", "/mine", nil, nil, nil), 200)
	far := deviceKey(12)
	rootSaying(t, n, far, record{Op: opMake, Bucket: "theirs"})
	for _, list := range []func(context.Context, string) ([]identity.Key, error){a.s.keepers, a.s.candidates} {
		devs, err := list(ctx, "theirs")
		if err != nil || len(devs) != 1 || devs[0] != far {
			t.Fatalf("the devices whose root names the bucket: %v %v", devs, err)
		}
	}
	gone.revoke(far)
	for _, list := range []func(context.Context, string) ([]identity.Key, error){a.s.keepers, a.s.candidates} {
		if devs, err := list(ctx, "theirs"); err != nil || len(devs) != 0 {
			t.Fatalf("the devices whose root names the bucket, once the only one was revoked: %v %v", devs, err)
		}
	}
}

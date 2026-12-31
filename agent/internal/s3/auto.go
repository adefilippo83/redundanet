package s3

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// A device that attaches by itself (RFC 0005). `redundanet s3 attach` is
// a person's command. A device that nobody types at is given the names
// when its agent starts, with --s3-attach, and the agent does the rest:
// it finds the device that keeps each bucket, attaches to it, follows it
// when a person has moved the bucket to another device, and says when a
// program beside it may start (Ready).
//
// Three things hold for a name given at start:
//
//   - This device makes no bucket of that name. Until the bucket is
//     attached its requests are answered 503, the one to make it too:
//     a tool that makes the bucket it does not find would otherwise make
//     one of this device's own, and the device could never attach to the
//     other.
//   - It attaches to a device only when that device alone answers for
//     the name. Two that answer are two buckets, and which one lives is
//     a person's to say.
//   - Nothing of it names a bucket in the log.

// AutoAttach is one bucket named at start.
type AutoAttach struct {
	Bucket string
	// Device is the device that keeps it, when the command line named
	// it: nothing is then looked for and no other device is asked.
	Device identity.Key
}

// ParseAutoAttach reads one --s3-attach: BUCKET, or BUCKET=DEVICE with
// the device's key.
func ParseAutoAttach(word string) (AutoAttach, error) {
	name, device, named := strings.Cut(word, "=")
	if !bucketName.MatchString(name) {
		return AutoAttach{}, errors.New("--s3-attach names a bucket: " + badName)
	}
	a := AutoAttach{Bucket: name}
	if named {
		k, err := identity.ParseKey(device)
		if err != nil || k.IsZero() {
			return AutoAttach{}, errors.New("--s3-attach BUCKET=DEVICE names the device by its key, as redundanet device list shows it")
		}
		a.Device = k
	}
	return a, nil
}

// autoTimes is how long the agent waits. A test shortens them.
type autoTimes struct {
	// probe is how long a device that was asked is waited for. One that
	// has not answered by then counts as away.
	probe time.Duration
	// first is the wait before the devices are asked again, at first. It
	// doubles up to most, which is also how often a keeping device that
	// answers is asked whether it still does.
	first, most time.Duration
	// fresh is how old a keeping device's word may be for Ready. Ready
	// asks a device whose word is half that old, and waits for it as a
	// status does.
	fresh time.Duration
	// move is for how long a keeping device must not have answered for
	// a bucket before the attachment moves to another that does: one
	// answer that was late is no take-over.
	move time.Duration
}

func (t autoTimes) orDefault() autoTimes {
	if t.probe <= 0 {
		t.probe = probeFor
	}
	if t.first <= 0 {
		t.first = 500 * time.Millisecond
	}
	if t.most <= 0 {
		t.most = probeAfter
	}
	if t.fresh <= 0 {
		t.fresh = probeAfter
	}
	if t.move <= 0 {
		t.move = probeAfter
	}
	return t
}

// autoAttach is one name given at start, with why it is not attached,
// when it is not.
type autoAttach struct {
	bucket string
	from   identity.Key

	// wake ends the wait between two rounds: the interface came on.
	wake chan struct{}
	// round is held for a round: a name is looked at by one at a time.
	round sync.Mutex
	// silent is since when the device the bucket is attached to has
	// answered nothing; zero while it answers. Under round.
	silent time.Time
	// unread counts the rounds in a row that could not read this
	// device's buckets. Under round.
	unread int

	mu  sync.Mutex
	why string
}

func (a *autoAttach) reason() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.why
}

// errAwaited is what a request is told for a name given at start that
// is not attached yet.
var errAwaited = &apiError{http.StatusServiceUnavailable, "SlowDown", "this device attaches to the bucket by itself and has not attached to it yet; ask again"}

const (
	whyOwnName  = "this device has a bucket of its own of that name, and a name is one bucket here: it attaches to none of that name"
	whyAtStart  = "the agent was started to attach to a bucket of that name by itself (--s3-attach), and makes none of that name"
	whyNoDetach = "the agent was started to attach to a bucket of that name by itself (--s3-attach), and would attach again: start it without that flag"
)

// setAuto takes the names given at start. NewService calls it.
func (s *Service) setAuto(names []AutoAttach, times autoTimes) error {
	s.times = times.orDefault()
	s.auto = map[string]*autoAttach{}
	for _, n := range names {
		if !bucketName.MatchString(n.Bucket) {
			return errors.New("s3: a bucket to attach to at start: " + badName)
		}
		if s.auto[n.Bucket] != nil {
			return errors.New("s3: a bucket to attach to at start is named twice")
		}
		s.auto[n.Bucket] = &autoAttach{bucket: n.Bucket, from: n.Device, wake: make(chan struct{}, 1)}
	}
	return nil
}

// awaits is Config.Awaited: the name was given at start and the bucket
// is not attached.
func (s *Service) awaits(bucket string) bool {
	return s.auto[bucket] != nil && s.attachments()[bucket] == nil
}

// startAuto runs the attaching of the names given at start until the
// agent stops. Start calls it, once.
func (s *Service) startAuto(ctx context.Context) {
	if len(s.auto) == 0 || !s.autoOn.CompareAndSwap(false, true) {
		return
	}
	s.log.Info("the agent attaches by itself to the buckets named at start (--s3-attach)", "buckets", len(s.auto))
	for _, a := range s.auto {
		go s.attachLoop(ctx, a)
	}
}

// wakeAuto has the names given at start looked at now. The interface
// calls it when it comes on: nothing is asked while it is off.
func (s *Service) wakeAuto() {
	for _, a := range s.auto {
		select {
		case a.wake <- struct{}{}:
		default:
		}
	}
}

func (s *Service) attachLoop(ctx context.Context, a *autoAttach) {
	wait := s.times.first
	for {
		next := wait
		if s.attachRound(ctx, a) {
			wait, next = s.times.first, s.times.most
		} else if wait *= 2; wait > s.times.most {
			wait = s.times.most
		}
		t := time.NewTimer(next)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-a.wake:
			t.Stop()
			wait = s.times.first
		case <-t.C:
		}
	}
}

// say keeps why a name is not attached, and logs it when it changed. An
// empty why says nothing is wrong, or nothing that is this name's.
func (s *Service) say(a *autoAttach, why string) {
	a.mu.Lock()
	changed := a.why != why
	a.why = why
	a.mu.Unlock()
	if changed && why != "" {
		s.log.Warn("a bucket named at start (--s3-attach) is not attached", "why", why)
	}
}

// unreadQuiet is how many rounds in a row may fail to read this device's
// buckets before the agent says so: with the waits between rounds, a few
// seconds from its start.
const unreadQuiet = 3

// claim is what a device answered when it was asked for a bucket.
type claim int

const (
	// claimNone: it answered, and not for the bucket: it has none of the
	// name, or does not share it with this device.
	claimNone claim = iota
	// claimAway: it did not answer, or in a version this one does not
	// read.
	claimAway
	// claimHolds: it answered for the bucket. That is so too when it
	// could not serve just then, its interface being off or busy: it
	// said that it shares a bucket of the name with this device.
	claimHolds
)

// asks puts to a device the one question an attach puts: the first name
// of the bucket's listing.
func (s *Service) asks(ctx context.Context, k *Asker, bucket string) claim {
	pctx, cancel := context.WithTimeout(ctx, s.times.probe)
	defer cancel()
	_, _, ae := k.List(pctx, bucket, "", "", true, 1)
	switch {
	case ae == nil:
		return claimHolds
	case ae == errAway || ae == errNewer:
		return claimAway
	case ae.Status >= 500:
		return claimHolds
	}
	return claimNone
}

// attachRound does what can be done for one name now, and says whether
// the name is attached to a device that answers for it.
func (s *Service) attachRound(ctx context.Context, a *autoAttach) bool {
	a.round.Lock()
	defer a.round.Unlock()
	if s.cfg.Ask == nil {
		s.say(a, "this device cannot ask another device of yours")
		return false
	}
	g := s.live.Load()
	if g == nil {
		// Off: nothing is asked, and Ready says that first.
		s.say(a, "")
		return false
	}
	if err := g.ready(ctx); err != nil {
		// An agent that has just started reaches no storage server for
		// a moment, and is asked again within a second: that is said
		// only when it lasts. Ready says meanwhile that the buckets are
		// not read.
		if a.unread++; a.unread > unreadQuiet && ctx.Err() == nil {
			s.say(a, "the buckets of this device could not be read: "+err.Error())
		}
		return false
	}
	a.unread = 0
	if g.bucket(a.bucket) != nil {
		s.say(a, whyOwnName)
		return false
	}
	cur := s.attachments()[a.bucket]
	if s.seat() && len(s.mayKeepers()) > 1 {
		// A seat whose issuer named devices that stand by: the bucket is
		// on the device that made the seat or on one of those.
		if cur != nil && s.mayKeep(cur.device) {
			s.say(a, "")
			return true
		}
		if to, _ := s.keptBy(ctx, a.bucket, 0); !to.IsZero() && to != a.from {
			if _, err := s.Attach(ctx, a.bucket, to); err == nil {
				s.log.Info("attached by itself to a bucket that a device standing by for the one named at start keeps", "peer", to.Short())
				s.say(a, "")
				return true
			}
		}
		if ctx.Err() != nil {
			return false
		}
	}
	if !a.from.IsZero() {
		// The device was named: as `attach --from`, and no other is asked.
		if cur == nil || cur.device != a.from {
			if _, err := s.Attach(ctx, a.bucket, a.from); err != nil {
				if ctx.Err() == nil {
					s.say(a, err.Error())
				}
				return false
			}
			s.log.Info("attached by itself to a bucket of the device named at start", "peer", a.from.Short())
		}
		s.say(a, "")
		return true
	}
	if cur != nil {
		if s.asks(ctx, cur.asker, a.bucket) == claimHolds {
			a.silent = time.Time{}
			s.say(a, "")
			return true
		}
		if ctx.Err() != nil {
			return false
		}
		// One answer that was late is no take-over: another device is
		// looked for only when this one has answered nothing for a
		// while, no question of this loop and none of a program's
		// requests.
		if a.silent.IsZero() {
			a.silent = time.Now()
		}
		if last := cur.asker.State().Answered; last.After(a.silent) {
			a.silent = last
		}
		if time.Since(a.silent) < s.times.move {
			s.say(a, "")
			return false
		}
	}
	if ctx.Err() != nil {
		return false
	}
	// Not attached, or to a device that does not answer for the name any
	// more: every device whose root names the bucket is asked, at once.
	cands, err := s.candidates(ctx, a.bucket)
	if err != nil {
		if cur == nil && ctx.Err() == nil {
			s.say(a, err.Error())
		}
		return false
	}
	said := make([]claim, len(cands))
	var wg sync.WaitGroup
	for i, k := range cands {
		if cur != nil && k == cur.device {
			said[i] = claimAway // asked just now
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			said[i] = s.asks(ctx, s.asker(k), a.bucket)
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return false
	}
	var holds []identity.Key
	for i, k := range cands {
		if said[i] == claimHolds {
			holds = append(holds, k)
		}
	}
	if len(holds) == 1 {
		if err := s.attachTo(a.bucket, holds[0]); err != nil {
			s.say(a, err.Error())
			return false
		}
		a.silent = time.Time{}
		if cur != nil {
			s.log.Info("the device that kept a bucket named at start answers for it no more and another does: the attachment moved", "from", cur.device.Short(), "peer", holds[0].Short())
		} else {
			s.log.Info("attached by itself to a bucket another device of the member keeps", "peer", holds[0].Short(), "asked", len(cands))
		}
		s.say(a, "")
		return true
	}
	switch {
	case cur != nil:
		// It stays attached where it was: that device may be back.
		s.say(a, "")
	case len(holds) == 0 && len(cands) == 0:
		s.say(a, "no other device of yours has a bucket of that name in its root yet")
	case len(holds) == 0:
		s.say(a, fmt.Sprintf("of your devices whose root names a bucket of that name, %d, none answers for it yet: the device that keeps it runs with its S3 interface on and shares the bucket (redundanet s3 share)", len(cands)))
	default:
		s.say(a, fmt.Sprintf("%d of your devices answer for a bucket of that name, and this device attaches to neither: redundanet s3 unshare on the one that should not, or --s3-attach BUCKET=DEVICE at start", len(holds)))
	}
	return false
}

// revoked says the member revoked a device, every certificate of it:
// one whose root says nothing of who keeps a bucket.
func (s *Service) revoked(device identity.Key) bool {
	return s.cfg.Revoked != nil && s.cfg.Revoked(device)
}

// candidates is the member's other devices that may keep a bucket: those
// whose root names it, and those whose root did not read, which are
// asked rather than left out. A device the member revoked is none.
func (s *Service) candidates(ctx context.Context, bucket string) ([]identity.Key, error) {
	roots, err := s.cfg.Engine.GetRoots(ctx, s.cfg.Member)
	if err == nil {
		err = roots.Trusted()
	}
	if err != nil {
		return nil, fmt.Errorf("the roots of your devices could not be read: %w", err)
	}
	var out []identity.Key
	for _, v := range roots.Views {
		if v.Device == s.cfg.Device || v.Root == nil || s.revoked(v.Device) {
			continue
		}
		if has, err := rootNames(ctx, s.cfg.Engine, v.Root.IndexCap, v.Root.Note, bucket); has || err != nil {
			out = append(out, v.Device)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].String() < out[j].String() })
	return out, nil
}

// attachTo writes down that a device keeps a bucket this device's
// interface answers too.
func (s *Service) attachTo(bucket string, device identity.Key) error {
	s.smu.Lock()
	defer s.smu.Unlock()
	sh := s.shr.clone()
	was := sh.Attached[bucket]
	sh.Attached[bucket] = &attachedTo{Device: device.String(), Since: s.cfg.Now().UTC().Truncate(time.Second)}
	if err := s.setSharing(sh); err != nil {
		return err
	}
	if was != nil && was.Device != device.String() {
		// What a program still waits for from the device the bucket was
		// attached to is asked again, of this one.
		s.moved(bucket)
	}
	return nil
}

// AwaitedStatus is a bucket named at start that is not attached, as
// Status gives it.
type AwaitedStatus struct {
	Bucket string `json:"bucket"`
	// Why is what is in the way, when the agent knows.
	Why string `json:"why,omitempty"`
}

func (s *Service) awaitedStatus() []AwaitedStatus {
	var out []AwaitedStatus
	for name, a := range s.auto {
		if s.attachments()[name] == nil {
			out = append(out, AwaitedStatus{Bucket: name, Why: a.reason()})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Bucket < out[j].Bucket })
	return out
}

// Ready is the answer to `redundanet s3 ready`.
type Ready struct {
	Ready bool `json:"ready"`
	// Missing is what is in the way, the first thing only. It names no
	// bucket: whatever starts the program beside the agent keeps this
	// line where more people read than the agent's own commands.
	Missing string `json:"missing,omitempty"`
}

// Ready says whether a program beside the agent may start: the interface
// listens and its buckets are read, the key pair is in the file the
// agent was asked to write it to, and every bucket named at start is
// attached to a device that answered for it just now. It waits for
// nothing but a keeping device's answer, a moment: whoever asks, asks
// again.
func (s *Service) Ready(ctx context.Context) *Ready {
	not := func(missing string) *Ready { return &Ready{Missing: missing} }
	g, st := s.running()
	switch {
	case g == nil && st.On:
		return not("the S3 interface is on and does not listen: " + st.Error)
	case g == nil:
		return not("the S3 interface is off: redundanet s3 on turns it on, or --s3 at the agent's start")
	}
	if !g.isLoaded() {
		// It is read once, and not for as long as this question waits.
		if s.loading.CompareAndSwap(false, true) {
			go func() {
				defer s.loading.Store(false)
				_ = g.ready(s.base)
			}()
		}
		return not("the buckets of this device are not read yet")
	}
	if path := s.cfg.Credentials; path != "" {
		if _, err := os.Stat(path); err != nil {
			return not("the key pair is not in the file that --s3-credentials names")
		}
	}
	names := make([]string, 0, len(s.auto))
	for name := range s.auto {
		names = append(names, name)
	}
	sort.Strings(names)
	att := s.attachments()
	for _, name := range names {
		if att[name] != nil {
			continue
		}
		why := s.auto[name].reason()
		if why == "" {
			why = "the device that keeps it is being looked for"
		}
		return not("a bucket named at start (--s3-attach) is not attached yet: " + why)
	}
	if len(names) == 0 {
		return &Ready{Ready: true}
	}
	s.probe(ctx, s.times.fresh/2)
	for _, name := range names {
		a := s.attachments()[name]
		if a == nil {
			return not("a bucket named at start (--s3-attach) is not attached yet")
		}
		switch st := a.asker.State(); {
		case st.Failed.After(st.Answered):
			return not("the device that keeps a bucket named at start (--s3-attach) does not answer for it: redundanet s3 status says why")
		case st.Answered.IsZero() || time.Since(st.Answered) > s.times.fresh:
			return not("the device that keeps a bucket named at start (--s3-attach) has not answered yet")
		}
	}
	return &Ready{Ready: true}
}

// autoFlags is what the service keeps for the names given at start,
// beside the names themselves.
type autoFlags struct {
	autoOn  atomic.Bool
	loading atomic.Bool
}

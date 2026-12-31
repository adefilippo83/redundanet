package s3

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
	"github.com/adefilippo83/redundanet/agent/internal/tail"
)

// A device that stands by for a bucket another device of the member
// keeps, and how the devices attached to a bucket follow it when it
// moves (RFC 0007, "Several devices that keep"). The rule by which a
// bucket moves is the gateway's (switch.go); this is who tries, and
// when.

// SwitchTimes are the waits of a device that stands by and of one that
// follows a bucket. The zero value is the waits of RFC 0007.
type SwitchTimes struct {
	// Every is how often the device looks.
	Every time.Duration
	// After is how long the device that keeps a bucket gives no answer
	// before a device that stands by takes it, unless `s3 standby
	// --after` said otherwise, and Each how much longer for each device
	// that stands by before this one, in the order of their keys.
	After, Each time.Duration
	// Ask is how long a question to another device waits.
	Ask time.Duration
	// Silent is for how long the device an attached bucket is kept by
	// gives no answer before the bucket is looked for on another.
	Silent time.Duration
}

func (t SwitchTimes) orDefault() SwitchTimes {
	if t.Every <= 0 {
		t.Every = 10 * time.Second
	}
	if t.After <= 0 {
		t.After = 2 * time.Minute
	}
	if t.Each <= 0 {
		t.Each = time.Minute
	}
	if t.Ask <= 0 {
		t.Ask = 10 * time.Second
	}
	if t.Silent <= 0 {
		t.Silent = 20 * time.Second
	}
	return t
}

// following is what the device knows of a bucket another keeps, between
// two looks.
type following struct {
	// silent is since when the device that keeps it gave no answer.
	silent time.Time
	// high is the highest number a device was seen to keep it at: a
	// seat never goes back to a lower one.
	high int
	// wait is until when the roots are not read for it again: they held
	// no number for it.
	wait time.Time
	// asked is when a seat last asked the device whether it keeps it.
	asked time.Time
	// unheard says this device stands by for the bucket since it let it
	// go to the device that took it, and has had no answer of that
	// device yet (stand): it takes no bucket from a device it has not
	// heard. told says the log said so, for the silence that is on.
	unheard, told bool
}

// followOf is the note of a bucket, made when there is none. The caller
// holds fmu.
func (s *Service) followOf(bucket string) *following {
	if s.follows == nil {
		s.follows = map[string]*following{}
	}
	f := s.follows[bucket]
	if f == nil {
		f = &following{}
		s.follows[bucket] = f
	}
	return f
}

// SetStandbys names the other devices that may keep the buckets of the
// seat this device runs on: the ones its issuer answered with. It
// follows a bucket to one of them and to no other device.
func (s *Service) SetStandbys(keys []identity.Key) {
	var out []identity.Key
	for _, k := range keys {
		if !k.IsZero() && k != s.cfg.Keeper && k != s.cfg.Device {
			out = append(out, k)
		}
	}
	s.others.Store(&out)
}

// keepers is the devices that may keep a seat's buckets: the one that
// made the seat, and the ones that stand by.
func (s *Service) mayKeepers() []identity.Key {
	out := []identity.Key{s.cfg.Keeper}
	if o := s.others.Load(); o != nil {
		out = append(out, *o...)
	}
	return out
}

// mayKeep says a device is one a seat's buckets may be kept by.
func (s *Service) mayKeep(k identity.Key) bool {
	for _, c := range s.mayKeepers() {
		if c == k {
			return true
		}
	}
	return false
}

// carried is Config.Carried: who a bucket of this device is shared with
// and lent to, as the records that stand in its root.
func (s *Service) carried(bucket string) []record {
	var out []record
	s.smu.Lock()
	// The devices it is shared with, and then the ones that wait: a
	// bucket is being shared with them, or was taken back from them and
	// it is not read yet that they claim nothing (counted.go).
	shared := map[string]bool{}
	every := false
	if w := s.shr.Shared[bucket]; w != nil {
		if every = w.All; every {
			out = append(out, record{Op: opLent, Bucket: bucket, Flags: flagEvery})
		}
		devices := append([]string(nil), w.Devices...)
		sort.Strings(devices)
		for _, d := range devices {
			shared[d] = true
			out = append(out, record{Op: opLent, Bucket: bucket, Key: d})
		}
	}
	var waiting []string
	all := false
	for _, u := range []*unsharedFrom{s.uns[bucket], s.arr[bucket]} {
		if u == nil {
			continue
		}
		all = all || u.All
		for _, d := range u.Devices {
			if !shared[d] {
				shared[d] = true
				waiting = append(waiting, d)
			}
		}
	}
	if all && !every {
		out = append(out, record{Op: opLent, Bucket: bucket, Flags: flagEvery | flagWaits})
	}
	sort.Strings(waiting)
	for _, d := range waiting {
		if every {
			// Shared with every device, and so with this one.
			break
		}
		out = append(out, record{Op: opLent, Bucket: bucket, Key: d, Flags: flagWaits})
	}
	s.smu.Unlock()
	if s.cfg.Seats != nil {
		issued := s.cfg.Seats.Issued(bucket)
		sort.Slice(issued, func(i, j int) bool { return issued[i].Issuer.String() < issued[j].Issuer.String() })
		for _, c := range issued {
			rec, err := lentRecord(bucket, c)
			if err != nil {
				s.log.Error("a lending could not be written for the device that takes the bucket", "err", err)
				continue
			}
			out = append(out, rec)
		}
	}
	return out
}

// adopt is Config.Adopt: this device is taking a bucket, and what the
// device that kept it shared it with and lent it to goes with it. It is
// written here, the book of seats and the list of the shared buckets,
// before the bucket is this device's.
func (s *Service) adopt(bucket string, from identity.Key, recs []record) error {
	var issued []Carried
	w, self := &sharedWith{}, s.cfg.Device.String()
	// The devices that wait in that root wait here too: counted, and
	// taking nothing, until this device has read that they claim
	// nothing (settle).
	waits := &unsharedFrom{}
	for i := range recs {
		rec := &recs[i]
		switch {
		case rec.Flags&^(flagIssuer|flagReadOnly|flagEvery|flagWaits) != 0, rec.Flags&flagIssuer != 0 && rec.Flags&flagWaits != 0:
			return errors.New("the root of the device that kept the bucket says whom it is lent to in a form this version does not read")
		case rec.Flags&flagIssuer != 0:
			c, err := carriedOf(rec)
			if err != nil {
				return err
			}
			issued = append(issued, c)
		case rec.Flags&flagEvery != 0:
			if rec.Flags&flagWaits != 0 {
				waits.All = true
			} else {
				w.All = true
			}
		default:
			k, err := identity.ParseKey(rec.Key)
			if err != nil || k.IsZero() {
				return errors.New("the root of the device that kept the bucket names a device it is shared with that is none")
			}
			switch {
			case rec.Key == self:
			case rec.Flags&flagWaits != 0:
				if !waits.with(k) {
					waits.Devices = append(waits.Devices, rec.Key)
				}
			case !w.with(k):
				w.Devices = append(w.Devices, rec.Key)
			}
		}
	}
	// The device that kept it attaches to this one when it is back.
	if !w.with(from) {
		w.Devices = append(w.Devices, from.String())
	}
	if w.All {
		w.Devices = nil
	}
	sort.Strings(w.Devices)
	if len(issued) > 0 {
		if s.cfg.Seats == nil {
			return errors.New("the bucket is lent to issuers of seats, and this device has no book of seats")
		}
		if err := s.cfg.Seats.Adopt(bucket, issued); err != nil {
			return err
		}
	}
	s.smu.Lock()
	defer s.smu.Unlock()
	// The ones that wait first: a device is on one of the two lists at
	// every moment.
	var still []string
	for _, d := range waits.Devices {
		if k, err := identity.ParseKey(d); err == nil && !w.with(k) {
			still = append(still, d)
		}
	}
	sort.Strings(still)
	waits.Devices = still
	if waits.All = waits.All && !w.All; waits.All {
		waits.Devices = nil
	}
	if w.All {
		waits.Devices = nil
	}
	if waits.All || len(waits.Devices) > 0 {
		if s.unsErr != "" {
			return errors.New(s.unsErr)
		}
		uns := cloneUnsharing(s.uns)
		uns[bucket] = waits
		if err := s.setUnsharing(uns); err != nil {
			return err
		}
		s.unsSeq[bucket]++
	}
	sh := s.shr.clone()
	sh.Shared[bucket] = w
	if err := s.setSharing(sh); err != nil {
		return err
	}
	s.log.Info("who a bucket is shared with and lent to came with it from the device that kept it", "from", from.Short(), "every_device", w.All, "devices", len(w.Devices), "issuers", len(issued))
	return nil
}

// took is Config.Took: the bucket is this device's, and it is attached
// to it no longer.
func (s *Service) took(bucket string, from identity.Key) {
	s.smu.Lock()
	if s.shr.Attached[bucket] != nil {
		sh := s.shr.clone()
		delete(sh.Attached, bucket)
		if err := s.setSharing(sh); err != nil {
			s.log.Warn("a bucket this device took is still on the list of the buckets it is attached to; its own is the one answered", "err", err)
		}
	}
	s.smu.Unlock()
	s.fmu.Lock()
	delete(s.follows, bucket)
	s.fmu.Unlock()
	// What a program still waits for from the device that kept the
	// bucket is asked again, and answered with this device's own.
	s.moved(bucket)
}

// dropped is Config.Dropped: a bucket that was not taken after all is
// shared with and lent to nobody here.
func (s *Service) dropped(bucket string) error {
	s.rm.Lock()
	defer s.rm.Unlock()
	if err := s.forgetAs(bucket, "a bucket this device claimed was not taken: whom it came shared with and lent to is forgotten here"); err != nil {
		s.log.Warn("who a bucket was shared with and lent to came with it, and the bucket was not taken: that could not be forgotten again", "err", err)
		return err
	}
	return nil
}

// tell has the next root say who a bucket of this device is shared
// with, after that changed, when the bucket has a number: a device
// that takes it reads that there.
func (s *Service) tell(bucket string) {
	g := s.live.Load()
	if g == nil || !g.isLoaded() || g.keepingOf(bucket) == nil {
		return
	}
	g.touch()
	ctx, cancel := context.WithTimeout(s.base, 30*time.Second)
	defer cancel()
	if err := g.publish(ctx); err != nil {
		s.log.Warn("the root that tells a device that takes a bucket whom it is shared with did not reach a majority; it is written again", "err", err)
	}
}

// left is Config.Left: another device keeps a bucket of this device
// now. Who it was shared with and lent to is forgotten here, in the
// files, and this device attaches to that one.
func (s *Service) left(bucket string, to identity.Key) error {
	s.rm.Lock()
	defer s.rm.Unlock()
	if err := s.forgetAs(bucket, "another device of the member keeps a bucket of this device now: whom it was shared with and lent to is forgotten here, and is with that device"); err != nil {
		return err
	}
	return s.attachTo(bucket, to)
}

// minAfter and maxAfter are the least and the longest wait of a device
// that stands by.
const (
	minAfter = 10 * time.Second
	maxAfter = 24 * time.Hour
)

// stand is Config.Stand: another device took a bucket of this device,
// which stands by for it from the moment it has let it go, as when
// `s3 standby` is run here, so that a bucket that moved once has a
// second device again without a person. It stands by with the seconds
// the device that took the bucket stood by with, and with its own where
// that one says none: it took the bucket by hand.
//
// It takes the bucket back only from a device that has answered it. Two
// devices that reach the storage servers and not each other would
// otherwise take the bucket from one another for as long as that lasts,
// each as the other fell silent to it. So the silence of the device
// that took the bucket counts from its first answer, as `s3 standby`
// by hand asks that device before this one stands by. An agent that
// starts again knows only that it stands by, and counts from its start.
func (s *Service) stand(bucket string, to identity.Key, waited int) (int, bool) {
	if s.seat() {
		return 0, false
	}
	if s.cfg.NoRemote {
		s.log.Info("another device took a bucket of this device, which was started with --no-remote and stands by for none")
		return 0, false
	}
	if s.cfg.GuardSwitch != nil {
		if err := s.cfg.GuardSwitch(); err != nil {
			s.log.Warn("another device took a bucket of this device, which does not stand by for it by itself: redundanet s3 standby on this device says why")
			return 0, false
		}
	}
	after := time.Duration(waited) * time.Second
	if after < minAfter || after > maxAfter {
		after = s.swt.After
	}
	s.fmu.Lock()
	f := s.followOf(bucket)
	f.silent, f.unheard, f.told = time.Time{}, true, false
	s.fmu.Unlock()
	return int(after / time.Second), true
}

// Told has a root confirmed that says who the buckets of this device
// that have a number are shared with and lent to, after that changed:
// a device that takes a bucket reads it there. It answers nil for a
// device none of whose buckets has a number.
func (s *Service) Told(ctx context.Context) error {
	g := s.live.Load()
	if g != nil && g.isLoaded() {
		if !g.numbered() {
			return nil
		}
		g.touch()
		if err := g.publish(ctx); err != nil {
			return fmt.Errorf("the root that tells a device that takes a bucket of this change did not reach a majority of the storage servers (%w): it is written again, and until it is a device that takes the bucket takes it as it was lent before", err)
		}
		return nil
	}
	if s.seat() {
		return nil
	}
	// Off, or not read yet: whether a bucket has a number is in the
	// device's root.
	roots, err := s.cfg.Engine.GetRoots(ctx, s.cfg.Member)
	if err != nil {
		return nil
	}
	for _, v := range roots.Views {
		if v.Device != s.cfg.Device || v.Root == nil {
			continue
		}
		recs, err := tail.Decode(v.Root.Note)
		if err != nil {
			return nil
		}
		for i := range recs {
			if recs[i].Op == opKeeps && recs[i].Flags&flagGiven == 0 {
				return errors.New("the S3 interface of this device is off, and a device stands by for a bucket it keeps: the root that tells a device that takes the bucket of this change is written when the interface is on again. A device that takes the bucket before that takes it as it was lent before")
			}
		}
	}
	return nil
}

// Standing is the answer to `redundanet s3 standby`.
type Standing struct {
	Bucket string `json:"bucket"`
	On     bool   `json:"on"`
	// After is the seconds without an answer after which this device
	// takes the bucket, Number the number the bucket has and Device the
	// device that keeps it.
	After  int    `json:"after,omitempty"`
	Number int    `json:"number,omitempty"`
	Device string `json:"device,omitempty"`
	// Warning is what was not done yet, when the device stands by all
	// the same.
	Warning string `json:"warning,omitempty"`
}

const whyNoKey = "this device runs on a seat and holds no key of the member: a device that stands by for a bucket, or takes one, holds it"

// Standby makes this device stand by for a bucket it is attached to: it
// asks the device that keeps the bucket every few seconds, and takes
// the bucket when no answer came for after. Off, it stands by no
// longer. The bucket keeps the number it was given.
func (s *Service) Standby(ctx context.Context, bucket string, on bool, after time.Duration) (*Standing, error) {
	if s.seat() {
		return nil, errors.New(whyNoKey)
	}
	if !bucketName.MatchString(bucket) {
		return nil, errors.New(badName)
	}
	g, err := s.own(ctx)
	if err != nil {
		return nil, err
	}
	if !on {
		if _, ok := g.standsFor()[bucket]; !ok {
			return nil, errors.New("this device stands by for no bucket of that name")
		}
		out := &Standing{Bucket: bucket}
		if err := g.standFor(ctx, bucket, false, 0); err != nil {
			out.Warning = "the root that says so did not reach a majority of the storage servers yet; it is written again"
		}
		s.log.Info("this device stands by for a bucket no longer")
		return out, nil
	}
	if s.cfg.NoRemote {
		return nil, errors.New("this device was started with --no-remote: it answers none of your other devices, and so cannot keep a bucket for them")
	}
	if s.cfg.GuardSwitch != nil {
		if err := s.cfg.GuardSwitch(); err != nil {
			return nil, err
		}
	}
	if after != 0 && (after < minAfter || after > maxAfter) {
		return nil, errors.New("the wait before the bucket is taken is between ten seconds and a day")
	}
	if k := g.keepingOf(bucket); k != nil && k.given {
		return nil, errors.New("another device of yours took this bucket from this device, which has not let it go yet: it does within half a minute, and stands by for the bucket by itself from then on. Ask again then for another wait")
	}
	if g.bucket(bucket) != nil {
		return nil, errors.New("this device has a bucket of that name itself: a device stands by for a bucket another keeps, which it is attached to")
	}
	a := s.attachments()[bucket]
	if a == nil {
		return nil, errors.New("this device is attached to no bucket of that name: redundanet s3 attach, and then it can stand by for it")
	}
	actx, cancel := context.WithTimeout(ctx, s.swt.Ask)
	n, ae := a.asker.Number(actx, bucket)
	cancel()
	switch {
	case ae == nil:
	case ae == errNewer || ae.Code == errNewer.Code:
		return nil, errors.New("the device that keeps the bucket runs a version from before a device could stand by for it; it updates itself, or redundanet update check on it asks now")
	case ae == errAway:
		return nil, errors.New("the device that keeps the bucket did not answer: it gives the bucket its number, so it is there when a device first stands by")
	default:
		return nil, errors.New(ae.Message)
	}
	if after == 0 {
		// The wait it stands by with already, or the device's own.
		after = s.swt.After
		if had, ok := g.standsFor()[bucket]; ok && had > 0 {
			after = time.Duration(had) * time.Second
		}
	}
	out := &Standing{Bucket: bucket, On: true, After: int(after / time.Second), Number: n, Device: a.device.String()}
	if err := g.standFor(ctx, bucket, true, out.After); err != nil {
		out.Warning = "the root that says so did not reach a majority of the storage servers yet; it is written again"
	}
	s.fmu.Lock()
	f := s.followOf(bucket)
	// And a look that found the bucket with no device put off no look
	// of this standing by: the device that keeps it has just answered.
	f.silent, f.wait, f.unheard, f.told = time.Time{}, time.Time{}, false, false
	s.fmu.Unlock()
	s.log.Info("this device stands by for a bucket another device of the member keeps", "peer", a.device.Short(), "number", n, "after_s", out.After)
	return out, nil
}

// Taken is the answer to `redundanet s3 take`.
type Taken struct {
	Bucket string `json:"bucket"`
	Number int    `json:"number"`
	// Warning is what is not confirmed yet, when the bucket is this
	// device's all the same.
	Warning string `json:"warning,omitempty"`
}

// Take takes a bucket another device of the member keeps, now. The
// bucket has a number: a device stood by for it while that device
// answered.
func (s *Service) Take(ctx context.Context, bucket string) (*Taken, error) {
	if s.seat() {
		return nil, errors.New(whyNoKey)
	}
	if !bucketName.MatchString(bucket) {
		return nil, errors.New(badName)
	}
	if s.cfg.NoRemote {
		return nil, errors.New("this device was started with --no-remote: it answers none of your other devices, and so cannot keep a bucket for them")
	}
	if s.cfg.GuardSwitch != nil {
		if err := s.cfg.GuardSwitch(); err != nil {
			return nil, err
		}
	}
	g, err := s.own(ctx)
	if err != nil {
		return nil, err
	}
	n, err := g.Take(ctx, bucket)
	if err != nil && n == 0 {
		return nil, err
	}
	out := &Taken{Bucket: bucket, Number: n}
	if err != nil {
		out.Warning = err.Error()
	}
	return out, nil
}

// watch is the device looking, until the interface is off: every so
// often, and at once when a program was refused for a bucket that may
// have gone to another device (went).
func (s *Service) watch(ctx context.Context, g *Gateway) {
	t := time.NewTicker(s.swt.Every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.kick:
		}
		s.look(ctx, g)
	}
}

// errMoving is what a program is told for a bucket this device is
// attached to, when the device that kept it answers for it no longer and
// this device has not looked yet for the one that does.
var errMoving = &apiError{503, "SlowDown", "the device this one is attached to keeps the bucket no longer, and this device is looking for the one that does; ask again"}

// followed is the Keeper of a bucket this device is attached to. Every
// answer is the keeping device's own but one: a device that keeps a
// bucket no longer answers as for a bucket that is not there or not
// shared, which a program takes as a refusal for good, and it is none
// while the bucket is another device's that this one has not found yet
// (went).
type followed struct {
	Keeper
	s      *Service
	bucket string
}

func (f followed) Change(ctx context.Context, bucket string, recs []record) *apiError {
	ctx, done := f.s.during(ctx, f.bucket)
	defer done()
	return f.s.went(f.bucket, f.Keeper.Change(ctx, bucket, recs))
}

func (f followed) Entry(ctx context.Context, bucket, key string) (*snapshot.Entry, string, *apiError) {
	ctx, done := f.s.during(ctx, f.bucket)
	defer done()
	e, in, ae := f.Keeper.Entry(ctx, bucket, key)
	return e, in, f.s.went(f.bucket, ae)
}

func (f followed) List(ctx context.Context, bucket, prefix, after string, slash bool, max int) ([]listed, bool, *apiError) {
	ctx, done := f.s.during(ctx, f.bucket)
	defer done()
	items, more, ae := f.Keeper.List(ctx, bucket, prefix, after, slash, max)
	return items, more, f.s.went(f.bucket, ae)
}

func (f followed) Upload(ctx context.Context, bucket, key, id string, with int) (*multipart, *apiError) {
	ctx, done := f.s.during(ctx, f.bucket)
	defer done()
	u, ae := f.Keeper.Upload(ctx, bucket, key, id, with)
	return u, f.s.went(f.bucket, ae)
}

func (f followed) Uploads(ctx context.Context, bucket string) ([]*multipart, *apiError) {
	ctx, done := f.s.during(ctx, f.bucket)
	defer done()
	ups, ae := f.Keeper.Uploads(ctx, bucket)
	return ups, f.s.went(f.bucket, ae)
}

// during is the time a program waits for the device a bucket is attached
// to: what it answers is ended when the bucket is attached to another
// device meanwhile, or taken by this one (moved), and the program is
// told to ask again, which it then asks of the device that has it. A device that is gone would keep it waiting
// for as long as a question may take. A change that was being made when
// the wait ended may have been made, as with every 503 for a change.
func (s *Service) during(ctx context.Context, bucket string) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	s.fmu.Lock()
	s.waitSeq++
	id := s.waitSeq
	if s.waiting == nil {
		s.waiting = map[string]map[uint64]context.CancelFunc{}
	}
	if s.waiting[bucket] == nil {
		s.waiting[bucket] = map[uint64]context.CancelFunc{}
	}
	s.waiting[bucket][id] = cancel
	s.fmu.Unlock()
	return ctx, func() {
		s.fmu.Lock()
		delete(s.waiting[bucket], id)
		if len(s.waiting[bucket]) == 0 {
			delete(s.waiting, bucket)
		}
		s.fmu.Unlock()
		cancel()
	}
}

// moved ends what programs wait for from the device a bucket was
// attached to: it is attached to another, or it is this device's now.
func (s *Service) moved(bucket string) {
	s.fmu.Lock()
	for _, cancel := range s.waiting[bucket] {
		cancel()
	}
	s.fmu.Unlock()
}

// went is asked with what the device a bucket is attached to answered a
// program's request. Where that device says the bucket is not there, or
// not shared with this one, and the bucket is one that can go to another
// device, the program is told to ask again and this device looks at
// once: the device that kept the bucket answers so once it has let go of
// it. When a look has found the bucket with no other device, the answer
// is passed on as it is, until the next look is due: a bucket that was
// deleted, or shared no longer, is one.
func (s *Service) went(bucket string, ae *apiError) *apiError {
	if ae == nil || !(ae.Code == errNoSuchBucket.Code || (ae.Code == errNotShared.Code && ae.Message == errNotShared.Message)) {
		return ae
	}
	if !s.canGo(bucket) {
		return ae
	}
	now := s.cfg.Now()
	s.fmu.Lock()
	looked := now.Before(s.followOf(bucket).wait)
	due := !looked && now.Sub(s.kicked) >= time.Second
	if due {
		s.kicked = now
	}
	s.fmu.Unlock()
	if looked {
		return ae
	}
	if due {
		select {
		case s.kick <- struct{}{}:
		default:
		}
	}
	return errMoving
}

// canGo says whether a bucket this device is attached to can be another
// device's than the one it is attached to: on a seat, when its issuer
// named a device that stands by; on a device of the member, when this
// device stands by for it or has seen it kept at a number. A bucket
// named at start with its device is asked of that device and no other.
func (s *Service) canGo(bucket string) bool {
	if s.seat() {
		return len(s.mayKeepers()) >= 2
	}
	if au := s.auto[bucket]; au != nil && !au.from.IsZero() {
		return false
	}
	if g := s.live.Load(); g != nil {
		if _, ok := g.standsFor()[bucket]; ok {
			return true
		}
	}
	s.fmu.Lock()
	defer s.fmu.Unlock()
	return s.followOf(bucket).high > 0
}

// away is the devices that gave no answer in one look, each with the
// moment it was asked. A device that is gone is waited for as long as a
// question may take, and a look asks about one bucket after the other:
// so a device is asked once in a look, and what it did not answer stands
// for its other buckets. Without it every bucket of a lost device made
// each look of the others that much longer, and a device that kept ten
// was taken from in minutes.
type away map[identity.Key]time.Time

// look is one round of it.
func (s *Service) look(ctx context.Context, g *Gateway) {
	gone := away{}
	var stands map[string]int
	if !s.seat() {
		g.tick(ctx)
		s.settle(ctx, g)
		stands = g.standsFor()
		for _, bucket := range sortedNames(stands) {
			// A wait under a second is the device's own, not the root's.
			after := time.Duration(stands[bucket]) * time.Second
			if after == 0 {
				after = s.swt.After
			}
			s.standRound(ctx, g, bucket, after, gone)
		}
	}
	s.followIn(ctx, g, stands, gone)
}

// whoKeeps asks a device whether it keeps the bucket.
func (s *Service) whoKeeps(ctx context.Context, k *Asker, bucket string) (keeps bool, n int, ae *apiError) {
	return s.whoKeepsWithin(ctx, k, bucket, s.swt.Ask)
}

// whoKeepsWithin is whoKeeps with the time the question may take.
func (s *Service) whoKeepsWithin(ctx context.Context, k *Asker, bucket string, within time.Duration) (keeps bool, n int, ae *apiError) {
	actx, cancel := context.WithTimeout(ctx, within)
	defer cancel()
	return k.Who(actx, bucket)
}

// moment is how far short of its time a device may be at a look and
// still be at it: a look comes round as the time is up, a moment before
// it or after by what the looks before it took.
func (t SwitchTimes) moment(need time.Duration) time.Duration {
	return min(t.Every/10, need/20)
}

// whoKeepsIn is whoKeeps in a look: a device that gave no answer in it
// is not asked again. It says when the question was asked, which for
// such a device is when the one it did not answer was.
func (s *Service) whoKeepsIn(ctx context.Context, gone away, dev identity.Key, k *Asker, bucket string, within time.Duration) (keeps bool, n int, ae *apiError, at time.Time) {
	if at, ok := gone[dev]; ok {
		return false, 0, errAway, at
	}
	at = s.cfg.Now()
	keeps, n, ae = s.whoKeepsWithin(ctx, k, bucket, within)
	if ae == errAway && ctx.Err() == nil {
		gone[dev] = at
	}
	return keeps, n, ae, at
}

// standRound is one look of a device that stands by for a bucket: the
// device that keeps it is asked, and when it has given no answer for
// long enough, and the roots can be read surely, this device takes the
// bucket. Where the roots say another device took it, this one
// attaches to that.
func (s *Service) standRound(ctx context.Context, g *Gateway, bucket string, after time.Duration, gone away) {
	a := s.attachments()[bucket]
	if a == nil || g.bucket(bucket) != nil {
		// Its own now, or not attached: nothing to stand by for.
		return
	}
	// A device whose time is up as this look begins has left every
	// question since unanswered. It is asked once more, in case it is
	// back this moment, and not waited for as long as a question may
	// take: the bucket would be taken that much after its time.
	within := s.swt.Ask
	s.fmu.Lock()
	if since := s.followOf(bucket).silent; !since.IsZero() && s.cfg.Now().Sub(since)+s.swt.moment(after) >= after {
		within = s.swt.Ask / 5
	}
	s.fmu.Unlock()
	keeps, n, ae, at := s.whoKeepsIn(ctx, gone, a.device, a.asker, bucket, within)
	if ctx.Err() != nil {
		return
	}
	now := s.cfg.Now()
	// It answers, and not for the bucket: deleted, shared with this
	// device no longer, or another device's by now. There is nothing to
	// take from it.
	answers := ae != nil && ae != errAway && ae.Status < 500
	s.fmu.Lock()
	f := s.followOf(bucket)
	f.asked = now
	if (ae == nil && keeps) || (ae != nil && ae.Code == errNewer.Code) {
		f.silent, f.high = time.Time{}, max(f.high, n)
		f.unheard, f.told = false, false
		s.fmu.Unlock()
		return
	}
	if answers {
		f.silent = time.Time{}
	} else if f.silent.IsZero() {
		// It has given no answer since the question it did not answer
		// was asked, not since this device stopped waiting for one: a
		// look that comes round as the time is up would find it a
		// moment short, and take the bucket a look later.
		f.silent = at
	}
	silent, wait, unheard := now.Sub(f.silent), f.wait, f.unheard
	s.fmu.Unlock()
	if now.Before(wait) {
		return
	}
	see, err := g.see(ctx)
	if err != nil {
		// Too few storage servers reached: this device may be the one
		// that is cut off.
		return
	}
	// By the device the bucket is attached to, and the devices its root
	// names: what any other root says of the bucket counts for nothing.
	self := s.cfg.Device
	of := see.circle(bucket, a.device)
	to, kn, given, ok := see.keeper(bucket, self, of)
	if ok && !given && to != a.device {
		if err := s.attachTo(bucket, to); err == nil {
			s.log.Info("the bucket this device stands by for is kept by another device now: the attachment moved", "from", a.device.Short(), "peer", to.Short(), "number", kn)
			s.fmu.Lock()
			f.silent, f.high = time.Time{}, max(f.high, kn)
			s.fmu.Unlock()
		}
		return
	}
	if answers {
		// The roots are not read for it again for a while.
		s.fmu.Lock()
		f.wait = now.Add(30 * s.swt.Every)
		s.fmu.Unlock()
		return
	}
	if ok && !see.names(bucket, to, self) {
		// The root of the device that keeps the bucket does not say
		// that it is shared with this device: it is not this device's
		// to take, and no claim is written (ErrNotNamed). The roots are
		// read again after a few looks: the device that keeps the
		// bucket may be back, and share it with this one.
		s.fmu.Lock()
		told := f.told
		f.told = true
		f.wait = now.Add(3 * s.swt.Every)
		s.fmu.Unlock()
		if !told {
			s.log.Warn("the device that keeps a bucket this device stands by for gives no answer, and its root does not say that the bucket is shared with this device: this device does not take it. Share the bucket with this device on the one that keeps it, or take it over with redundanet s3 copy", "peer", to.Short())
		}
		return
	}
	need := after
	if top, _ := see.most(bucket, self, of); ok && top > kn {
		// Another device claims it: that one is given its time. A claim
		// whose device went away with it is passed by a later number.
		need += s.swt.Each
	}
	for _, d := range see.standers(bucket, of) {
		if d == self {
			break
		}
		need += s.swt.Each
	}
	// The device is not held to the next look for a moment.
	if silent+s.swt.moment(need) < need {
		return
	}
	if unheard {
		// The bucket was taken from this device, and the device that
		// took it has not answered this one since (stand).
		s.fmu.Lock()
		told := f.told
		f.told = true
		s.fmu.Unlock()
		if !told {
			s.log.Warn("the device that took a bucket from this device gives no answer, and has given none since it took it: this device stands by, and takes the bucket by itself only once that device has answered it. redundanet s3 take on this device takes it now", "peer", a.device.Short())
		}
		return
	}
	s.log.Info("the device that keeps a bucket this device stands by for gave no answer: this device takes the bucket", "peer", a.device.Short(), "silent_s", int(silent/time.Second))
	if _, err := s.Take(ctx, bucket); err != nil {
		if ctx.Err() == nil {
			s.log.Info("the bucket was not taken", "err", err)
		}
		// It tries again after a wait of its own, as another device may.
		s.fmu.Lock()
		f.silent = now.Add(-need + s.swt.Each/2 + time.Duration(s.cfg.Device[0])*s.swt.Each/512)
		s.fmu.Unlock()
	}
}

// follow moves the attachment of a bucket to the device that keeps it
// now. While the device a bucket is attached to answers this device's
// programs it is asked once in a while whether it still keeps the
// bucket, and when it gives no answer for a while, or answers that it
// does not, the device that does is looked for: in the roots of the
// member's devices,
// or, on a seat, which reads no root, among the device that made the
// seat and the ones its issuer says stand by for it. A seat never goes
// back to a device that keeps the bucket at a lower number than it has
// seen.
func (s *Service) follow(ctx context.Context, g *Gateway, stands map[string]int) {
	s.followIn(ctx, g, stands, away{})
}

// followIn is follow in a look.
func (s *Service) followIn(ctx context.Context, g *Gateway, stands map[string]int, gone away) {
	seat := s.seat()
	if seat && len(s.mayKeepers()) < 2 {
		return
	}
	now := s.cfg.Now()
	atts := s.attachments()
	names := make([]string, 0, len(atts))
	for name := range atts {
		names = append(names, name)
	}
	sort.Strings(names)
	var see *seen
	for _, name := range names {
		a := atts[name]
		if _, ok := stands[name]; ok || g.bucket(name) != nil {
			continue
		}
		if au := s.auto[name]; au != nil && !seat && !au.from.IsZero() {
			// Named at start with its device (--s3-attach BUCKET=DEVICE):
			// that device is asked and no other.
			continue
		}
		st := a.asker.State()
		s.fmu.Lock()
		f := s.followOf(name)
		// A device that answers this device's programs is asked once in
		// a while; one that gave no answer is asked at every look that
		// is due.
		quiet := f.silent.IsZero() && !st.Failed.After(st.Answered) && now.Sub(f.asked) < 6*s.swt.Every
		wait := f.wait
		// A device that left a program's request unanswered, or whose
		// time is up, is asked once more, in case it is back this
		// moment, and not waited for as long as a question may take.
		within := s.swt.Ask
		if st.Failed.After(st.Answered) || (!f.silent.IsZero() && now.Sub(f.silent)+s.swt.moment(s.swt.Silent) >= s.swt.Silent) {
			within = s.swt.Ask / 5
		}
		s.fmu.Unlock()
		if quiet || now.Before(wait) {
			continue
		}
		keeps, n, ae, _ := s.whoKeepsIn(ctx, gone, a.device, a.asker, name, within)
		if ctx.Err() != nil {
			return
		}
		// A program's request may have gone unanswered while the device
		// was asked.
		st = a.asker.State()
		// It answers, and not for the bucket: deleted, or shared with
		// this device no longer.
		answers := ae != nil && ae != errAway && ae.Status < 500
		s.fmu.Lock()
		f.asked = now
		if (ae == nil && keeps) || (ae != nil && ae.Code == errNewer.Code) {
			// It keeps the bucket, or runs a version that knows no
			// number: the bucket is where it was.
			f.silent, f.high = time.Time{}, max(f.high, n)
			s.fmu.Unlock()
			continue
		}
		if f.silent.IsZero() {
			f.silent = now
		}
		if st.Failed.After(st.Answered) && now.Sub(f.silent) < s.swt.Silent {
			// It left a program of this device without an answer, for
			// as long as a connection is held to: it has been waited
			// for once, and is not a second time.
			f.silent = now.Add(-s.swt.Silent)
		}
		since, high := f.silent, f.high
		s.fmu.Unlock()
		// A device that gives no answer is waited for, since it may be
		// back the next moment. One that answers, and says that it does
		// not keep the bucket, is not: the bucket is another device's.
		if told := ae == nil || answers; !told && now.Sub(since) < s.swt.Silent {
			continue
		}
		var to identity.Key
		// Whether another device can have the bucket at all: one of a
		// seat's devices that stand by, or, by the roots, any device
		// once the bucket has a number.
		top, switches := 0, seat
		if seat {
			to, top = s.keptByIn(ctx, gone, name, high)
			if ctx.Err() != nil {
				return
			}
		} else {
			if see == nil {
				var err error
				if see, err = g.see(ctx); err != nil {
					return
				}
			}
			// By the device the bucket is attached to and the devices
			// its root names, and from there by each device the bucket
			// went to: a root of another device moves no attachment.
			of := see.circle(name, a.device)
			if k, kn, given, ok := see.keeper(name, s.cfg.Device, of); ok && !given {
				to, top = k, kn
			}
			_, switches = see.most(name, s.cfg.Device, of)
		}
		if to.IsZero() || to == a.device {
			// Nobody else keeps it that this device can tell: it stays
			// attached where it was. A device that gives no answer may
			// be one whose bucket is being taken this moment, so where
			// another device can have the bucket this one looks again
			// at its next look at first, and at every other for a
			// while. One that answers, and not for the bucket, and one
			// that has been away for long are looked past once in a
			// while.
			again := 30 * s.swt.Every
			if !answers && switches {
				switch away := now.Sub(since); {
				case away < 9*s.swt.Every:
					again = s.swt.Every
				case away < 60*s.swt.Every:
					again = 2 * s.swt.Every
				}
			}
			s.fmu.Lock()
			// The look that is due comes round a moment before or after.
			f.wait = now.Add(again - s.swt.moment(again))
			s.fmu.Unlock()
			continue
		}
		if err := s.attachTo(name, to); err != nil {
			s.log.Warn("the device that keeps a bucket changed, and that could not be written down", "err", err)
			continue
		}
		s.fmu.Lock()
		f.silent, f.high = time.Time{}, max(f.high, top)
		s.fmu.Unlock()
		s.log.Info("a bucket this device is attached to is kept by another device now: the attachment moved", "from", a.device.Short(), "peer", to.Short(), "number", top)
	}
}

// keptBy asks every device a seat's buckets may be kept by whether it
// keeps the bucket, at once, and answers the one that keeps it at the
// highest number, not below least: the zero key when none answers that
// it does. A device that keeps it without a number keeps it at 0.
func (s *Service) keptBy(ctx context.Context, bucket string, least int) (identity.Key, int) {
	return s.keptByIn(ctx, away{}, bucket, least)
}

// keptByIn is keptBy in a look: a device that gave no answer in it is
// not asked again, and one that gives none here is not asked for the
// next bucket.
func (s *Service) keptByIn(ctx context.Context, gone away, bucket string, least int) (identity.Key, int) {
	cands := s.mayKeepers()
	type said struct {
		keeps bool
		n     int
		away  bool
	}
	heard := make([]said, len(cands))
	var wg sync.WaitGroup
	at := s.cfg.Now()
	for i, k := range cands {
		if _, ok := gone[k]; ok {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			keeps, n, ae := s.whoKeeps(ctx, s.asker(k), bucket)
			heard[i] = said{ae == nil && keeps, n, ae == errAway}
		}()
	}
	wg.Wait()
	if ctx.Err() == nil {
		for i, k := range cands {
			if heard[i].away {
				gone[k] = at
			}
		}
	}
	best, top := identity.Key{}, -1
	for i, k := range cands {
		if heard[i].keeps && heard[i].n >= least && heard[i].n > top {
			best, top = k, heard[i].n
		}
	}
	return best, max(top, 0)
}

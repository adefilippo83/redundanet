package s3

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync/atomic"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
	"github.com/adefilippo83/redundanet/agent/internal/tail"
)

// What a device keeps of the buckets it shares with its member's other
// devices and of those it is attached to (RFC 0004): `redundanet s3
// share`, `unshare`, `attach` and `detach`. It is a file of the data
// directory and not on the network. A device that lost its data
// directory shares again, and attaches again.

// sharing is that file. It is beside the settings and not in them: an
// agent from before it that saved the settings would drop what it does
// not know.
type sharing struct {
	// Shared is the buckets of this device that other devices of the
	// member may ask about, by name.
	Shared map[string]*sharedWith `json:"shared,omitempty"`
	// Attached is the buckets other devices keep that this device's
	// interface answers too, by name.
	Attached map[string]*attachedTo `json:"attached,omitempty"`
}

// sharedWith says which devices a bucket is shared with: every device of
// the member, or the ones named by their keys.
type sharedWith struct {
	All     bool     `json:"all,omitempty"`
	Devices []string `json:"devices,omitempty"`
}

func (w *sharedWith) with(device identity.Key) bool {
	if w == nil {
		return false
	}
	if w.All {
		return true
	}
	for _, d := range w.Devices {
		if d == device.String() {
			return true
		}
	}
	return false
}

type attachedTo struct {
	Device string    `json:"device"`
	Since  time.Time `json:"since"`
}

// SharingFile is where the lists are kept, for the owner alone.
func SharingFile(dir string) string { return filepath.Join(dir, "s3-shared.json") }

// loadSharing reads the lists strictly: a word in the file that this
// version does not know may say with whom a bucket is shared, or how.
func loadSharing(dir string) (sharing, error) {
	b, err := os.ReadFile(SharingFile(dir))
	if errors.Is(err, os.ErrNotExist) {
		return sharing{}, nil
	}
	if err != nil {
		return sharing{}, err
	}
	var sh sharing
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&sh); err != nil {
		return sharing{}, fmt.Errorf("%s does not read (%w)", SharingFile(dir), err)
	}
	for name, w := range sh.Shared {
		if w == nil || !bucketName.MatchString(name) || len(keysOf(w.Devices)) != len(w.Devices) {
			return sharing{}, fmt.Errorf("%s does not read (a bucket it shares)", SharingFile(dir))
		}
	}
	for name, a := range sh.Attached {
		if a == nil || !bucketName.MatchString(name) || len(keysOf([]string{a.Device})) != 1 {
			return sharing{}, fmt.Errorf("%s does not read (a bucket it is attached to)", SharingFile(dir))
		}
	}
	return sh, nil
}

func (sh sharing) save(dir string) error {
	b, err := json.MarshalIndent(sh, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp := SharingFile(dir) + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, SharingFile(dir))
}

func (sh sharing) clone() sharing {
	out := sharing{Shared: map[string]*sharedWith{}, Attached: map[string]*attachedTo{}}
	for k, v := range sh.Shared {
		c := *v
		c.Devices = append([]string(nil), v.Devices...)
		out.Shared[k] = &c
	}
	for k, v := range sh.Attached {
		c := *v
		out.Attached[k] = &c
	}
	return out
}

// attachment is a bucket this device is attached to, with the asking
// side of it.
type attachment struct {
	device identity.Key
	since  time.Time
	asker  *Asker
	// probing says a status is asking the keeping device whether it
	// answers.
	probing atomic.Bool
}

// asking is a question that is being answered. An unshare ends it.
type asking struct {
	bucket string
	device identity.Key
	// who is the key the asking device is counted and ended by: its
	// own, or for a seat that ends its issuer's (namedBy). seat says the
	// device is a seat.
	who    identity.Key
	seat   bool
	cancel context.CancelFunc
	// ended is set, under smu, when the asking device is a seat that
	// was ended while its question was being answered: it is given
	// nothing that was read for it.
	ended bool
}

// asked counts what one device asked about one bucket since the agent
// started.
type asked struct {
	Questions int64
	Changes   int64
}

// setSharing puts the lists in place: the file, and what the gateway and
// the answers read without a lock. The caller holds s.smu.
func (s *Service) setSharing(sh sharing) error {
	if s.shrErr != "" {
		return errors.New(s.shrErr)
	}
	if err := sh.save(s.cfg.DataDir); err != nil {
		return err
	}
	s.place(sh)
	return nil
}

// place is setSharing without the file. The caller holds s.smu, or is
// NewService.
func (s *Service) place(sh sharing) {
	s.shr = sh
	att := map[string]*attachment{}
	for name, a := range sh.Attached {
		k, err := identity.ParseKey(a.Device)
		if err != nil {
			continue
		}
		if old := s.attachments()[name]; old != nil && old.device == k {
			att[name] = old // the same device still: what is known of its answers stays
			continue
		}
		att[name] = &attachment{device: k, since: a.Since, asker: s.asker(k)}
	}
	s.att.Store(&att)
}

func (s *Service) attachments() map[string]*attachment {
	if m := s.att.Load(); m != nil {
		return *m
	}
	return nil
}

func (s *Service) asker(device identity.Key) *Asker {
	return &Asker{Ask: func(ctx context.Context, ask []byte) ([]byte, error) {
		if s.cfg.Ask == nil {
			return nil, errors.New("this device cannot ask another")
		}
		return s.cfg.Ask(ctx, device, ask)
	}}
}

// removing is Config.Removing: a bucket of this device is removed only
// once it is shared and lent no longer, in the files too. One made again
// under the name is another bucket, and nothing of the first is its.
// Whoever asks meanwhile whether the device keeps the bucket, to lend a
// seat with it, waits (Keeps): it is answered before the bucket was
// touched or after it is gone.
func (s *Service) removing(bucket string, remove func()) error {
	s.rm.Lock()
	defer s.rm.Unlock()
	if err := s.forget(bucket); err != nil {
		return err
	}
	remove()
	return nil
}

// forget takes a bucket out of the book of seats and off the list of the
// shared buckets, and ends what is being asked about it. An error is a
// file that could not be written, or a book that does not read and so
// cannot be said to lend the bucket no longer: nothing is forgotten in
// memory that is not forgotten in the file.
func (s *Service) forget(bucket string) error {
	return s.forgetAs(bucket, "a bucket that was shared was deleted, and is shared no longer")
}

// forgetAs is forget with what the log says of it: a bucket that
// another device of the member keeps now was not deleted.
func (s *Service) forgetAs(bucket, said string) error {
	// The seats first, and outside the lock: the book is asked under it.
	seats := 0
	if s.cfg.Seats != nil {
		with, err := s.cfg.Seats.Forget(bucket)
		if err != nil {
			return fmt.Errorf("the seats it may be lent with could not be taken from it (%w)", err)
		}
		seats = len(with)
	}
	s.smu.Lock()
	defer s.smu.Unlock()
	// The bucket is this device's no longer: nothing is counted for it.
	if err := s.uncounted(bucket); err != nil {
		return fmt.Errorf("the devices it was taken back from could not be forgotten (%w)", err)
	}
	if s.shr.Shared[bucket] == nil && seats == 0 {
		return nil
	}
	if s.shr.Shared[bucket] != nil {
		sh := s.shr.clone()
		delete(sh.Shared, bucket)
		if err := s.setSharing(sh); err != nil {
			return fmt.Errorf("it could not be taken off the list of the shared buckets (%w)", err)
		}
	}
	for _, a := range s.asking {
		if a.bucket == bucket {
			a.cancel()
		}
	}
	delete(s.counts, bucket)
	s.log.Info(said, "seats", seats)
	return nil
}

// ErrNotOffered is what ServiceConfig.Ask answers for a device whose
// version is from before a device could keep a bucket for others.
var ErrNotOffered = errors.New("that device runs a version that keeps no bucket for your other devices; it updates itself, or redundanet update check on it asks now")

// ErrRefuses is in what ServiceConfig.Ask answers for a device that
// refuses every question of this one, with that device's own words after
// it: it was started with --no-remote, or is another member's. That is no
// absence that ends by itself, and such a device is not attached to.
var ErrRefuses = errors.New("that device does not answer this one")

// keeperOf is Config.Attached: the Keeper of a bucket this device is
// attached to.
func (s *Service) keeperOf(bucket string) Keeper {
	if a := s.attachments()[bucket]; a != nil {
		return followed{Keeper: a.asker, s: s, bucket: bucket}
	}
	return nil
}

// attachedList is Config.AttachedList.
func (s *Service) attachedList() []AttachedBucket {
	var out []AttachedBucket
	for name, a := range s.attachments() {
		out = append(out, AttachedBucket{Name: name, Since: a.since})
	}
	return out
}

// Kept answers a question another device of the member asks about a
// bucket this device keeps. The connection has verified that the device
// is the member's. It is answered when the bucket is one of this device's
// own and is shared with the asking device, and only for what an attached
// device may ask: the changes of an object and of an upload in parts, an
// entry, a listing, the uploads. The answer carries an S3 error when
// there is one. What is logged names the device, and no bucket and no
// key.
//
// A seat (RFC 0005) is answered for the buckets it was lent with and for
// no other: a bucket shared with every device of the member is not shared
// with a seat, nor is one shared with the seat's device by its key. Any
// other bucket is answered as one that is not there, and so is every
// bucket once the seat was ended. A seat that was lent to read only is
// answered what reads, and no change: nothing of the change is looked
// at, and nothing is made.
func (s *Service) Kept(ctx context.Context, peer identity.Peer, raw []byte) ([]byte, error) {
	start := time.Now()
	device := peer.Device
	q, ae := readQuestion(raw)
	var h *heard
	op := "?"
	if ae != nil {
		h = refusal(ae)
	} else {
		op = q.Op
		h = s.answer(ctx, peer, q)
	}
	s.log.Debug("question of another device of the member", "peer", device.Short(), "op", op, "status", h.Status, "code", h.Code, "ms", time.Since(start).Milliseconds())
	return identity.Marshal(h)
}

func (s *Service) answer(ctx context.Context, peer identity.Peer, q *question) *heard {
	device := peer.Device
	s.smu.Lock()
	// The two ways a bucket is another device's to ask about, and they do
	// not meet: a seat's is the book of seats, any other device's the
	// list of the shared buckets.
	shared, readOnly := s.shr.Shared[q.Bucket].with(device), false
	who := device
	if peer.Seat() {
		shared, readOnly = s.lent(peer.Certificate, q.Bucket)
		who = namedBy(peer.Certificate)
	}
	// A storage node that holds no key (RFC 0006) is a device of the
	// member to the mesh and no device for a bucket: one shared with
	// every device of the member is not shared with it, and nothing is
	// lent to it. Remote.serve refuses it before this is asked.
	if peer.Keyless() {
		shared = false
	}
	if !shared {
		s.smu.Unlock()
		return refusal(errNotShared)
	}
	if readOnly && !reads(q.Op) {
		s.smu.Unlock()
		return refusal(errReadsOnly)
	}
	if q.Op == askNumber {
		// A device that stands by takes the bucket with the member's
		// key: no seat does. And the bucket is given a number only
		// where this device could be put back to an agent that knows
		// what a number is.
		var no *apiError
		if peer.Seat() {
			no = errNoStandby
		} else if s.cfg.GuardSwitch != nil {
			if err := s.cfg.GuardSwitch(); err != nil {
				no = &apiError{409, "InvalidRequest", "the device that keeps the bucket gives it no number: " + err.Error()}
			}
		}
		if no != nil {
			s.smu.Unlock()
			return refusal(no)
		}
	}
	g := s.live.Load()
	if g == nil {
		s.smu.Unlock()
		return refusal(errKeeperOff)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s.askSeq++
	id := s.askSeq
	if s.asking == nil {
		s.asking = map[uint64]*asking{}
	}
	a := &asking{bucket: q.Bucket, device: device, who: who, seat: peer.Seat(), cancel: cancel}
	s.asking[id] = a
	s.smu.Unlock()

	h := g.kept(ctx, q)
	if s.afterKept != nil {
		s.afterKept()
	}

	s.smu.Lock()
	delete(s.asking, id)
	if a.ended && q.Op != askChange {
		// The seat was ended while this was read for it: it is given
		// none of it, and is told what it is told of every bucket from
		// now on. A change is another matter, and its answer stands:
		// one that waited was not made and one that was being made is
		// not confirmed, which is 503 either way (commitAll), and one
		// that was made and confirmed was.
		s.smu.Unlock()
		return refusal(errNotShared)
	}
	if s.counts == nil {
		s.counts = map[string]map[identity.Key]*asked{}
	}
	if s.counts[q.Bucket] == nil {
		s.counts[q.Bucket] = map[identity.Key]*asked{}
	}
	c := s.counts[q.Bucket][who]
	if c == nil {
		c = &asked{}
		s.counts[q.Bucket][who] = c
	}
	c.Questions++
	if q.Op == askChange && h.Status == 0 {
		c.Changes += int64(len(q.Recs))
	}
	s.smu.Unlock()
	return h
}

// endQuestions ends every question that is being answered.
func (s *Service) endQuestions() {
	s.smu.Lock()
	defer s.smu.Unlock()
	for _, a := range s.asking {
		a.cancel()
	}
}

// own is the gateway with its buckets read, for a command that names a
// bucket of this device or must know that a name is none.
func (s *Service) own(ctx context.Context) (*Gateway, error) {
	g := s.live.Load()
	if g == nil {
		return nil, ErrOff
	}
	if err := g.ready(ctx); err != nil {
		return nil, fmt.Errorf("the buckets could not be read: %w", err)
	}
	return g, nil
}

const badName = "a bucket's name is 3 to 63 lower-case letters, digits, dots and hyphens"

// Share lets other devices of the member attach to a bucket this device
// keeps: every device of the member, or with devices only the ones
// named, beside those named before. It answers who the bucket is shared
// with from now on: nil for every device.
func (s *Service) Share(ctx context.Context, bucket string, devices []identity.Key) ([]identity.Key, error) {
	with, err := s.share(ctx, bucket, devices)
	if err == nil && !s.settleSoon(bucket) {
		s.tell(bucket)
	}
	return with, err
}

func (s *Service) share(ctx context.Context, bucket string, devices []identity.Key) ([]identity.Key, error) {
	if s.seat() {
		return nil, ErrSeatKeeps
	}
	if !bucketName.MatchString(bucket) {
		return nil, errors.New(badName)
	}
	if s.cfg.NoRemote {
		return nil, errors.New("this device was started with --no-remote: it answers none of your other devices, and so keeps no bucket for them")
	}
	g, err := s.own(ctx)
	if err != nil {
		return nil, err
	}
	if g.bucket(bucket) == nil {
		if s.keeperOf(bucket) != nil {
			return nil, errors.New("another device keeps that bucket, and this one is attached to it: it is shared on the device that keeps it")
		}
		return nil, errors.New("this device has no bucket of that name: redundanet s3 status lists its buckets")
	}
	for _, d := range devices {
		if d == s.cfg.Device {
			return nil, errors.New("that is this device, which keeps the bucket")
		}
	}
	// One at a time: a bucket that has a number is shared in two steps
	// (arrive).
	s.shmu.Lock()
	defer s.shmu.Unlock()
	// A bucket that has a number says in every root whom it is shared
	// with, for the device that takes it: that has its room (fits).
	// And a device it is shared with from now on waits first.
	narrowed, arrived := false, false
	if k := g.keepingOf(bucket); k != nil {
		if k.given {
			return nil, errors.New("another device of yours claims the bucket, and this device gave it up: it is shared on the device that keeps it, or here once the bucket is this device's again")
		}
		s.smu.Lock()
		w := s.shr.Shared[bucket]
		var more []record
		var coming unsharedFrom
		switch {
		case len(devices) > 0 && w != nil && w.All:
			// From every device to the ones named: it is shared with
			// them already, and by name from now on. The others wait
			// (below), in the record that named every device.
			narrowed = true
			for _, d := range devices {
				more = append(more, record{Op: opLent, Bucket: bucket, Key: d.String()})
			}
		case len(devices) > 0:
			for _, d := range devices {
				if !w.with(d) {
					more = append(more, record{Op: opLent, Bucket: bucket, Key: d.String(), Flags: flagWaits})
					coming.Devices = append(coming.Devices, d.String())
				}
			}
		case w == nil || !w.All:
			// With every device: one record, in the place of those of
			// the devices it was shared with by name.
			more = []record{{Op: opLent, Bucket: bucket, Flags: flagEvery | flagWaits}}
			coming.All = true
		}
		s.smu.Unlock()
		switch {
		case narrowed:
			// The record that named every device says from now on that
			// they wait.
			if !g.fitsWaiting(bucket, func(string) bool { return false }, false, more...) {
				return nil, errNoRoom
			}
		case len(more) > 0 && !g.fits(more...):
			return nil, errNoRoom
		}
		if coming.All || len(coming.Devices) > 0 {
			if err := s.arrive(ctx, g, bucket, &coming); err != nil {
				return nil, err
			}
			arrived = true
		}
	}
	with, err := s.shareWith(g, bucket, devices, narrowed)
	if err != nil && arrived {
		// The root says no longer that the devices wait.
		g.touch()
	}
	return with, err
}

// shareWith writes whom a bucket is shared with from now on. For a
// bucket that has a number the devices waited first (arrive).
func (s *Service) shareWith(g *Gateway, bucket string, devices []identity.Key, narrowed bool) ([]identity.Key, error) {
	// Not while a bucket is being removed (removing), and no bucket
	// that was removed since it was asked: its sharing was forgotten
	// with it.
	s.rm.RLock()
	defer s.rm.RUnlock()
	gone := g.bucket(bucket) == nil
	s.smu.Lock()
	defer s.smu.Unlock()
	delete(s.arr, bucket)
	if gone {
		return nil, errors.New("this device has no bucket of that name: redundanet s3 status lists its buckets")
	}
	sh := s.shr.clone()
	w := sh.Shared[bucket]
	if w == nil {
		w = &sharedWith{}
		sh.Shared[bucket] = w
	}
	if narrowed && w.All {
		// It is taken back from all the others, which wait until it is
		// read that none claims the bucket (counted.go).
		if s.unsErr != "" {
			return nil, errors.New(s.unsErr)
		}
		if err := s.stillCounted(bucket, w, nil); err != nil {
			return nil, fmt.Errorf("the devices the bucket is taken back from could not be written down as counted still (%w)", err)
		}
	}
	if len(devices) == 0 {
		w.All, w.Devices = true, nil
	} else {
		w.All = false
		for _, d := range devices {
			if !w.with(d) {
				w.Devices = append(w.Devices, d.String())
			}
		}
		sort.Strings(w.Devices)
	}
	if err := s.setSharing(sh); err != nil {
		return nil, err
	}
	s.log.Info("a bucket is shared with other devices of the member", "every_device", w.All, "devices", len(w.Devices))
	return keysOf(w.Devices), nil
}

func keysOf(devices []string) []identity.Key {
	var out []identity.Key
	for _, d := range devices {
		if k, err := identity.ParseKey(d); err == nil {
			out = append(out, k)
		}
	}
	return out
}

// Unshare takes a bucket back from the member's other devices: from all
// of them, or with devices from the ones named. A question that is being
// answered for a device it is taken from ends, and the next is refused.
// It answers who the bucket is still shared with.
func (s *Service) Unshare(bucket string, devices []identity.Key) ([]identity.Key, error) {
	with, err := s.unshare(bucket, devices)
	if err == nil && !s.settleSoon(bucket) {
		s.tell(bucket)
	}
	return with, err
}

func (s *Service) unshare(bucket string, devices []identity.Key) ([]identity.Key, error) {
	if s.seat() {
		return nil, ErrSeatKeeps
	}
	if !bucketName.MatchString(bucket) {
		return nil, errors.New(badName)
	}
	// Only a bucket this device knows to have no number is taken back
	// without more: with the interface off its root says what it said.
	g := s.live.Load()
	numbered := g == nil || !g.isLoaded() || g.keepingOf(bucket) != nil
	if g != nil && g.isLoaded() && g.keepingOf(bucket) != nil {
		// The devices wait from now on, which has its room.
		var going func(string) bool
		if len(devices) > 0 {
			names := map[string]bool{}
			for _, d := range devices {
				names[d.String()] = true
			}
			going = func(key string) bool { return names[key] }
		}
		if !g.fitsWaiting(bucket, going, true) {
			return nil, errNoRoom
		}
	}
	s.smu.Lock()
	defer s.smu.Unlock()
	sh := s.shr.clone()
	w := sh.Shared[bucket]
	if w == nil {
		return nil, errors.New("the bucket is not shared")
	}
	// A bucket that has a number, or may have one, counts the devices
	// it is taken back from until it has read that none claims it
	// (counted.go). That is written first: a device is on one of the
	// two lists at every moment.
	if numbered {
		if len(devices) > 0 && w.All {
			return nil, errors.New("the bucket is shared with every device of yours: unshare it, then share it with the devices that stay, each with --device")
		}
		for _, d := range devices {
			if !w.with(d) {
				return nil, fmt.Errorf("the bucket is not shared with %s", d.Short())
			}
		}
		if s.unsErr != "" {
			return nil, errors.New(s.unsErr)
		}
		if err := s.stillCounted(bucket, w, devices); err != nil {
			return nil, fmt.Errorf("the devices the bucket is taken back from could not be written down as counted still (%w)", err)
		}
	}
	gone := map[identity.Key]bool{}
	switch {
	case len(devices) == 0:
		delete(sh.Shared, bucket)
		w = nil
	case w.All:
		return nil, errors.New("the bucket is shared with every device of yours: unshare it, then share it with the devices that stay, each with --device")
	default:
		for _, d := range devices {
			if !w.with(d) {
				return nil, fmt.Errorf("the bucket is not shared with %s", d.Short())
			}
			gone[d] = true
		}
		var left []string
		for _, d := range w.Devices {
			if k, err := identity.ParseKey(d); err == nil && !gone[k] {
				left = append(left, d)
			}
		}
		if w.Devices = left; len(left) == 0 {
			delete(sh.Shared, bucket)
			w = nil
		}
	}
	if err := s.setSharing(sh); err != nil {
		return nil, err
	}
	ended := 0
	for _, a := range s.asking {
		if a.bucket == bucket && (len(devices) == 0 || gone[a.device]) {
			a.cancel()
			ended++
		}
	}
	s.log.Info("a bucket was taken back from other devices of the member", "still_shared", w != nil, "questions_ended", ended)
	if w == nil {
		return nil, nil
	}
	return keysOf(w.Devices), nil
}

// Attachment is what Attach answers: the device that keeps the bucket,
// and what that device said when it was asked just then. Warning is why
// it did not answer, when it did not: the bucket is attached all the
// same, and answers when that device does.
type Attachment struct {
	Bucket  string `json:"bucket"`
	Device  string `json:"device"`
	Warning string `json:"warning,omitempty"`
}

// ErrWhichDevice is what Attach answers when it was not told which
// device keeps the bucket and could not tell by itself: no other device
// of the member has a bucket of that name in its root, or more than one
// has. The error itself is a WhichDevice.
var ErrWhichDevice = errors.New("which device keeps the bucket is not known")

// WhichDevice is that refusal. Its text is in the words of the command,
// which name its flag; the page reads the devices and says it in its own.
type WhichDevice struct {
	// Devices are the member's devices that have a bucket of the name:
	// none, or more than one.
	Devices []identity.Key
	text    string
}

func (e *WhichDevice) Error() string {
	if e.text == "" {
		return ErrWhichDevice.Error()
	}
	return e.text
}

func (e *WhichDevice) Is(target error) bool { return target == ErrWhichDevice }

// probeFor is how long a look at whether the keeping device answers
// waits.
const probeFor = 10 * time.Second

// Attach makes this device's interface answer a bucket that another
// device of the member keeps. Without from, the device that keeps it is
// looked for in the roots of the member's devices. A device that says
// the bucket is not shared with this one, or that it has none of that
// name, is not attached to.
func (s *Service) Attach(ctx context.Context, bucket string, from identity.Key) (*Attachment, error) {
	if !bucketName.MatchString(bucket) {
		return nil, errors.New(badName)
	}
	if s.cfg.Ask == nil {
		return nil, errors.New("this device cannot ask another device of yours")
	}
	if from == s.cfg.Device {
		return nil, errors.New("that is this device: a bucket of its own needs no attaching")
	}
	if s.seat() {
		// A seat's buckets are on the device that made it. No root is
		// read to find another, and none is asked.
		if from.IsZero() {
			from = s.cfg.Keeper
		}
		// Or one its issuer says stands by for that device (RFC 0007).
		if !s.mayKeep(from) {
			return nil, errors.New("this device runs on a seat, and attaches to the device that made the seat, or to one its issuer says stands by for that device, and to no other")
		}
	}
	g, err := s.own(ctx)
	if err != nil {
		return nil, err
	}
	if g.bucket(bucket) != nil {
		return nil, errors.New("this device has a bucket of that name, and a name is one bucket here")
	}
	if a := s.attachments()[bucket]; a != nil && (from.IsZero() || a.device == from) {
		return &Attachment{Bucket: bucket, Device: a.device.String()}, nil
	}
	if from.IsZero() {
		found, err := s.keepers(ctx, bucket)
		if err != nil {
			return nil, err
		}
		switch len(found) {
		case 0:
			return nil, &WhichDevice{text: "no other device of yours has a bucket of that name in its root; --from names the device"}
		case 1:
			from = found[0]
		default:
			names := ""
			for _, k := range found {
				names += " " + k.String()
			}
			return nil, &WhichDevice{Devices: found, text: fmt.Sprintf("%d of your devices have a bucket of that name; --from names the one:%s", len(found), names)}
		}
	}
	out := &Attachment{Bucket: bucket, Device: from.String()}
	probe := s.asker(from)
	pctx, cancel := context.WithTimeout(ctx, probeFor)
	_, _, ae := probe.List(pctx, bucket, "", "", true, 1)
	cancel()
	switch {
	case ae == nil:
	case probe.failedWith(ErrNotOffered):
		return nil, ErrNotOffered
	case probe.failedWith(ErrRefuses):
		return nil, probe.lastError()
	case ae.Status >= 500:
		out.Warning = "the device that keeps the bucket did not answer just now"
		if why := probe.State().Why; why != "" {
			out.Warning += ": " + why
		}
	default:
		return nil, errors.New(ae.Message)
	}
	if err := s.attachTo(bucket, from); err != nil {
		return nil, err
	}
	s.anew(bucket)
	s.log.Info("attached to a bucket another device of the member keeps", "peer", from.Short(), "answered", out.Warning == "")
	return out, nil
}

// anew forgets when this device last looked for a bucket, and for how
// long the device it was attached to gave no answer: both were of that
// device, and a person attached this one to a device, or detached it.
// Kept, a look that found the bucket with no other device would put
// off the next one for the device it is attached to now. The number a
// seat saw the bucket at stays (follow).
func (s *Service) anew(bucket string) {
	s.fmu.Lock()
	if f := s.follows[bucket]; f != nil {
		f.silent, f.wait, f.asked = time.Time{}, time.Time{}, time.Time{}
	}
	s.fmu.Unlock()
}

// Detach makes this device's interface no longer answer a bucket another
// device keeps. Nothing of the bucket changes; a device that stood by
// for it says in its root that it does so no longer.
func (s *Service) Detach(bucket string) error {
	if s.auto[bucket] != nil {
		return errors.New(whyNoDetach)
	}
	if err := s.detach(bucket); err != nil {
		return err
	}
	s.anew(bucket)
	// A device stands by for a bucket it is attached to, and one a
	// bucket was taken from does so without a person having asked:
	// detached, it stands by no longer. With the interface off its root
	// says so until `s3 standby --off`.
	if g := s.live.Load(); g != nil && g.isLoaded() {
		if _, ok := g.standsFor()[bucket]; ok {
			ctx, cancel := context.WithTimeout(s.base, 30*time.Second)
			defer cancel()
			if err := g.standFor(ctx, bucket, false, 0); err != nil {
				s.log.Warn("this device was detached from a bucket it stood by for, and the root that says it stands by no longer did not reach a majority yet; it is written again", "err", err)
			} else {
				s.log.Info("this device was detached from a bucket it stood by for, and stands by for it no longer")
			}
		}
	}
	return nil
}

// detach takes a bucket off the list of the ones this device is
// attached to.
func (s *Service) detach(bucket string) error {
	s.smu.Lock()
	defer s.smu.Unlock()
	if s.shr.Attached[bucket] == nil {
		return errors.New("this device is attached to no bucket of that name")
	}
	sh := s.shr.clone()
	delete(sh.Attached, bucket)
	if err := s.setSharing(sh); err != nil {
		return err
	}
	s.log.Info("detached from a bucket another device of the member keeps")
	return nil
}

// keepers is the member's other devices whose root names a bucket: in
// its index, or among the changes it carries. A device the member
// revoked is none: it answers no device any more.
func (s *Service) keepers(ctx context.Context, bucket string) ([]identity.Key, error) {
	roots, err := s.cfg.Engine.GetRoots(ctx, s.cfg.Member)
	if err != nil {
		return nil, fmt.Errorf("the roots of your devices could not be read: %w", err)
	}
	if err := roots.Trusted(); err != nil {
		return nil, fmt.Errorf("the roots of your devices could not be read: %w", err)
	}
	var out []identity.Key
	for _, v := range roots.Views {
		if v.Device == s.cfg.Device || v.Root == nil || s.revoked(v.Device) {
			continue
		}
		has, err := rootNames(ctx, s.cfg.Engine, v.Root.IndexCap, v.Root.Note, bucket)
		if err != nil {
			return nil, fmt.Errorf("the root of the device %s could not be read: %w; --from names the device", v.Device.Short(), err)
		}
		if has {
			out = append(out, v.Device)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].String() < out[j].String() })
	return out, nil
}

// rootNames says whether a root names a bucket: the newest snapshot of
// the bucket's set lists it, or a change that waits made it, and none
// after that deleted it.
func rootNames(ctx context.Context, eng engine.Engine, indexCap, note, bucket string) (bool, error) {
	has := false
	if indexCap != "" {
		rc, err := object.ParseReadCap(indexCap)
		if err != nil {
			return false, err
		}
		var buf bytes.Buffer
		if err := eng.Get(ctx, rc, &buf, nil); err != nil {
			return false, err
		}
		x, err := snapshot.DecodeIndex(buf.Bytes())
		if err != nil {
			return false, err
		}
		for i := range x.Snapshots {
			if sn := &x.Snapshots[i]; sn.Set == setOf(bucket) {
				has = len(sn.Folders) > 0
			}
		}
	}
	recs, err := tail.Decode(note)
	if err != nil {
		return false, err
	}
	for i := range recs {
		if recs[i].Bucket != bucket {
			continue
		}
		switch recs[i].Op {
		case opMake, opPoint:
			has = true
		case opRemove, opGiven:
			has = false
		}
	}
	return has, nil
}

// SharedDevice is one device a bucket is shared with, or that asked
// about it, with what it asked since the agent started.
type SharedDevice struct {
	Device    string `json:"device"`
	Questions int64  `json:"questions"`
	Changes   int64  `json:"changes"`
}

// SharedStatus is a bucket this device keeps for others, as Status
// gives it.
type SharedStatus struct {
	Bucket string `json:"bucket"`
	// Every says the bucket is shared with every device of the member.
	// Devices is then the ones that asked.
	Every   bool           `json:"every_device"`
	Devices []SharedDevice `json:"devices"`
}

// AttachedStatus is a bucket another device keeps, as Status gives it.
type AttachedStatus struct {
	Bucket string    `json:"bucket"`
	Device string    `json:"device"`
	Since  time.Time `json:"since"`
	// Answers says the keeping device answered when it was last asked.
	// Error is what was wrong when it did not.
	Answers  bool      `json:"answers"`
	Error    string    `json:"error,omitempty"`
	Answered time.Time `json:"answered,omitzero"`
}

// A status asks a keeping device for one name of its listing when its
// last word is older than probeAfter, or than probeAgain when that word
// was no answer, and waits probeWait for it: the page reads the status
// each time it is shown, and does not wait long for a device that is
// away. An answer that comes later is in the next status.
const (
	probeAfter = 30 * time.Second
	probeAgain = 5 * time.Second
	probeWait  = 3 * time.Second
)

// probe asks the keeping devices that are due, those whose word is older
// than after, and waits a moment.
func (s *Service) probe(ctx context.Context, after time.Duration) {
	var asked []chan struct{}
	for name, a := range s.attachments() {
		st := a.asker.State()
		last, every := st.Answered, after
		if st.Failed.After(last) {
			last, every = st.Failed, probeAgain
		}
		if time.Since(last) < every || !a.probing.CompareAndSwap(false, true) {
			continue
		}
		done := make(chan struct{})
		asked = append(asked, done)
		go func() {
			defer close(done)
			defer a.probing.Store(false)
			pctx, cancel := context.WithTimeout(context.Background(), probeFor)
			defer cancel()
			_, _, _ = a.asker.List(pctx, name, "", "", true, 1)
		}()
	}
	wait := time.NewTimer(probeWait)
	defer wait.Stop()
	for _, done := range asked {
		select {
		case <-done:
		case <-wait.C:
			return
		case <-ctx.Done():
			return
		}
	}
}

// sharingStatus is the two lists for a status.
func (s *Service) sharingStatus(ctx context.Context) ([]SharedStatus, []AttachedStatus) {
	s.smu.Lock()
	var shared []SharedStatus
	for name, w := range s.shr.Shared {
		st := SharedStatus{Bucket: name, Every: w.All, Devices: []SharedDevice{}}
		seen := map[string]bool{}
		for _, d := range w.Devices {
			seen[d] = true
			sd := SharedDevice{Device: d}
			if k, err := identity.ParseKey(d); err == nil {
				if c := s.counts[name][k]; c != nil {
					sd.Questions, sd.Changes = c.Questions, c.Changes
				}
			}
			st.Devices = append(st.Devices, sd)
		}
		for k, c := range s.counts[name] {
			if w.All && !seen[k.String()] {
				st.Devices = append(st.Devices, SharedDevice{Device: k.String(), Questions: c.Questions, Changes: c.Changes})
			}
		}
		sort.Slice(st.Devices, func(i, j int) bool { return st.Devices[i].Device < st.Devices[j].Device })
		shared = append(shared, st)
	}
	s.smu.Unlock()
	sort.Slice(shared, func(i, j int) bool { return shared[i].Bucket < shared[j].Bucket })

	var attached []AttachedStatus
	g := s.live.Load()
	if g != nil {
		s.probe(ctx, probeAfter)
	}
	for name, a := range s.attachments() {
		st := a.asker.State()
		as := AttachedStatus{Bucket: name, Device: a.device.String(), Since: a.since, Answered: st.Answered}
		switch {
		case g != nil && g.bucket(name) != nil:
			// It can only come of a device put back to an agent from
			// before, on which a tool made the bucket it did not find.
			as.Error = "this device has a bucket of its own of that name, which is the one its tools are answered with: detach, or copy that bucket to another name and delete it"
		case st.Failed.After(st.Answered):
			as.Error = st.Why
		case st.Answered.IsZero():
			as.Error = "it has not answered yet"
		default:
			as.Answers = true
		}
		attached = append(attached, as)
	}
	sort.Slice(attached, func(i, j int) bool { return attached[i].Bucket < attached[j].Bucket })
	return shared, attached
}

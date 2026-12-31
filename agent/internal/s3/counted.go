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
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// Whose word about a bucket this device goes by (RFC 0007, "Whose word
// about a bucket counts"): what the service tells its gateway of the
// lists it keeps.
//
// A device that keeps a bucket goes by the devices it shares it with,
// and by the ones that wait. A device that waits is counted and takes
// nothing, and the root says so (flagWaits), so that every device that
// reads the root counts what this device counts. Whom a bucket that has
// a number is shared with changes through it, by writing and then
// reading, like the rest of the switch:
//
//   - a device the bucket is shared with from now on waits until the
//     root that says so is confirmed and a reading that began after it
//     shows no device that claims the bucket (arrive). A device that
//     claimed before reads the root before, and did not count the new
//     one: beside it the bucket is not shared;
//   - a device the bucket is taken back from waits until the root that
//     says so is confirmed and a reading that began after it shows that
//     the device claims nothing (settle). One that claims may have read
//     that the bucket is shared with it, and is taking it.
//
// A device goes on with a taking only when the root it reads after its
// claim names it, and not as one that waits.
//
// All of it holds between devices that know the rule, and an agent
// from before it goes by every device of the member. So the rule is in
// force for a bucket only once the root of the device that keeps it
// says so (the mark, records.go): from the root that carries the mark
// on, no agent from before takes the bucket, and the device puts the
// rule in force when a reading after that root shows nobody ahead
// (checked). Until then, and beside a keeping device from before the
// rule, every device counts and all they say, as before. The devices that wait
// since the bucket was taken back from them are in a file of their own,
// so that a restart does not forget them; the ones that wait to be
// shared with are in memory, and a start forgets them, which shares
// nothing.

// UnsharingFile is where the devices are kept that a bucket of this
// device was shared with and that it counts still.
func UnsharingFile(dir string) string { return filepath.Join(dir, "s3-unsharing.json") }

// unsharingVersion is the one form of the file. It is read strictly: a
// file the agent does not read is not written over, and while it is
// there the device goes by every device of the member, which is the
// rule of an agent from before the file.
const unsharingVersion = 1

type unsharing struct {
	Version   int                      `json:"version"`
	Unsharing map[string]*unsharedFrom `json:"unsharing"`
}

// unsharedFrom is the devices a bucket was taken back from and that are
// counted still: all of the member's, or the ones named.
type unsharedFrom struct {
	All     bool     `json:"all,omitempty"`
	Devices []string `json:"devices,omitempty"`
}

func (u *unsharedFrom) with(d identity.Key) bool {
	for _, k := range u.Devices {
		if k == d.String() {
			return true
		}
	}
	return false
}

func loadUnsharing(dir string) (map[string]*unsharedFrom, error) {
	b, err := os.ReadFile(UnsharingFile(dir))
	if errors.Is(err, os.ErrNotExist) {
		return map[string]*unsharedFrom{}, nil
	}
	if err != nil {
		return nil, err
	}
	var u unsharing
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&u); err != nil {
		return nil, fmt.Errorf("%s does not read (%w)", UnsharingFile(dir), err)
	}
	if u.Version != unsharingVersion {
		return nil, fmt.Errorf("%s does not read (version %d)", UnsharingFile(dir), u.Version)
	}
	for name, from := range u.Unsharing {
		if from == nil || !bucketName.MatchString(name) || len(keysOf(from.Devices)) != len(from.Devices) || from.All == (len(from.Devices) > 0) {
			return nil, fmt.Errorf("%s does not read (a bucket it names)", UnsharingFile(dir))
		}
	}
	if u.Unsharing == nil {
		u.Unsharing = map[string]*unsharedFrom{}
	}
	return u.Unsharing, nil
}

func saveUnsharing(dir string, uns map[string]*unsharedFrom) error {
	if len(uns) == 0 {
		// Nothing is counted beyond the lists: no file, as on a device
		// that never took a bucket back.
		if err := os.Remove(UnsharingFile(dir)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	b, err := json.MarshalIndent(unsharing{Version: unsharingVersion, Unsharing: uns}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp := UnsharingFile(dir) + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, UnsharingFile(dir))
}

func cloneUnsharing(uns map[string]*unsharedFrom) map[string]*unsharedFrom {
	out := make(map[string]*unsharedFrom, len(uns))
	for name, from := range uns {
		out[name] = &unsharedFrom{All: from.All, Devices: append([]string(nil), from.Devices...)}
	}
	return out
}

// setUnsharing puts the devices that are counted still in place: the
// file, then memory. The caller holds s.smu.
func (s *Service) setUnsharing(uns map[string]*unsharedFrom) error {
	if s.unsErr != "" {
		return errors.New(s.unsErr)
	}
	if err := saveUnsharing(s.cfg.DataDir, uns); err != nil {
		return err
	}
	s.uns = uns
	return nil
}

// goesBy is Config.Counts: the devices whose word about a bucket of
// this device counts. Nil is every device of the member: the bucket is
// shared with all of them, or was, or a list did not read.
func (s *Service) goesBy(bucket string) func(identity.Key) bool {
	s.smu.Lock()
	defer s.smu.Unlock()
	if s.shrErr != "" || s.unsErr != "" {
		return nil
	}
	in := map[identity.Key]bool{}
	if w := s.shr.Shared[bucket]; w != nil {
		if w.All {
			return nil
		}
		for _, k := range keysOf(w.Devices) {
			in[k] = true
		}
	}
	for _, u := range []*unsharedFrom{s.uns[bucket], s.arr[bucket]} {
		if u == nil {
			continue
		}
		if u.All {
			return nil
		}
		for _, k := range keysOf(u.Devices) {
			in[k] = true
		}
	}
	return func(dev identity.Key) bool { return in[dev] }
}

// arrive is the first step of sharing a bucket that has a number: the
// devices wait, in a root that is confirmed, and then a reading that
// began after it shows no device of the circle that claims the bucket.
// Only then does the caller write that the bucket is shared with them.
// An error shares nothing, and the root says so again.
func (s *Service) arrive(ctx context.Context, g *Gateway, bucket string, coming *unsharedFrom) error {
	s.smu.Lock()
	s.arr[bucket] = coming
	s.smu.Unlock()
	undo := func() {
		s.smu.Lock()
		delete(s.arr, bucket)
		s.smu.Unlock()
		g.touch()
	}
	gen := g.touch()
	if err := g.publish(ctx); err != nil || !g.confirmed(gen) {
		undo()
		return fmt.Errorf("the root that says whom the bucket is shared with did not reach a majority of the storage servers, and a bucket that several of your devices can keep is shared with another only once it has: it is shared as it was (%v)", err)
	}
	passed, err := g.checked(ctx, 0)
	if err != nil {
		undo()
		return fmt.Errorf("the roots of your devices could not be read surely, and a bucket that several of your devices can keep is shared with another only then: it is shared as it was (%w)", err)
	}
	if k := g.keepingOf(bucket); passed[bucket] || k == nil || k.given {
		undo()
		return errors.New("another device of yours claims the bucket, and this device gave it up: it is shared as it was, and is shared on the device that keeps it from now on")
	}
	return nil
}

// attachedKey is Config.AttachedTo: the device this one is attached to
// for a bucket another device keeps.
func (s *Service) attachedKey(bucket string) (identity.Key, bool) {
	if a := s.attachments()[bucket]; a != nil {
		return a.device, true
	}
	return identity.Key{}, false
}

// stillCounted writes down, before a bucket is taken back from devices,
// that they are counted still. With no device named it is every device
// the bucket was shared with. The caller holds s.smu, and has not
// changed the list of the shared buckets yet: a device is on one of the
// two at every moment.
func (s *Service) stillCounted(bucket string, was *sharedWith, gone []identity.Key) error {
	uns := cloneUnsharing(s.uns)
	u := uns[bucket]
	if u == nil {
		u = &unsharedFrom{}
		uns[bucket] = u
	}
	switch {
	case u.All:
	case len(gone) == 0 && was.All:
		u.All, u.Devices = true, nil
	default:
		if len(gone) == 0 {
			gone = keysOf(was.Devices)
		}
		for _, d := range gone {
			if !u.with(d) {
				u.Devices = append(u.Devices, d.String())
			}
		}
		sort.Strings(u.Devices)
	}
	if !u.All && len(u.Devices) == 0 {
		delete(uns, bucket)
	}
	if err := s.setUnsharing(uns); err != nil {
		return err
	}
	// The root that a reading has to come after is one written from
	// now on (settle).
	s.unsSeq[bucket]++
	return nil
}

// uncounted forgets the devices that were counted still for a bucket
// that is this device's no longer. The caller holds s.smu.
func (s *Service) uncounted(bucket string) error {
	if s.unsErr != "" || s.uns[bucket] == nil {
		return nil
	}
	uns := cloneUnsharing(s.uns)
	delete(uns, bucket)
	if err := s.setUnsharing(uns); err != nil {
		return err
	}
	s.unsSeq[bucket]++
	return nil
}

// settle ends the waiting of the devices a bucket was taken back from,
// for each that a reading allows it for: the root in which the device
// waits is confirmed, and a reading that began after it shows the
// device with no claim to the bucket and no keeping of it above this
// device's number. Such a device is named no longer from the next root
// on. What counts is what counts where the rule is in force: a claim as
// a device that knows the rule writes it, and a keeping. An agent from
// before the rule takes no bucket that carries the mark, so what it
// claims holds nothing up.
func (s *Service) settle(ctx context.Context, g *Gateway) {
	s.smu.Lock()
	if s.unsErr != "" || len(s.uns) == 0 {
		s.smu.Unlock()
		return
	}
	// As the lists are now: a bucket that is taken back from another
	// device while this runs is left for the next time.
	seq := make(map[string]uint64, len(s.uns))
	sure := make(map[string]bool, len(s.uns))
	for name := range s.uns {
		seq[name] = s.unsSeq[name]
		sure[name] = s.unsSure[name] == seq[name]+1
	}
	s.smu.Unlock()
	if g == nil || g.cfg.Seat || !g.isLoaded() {
		return
	}
	// A bucket that has no number here has no switch: nothing reads in
	// a root whom it is shared with, and nothing is counted for it.
	numbers := map[string]int{}
	var none []string
	write := false
	for name := range seq {
		if k := g.keepingOf(name); k != nil {
			numbers[name] = k.n
			write = write || !sure[name]
		} else {
			none = append(none, name)
		}
	}
	// The root that says which devices wait now, confirmed: one made
	// after the lists were read here. It is written once for a change
	// of the lists, and not again at every look.
	if write {
		gen := g.touch()
		if err := g.publish(ctx); err != nil || !g.confirmed(gen) {
			for name := range numbers {
				if !sure[name] {
					delete(numbers, name)
				}
			}
		} else {
			s.smu.Lock()
			for name := range numbers {
				if s.unsSeq[name] == seq[name] {
					s.unsSure[name] = seq[name] + 1
				}
			}
			s.smu.Unlock()
		}
	}
	var see *seen
	if len(numbers) > 0 {
		var err error
		if see, err = g.see(ctx); err != nil {
			numbers = nil
		}
	}
	if len(numbers)+len(none) == 0 {
		return
	}
	s.smu.Lock()
	defer s.smu.Unlock()
	uns := cloneUnsharing(s.uns)
	changed := false
	for _, name := range none {
		if uns[name] != nil && s.unsSeq[name] == seq[name] {
			delete(uns, name)
			changed = true
		}
	}
	for name, n := range numbers {
		u := uns[name]
		if u == nil || s.unsSeq[name] != seq[name] {
			continue
		}
		var still []string
		for dev, recs := range see.stand {
			if dev == s.cfg.Device || (!u.All && !u.with(dev)) {
				continue
			}
			if w := s.shr.Shared[name]; w != nil && (w.All || w.with(dev)) {
				// Shared with it again, or still: it does not wait.
				continue
			}
			for i := range recs {
				if recs[i].Bucket != name {
					continue
				}
				if (recs[i].Op == opClaims && recs[i].Flags&flagCircle != 0) || (recs[i].Op == opKeeps && recs[i].Part > n) {
					still = append(still, dev.String())
					break
				}
			}
		}
		sort.Strings(still)
		if u.All || len(still) != len(u.Devices) {
			changed = true
		}
		if len(still) == 0 {
			delete(uns, name)
			continue
		}
		uns[name] = &unsharedFrom{Devices: still}
	}
	if !changed {
		return
	}
	if err := s.setUnsharing(uns); err != nil {
		s.log.Warn("the devices a bucket was taken back from, which are counted still, could not be written down; they stay counted", "err", err)
		return
	}
	s.log.Info("a bucket was taken back from devices of the member, and what their roots say of it was read", "buckets_with_a_device_counted_still", len(uns))
}

// settleSoon is settle once, with a bound, after a bucket was taken
// back: so that the command that did it can say whether a device is
// counted still. It says false when nothing is counted for the bucket,
// and so no root was written here for it.
func (s *Service) settleSoon(bucket string) bool {
	s.smu.Lock()
	counted := s.uns[bucket] != nil
	s.smu.Unlock()
	g := s.live.Load()
	if !counted || g == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(s.base, 20*time.Second)
	defer cancel()
	s.settle(ctx, g)
	// And the root says what is left of it: a device that waits no
	// longer is named no longer.
	if g.isLoaded() && g.keepingOf(bucket) != nil {
		g.touch()
		if err := g.publish(ctx); err != nil {
			s.log.Warn("the root that says whom a bucket is shared with did not reach a majority; it is written again", "err", err)
		}
	}
	return true
}

// countedStill is the devices a bucket was taken back from and that are
// counted still, for Status: every says all of the member's.
func (s *Service) countedStill(bucket string) (devices []string, every bool) {
	s.smu.Lock()
	defer s.smu.Unlock()
	if u := s.uns[bucket]; u != nil {
		return append([]string(nil), u.Devices...), u.All
	}
	return nil, false
}

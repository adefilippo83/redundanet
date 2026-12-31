package s3

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/tail"
)

// Several devices that can keep one bucket, one at a time (RFC 0007,
// "The switch").
//
// A bucket that a device stands by for has a number, 1 at first. Who
// keeps it and who claims it stands in the tail of each device's own
// root (records.go): a device writes its own root and no other, a
// storage server takes a root only with a higher version, a root is
// confirmed on a majority, and a reading of the roots is built on when
// enough servers answered that one of them holds every confirmed root
// (engine.Roots.Trusted). The rule is one idea on both sides, write and
// then read:
//
//   - the device that keeps the bucket answers OK for a change once the
//     root that carries it is confirmed and, after that, a reading of
//     the member's roots shows no other device that claims the bucket or
//     keeps it at a later number. When it sees one, it gives the bucket
//     up;
//   - a device that takes the bucket writes its claim, one more than the
//     highest number it has seen, has that root confirmed, and only then
//     reads the roots. It gives way to any other device that keeps the
//     bucket at its number or later, or claims a number that is not
//     below its own. Otherwise it takes the bucket as it is in the root
//     of whoever kept it last.
//
// Why nothing told OK is lost: the keeping device's reading began after
// its change was confirmed. If it showed no claim, the claim was not
// confirmed when it began, so the taker's reading began later still,
// and a reading that is built on holds every root confirmed before it
// began. Why two devices do not keep one number: each of two takers
// reads after its own claim is confirmed, so at least one sees the
// other's and gives way. Both may, and then neither has the bucket
// until one tries again. Nothing is settled by which key is lower, and
// there is no clock in either argument: the waits say when a device
// tries, not why it is safe.

// readFresh is how old the last sure reading may be when a bucket that
// has a number is read: a device that still asks a keeper another took
// the bucket from reads what the bucket held then for that long at
// most.
var readFresh = 30 * time.Second

var (
	errUnsure   = &apiError{503, "SlowDown", "a device stands by for the bucket, and the roots of the member's devices could not be read surely just now; ask again"}
	errTaken    = &apiError{503, "SlowDown", "another device of the member is taking the bucket, or has taken it; ask again"}
	errSettling = &apiError{503, "SlowDown", "this device has just taken the bucket, and the root that says so is not confirmed yet; ask again"}
	errHalfHere = &apiError{503, "SlowDown", "this device is taking the bucket from the device that kept it, and not all of it is here yet; ask again"}
)

// ErrNoNumber says a bucket has no number: no device ever stood by for
// it, so the device that keeps it does not read the roots before it
// answers, and nothing can take the bucket from it safely.
var ErrNoNumber = errors.New("the bucket has no number: no device has stood by for it while the device that keeps it answered (redundanet s3 standby). A bucket of a device that is lost for good is taken over with redundanet s3 copy --device")

// ErrKeeperRevoked says the only device whose root says it keeps the
// bucket is one the member revoked. No device builds on the root of a
// revoked device by itself, so the bucket is taken by nobody: a person
// takes it over, naming the device.
var ErrKeeperRevoked = errors.New("the device that kept the bucket was revoked, and no device takes a bucket from the root of a revoked device by itself: redundanet s3 copy BUCKET BUCKET --device DEVICE takes it over as that root has it, at your word")

// ErrOutrun says another device claims the bucket or keeps it at a
// number that is not below this device's claim. This device gave way.
var ErrOutrun = errors.New("another device of yours claims the bucket or has taken it, and this one gave way")

// ErrNotNamed says the root of the device that keeps the bucket does
// not say that the bucket is shared with this device. A device takes a
// bucket only from a root that names it: the device that keeps the
// bucket goes by the claims of the devices it shares it with, and by no
// other.
var ErrNotNamed = errors.New("the root of the device that keeps the bucket does not say that the bucket is shared with this device, and a bucket is taken only by a device that root names: redundanet s3 share on that device, or redundanet s3 copy BUCKET BUCKET --device DEVICE for a bucket of a device that is lost")

// ErrNotAttached says this device is not attached to the bucket and
// never kept it, so it has no device whose word about the bucket it
// goes by.
var ErrNotAttached = errors.New("this device is attached to no bucket of that name, and takes a bucket only from the device it is attached to or from one that device shares it with: redundanet s3 attach first")

// lists says this gateway was given the lists of whoever keeps them: a
// gateway without them goes by every device of the member.
func (g *Gateway) lists() bool { return g.cfg.Counts != nil || g.cfg.AttachedTo != nil }

// shares is the circle of a bucket this device keeps, or kept and has
// not let go: the devices it shares it with, by its own list.
//
// Until the rule is in force for the bucket (keeping.inForce) it is
// every device of the member, as before the rule: an agent from before
// may be taking the bucket, and it goes by every device.
func (g *Gateway) shares(bucket string) counted {
	k := g.keepingOf(bucket)
	if g.cfg.Counts == nil || k == nil || !k.inForce {
		return counted{}
	}
	return counted{in: g.cfg.Counts(bucket), strict: true}
}

// circleOf is whose word about a bucket this device goes by in a
// reading: its own list for a bucket it keeps, or kept and has not let
// go, and otherwise the circle of the device it is attached to. It
// says false when the device is neither: it goes by no root then.
func (g *Gateway) circleOf(s *seen, bucket string) (counted, bool) {
	if g.keepingOf(bucket) != nil {
		return g.shares(bucket), true
	}
	if g.cfg.AttachedTo == nil {
		return counted{}, true
	}
	anchor, ok := g.cfg.AttachedTo(bucket)
	if !ok {
		return counted{}, false
	}
	return s.circle(bucket, anchor), true
}

// keeping is a bucket this device keeps with a number, or kept and gave
// up.
type keeping struct {
	n     int
	given bool
	// since is when it was given up.
	since time.Time
	// gen is the count of what stands at which this was set: until a
	// root of that count is confirmed, the network does not know.
	gen uint64
	// again says that whether this device stands by for the bucket, once
	// it has let it go to the device that took it, was decided
	// (standAgain): it is decided once.
	again bool
	// inForce says the bucket is held to its circle (RFC 0007, "Whose
	// word about a bucket counts"): no agent from before the rule takes
	// it any more, and this device goes by the devices it shares it
	// with and by no other (strict). Until then it goes by every
	// device of the member, as before the rule. mark is the count of
	// what stands from which this device's root says that the bucket is
	// to be held so, which is what keeps an agent from before from
	// taking it: a reading that began after a root of that count was
	// confirmed, and that shows nobody ahead, puts the rule in force
	// (checked). So a taking that an agent from before began on the
	// root before is seen, and is given the bucket as it was.
	inForce bool
	mark    uint64
}

// standing is what stands in this device's tail now, and the count it
// was made at.
func (g *Gateway) standing() ([]record, uint64) {
	g.mu.Lock()
	gen := g.standGen
	if len(g.numbers)+len(g.claims)+len(g.standby) == 0 {
		g.mu.Unlock()
		return nil, gen
	}
	type one struct {
		name   string
		n      int
		given  bool
		waited int
		marked bool
	}
	var kept []one
	for name, k := range g.numbers {
		kept = append(kept, one{name, k.n, k.given, g.waited[name], k.inForce})
	}
	claims := make(map[string]int, len(g.claims))
	for name, n := range g.claims {
		claims[name] = n
	}
	standby := make(map[string]int, len(g.standby))
	for name, n := range g.standby {
		standby[name] = n
	}
	g.mu.Unlock()
	sort.Slice(kept, func(i, j int) bool { return kept[i].name < kept[j].name })
	var out []record
	for _, k := range kept {
		rec := record{Op: opKeeps, Bucket: k.name, Part: k.n}
		if k.given {
			// Whom it is shared with is said for as long as the bucket
			// has not left: a device takes it only from a root that
			// names it, and a bucket that was given up and not taken is
			// one a device named here can take.
			rec.Flags = flagGiven
			out = append(out, rec, mark(k.name, k.marked))
			if g.cfg.Carried != nil {
				out = append(out, g.cfg.Carried(k.name)...)
			}
			continue
		}
		out = append(out, rec)
		if k.waited > 0 {
			out = append(out, record{Op: opWaited, Bucket: k.name, Part: k.waited})
		}
		// Every root that says this device keeps the bucket says that it
		// is held to its circle, or is to be: no agent from before takes
		// it from such a root.
		out = append(out, mark(k.name, k.marked))
		if g.cfg.Carried != nil {
			out = append(out, g.cfg.Carried(k.name)...)
		}
	}
	for _, name := range sortedNames(claims) {
		out = append(out, record{Op: opClaims, Bucket: name, Part: claims[name], Flags: flagCircle})
	}
	for _, name := range sortedNames(standby) {
		// With the device this one is attached to for the bucket: a
		// device that is still attached to this one finds the bucket
		// there (seen.circle).
		rec := record{Op: opStands, Bucket: name, Part: standby[name]}
		if g.cfg.AttachedTo != nil {
			if to, ok := g.cfg.AttachedTo(name); ok {
				rec.Key = to.String()
			}
		}
		out = append(out, rec)
	}
	return out, gen
}

// standShare is the part of the tail's hard limit that what stands may
// take. It is in every root this device writes and no fold takes it
// away, so it is held to a part that leaves the changes that wait their
// room: past it a root could say nothing more, and then not be written.
const standShare = 4

// standFull is why a device says nothing more of such buckets.
const standFull = "no room in its root to say more of the buckets that several of your devices can keep: who keeps them, who stands by, and whom they are shared with and lent to. A bucket that is shared with fewer devices and lent to fewer issuers, or that no device stands by for (redundanet s3 standby --off), makes room"

var (
	// errStandFull is the keeping device's answer to a device that asks
	// for a bucket's number, and errNoRoom what a command of this device
	// is told.
	errStandFull = &apiError{400, "InvalidRequest", "the device that keeps the bucket has " + standFull}
	errNoRoom    = errors.New("this device has " + standFull)
)

// fits says that what stands in this device's tail, with more, stays
// within its share of the tail. It is asked wherever what stands grows:
// a bucket is given a number, a device stands by or claims, and a
// bucket that has a number is shared with another device or lent to
// another issuer, or taken with the lendings it has and the wait of
// the device that takes it.
func (g *Gateway) fits(more ...record) bool {
	return g.fitsIn(g.standRoom(), more...)
}

// fitsTaken is fits for a bucket that is taken with what its device's
// root says of it. That was held to its room on the device that kept
// the bucket, and this device may stand by for more than it: it is
// given half as much again, so that a device can take every bucket of
// one that is gone.
func (g *Gateway) fitsTaken(more ...record) bool {
	return g.fitsIn(g.standRoom()*3/2, more...)
}

func (g *Gateway) fitsIn(room int, more ...record) bool {
	stand, _ := g.standing()
	note, err := tail.Encode(append(stand, more...))
	return err == nil && len(note) <= room
}

// fitsWaiting is fits for a bucket whose devices wait from now on: all
// that the bucket is shared with, or with going the ones it says, and
// more beside them. A record that says a device waits is a little
// longer than one that says the bucket is shared with it. A bucket
// that is taken back (back) has half as much again, like a taking: it
// is taken back from every device it could be shared with.
func (g *Gateway) fitsWaiting(bucket string, going func(key string) bool, back bool, more ...record) bool {
	stand, _ := g.standing()
	for i := range stand {
		r := &stand[i]
		if r.Op != opLent || r.Bucket != bucket || r.Flags&(flagIssuer|flagWaits|flagCircle) != 0 {
			continue
		}
		if r.Flags&flagEvery != 0 || going == nil || going(r.Key) {
			r.Flags |= flagWaits
		}
	}
	room := g.standRoom()
	if back {
		room = room * 3 / 2
	}
	note, err := tail.Encode(append(stand, more...))
	return err == nil && len(note) <= room
}

// standRoom is the bytes what stands may take of a note: its share of
// the hard limit, and no more than half of what makes a fold due, so
// that what stands never does alone, with what a taking adds either.
func (g *Gateway) standRoom() int {
	return min(g.cfg.HardTail/standShare, g.cfg.SoftTail/2)
}

// sumOf is what stands, as one word to compare.
func sumOf(stand []record) string {
	if len(stand) == 0 {
		return ""
	}
	b, err := identity.Marshal(stand)
	if err != nil {
		return "?"
	}
	sum := sha256.Sum256(b)
	return string(sum[:])
}

func sortedNames(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for name := range m {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// place puts in place what the device's own root said when it was read:
// what stood in its tail, without the buckets a change that waits says
// have left. The caller holds the lock.
func (g *Gateway) place(stand, changes []record) {
	g.numbers, g.claims, g.standby, g.waited = map[string]*keeping{}, map[string]int{}, map[string]int{}, map[string]int{}
	left := map[string]bool{}
	for i := range changes {
		switch changes[i].Op {
		case opGiven, opRemove:
			left[changes[i].Bucket] = true
		case opMake, opPoint:
			delete(left, changes[i].Bucket)
		}
	}
	// A bucket the root says is held to its circle, in force, is held so
	// from the start: the reading that put it in force was made before
	// that root was written. One whose root says less, a root of an
	// agent from before or one of the moment before the rule came into
	// force, begins again: the next root says the mark, and a reading
	// after it puts the rule in force (checked).
	inForce := map[string]bool{}
	for i := range stand {
		if isMark(&stand[i]) && stand[i].Part == 1 {
			inForce[stand[i].Bucket] = true
		}
	}
	for i := range stand {
		rec := &stand[i]
		switch rec.Op {
		case opKeeps:
			if !left[rec.Bucket] {
				k := &keeping{n: rec.Part, given: rec.Flags&flagGiven != 0, since: g.cfg.Now(), inForce: inForce[rec.Bucket]}
				if !k.inForce {
					g.standGen++
					k.mark = g.standGen
				}
				g.numbers[rec.Bucket] = k
			}
		case opClaims:
			g.claims[rec.Bucket] = rec.Part
		case opStands:
			g.standby[rec.Bucket] = rec.Part
		case opWaited:
			g.waited[rec.Bucket] = rec.Part
		}
	}
	// A device does not stand by for a bucket it keeps: a root from
	// before it took the bucket may still say both.
	for name, k := range g.numbers {
		if !k.given {
			delete(g.standby, name)
		}
	}
	// And the wait it took a bucket with is of a bucket it keeps.
	for name := range g.waited {
		if k := g.numbers[name]; k == nil || k.given {
			delete(g.waited, name)
		}
	}
	// What the root said is finished before anything is answered for a
	// bucket that has a number (resume). A device that has none goes on
	// as before.
	g.resumed = len(g.numbers)+len(g.claims) == 0
	g.sureAt, g.saw = time.Time{}, nil
}

// numbered says this device keeps a bucket that has a number.
func (g *Gateway) numbered() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, k := range g.numbers {
		if !k.given {
			return true
		}
	}
	return false
}

// keepingOf is a copy of what this device has of a bucket's number, nil
// when the bucket has none here.
func (g *Gateway) keepingOf(bucket string) *keeping {
	if bucket == "" {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	k := g.numbers[bucket]
	if k == nil {
		return nil
	}
	c := *k
	return &c
}

// halfTaken says the bucket is listed here because this device is
// taking it, and the claim still stands: not all of it is here.
func (g *Gateway) halfTaken(bucket string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	_, claimed := g.claims[bucket]
	return claimed && g.buckets[bucket] != nil && g.numbers[bucket] == nil
}

// bucketOf is the bucket a change is of: the one it names, or the one
// of the upload in parts it belongs to.
func (g *Gateway) bucketOf(rec *record) string {
	if rec.Bucket != "" {
		return rec.Bucket
	}
	if rec.Upload == "" {
		return ""
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if u := g.uploads[rec.Upload]; u != nil {
		return u.Bucket
	}
	return ""
}

// seen is a reading of the member's roots for the rule: what stands in
// each device's tail, and the roots themselves for a device that takes
// a bucket.
type seen struct {
	began time.Time
	views map[identity.Key]engine.RootView
	stand map[identity.Key][]record
	waits map[identity.Key][]record
	// gone is the buckets that the root of a revoked device says it
	// keeps: for the words of a refusal, and for nothing else.
	gone map[string]bool
}

// see reads the member's roots, and answers only a reading that is
// sure: enough servers answered, this device's own root is not older
// than the one it confirmed, and every root of the member opened and
// carried a tail this version reads. A root that does not read may hold
// a claim.
//
// The root of a device the member revoked is no part of a reading,
// whether it reads or not: what it keeps and what it claims count for
// nothing, no bucket is taken from it, and it does not make a reading
// unsure. The storage servers take no root from such a device any more,
// so what its last one says is all it will ever say: a root that nobody
// can write again decides nothing. Until it is revoked a device of the
// member is the member's, and its root counts as any other. A bucket whose keeping device was revoked before
// another took it is taken over by a person (ErrKeeperRevoked).
func (g *Gateway) see(ctx context.Context) (*seen, error) {
	began := g.cfg.Now()
	roots, err := g.cfg.Engine.GetRoots(ctx, g.cfg.Member)
	if err != nil {
		return nil, err
	}
	if roots.Trusted() != nil && roots.Own < roots.Confirmed && roots.Own > 0 {
		// The servers answered with a root of this device that is older
		// than the one it has confirmed. That is so, too, when a root
		// of this device was confirmed while they were asked: a fold
		// writes one beside the changes. A second reading, which began
		// after that one, says which it was.
		began = g.cfg.Now()
		if roots, err = g.cfg.Engine.GetRoots(ctx, g.cfg.Member); err != nil {
			return nil, err
		}
	}
	if err := roots.Trusted(); err != nil {
		return nil, err
	}
	s := &seen{began: began, views: map[identity.Key]engine.RootView{}, stand: map[identity.Key][]record{}, waits: map[identity.Key][]record{}, gone: map[string]bool{}}
	for _, v := range roots.Views {
		if v.Device != g.cfg.Device && g.cfg.Revoked != nil && g.cfg.Revoked(v.Device) {
			if v.Root == nil {
				continue
			}
			if recs, err := tail.Decode(v.Root.Note); err == nil {
				for i := range recs {
					if recs[i].Op == opKeeps && recs[i].Flags&flagGiven == 0 {
						s.gone[recs[i].Bucket] = true
					}
				}
			}
			continue
		}
		if v.Root == nil {
			return nil, fmt.Errorf("%w: the root of the device %s does not open with the member's key", engine.ErrRootsUnsure, v.Device.Short())
		}
		recs, err := tail.Decode(v.Root.Note)
		if err != nil {
			return nil, fmt.Errorf("%w: the root of the device %s carries changes this version does not read (%v)", engine.ErrRootsUnsure, v.Device.Short(), err)
		}
		s.views[v.Device] = v
		s.stand[v.Device], s.waits[v.Device] = split(recs)
	}
	return s, nil
}

// counted is whose word about a bucket a device goes by: the devices of
// its circle for the bucket (RFC 0007, "Whose word about a bucket
// counts"). Without in it is every device of the member.
//
// strict says the rule is in force for the bucket: the root of the
// device that keeps it says so, and from that root on no agent from
// before the rule takes the bucket. There a claim counts only as a
// device that knows the rule writes it, with flagCircle: an agent from
// before writes a claim and then finds that it cannot take the bucket,
// and a device that gave the bucket up for that claim would give it up
// for nothing, as often as the agent tries. A keeping counts as it is
// written, by any device of the circle.
//
// Where the rule is not in force, which is beside a keeping device
// from before the rule and for the moment after one has updated
// itself, a device goes by every device of the member and by all they
// say, as every device did before: an agent from before may take the
// bucket there, and two devices that count differently would both take
// it.
type counted struct {
	in     func(identity.Key) bool
	strict bool
}

func (c counted) has(dev identity.Key) bool { return c.in == nil || c.in(dev) }

// inForce says the root of dev says the bucket is held to its circle,
// in force.
func (s *seen) inForce(dev identity.Key, bucket string) bool {
	said := false
	for i := range s.stand[dev] {
		if rec := &s.stand[dev][i]; rec.Bucket == bucket && isMark(rec) {
			if rec.Part != 1 {
				return false
			}
			said = true
		}
	}
	return said
}

// says is whether what the root of dev says of a bucket in rec, that it
// keeps it or claims it, counts in the circle.
func (s *seen) says(of counted, dev identity.Key, rec *record) bool {
	if !of.has(dev) {
		return false
	}
	return !of.strict || rec.Op != opClaims || rec.Flags&flagCircle != 0
}

// circle is whose word a device goes by for a bucket that it is
// attached to on anchor. The devices are that device, the devices its
// root names as shared with, the device a root of the circle says its
// writer is attached to for the bucket, and the same from each device
// that came in so. A root says whom a bucket is shared with only beside
// its own keeping of it, so this is the device the bucket was attached
// on and every device it went to from there by the keeping device's own
// word. A bucket shared with every device of the member has every
// device in its circle.
//
// Whether the rule is in force for the bucket is the word of the device
// of the circle that keeps it at the highest number, or kept it there:
// it is where that root says so (the mark with Part 1), and there only
// the circle counts (strict). Where that root does not say so, it is
// the root of an agent from before the rule, of one that has just
// updated itself, or of one that was put back to an earlier release:
// this device goes by every device of the member there, as that one
// does. The same where no device of the circle says that it keeps the
// bucket and one says that it stands by for it without saying for
// which device: that is an agent from before that let the bucket go,
// and it does not say where the bucket went. Where the circle says
// nothing of the bucket at all, nothing is known of it here, and a
// root of another device moves this one nowhere.
func (s *seen) circle(bucket string, anchor identity.Key) counted {
	in := map[identity.Key]bool{anchor: true}
	every, before := false, false
	for next := []identity.Key{anchor}; len(next) > 0; next = next[1:] {
		for i := range s.stand[next[0]] {
			rec := &s.stand[next[0]][i]
			if rec.Bucket != bucket {
				continue
			}
			switch {
			case rec.Op == opStands && rec.Key == "":
				before = true
				continue
			case rec.Op != opLent && rec.Op != opStands, rec.Flags&(flagIssuer|flagCircle) != 0:
				continue
			case rec.Op == opLent && rec.Flags&flagEvery != 0:
				every = true
				continue
			}
			k, err := identity.ParseKey(rec.Key)
			if err != nil || k.IsZero() || in[k] {
				continue
			}
			in[k] = true
			next = append(next, k)
		}
	}
	of := counted{in: func(dev identity.Key) bool { return in[dev] }}
	if every {
		of.in = nil
	}
	// The word of the device that keeps the bucket at the highest
	// number. Two that say the same number are not one word.
	top, kept, inForce := 0, false, false
	for dev, recs := range s.stand {
		if !of.has(dev) {
			continue
		}
		for i := range recs {
			if recs[i].Op != opKeeps || recs[i].Bucket != bucket {
				continue
			}
			switch {
			case !kept || recs[i].Part > top:
				top, kept, inForce = recs[i].Part, true, s.inForce(dev, bucket)
			case recs[i].Part == top:
				inForce = inForce && s.inForce(dev, bucket)
			}
		}
	}
	switch {
	case kept && inForce:
		of.strict = true
	case kept || before:
		return counted{}
	}
	return of
}

// names says the root of dev says the bucket is shared with who, and
// not as with a device that waits: such a device takes nothing.
func (s *seen) names(bucket string, dev, who identity.Key) bool {
	for _, rec := range s.stand[dev] {
		if rec.Op != opLent || rec.Bucket != bucket || rec.Flags&(flagIssuer|flagWaits|flagCircle) != 0 {
			continue
		}
		if rec.Flags&flagEvery != 0 || rec.Key == who.String() {
			return true
		}
	}
	return false
}

// outside is the devices that are not of the circle and whose root says
// that they keep the bucket above n or claim it: what a device that
// keeps the bucket does not go by, and says.
func (s *seen) outside(bucket string, n int, self identity.Key, of counted) []identity.Key {
	var out []identity.Key
	for dev, recs := range s.stand {
		if dev == self || of.has(dev) {
			continue
		}
		for i := range recs {
			if recs[i].Bucket == bucket && (recs[i].Op == opClaims || (recs[i].Op == opKeeps && recs[i].Part > n)) {
				out = append(out, dev)
				break
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].String() < out[j].String() })
	return out
}

// most is the highest number any device of the circle but self keeps or
// claims the bucket at, and whether any of them has a number for it.
func (s *seen) most(bucket string, self identity.Key, of counted) (n int, numbered bool) {
	for dev, recs := range s.stand {
		if dev == self || !of.has(dev) {
			continue
		}
		for i := range recs {
			if recs[i].Bucket != bucket || !s.says(of, dev, &recs[i]) {
				continue
			}
			switch recs[i].Op {
			case opKeeps:
				numbered = true
				n = max(n, recs[i].Part)
			case opClaims:
				n = max(n, recs[i].Part)
			}
		}
	}
	return n, numbered
}

// ahead says a device of the circle other than self claims the bucket
// above n, or keeps it above n: what the device that keeps it at n
// gives it up for.
func (s *seen) ahead(bucket string, n int, self identity.Key, of counted) bool {
	top, _ := s.most(bucket, self, of)
	return top > n
}

// notBelow says a device of the circle other than self keeps the bucket
// at e or later, or claims a number that is not below e: what a device
// that claims e gives way to.
func (s *seen) notBelow(bucket string, e int, self identity.Key, of counted) bool {
	top, _ := s.most(bucket, self, of)
	return top >= e
}

// keeper is the device of the circle other than self that keeps the
// bucket at the highest number, or last kept it there and gave it up.
func (s *seen) keeper(bucket string, self identity.Key, of counted) (dev identity.Key, n int, given, ok bool) {
	for d, recs := range s.stand {
		if d == self || !of.has(d) {
			continue
		}
		for i := range recs {
			if recs[i].Op == opKeeps && recs[i].Bucket == bucket && (!ok || recs[i].Part > n) && s.says(of, d, &recs[i]) {
				dev, n, given, ok = d, recs[i].Part, recs[i].Flags&flagGiven != 0, true
			}
		}
	}
	return dev, n, given, ok
}

// standers is the devices of the circle that stand by for the bucket,
// in the order of their keys.
func (s *seen) standers(bucket string, of counted) []identity.Key {
	var out []identity.Key
	for d, recs := range s.stand {
		if !of.has(d) {
			continue
		}
		for i := range recs {
			if recs[i].Op == opStands && recs[i].Bucket == bucket {
				out = append(out, d)
				break
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].String() < out[j].String() })
	return out
}

// waited is the seconds a device's root says it stood by with for a
// bucket it took and keeps: 0 when it says none.
func (s *seen) waited(dev identity.Key, bucket string) int {
	for _, rec := range s.stand[dev] {
		if rec.Op == opWaited && rec.Bucket == bucket {
			return rec.Part
		}
	}
	return 0
}

// carried is what a device's root says a bucket is shared with and lent
// to.
func (s *seen) carried(dev identity.Key, bucket string) []record {
	var out []record
	for _, rec := range s.stand[dev] {
		if rec.Op == opLent && rec.Bucket == bucket && !isMark(&rec) {
			out = append(out, rec)
		}
	}
	return out
}

// publish has a root confirmed that carries what stands now. It writes
// none when the last one that reached a majority does.
func (g *Gateway) publish(ctx context.Context) error {
	g.mu.Lock()
	k, due := g.held, g.sureGen != g.standGen
	g.mu.Unlock()
	if !due {
		return nil
	}
	if k == nil {
		return errClosed
	}
	_, _, err := k.Commit(ctx)
	return err
}

// touch says what stands changed outside the gateway: who a bucket is
// shared with or lent to. The next root is written for it. It answers
// the count of that change (confirmed).
func (g *Gateway) touch() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.standGen++
	return g.standGen
}

// confirmed says a root reached a majority that was made at the count
// gen of what stands, or later.
func (g *Gateway) confirmed(gen uint64) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.sureGen >= gen
}

// checked reads the member's roots and gives up every bucket of this
// device that another device claims or keeps at a later number. It
// answers the buckets it gave up. With within it reads nothing when a
// sure reading began no longer ago than that.
func (g *Gateway) checked(ctx context.Context, within time.Duration) (map[string]bool, error) {
	g.looking.Lock()
	defer g.looking.Unlock()
	if within > 0 {
		g.mu.Lock()
		fresh := !g.sureAt.IsZero() && g.cfg.Now().Sub(g.sureAt) < within
		g.mu.Unlock()
		if fresh {
			return nil, nil
		}
	}
	// The root that was confirmed before this reading began: a bucket
	// whose mark it carried is one no agent from before the rule has
	// begun to take since.
	g.mu.Lock()
	sure := g.sureGen
	g.mu.Unlock()
	s, err := g.see(ctx)
	if err != nil {
		return nil, err
	}
	// Whose word counts for each bucket is asked without the lock: the
	// lists are another's. A bucket that got its number meanwhile has
	// none here, which is every device.
	g.mu.Lock()
	circles := make(map[string]counted, len(g.numbers))
	for name, k := range g.numbers {
		if !k.given {
			circles[name] = counted{}
		}
	}
	g.mu.Unlock()
	for name := range circles {
		circles[name] = g.shares(name)
	}
	passed := map[string]bool{}
	strangers := map[identity.Key]bool{}
	inForce := 0
	g.mu.Lock()
	for name, k := range g.numbers {
		if k.given {
			continue
		}
		if s.ahead(name, k.n, g.cfg.Device, circles[name]) {
			k.given, k.since = true, g.cfg.Now()
			g.standGen++
			k.gen = g.standGen
			passed[name] = true
			continue
		}
		if !k.inForce && !circles[name].strict && k.mark <= sure {
			// Nobody is ahead, of every device of the member and by all
			// they say, in a reading that began after the root that
			// carries the bucket's mark was confirmed: no agent from
			// before the rule took the bucket, and none takes it from
			// now on. The rule is in force, and the next root says so.
			k.inForce = true
			g.standGen++
			inForce++
		}
		for _, d := range s.outside(name, k.n, g.cfg.Device, circles[name]) {
			strangers[d] = true
		}
	}
	g.sureAt, g.saw = s.began, s
	told := len(strangers) > 0 && g.cfg.Now().Sub(g.strangersSaid) >= time.Hour
	if told {
		g.strangersSaid = g.cfg.Now()
	}
	g.mu.Unlock()
	if told {
		var short []string
		for d := range strangers {
			short = append(short, d.Short())
		}
		sort.Strings(short)
		g.log.Warn("a device of the member that a bucket of this device is not shared with says that it keeps the bucket or claims it: this device does not go by it. Share the bucket with that device, or revoke the device if it is not yours any more", "devices", short)
	}
	if inForce > 0 {
		g.log.Info("a bucket this device keeps is held to the devices it is shared with from now on: no device on an earlier release takes it, and what a device it is not shared with says of it counts for nothing", "buckets", inForce)
	}
	if len(passed) > 0 {
		g.log.Info("another device of the member claims a bucket this device kept, or keeps it at a later number: this device gave it up and answers nothing more for it", "buckets", len(passed))
		if err := g.publish(ctx); err != nil && ctx.Err() == nil {
			g.log.Warn("the root that says a bucket was given up did not reach a majority; it is written again", "err", err)
		}
	}
	return passed, nil
}

// resume finishes what this device's own root said when the agent
// started: the root is written again, so that what the device goes on
// from is confirmed, a claim it had written is decided, and a bucket it
// kept is given up when another device claimed it meanwhile. Until then
// nothing is answered for a bucket that has a number.
func (g *Gateway) resume(ctx context.Context) error {
	g.taking.Lock()
	defer g.taking.Unlock()
	return g.resumeHeld(ctx)
}

// resumeHeld is resume for a caller that is taking a bucket.
func (g *Gateway) resumeHeld(ctx context.Context) error {
	g.mu.Lock()
	done, k := g.resumed, g.held
	var claims []string
	for name := range g.claims {
		claims = append(claims, name)
	}
	g.mu.Unlock()
	if done {
		return nil
	}
	if k == nil {
		return errClosed
	}
	if _, _, err := k.Commit(ctx); err != nil {
		return err
	}
	sort.Strings(claims)
	for _, name := range claims {
		if _, err := g.decide(ctx, name); err != nil && !errors.Is(err, ErrOutrun) {
			return err
		}
	}
	if _, err := g.checked(ctx, 0); err != nil {
		return err
	}
	g.mu.Lock()
	g.resumed = true
	g.mu.Unlock()
	return nil
}

// may says whether a request for a bucket of this device is answered
// now. One that has no number is. One that has is answered when this
// device still keeps it, the network knows that it does, and a sure
// reading of the roots no older than readFresh showed nobody ahead.
func (g *Gateway) may(ctx context.Context, name string) *apiError {
	g.mu.Lock()
	k := g.numbers[name]
	if _, claimed := g.claims[name]; claimed && (k == nil || k.given) {
		// A bucket this device claims is being made here from the root
		// of the device that kept it, or was when the agent stopped:
		// until all of it is here it is nobody's to read.
		g.mu.Unlock()
		if k != nil {
			return errTaken
		}
		return errHalfHere
	}
	if k == nil {
		g.mu.Unlock()
		return nil
	}
	given, settled, resumed := k.given, k.gen <= g.sureGen, g.resumed
	fresh := resumed && !g.sureAt.IsZero() && g.cfg.Now().Sub(g.sureAt) < readFresh
	g.mu.Unlock()
	switch {
	case given:
		return errTaken
	case resumed && !settled:
		return errSettling
	case fresh:
		return nil
	}
	if !resumed {
		if err := g.resume(ctx); err != nil {
			return errUnsure
		}
	}
	passed, err := g.checked(ctx, readFresh)
	if err != nil {
		return errUnsure
	}
	if k := g.keepingOf(name); passed[name] || (k != nil && k.given) {
		return errTaken
	}
	return nil
}

// whoFresh is how old the last sure reading may be when this device
// tells another that it keeps a bucket that has a number. It reads the
// roots while nothing asks (tick), so a reading that old is one it
// could not make for a while: it is cut off from the storage servers.
var whoFresh = 2 * readFresh

// errBlind is the answer of a device that keeps a bucket and cannot
// read the roots, to a device that asks whether it keeps it.
var errBlind = &apiError{503, "SlowDown", "this device keeps the bucket and could not read the roots of your devices lately: it answers nothing for it until it can; ask again"}

// sure is asked before this device tells another that it keeps a bucket
// that has a number. It says so only when it read the roots within
// whoFresh, or can read them now: a device that cannot tells its own
// programs nothing for the bucket (may), and a device that stands by is
// told nothing either, so that it takes the bucket when it reads the
// roots itself. A reading gives up what another device claims, as every
// reading does.
func (g *Gateway) sure(ctx context.Context, bucket string) *apiError {
	g.mu.Lock()
	k := g.numbers[bucket]
	numbered, resumed := k != nil && !k.given, g.resumed
	g.mu.Unlock()
	if !numbered {
		return nil
	}
	if !resumed {
		return errBlind
	}
	if _, err := g.checked(ctx, whoFresh); err != nil {
		return errBlind
	}
	return nil
}

// who says whether this device keeps the bucket, and at which number: 0
// for a bucket that has none.
func (g *Gateway) who(bucket string) (keeps bool, n int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.buckets[bucket] == nil {
		return false, 0
	}
	k := g.numbers[bucket]
	if _, claimed := g.claims[bucket]; claimed && k == nil {
		// Being taken, and not all here yet.
		return false, 0
	}
	if k == nil {
		return true, 0
	}
	return !k.given, k.n
}

// number gives a bucket of this device its number, 1, when it has none,
// and answers the number it has: a device asked to stand by for it. The
// answer is given once a root that says so is confirmed.
func (g *Gateway) number(ctx context.Context, bucket string) (int, *apiError) {
	// roomed says that what the number adds to every root was held to
	// its room (fits), which is asked without the lock.
	for roomed := false; ; roomed = true {
		g.mu.Lock()
		if g.buckets[bucket] == nil {
			g.mu.Unlock()
			return 0, errNoSuchBucket
		}
		k := g.numbers[bucket]
		if _, claimed := g.claims[bucket]; claimed && k == nil {
			// Being taken, and not all here yet: it has the number of the
			// claim once it is.
			g.mu.Unlock()
			return 0, errHalfHere
		}
		if k == nil && !roomed {
			g.mu.Unlock()
			// That it is kept, and whom it is shared with and lent to.
			more := []record{{Op: opKeeps, Bucket: bucket, Part: 1}, mark(bucket, true)}
			if g.cfg.Carried != nil {
				more = append(more, g.cfg.Carried(bucket)...)
			}
			if !g.fits(more...) {
				return 0, errStandFull
			}
			continue
		}
		if k == nil {
			g.standGen++
			// Held to its circle from its first number on: nothing took
			// a bucket that had none, and the first root that says the
			// number says the mark.
			k = &keeping{n: 1, gen: g.standGen, inForce: true}
			g.numbers[bucket] = k
			g.log.Info("a device stands by for a bucket of this device: the bucket has a number, and this device reads the roots before it answers OK for it")
		}
		n, given := k.n, k.given
		g.mu.Unlock()
		if given {
			return 0, errTaken
		}
		if err := g.publish(ctx); err != nil {
			return 0, errSettling
		}
		return n, nil
	}
}

// standFor makes this device stand by for a bucket another keeps, or no
// longer. after is the seconds without an answer of that device after
// which it takes the bucket.
func (g *Gateway) standFor(ctx context.Context, bucket string, on bool, after int) error {
	g.mu.Lock()
	_, stands := g.standby[bucket]
	g.mu.Unlock()
	if on && !stands && !g.fits(record{Op: opStands, Bucket: bucket, Part: after, Key: g.cfg.Device.String()}) {
		return errNoRoom
	}
	g.mu.Lock()
	had, ok := g.standby[bucket]
	switch {
	case on && (!ok || had != after):
		g.standby[bucket] = after
		g.standGen++
	case !on && ok:
		delete(g.standby, bucket)
		g.standGen++
	}
	g.mu.Unlock()
	return g.publish(ctx)
}

// standsFor is the buckets this device stands by for, with their
// seconds.
func (g *Gateway) standsFor() map[string]int {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make(map[string]int, len(g.standby))
	for name, n := range g.standby {
		out[name] = n
	}
	return out
}

// Take takes a bucket that another device of the member keeps, or that
// this device kept and gave up: it claims the bucket, has the claim
// confirmed, reads the roots and gives way or goes on (the rule at the
// top of this file). It answers the number this device keeps it at.
func (g *Gateway) Take(ctx context.Context, bucket string) (int, error) {
	if g.cfg.Seat {
		return 0, ErrSeatKeeps
	}
	if err := g.ready(ctx); err != nil {
		return 0, err
	}
	g.taking.Lock()
	defer g.taking.Unlock()
	if err := g.resumeHeld(ctx); err != nil {
		return 0, fmt.Errorf("what this device's root said at its start is not finished yet (%w)", err)
	}
	g.mu.Lock()
	k, own := g.numbers[bucket], g.buckets[bucket] != nil
	_, claimed := g.claims[bucket]
	mine := 0
	if k != nil {
		mine = k.n
	}
	g.mu.Unlock()
	switch {
	case k != nil && !k.given:
		return k.n, nil
	case own && k == nil:
		return 0, errors.New("this device has a bucket of that name, which is its own")
	}
	if !claimed {
		s, err := g.see(ctx)
		if err != nil {
			return 0, fmt.Errorf("the roots of your devices could not be read surely, and a bucket is taken only then: %w", err)
		}
		of, ok := g.circleOf(s, bucket)
		if !ok {
			if s.gone[bucket] {
				return 0, ErrKeeperRevoked
			}
			return 0, ErrNotAttached
		}
		top, numbered := s.most(bucket, g.cfg.Device, of)
		if !numbered && k == nil {
			if s.gone[bucket] {
				return 0, ErrKeeperRevoked
			}
			return 0, ErrNoNumber
		}
		// A device that the root it would take the bucket from does not
		// name writes no claim: it would give it up again (decide).
		if from, n, _, ok := s.keeper(bucket, g.cfg.Device, of); ok && n > mine && g.lists() && !s.names(bucket, from, g.cfg.Device) {
			return 0, ErrNotNamed
		}
		e := max(top, mine) + 1
		if !g.fits(record{Op: opClaims, Bucket: bucket, Part: e, Flags: flagCircle}) {
			return 0, errNoRoom
		}
		g.mu.Lock()
		g.claims[bucket] = e
		g.standGen++
		g.mu.Unlock()
		g.log.Info("this device claims a bucket", "number", e)
	}
	if err := g.publish(ctx); err != nil {
		return 0, fmt.Errorf("the claim did not reach a majority of the storage servers (%w); it stands in this device's root and is decided once it has", err)
	}
	return g.decide(ctx, bucket)
}

// decide is the second half of a taking: the claim is confirmed, the
// roots are read, and the device gives way or takes the bucket as it is
// in the root of whoever kept it last. An error that is not ErrOutrun
// leaves the claim standing, and it is decided again. The caller is
// the one that takes buckets on this device just now (taking).
func (g *Gateway) decide(ctx context.Context, bucket string) (int, error) {
	g.mu.Lock()
	e, claimed := g.claims[bucket]
	mine := g.numbers[bucket]
	if mine != nil {
		c := *mine
		mine = &c
	}
	g.mu.Unlock()
	if !claimed {
		return 0, nil
	}
	s, err := g.see(ctx)
	if err != nil {
		return 0, fmt.Errorf("the roots of your devices could not be read surely after the claim was written: %w", err)
	}
	of, attached := g.circleOf(s, bucket)
	if !attached {
		// Detached since the claim was written.
		g.withdraw(ctx, bucket)
		return 0, ErrNotAttached
	}
	if s.notBelow(bucket, e, g.cfg.Device, of) {
		g.withdraw(ctx, bucket)
		return 0, ErrOutrun
	}
	from, n, _, ok := s.keeper(bucket, g.cfg.Device, of)
	if !ok && mine == nil {
		g.withdraw(ctx, bucket)
		if s.gone[bucket] {
			return 0, ErrKeeperRevoked
		}
		return 0, ErrNoNumber
	}
	if !ok || (mine != nil && mine.n >= n) {
		// This device kept it last, and has it as it left it.
		g.mu.Lock()
		delete(g.claims, bucket)
		delete(g.standby, bucket)
		g.standGen++
		// Held to its circle as it was: no agent from before the rule
		// took it meanwhile, or it would be that one's.
		g.numbers[bucket] = &keeping{n: e, gen: g.standGen, inForce: mine.inForce, mark: g.standGen}
		g.mu.Unlock()
		g.log.Info("this device keeps again a bucket it had given up, which no other device took", "number", e)
		if err := g.publish(ctx); err != nil {
			return e, fmt.Errorf("the bucket is this device's again, and the root that says so did not reach a majority yet (%w): it answers once it has", err)
		}
		return e, nil
	}
	// Only from a root that names this device: the device that keeps
	// the bucket goes by the claims of the devices it shares it with,
	// and a taking it does not go by would leave two devices with the
	// bucket.
	if g.lists() && !s.names(bucket, from, g.cfg.Device) {
		g.withdraw(ctx, bucket)
		return 0, ErrNotNamed
	}
	// As it is in that device's root: the tree, and the changes the
	// device was told OK for and had not folded.
	view := s.views[from]
	x, err := rootIndex(ctx, g.cfg.Engine, view.Root.IndexCap)
	if err != nil {
		return 0, fmt.Errorf("the index of the device that kept the bucket could not be read: %w", err)
	}
	// A bucket of the name that is still listed here is one this device
	// gave up earlier and has not let go of: it is set to what the
	// device that kept it since has.
	var flags uint64
	if g.bucket(bucket) != nil {
		flags = flagReplace
	}
	base, after, ae := g.basis(ctx, x, s.waits[from], bucket, bucket, "", flags)
	if ae != nil {
		return 0, fmt.Errorf("the bucket could not be read as the device that kept it left it: %s", ae.Message)
	}
	if base == nil {
		g.withdraw(ctx, bucket)
		return 0, errors.New("the root of the device that kept the bucket holds no bucket of that name")
	}
	// What this device's roots say from then on, in the claim's place:
	// that it keeps the bucket, whom it is shared with and lent to, and
	// the wait this device stood by with, which the device it takes the
	// bucket from stands by with in its turn.
	g.mu.Lock()
	waited := g.standby[bucket]
	g.mu.Unlock()
	says := append(s.carried(from, bucket), record{Op: opKeeps, Bucket: bucket, Part: e}, mark(bucket, true))
	if waited > 0 {
		says = append(says, record{Op: opWaited, Bucket: bucket, Part: waited})
	}
	if !g.fitsTaken(says...) {
		g.withdraw(ctx, bucket)
		return 0, fmt.Errorf("%w, and the bucket was not taken", errNoRoom)
	}
	if g.cfg.Adopt != nil {
		if err := g.cfg.Adopt(bucket, from, s.carried(from, bucket)); err != nil {
			g.withdraw(ctx, bucket)
			return 0, fmt.Errorf("who the bucket is shared with and lent to could not be taken with it (%w), and the bucket was not taken", err)
		}
	}
	// The bucket is made here while the claim stands. A change that
	// takes a key away waits for a fold, so the bucket is made over more
	// than one root; nothing is answered for a bucket this device claims
	// (may), and the root that says this device keeps it is the first
	// that carries all of it. A taking that stops halfway, or an agent
	// that does, leaves the claim, and the bucket is made again from the
	// root of the device that kept it, which lets go of it only once
	// another keeps it.
	if ae := g.commitTaking(ctx, append([]record{*base}, after...)); ae != nil {
		if ae.Status < 500 {
			// The bucket cannot be made here: what was made of it goes
			// with the claim (withdraw).
			if g.withdraw(ctx, bucket) {
				return 0, fmt.Errorf("the bucket could not be taken: %s", ae.Message)
			}
			return 0, fmt.Errorf("the bucket could not be taken (%s), and what was made of it here is not removed yet: it is nobody's to read, and it is removed in a while", ae.Message)
		}
		return 0, fmt.Errorf("the bucket is not all here yet (%s): the claim stands, nothing is answered for the bucket, and it is taken again in a while", ae.Message)
	}
	// All of it is in this device's tail: the next root says that this
	// device keeps it, and the first request reads the roots again.
	// It keeps the bucket, and so stands by for it no longer.
	g.mu.Lock()
	delete(g.claims, bucket)
	delete(g.standby, bucket)
	if delete(g.waited, bucket); waited > 0 {
		g.waited[bucket] = waited
	}
	g.standGen++
	// Taken from a device that held it to its circle, the bucket is held
	// so from its first root here: only devices that know the rule
	// could take it there. Taken from an agent from before the rule,
	// every device still counts until a reading after that root shows
	// nobody ahead (checked).
	g.numbers[bucket] = &keeping{n: e, gen: g.standGen, inForce: s.inForce(from, bucket), mark: g.standGen}
	g.sureAt = time.Time{}
	g.mu.Unlock()
	g.log.Info("this device took a bucket from the device that kept it", "from", from.Short(), "number", e, "changes_that_waited", len(after))
	if g.cfg.Took != nil {
		g.cfg.Took(bucket, from)
	}
	if err := g.publish(ctx); err != nil {
		return e, fmt.Errorf("the bucket is this device's, and the root that says so did not reach a majority yet (%w): it answers once it has", err)
	}
	// Until now only the other device's root named the tree.
	if err := g.Fold(ctx); err != nil {
		g.log.Info("a bucket that was taken is not folded yet; it is folded later", "err", err)
	}
	return e, nil
}

// withdraw gives a claim up, and says whether it did. What a taking
// that did not end made of the bucket here goes first: it was never this
// device's, and a bucket that is listed with no number and no claim
// would be answered as one of its own. Who it was shared with and lent
// to came with it, and is forgotten before that, as when a bucket is
// removed. While either cannot be done the claim stands, nothing is
// answered for the bucket, and the claim is decided again.
func (g *Gateway) withdraw(ctx context.Context, bucket string) bool {
	g.mu.Lock()
	_, claimed := g.claims[bucket]
	listed, numbered := g.buckets[bucket] != nil, g.numbers[bucket] != nil
	g.mu.Unlock()
	if claimed && !numbered {
		if g.cfg.Dropped != nil {
			if err := g.cfg.Dropped(bucket); err != nil {
				return false
			}
		}
		if listed {
			if ae := g.commitTaking(ctx, []record{{Op: opGiven, Bucket: bucket}}); ae != nil {
				if ctx.Err() == nil {
					g.log.Warn("what was made here of a bucket this device did not take in the end is not removed for good yet; nothing is answered for it, and the claim is given up once it is", "err", ae.Message)
				}
				return false
			}
		}
	}
	g.mu.Lock()
	if _, ok := g.claims[bucket]; ok {
		delete(g.claims, bucket)
		g.standGen++
	}
	g.mu.Unlock()
	g.log.Info("this device gave up its claim to a bucket")
	if err := g.publish(ctx); err != nil && ctx.Err() == nil {
		g.log.Warn("the root that says a claim was given up did not reach a majority; it is written again", "err", err)
	}
	return true
}

// regainAfter is how long a bucket that this device gave up stays with
// nobody ahead of it, neither keeping nor claiming, before the device
// takes it again: the device that claimed it gave way to another, or
// gave up.
var regainAfter = 90 * time.Second

// tick is what a device with a bucket that has a number does without
// being asked: it finishes what its root said, writes again a root that
// missed its majority, reads the roots, and for a bucket it gave up
// follows the device that took it, and stands by for it from then on,
// or, when none did, takes it again.
func (g *Gateway) tick(ctx context.Context) {
	if g.cfg.Seat || !g.isLoaded() {
		return
	}
	// Who a bucket is shared with and lent to changes outside the
	// gateway, and so does the device this one is attached to for a
	// bucket it stands by for: the root is written again when it says
	// otherwise.
	g.mu.Lock()
	says := len(g.numbers)+len(g.standby) > 0
	g.mu.Unlock()
	if says {
		stand, _ := g.standing()
		g.mu.Lock()
		if g.sureGen == g.standGen && sumOf(stand) != g.sureSum {
			g.standGen++
		}
		g.mu.Unlock()
	}
	g.mu.Lock()
	idle := len(g.numbers)+len(g.claims) == 0 && g.sureGen == g.standGen
	g.mu.Unlock()
	if idle {
		return
	}
	if err := g.resume(ctx); err != nil {
		if ctx.Err() == nil {
			g.log.Info("what this device's root said of its buckets at the start is not finished yet; nothing is answered for a bucket that has a number until it is", "err", err)
		}
		return
	}
	if err := g.publish(ctx); err != nil {
		if ctx.Err() == nil {
			g.log.Info("a root that says whose a bucket is did not reach a majority; it is written again", "err", err)
		}
		return
	}
	g.mu.Lock()
	claims := make([]string, 0, len(g.claims))
	for name := range g.claims {
		claims = append(claims, name)
	}
	any := len(g.numbers) > 0
	g.mu.Unlock()
	// A claim that stood, because the roots could not be read then.
	sort.Strings(claims)
	for _, name := range claims {
		g.taking.Lock()
		_, err := g.decide(ctx, name)
		g.taking.Unlock()
		if err != nil && !errors.Is(err, ErrOutrun) && ctx.Err() == nil {
			g.log.Info("a claim to a bucket is not decided yet", "err", err)
		}
	}
	if !any {
		return
	}
	// The roots are read while nothing asks, so that a request finds a
	// reading that is fresh, and a bucket another device claims is given
	// up without a request.
	if _, err := g.checked(ctx, readFresh*2/3); err != nil {
		return
	}
	g.mu.Lock()
	s := g.saw
	type gave struct {
		name  string
		n     int
		since time.Time
	}
	var given []gave
	for name, k := range g.numbers {
		if k.given {
			given = append(given, gave{name, k.n, k.since})
		}
	}
	g.mu.Unlock()
	if s == nil {
		return
	}
	for _, b := range given {
		of := g.shares(b.name)
		to, n, gone, ok := s.keeper(b.name, g.cfg.Device, of)
		switch {
		case ok && n > b.n && !gone:
			g.leave(ctx, b.name, to, s.waited(to, b.name))
		case s.ahead(b.name, b.n, g.cfg.Device, of) && g.cfg.Now().Sub(b.since) < 2*regainAfter:
			// Claimed, and not taken yet: the device that claims it is
			// given its time. A claim whose device went away with it is
			// passed by a later number.
		case g.cfg.Now().Sub(b.since) >= regainAfter:
			if _, err := g.Take(ctx, b.name); err != nil && ctx.Err() == nil {
				g.log.Info("a bucket this device gave up, which no device took, is not this device's again yet", "err", err)
			}
		}
	}
}

// leave is the end of a switch on the device that kept the bucket:
// another device keeps it now. Who it was shared with and lent to is
// forgotten here and this device attaches to that one, and then the
// bucket leaves this device's buckets. From the root that says so this
// device stands by for the bucket in its turn (standAgain): waited is
// the seconds the device that took it says it stood by with.
func (g *Gateway) leave(ctx context.Context, bucket string, to identity.Key, waited int) {
	if g.cfg.Left != nil {
		if err := g.cfg.Left(bucket, to); err != nil {
			g.log.Warn("a bucket another device took is still listed here, answered nothing: who it was shared with and lent to could not be forgotten", "err", err)
			return
		}
	}
	g.standAgain(bucket, to, waited)
	if ae := g.commitAll(ctx, []record{{Op: opGiven, Bucket: bucket}}); ae != nil {
		if ctx.Err() == nil {
			g.log.Info("a bucket another device took has not left this device's root yet", "err", ae.Message)
		}
		return
	}
	if after, ok := g.standsFor()[bucket]; ok {
		g.log.Info("a bucket of this device is kept by another device of the member now: this one is attached to it, and stands by for the bucket", "to", to.Short(), "after_s", after)
		return
	}
	g.log.Info("a bucket of this device is kept by another device of the member now, and this one is attached to it", "to", to.Short())
}

// standAgain has this device stand by for a bucket it is letting go to
// the device that took it, where it may (Config.Stand). It is put with
// what stands before the change that lets the bucket go is made, so the
// root that says the bucket left this device says, too, that the device
// stands by for it: an agent that stops between the two finds both in
// its root, or neither and the bucket still to let go. It is decided
// once for a bucket that was given up: a person who has the device
// stand by no longer is not overruled by a change that is made again.
func (g *Gateway) standAgain(bucket string, to identity.Key, waited int) {
	g.mu.Lock()
	k := g.numbers[bucket]
	_, stands := g.standby[bucket]
	decided := k == nil || k.again
	if k != nil {
		k.again = true
	}
	g.mu.Unlock()
	if decided || stands || g.cfg.Stand == nil {
		return
	}
	after, ok := g.cfg.Stand(bucket, to, waited)
	if !ok {
		return
	}
	if !g.fits(record{Op: opStands, Bucket: bucket, Part: after, Key: to.String()}) {
		g.log.Warn("another device took a bucket of this device, which does not stand by for it by itself: it has " + standFull)
		return
	}
	g.mu.Lock()
	g.standby[bucket] = after
	g.standGen++
	g.mu.Unlock()
}

// SwitchStatus is a bucket that has a number, or that this device
// stands by for, as Status gives it.
type SwitchStatus struct {
	Bucket string `json:"bucket"`
	// Number is the number this device keeps the bucket at, or kept it
	// at before it gave it up. Keeps says it keeps it now, and Given
	// that it gave it up and waits for the device that took it.
	Number int  `json:"number,omitempty"`
	Keeps  bool `json:"keeps,omitempty"`
	Given  bool `json:"given,omitempty"`
	// Unsure says that this device keeps the bucket by its own root and
	// has no reading of the roots to go by: it has not finished what its
	// root said at the start, or could not read them for whoFresh. It
	// answers nothing for the bucket meanwhile, and another device may
	// have taken it.
	Unsure bool `json:"unsure,omitempty"`
	// Claims is a number this device claims the bucket at and has not
	// made good.
	Claims int `json:"claims,omitempty"`
	// StandsBy says this device stands by for the bucket, and After
	// after how many seconds without an answer it takes it. Unheard
	// says that it stands by since the bucket was taken from it, and
	// that the device that took it has not answered it yet: it takes
	// the bucket by itself only once that device has.
	StandsBy bool `json:"stands_by,omitempty"`
	After    int  `json:"after,omitempty"`
	Unheard  bool `json:"unheard,omitempty"`
	// Counted is the devices the bucket was shared with and is not any
	// more, whose word about it this device goes by still, and
	// CountedEvery says that those are all of the member's: a device is
	// counted until this device has read that it does not claim the
	// bucket.
	Counted      []string `json:"counted,omitempty"`
	CountedEvery bool     `json:"counted_every,omitempty"`
	// EveryCounts says that this device goes by every device of the
	// member for the bucket, as before the rule of whose word counts:
	// the root of the device that keeps it does not say yet that the
	// bucket is held to the devices it is shared with. That device runs
	// an earlier release, or has come from one and has not read the
	// roots since.
	EveryCounts bool `json:"every_counts,omitempty"`
	// Standbys is the devices that stood by for the bucket when the
	// roots were last read, of those this device goes by for it, and
	// Read when that was.
	Standbys []string  `json:"standbys,omitempty"`
	Read     time.Time `json:"read,omitzero"`
}

// switchStatus is the buckets of the switch for a status.
func (g *Gateway) switchStatus() []SwitchStatus {
	g.mu.Lock()
	by := map[string]*SwitchStatus{}
	get := func(name string) *SwitchStatus {
		if by[name] == nil {
			by[name] = &SwitchStatus{Bucket: name}
		}
		return by[name]
	}
	blind := !g.resumed || g.sureAt.IsZero() || g.cfg.Now().Sub(g.sureAt) >= whoFresh
	for name, k := range g.numbers {
		st := get(name)
		st.Number, st.Keeps, st.Given = k.n, !k.given, k.given
		st.Unsure = st.Keeps && blind
		st.EveryCounts = !k.inForce
	}
	for name, n := range g.claims {
		get(name).Claims = n
	}
	for name, n := range g.standby {
		st := get(name)
		st.StandsBy, st.After = true, n
	}
	saw := g.saw
	g.mu.Unlock()
	// The devices that stand by are those this device goes by for the
	// bucket: its lists are asked without the lock.
	out := make([]SwitchStatus, 0, len(by))
	for _, st := range by {
		if saw != nil {
			if of, ok := g.circleOf(saw, st.Bucket); ok {
				for _, d := range saw.standers(st.Bucket, of) {
					st.Standbys = append(st.Standbys, d.String())
				}
				if st.Number == 0 {
					// A bucket of another device: by what the roots
					// said when they were last read.
					_, numbered := saw.most(st.Bucket, g.cfg.Device, of)
					st.EveryCounts = numbered && !of.strict
				}
			}
			st.Read = saw.began
		}
		out = append(out, *st)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Bucket < out[j].Bucket })
	return out
}

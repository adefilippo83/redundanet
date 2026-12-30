package s3

import (
	"context"
	"errors"
	"sort"
	"strings"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// Seats is the book of the seats this device lends (RFC 0005), as the
// interface asks it. A bucket is shared with a seat by lending, and in no
// other way: what `share` wrote in s3-shared.json says nothing of a seat,
// so an agent from before seats, were the device put back to it, shares
// nothing with one.
type Seats interface {
	// Lent reports whether a seat is lent now, and with the bucket, and
	// in the same answer whether it was lent to read only. It is asked
	// with the certificate of the connection the question came on: a
	// seat that ends (RFC 0007) is lent with what its issuer is.
	Lent(seat *identity.SignedCertificate, bucket string) (lent, readOnly bool)
	// ReadOnly is the names seats are lent under now to read only.
	ReadOnly() map[string]bool
	// Issuers is the names that are lent now to an issuer, which signs
	// the seats.
	Issuers() map[string]bool
	// Lendings is the seats that are lent now: by bucket, then by the
	// name they were lent under.
	Lendings() map[string]map[string][]identity.Key
	// Forget is told of a bucket of this device that is being deleted,
	// before it is: no seat is lent with it from then on, and it
	// answers the seats that were. An error is a book that could not be
	// written, or that does not read: the bucket is then not deleted.
	Forget(bucket string) ([]identity.Key, error)
	// Issued is the issuers that are lent now with a bucket, as a root
	// carries them for the device that takes the bucket (RFC 0007).
	Issued(bucket string) []Carried
	// Adopt is told of a bucket this device is taking from the device
	// that kept it, with the issuers that device had lent it to: they
	// are lent with it here from then on. An error is a book that could
	// not be written, does not read, or holds one of them otherwise:
	// the bucket is then not taken.
	Adopt(bucket string, issued []Carried) error
}

// lent says whether a seat is answered for a bucket, and whether only
// what it reads: the one place the interface asks.
func (s *Service) lent(seat *identity.SignedCertificate, bucket string) (lent, readOnly bool) {
	if s.cfg.Seats == nil {
		return false, false
	}
	return s.cfg.Seats.Lent(seat, bucket)
}

// namedBy is the key the book names a seat by: the seat's own, or for a
// seat that ends (RFC 0007) its issuer's, which is what a lending is
// ended by and what is counted, however many devices the issuer signed
// for.
func namedBy(c *identity.SignedCertificate) identity.Key {
	if c.Ends() {
		return c.Certificate.Issuer
	}
	return c.Certificate.Device
}

// reads says whether a question changes nothing: what a seat that was
// lent to read only is answered. The list is of what reads, so that a
// question this version does not know is not such a seat's.
func reads(op string) bool {
	switch op {
	case askEntry, askList, askUpload, askWho:
		return true
	}
	return false
}

// Keeps answers nil when this device keeps the bucket and answers other
// devices for it, and otherwise why not: what a seat is lent with.
func (s *Service) Keeps(ctx context.Context, bucket string) error {
	if !bucketName.MatchString(bucket) {
		return errors.New(badName)
	}
	if s.cfg.NoRemote {
		return errors.New("this device was started with --no-remote: it answers no other device, and so keeps no bucket for a seat")
	}
	// Not while a bucket is being removed (removing).
	s.rm.RLock()
	defer s.rm.RUnlock()
	g, err := s.own(ctx)
	if err != nil {
		return err
	}
	if g.bucket(bucket) == nil {
		if s.keeperOf(bucket) != nil {
			return errors.New("another device keeps that bucket, and this one is attached to it: a seat is lent by the device that keeps the bucket")
		}
		return errors.New("this device has no bucket of that name: redundanet s3 status lists its buckets")
	}
	if k := g.keepingOf(bucket); k != nil && k.given {
		return errors.New("another device of yours is taking that bucket, or has taken it: a seat is lent by the device that keeps the bucket")
	}
	if g.halfTaken(bucket) {
		return errors.New("this device is taking that bucket from the device that kept it, and not all of it is here yet: a seat is lent once it is")
	}
	return nil
}

// The book of seats asks Room by this name and form (roomed in
// internal/seat): another form would be asked nothing, and say nothing.
var _ interface {
	Room(context.Context, string) error
} = (*Service)(nil)

// Room says whether this device's root can say, for a device that takes
// the bucket, that one more issuer is lent with it: nil for a bucket
// that has no number, which says nothing of its lendings in a root. The
// book of seats asks it before a bucket is lent to an issuer.
func (s *Service) Room(ctx context.Context, bucket string) error {
	g, err := s.own(ctx)
	if err != nil {
		return err
	}
	if g.keepingOf(bucket) == nil {
		return nil
	}
	// As long as a lending's record gets.
	rec, err := lentRecord(bucket, Carried{Issuer: s.cfg.Device, Name: strings.Repeat("n", 63), Serial: 1 << 62, Hours: 168,
		Made: s.cfg.Now(), Lent: s.cfg.Now(), Ends: s.cfg.Now()})
	if err != nil {
		return err
	}
	if !g.fits(rec) {
		return errNoRoom
	}
	return nil
}

// Unseat ends the questions of these seats that are being answered: the
// seats were ended, and are answered nothing from that moment. A key is
// a seat's, or an issuer's for every seat it signed (namedBy).
func (s *Service) Unseat(seats []identity.Key) {
	gone := map[identity.Key]bool{}
	for _, k := range seats {
		gone[k] = true
	}
	s.smu.Lock()
	defer s.smu.Unlock()
	ended := 0
	for _, a := range s.asking {
		if a.seat && gone[a.who] {
			a.ended = true
			a.cancel()
			ended++
		}
	}
	for _, by := range s.counts {
		for k := range by {
			if gone[k] {
				delete(by, k)
			}
		}
	}
	s.log.Info("seats were ended, and are answered nothing", "seats", len(seats), "questions_ended", ended)
}

// LentStatus is the seats a bucket is lent with under one name, as Status
// gives them, with what they asked since the agent started.
type LentStatus struct {
	Bucket string `json:"bucket"`
	Name   string `json:"name"`
	Seats  int    `json:"seats"`
	// ReadOnly says the seats read the bucket and change nothing in it.
	ReadOnly bool `json:"read_only,omitempty"`
	// Issuer says the name is lent to an issuer, which signs the seats:
	// how many they are is not known here, and Seats is 0.
	Issuer    bool  `json:"issuer,omitempty"`
	Questions int64 `json:"questions"`
	Changes   int64 `json:"changes"`
}

// lentStatus is the lendings for a status.
func (s *Service) lentStatus() []LentStatus {
	if s.cfg.Seats == nil {
		return nil
	}
	var out []LentStatus
	lend := s.cfg.Seats.Lendings()
	only := s.cfg.Seats.ReadOnly()
	issuers := s.cfg.Seats.Issuers()
	s.smu.Lock()
	for bucket, names := range lend {
		for name, seats := range names {
			ls := LentStatus{Bucket: bucket, Name: name, Seats: len(seats), ReadOnly: only[name]}
			if issuers[name] {
				ls.Issuer, ls.Seats = true, 0
			}
			for _, k := range seats {
				if c := s.counts[bucket][k]; c != nil {
					ls.Questions += c.Questions
					ls.Changes += c.Changes
				}
			}
			out = append(out, ls)
		}
	}
	s.smu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].Bucket != out[j].Bucket {
			return out[i].Bucket < out[j].Bucket
		}
		return out[i].Name < out[j].Name
	})
	return out
}

package seat

import (
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// Carried is a lending to an issuer as the root of the device that
// keeps a bucket carries it, for the device that takes the bucket (RFC
// 0007, "Several devices that keep"): the seats that issuer signs are
// lent with the bucket by whichever device keeps it. A seat that does
// not end is not carried: it is the one device's that made it.
type Carried struct {
	Issuer identity.Key
	// Name is what the lending was noted under on the device that
	// appointed the issuer.
	Name string
	// Serial is the appointment's, and Hours the longest a seat the
	// issuer signs lasts.
	Serial uint64
	Hours  int
	// Made is when the issuer was appointed, Lent when the lending was
	// noted, and Ends when the appointment ends, zero for one that does
	// not.
	Made, Lent, Ends time.Time
	// ReadOnly says the issuer's seats read the bucket and change
	// nothing in it.
	ReadOnly bool
}

// Issued is the issuers that are lent now with a bucket, in the order
// of their keys.
func (b *Book) Issued(bucket string) []Carried {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.unread != "" {
		return nil
	}
	var out []Carried
	for _, e := range b.seats {
		if e.Issuer == nil || e.state() != Lent {
			continue
		}
		for _, bk := range e.Buckets {
			if bk == bucket {
				out = append(out, Carried{Issuer: e.key, Name: e.Name, Serial: e.Issuer.Serial, Hours: e.Issuer.Hours,
					Made: e.Made, Lent: e.Lent, Ends: e.Issuer.Ends, ReadOnly: e.ReadOnly})
				break
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Issuer.String() < out[j].Issuer.String() })
	return out
}

// Adopt is for a bucket this device is taking from the device that kept
// it, and is asked before the bucket is this device's: the issuers that
// device had lent it to are lent with it here from then on, each under
// the appointment the other device's root named.
//
// An issuer this book ended is not lent again, whatever another
// device's root says: it is left out, and the bucket is taken without
// it. An issuer the book holds otherwise, as a seat, under another
// appointment or to read where the root says to write, is an error, and
// so is a book that does not read or could not be written: the bucket
// is not taken then.
func (b *Book) Adopt(bucket string, issued []Carried) error {
	if len(issued) == 0 {
		return nil
	}
	if !bucketName.MatchString(bucket) {
		return errors.New("a bucket of no bucket's name")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.unread != "" {
		return errors.New(b.unread)
	}
	self := b.cfg.Self
	next := b.copyAll()
	changed, skipped := 0, 0
	for _, c := range issued {
		switch {
		case c.Issuer.IsZero() || c.Issuer == self.Device:
			return errors.New("the root of the device that kept the bucket names an issuer that is none")
		case c.Serial == 0 || c.Hours < 1 || c.Hours > identity.MaxSeatHours:
			return errors.New("the root of the device that kept the bucket names an issuer with an appointment that is none")
		}
		var have *entry
		for _, e := range next {
			if e.key == c.Issuer {
				have = e
				break
			}
		}
		if have != nil {
			switch {
			case have.Issuer == nil:
				return errors.New("the book of seats holds as a seat a key that the device that kept the bucket lent it to as an issuer")
			case have.state() == Ended:
				// Ended here, and never lent again.
				skipped++
				continue
			case have.Issuer.Serial != c.Serial:
				return errors.New("the book of seats holds an issuer under another appointment than the device that kept the bucket lent the bucket to")
			case have.state() != Lent || have.ReadOnly != c.ReadOnly:
				return errors.New("the book of seats holds an issuer otherwise than the device that kept the bucket lent the bucket to it")
			}
			with := false
			for _, bk := range have.Buckets {
				with = with || bk == bucket
			}
			if !with {
				have.Buckets = append(have.Buckets, bucket)
				sort.Strings(have.Buckets)
				changed++
			}
			continue
		}
		if len(next) >= MaxSeats {
			return fmt.Errorf("a device keeps at most %d seats and issuers: the ended ones leave when they are revoked (redundanet seats revoke)", MaxSeats)
		}
		name := c.Name
		if !lendName.MatchString(name) {
			name = "taken"
		}
		// A name is one lending's: another that has it here keeps it.
		for _, e := range next {
			if e.Name == name && e.state() == Lent {
				short := "-" + c.Issuer.Short()
				if len(name)+len(short) > 63 {
					name = name[:63-len(short)]
				}
				name += short
				break
			}
		}
		next = append(next, &entry{Device: c.Issuer.String(), Made: c.Made.UTC(), Name: name, Buckets: []string{bucket}, ReadOnly: c.ReadOnly,
			Lent: c.Lent.UTC(), Issuer: &appointed{Serial: c.Serial, Hours: c.Hours, Ends: c.Ends}, key: c.Issuer})
		changed++
	}
	if changed > 0 {
		if err := b.save(next); err != nil {
			return fmt.Errorf("the book of seats could not be written: %w", err)
		}
	}
	b.log.Info("issuers came with a bucket this device took from the device that kept it", "lent", changed, "ended_here_and_left_out", skipped)
	return nil
}

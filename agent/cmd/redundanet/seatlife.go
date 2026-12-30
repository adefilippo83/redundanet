package main

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// seatLife is a seat that ends (RFC 0007) on the device that runs on
// it. The device asks its issuer for another certificate at half of the
// seat's life, with the key it has, and goes on asking while the issuer
// does not answer. What it holds is the certificate it has now: what it
// presents on the connections it makes from then on, and what the
// objects it signs carry.
//
// The identity file keeps the certificate the device took at its first
// start: an identity is written where the list says and nowhere else,
// so a certificate signed again is in memory, and an agent that starts
// with a certificate that is past half of its life asks before it
// connects.
type seatLife struct {
	from    *seatFrom
	dev     *identity.DeviceKey
	network string
	member  identity.Key
	keeper  identity.Key
	log     *slog.Logger
	now     func() time.Time

	cur atomic.Pointer[identity.SignedCertificate]
	// took, when set, is told each certificate the issuer signed, and
	// stood the devices the issuer says stand by for the one that keeps
	// the buckets (RFC 0007), each time it answers.
	took  func(*identity.SignedCertificate)
	stood func([]identity.Key)
	// named is what the issuer last said stands by, for a stood that is
	// set after the first answer.
	named atomic.Pointer[[]identity.Key]
}

// standbysOf is the devices an issuer's answer names beside the one
// that keeps the buckets: the ones that stand by for it.
func standbysOf(keepers []identity.Key, keeper, self identity.Key) []identity.Key {
	var out []identity.Key
	seen := map[identity.Key]bool{keeper: true, self: true}
	for _, k := range keepers {
		if !k.IsZero() && !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	return out
}

// newSeatLife is the life of the seat a device runs on, from the
// certificate of its identity file. from is nil for an agent that was
// not told its issuer: it asks nobody, and its seat ends at its hour.
func newSeatLife(from *seatFrom, dev *identity.DeviceKey, st *identity.State, keeper identity.Key, lg *slog.Logger) (*seatLife, error) {
	c := &st.Certificate
	if !c.Seat() || !c.Ends() {
		return nil, errors.New("this device's certificate is no seat that ends")
	}
	if from != nil && from.issuer != c.Certificate.Issuer {
		return nil, errors.New("--issuer names " + from.issuer.Short() + ", and this device runs on a seat that " + c.Certificate.Issuer.Short() + " signed: a device asks the issuer of its seat and no other")
	}
	l := &seatLife{from: from, dev: dev, network: st.Network, member: st.Member, keeper: keeper, log: lg, now: time.Now}
	l.cur.Store(c)
	return l, nil
}

// Certificate is the certificate the device has now.
func (l *seatLife) Certificate() *identity.SignedCertificate { return l.cur.Load() }

// Ended reports whether the seat the device has now has ended.
func (l *seatLife) Ended() bool { return l.cur.Load().Ended(l.now()) }

// due is when the device asks for another: at half of the life of the
// one it has.
func (l *seatLife) due() time.Time {
	c := l.cur.Load().Certificate
	return c.IssuedAt.Add(c.EndsAt.Sub(c.IssuedAt) / 2)
}

// ask asks the issuer once, and takes what it answers when that is a
// seat of this device's member and network that ends later than the one
// it has.
func (l *seatLife) ask(ctx context.Context) error {
	if l.from == nil {
		return errors.New("the agent was not told its issuer (--seat-from and --issuer)")
	}
	got, err := l.from.ask(ctx, l.dev, l.now())
	if err != nil {
		return err
	}
	c := got.Certificate.Certificate
	switch {
	case c.Network != l.network:
		return errors.New("the issuer answered a seat of another network")
	case c.Member != l.member:
		return errors.New("the issuer answered a seat of another member")
	}
	// Who keeps the buckets, and who stands by, is what the issuer says
	// now, whether or not the seat it signed is a later one.
	kept := false
	for _, k := range got.Keepers {
		kept = kept || k == l.keeper
	}
	if !kept {
		l.log.Warn("the issuer names other devices that keep the buckets than the one this device took its seat with: it goes on asking the one it has", "kept_by", l.keeper.Short())
	} else {
		keys := standbysOf(got.Keepers, l.keeper, l.dev.ID())
		l.named.Store(&keys)
		if l.stood != nil {
			l.stood(keys)
		}
	}
	have := l.cur.Load()
	if !c.EndsAt.After(have.Certificate.EndsAt) {
		// Nothing gained: the issuer's appointment ends, or it was asked
		// twice in a second.
		return nil
	}
	l.cur.Store(got.Certificate)
	l.log.Info("this device's seat was signed again", "device", l.dev.ID().Short(), "ends", c.EndsAt.UTC().Format(time.RFC3339))
	if l.took != nil {
		l.took(got.Certificate)
	}
	return nil
}

// atStart asks before the agent connects, when the certificate of the
// identity file is past half of its life: it is the one the device took
// at its first start, and an agent that started again since has had
// others. It tries for a short while and then lets the agent start: run
// goes on asking.
func (l *seatLife) atStart(ctx context.Context) {
	if l.from == nil {
		l.log.Warn("this device runs on a seat that ends, and the agent was not told its issuer (--seat-from and --issuer): it asks for no other, and the S3 interface answers 503 from the seat's end",
			"ends", l.cur.Load().Certificate.EndsAt.UTC().Format(time.RFC3339))
		return
	}
	if l.now().Before(l.due()) {
		return
	}
	// One try, and a short one: the agent goes on with the seat it has
	// and asks again as it runs. A start is not held up for an issuer
	// that does not answer, least of all the start of an update's
	// candidate, which has two minutes to show that it is healthy.
	actx, cancel := context.WithTimeout(ctx, startAsk)
	err := l.ask(actx)
	cancel()
	if err != nil {
		l.said(err)
	}
}

// startAsk is how long the agent waits for its issuer before it
// connects, at a start with a seat that is past half of its life.
var startAsk = 10 * time.Second

func (l *seatLife) said(err error) {
	ends := l.cur.Load().Certificate.EndsAt.UTC().Format(time.RFC3339)
	if l.Ended() {
		l.log.Error("this device's seat has ended and its issuer gave it no other: the storage servers refuse it, and the S3 interface answers 503 until the issuer does", "ended", ends, "err", err)
		return
	}
	l.log.Warn("the issuer gave this device no other seat: it goes on with the one it has, and asks again", "ends", ends, "err", err)
}

// run asks at half of each seat's life until ctx ends. While the issuer
// does not answer it asks again, sooner at first.
func (l *seatLife) run(ctx context.Context) {
	if l.from == nil {
		return
	}
	sleep := func(d time.Duration) bool {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(d):
			return true
		}
	}
	const first, most = 15 * time.Second, 5 * time.Minute
	wait := first
	for {
		if d := l.due().Sub(l.now()); d > 0 {
			if !sleep(d) {
				return
			}
			continue
		}
		actx, cancel := context.WithTimeout(ctx, time.Minute)
		err := l.ask(actx)
		cancel()
		if ctx.Err() != nil {
			return
		}
		if err == nil && l.now().Before(l.due()) {
			wait = first
			continue
		}
		if err != nil {
			l.said(err)
		}
		// No other seat, or one that is past its half already: not
		// asked again at once.
		if !sleep(wait) {
			return
		}
		if wait *= 2; wait > most {
			wait = most
		}
	}
}

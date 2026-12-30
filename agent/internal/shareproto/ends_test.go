package shareproto

import (
	"errors"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/object"
)

// Admit is the test policy's word on a seat that is connected: what the
// test set, or the seat's own end.
func (p *policy) Admit(peer identity.Peer) error {
	p.mu.Lock()
	admit := p.admit
	p.mu.Unlock()
	if admit != nil {
		return admit(peer)
	}
	if peer.Certificate.Ended(time.Now()) {
		return errors.New("the seat has ended")
	}
	return nil
}

// EndSeats keeps what a peer delivered, as the agent's policy does.
func (p *policy) EndSeats(r *identity.SignedSeatsEnded) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ended = append(p.ended, r)
	return nil
}

// endingSeatOf is a seat that an issuer of the member signed, for life.
func endingSeatOf(t *testing.T, m *member, life time.Duration) (*member, [32]byte) {
	t.Helper()
	issuer, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	ap, err := identity.Appoint(m.seed, identity.Appointment{Network: "testnet", Issuer: issuer.ID(), Serial: 21, IssuedAt: time.Now().Add(-time.Hour), SeatHours: 24})
	if err != nil {
		t.Fatal(err)
	}
	dev, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	cert, err := identity.IssueSeat(issuer, ap, dev.ID(), time.Now(), life)
	if err != nil {
		t.Fatal(err)
	}
	tlsID, err := identity.NewTLSIdentity(dev, cert)
	if err != nil {
		t.Fatal(err)
	}
	var own [32]byte
	copy(own[:], dev.Seed())
	own[0] ^= 0x5a
	return &member{seed: m.seed, key: m.key, dev: dev, cert: cert, tls: tlsID}, own
}

func noLongerAdmitted(err error) bool {
	var se *StatusError
	return errors.As(err, &se) && se.Status == StatusRefused && se.Message == seatEnded
}

// A storage server holds a seat to its end at every request (RFC 0007),
// on the connection the seat made while it was good. What the seat stored
// before stays, and the member's devices read it after.
func TestAStorageServerHoldsASeatToItsEnd(t *testing.T) {
	w := newWorld(t)
	server := w.server.dev.ID()
	alice := newMember(t, 2, identity.RoleClient)
	w.pol.mu.Lock()
	w.pol.active[alice.key] = true
	w.pol.mu.Unlock()
	laptop, lctx, _ := client(t, w, alice)

	seat, own := endingSeatOf(t, alice, 4*time.Second)
	ends := seat.cert.Certificate.EndsAt
	sc, sctx := as(t, w, seat)
	o := encodeOwn(t, seat, own, 2*8192+9, 6)
	si := o.sd.Descriptor.StorageIndex
	if o.sd.Descriptor.Version != object.DescriptorOwnKey || !o.sd.Certificate.Ends() {
		t.Fatal("the object is not one a seat that ends signed")
	}
	if err := put(t, sctx, sc, server, o, 0); err != nil {
		t.Fatalf("a seat that has not ended stores a share: %v", err)
	}
	if p, err := sc.Has(sctx, server, alice.key, si); err != nil || p == nil || len(p.Complete) != 1 {
		t.Fatalf("a seat that has not ended asks: %+v %v", p, err)
	}

	time.Sleep(time.Until(ends) + 200*time.Millisecond)
	// The same connection, after the hour.
	if err := put(t, sctx, sc, server, o, 1); !noLongerAdmitted(err) {
		t.Fatalf("a seat that ended stored a share: %v", err)
	}
	if _, err := sc.Has(sctx, server, alice.key, si); !noLongerAdmitted(err) {
		t.Fatalf("a seat that ended was answered: %v", err)
	}
	// What it stored is there, for the member's laptop, and its
	// descriptor holds with no look at the clock.
	p, err := laptop.Has(lctx, server, alice.key, si)
	if err != nil || p == nil || len(p.Complete) != 1 || p.Owner != alice.key {
		t.Fatalf("the laptop asks about the seat's object after the seat ended: %+v %v", p, err)
	}
	if err := o.sd.Verify("testnet"); err != nil {
		t.Fatalf("the descriptor a seat signed, read after its end: %v", err)
	}
	// The laptop brings the other share of the object the seat signed:
	// what was signed while the seat was good is the member's object.
	if err := put(t, lctx, laptop, server, o, 1); err != nil {
		t.Fatalf("a device of the member stores a share of the seat's object after the seat ended: %v", err)
	}

	// The server asks its policy, and not the certificate alone: a seat
	// that has hours left is refused the moment the policy says so, which
	// is how a revoked issuer and a member's word that seats are ended
	// reach a connection that is up.
	long, lown := endingSeatOf(t, alice, time.Hour)
	lc, lcctx := as(t, w, long)
	lo := encodeOwn(t, long, lown, 8192+3, 7)
	if err := put(t, lcctx, lc, server, lo, 0); err != nil {
		t.Fatal(err)
	}
	w.pol.mu.Lock()
	w.pol.admit = func(p identity.Peer) error {
		if p.Device == long.dev.ID() {
			return errors.New("its issuer is revoked")
		}
		return nil
	}
	w.pol.mu.Unlock()
	if err := put(t, lcctx, lc, server, lo, 1); !noLongerAdmitted(err) {
		t.Fatalf("a seat the policy no longer admits stored a share: %v", err)
	}
	// A device that is no seat is not asked.
	w.pol.mu.Lock()
	w.pol.admit = func(identity.Peer) error { return errors.New("nobody") }
	w.pol.mu.Unlock()
	if _, err := laptop.Has(lctx, server, alice.key, si); err != nil {
		t.Fatalf("a laptop was held to a seat's rule: %v", err)
	}
}

// A member's word that its seats are ended reaches a storage server as a
// revocation does: any device that may ask at all brings it, the record
// carries its own proof, and a seat and a storage node without the key
// bring none.
func TestAStorageServerTakesTheRecordThatEndsSeats(t *testing.T) {
	w := newWorld(t)
	server := w.server.dev.ID()
	alice := newMember(t, 2, identity.RoleClient)
	bob := newMember(t, 3, identity.RoleClient)
	stranger := newMember(t, 4, identity.RoleClient)
	w.pol.mu.Lock()
	w.pol.active[alice.key], w.pol.active[bob.key] = true, true
	w.pol.mu.Unlock()
	laptop, lctx, _ := client(t, w, alice)
	bobs, bctx, _ := client(t, w, bob)
	end := func(m *member, network string) *identity.SignedSeatsEnded {
		r, err := identity.EndSeats(m.seed, identity.SeatsEnded{Network: network, Before: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	kept := func() int {
		w.pol.mu.Lock()
		defer w.pol.mu.Unlock()
		return len(w.pol.ended)
	}
	if err := laptop.EndSeats(lctx, server, end(alice, "testnet")); err != nil {
		t.Fatalf("the member's own device brings the record: %v", err)
	}
	// Another member's device may carry it: the proof is in the record.
	if err := bobs.EndSeats(bctx, server, end(alice, "testnet")); err != nil {
		t.Fatalf("another member's device brings the record: %v", err)
	}
	if kept() != 2 {
		t.Fatalf("%d records reached the policy", kept())
	}
	bad := end(alice, "testnet")
	bad.SeatsEnded.Before = bad.SeatsEnded.Before.Add(time.Hour)
	for name, r := range map[string]*identity.SignedSeatsEnded{
		"a record that was changed":               bad,
		"a record for another network":            end(alice, "othernet"),
		"a record of a member that is not listed": end(stranger, "testnet"),
	} {
		if err := laptop.EndSeats(lctx, server, r); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
	if err := laptop.EndSeats(lctx, server, nil); !refusedWith(err, StatusBad, "without a record") {
		t.Fatalf("a request with no record: %v", err)
	}
	if kept() != 2 {
		t.Fatalf("%d records reached the policy after the refusals", kept())
	}
	// A seat and a storage node that holds no key bring nothing in the
	// member's name.
	seat, _ := seatOf(t, alice)
	sc, sctx := as(t, w, seat)
	if err := sc.EndSeats(sctx, server, end(alice, "testnet")); !notASeats(err) {
		t.Fatalf("a seat brought the record: %v", err)
	}
	node := newMember(t, 2, identity.RoleStorage, identity.RoleKeyless)
	nc, nctx := as(t, w, node)
	if err := nc.EndSeats(nctx, server, end(alice, "testnet")); !refusedWith(err, StatusRefused, keylessRefused) {
		t.Fatalf("a storage node without the key brought the record: %v", err)
	}
	if kept() != 2 {
		t.Fatalf("%d records reached the policy", kept())
	}
}

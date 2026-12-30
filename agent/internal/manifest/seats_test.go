package manifest

import (
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// What a seat is held to at the door beside what every device is (RFC
// 0007): one that ends has not ended and its issuer is not revoked, and
// no seat was made before the moment its member ended its seats at.
func TestASeatAtTheDoor(t *testing.T) {
	f := newFixture(t)
	m := mustParse(t, f.yaml(t, func(*string) {}))
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	newPolicy := func() *Policy {
		p := NewPolicy(m, nil)
		p.Now = func() time.Time { return now }
		return p
	}
	key := func() *identity.DeviceKey {
		k, err := identity.NewDeviceKey()
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	appoint := func(issuer identity.Key, serial uint64, at time.Time) *identity.SignedAppointment {
		a, err := identity.Appoint(f.alice, identity.Appointment{Network: "testnet", Issuer: issuer, Serial: serial, IssuedAt: at, SeatHours: 24})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	peer := func(sc *identity.SignedCertificate) identity.Peer {
		return identity.Peer{Device: sc.Certificate.Device, Member: sc.Certificate.Member, Certificate: sc}
	}
	issuer := key()
	ap := appoint(issuer.ID(), 7, now.Add(-time.Hour))
	seat := func(is *identity.DeviceKey, a *identity.SignedAppointment, at time.Time) identity.Peer {
		sc, err := identity.IssueSeat(is, a, key().ID(), at, 24*time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		return peer(sc)
	}
	made := func(roles []string, at time.Time, serial uint64) identity.Peer {
		sc, err := identity.Issue(f.alice, identity.Certificate{Network: "testnet", Device: key().ID(), Roles: roles, IssuedAt: at, Serial: serial})
		if err != nil {
			t.Fatal(err)
		}
		return peer(sc)
	}
	refused := func(p *Policy, who identity.Peer, why string) {
		t.Helper()
		err := p.Allow(who)
		if err == nil {
			t.Fatalf("admitted, and should be refused: %s", why)
		}
		if !strings.Contains(err.Error(), why) {
			t.Fatalf("refused for another reason than %q: %v", why, err)
		}
	}

	// It ends at its hour, and not a second before.
	p := newPolicy()
	s := seat(issuer, ap, now)
	if err := p.Allow(s); err != nil {
		t.Fatalf("a seat that has not ended: %v", err)
	}
	if err := p.AllowAt(s, now.Add(24*time.Hour-time.Second)); err != nil {
		t.Fatalf("a second before its end: %v", err)
	}
	if err := p.AllowAt(s, now.Add(24*time.Hour)); err == nil || !strings.Contains(err.Error(), "has ended") {
		t.Fatalf("at its end: %v", err)
	}
	now = now.Add(25 * time.Hour)
	refused(p, s, "has ended")
	if err := p.MayWrite(s); err == nil {
		t.Fatal("a seat that ended may write")
	}
	// A clock that is behind the manifest's signature is not believed.
	now = now.Add(-72 * time.Hour)
	if err := p.Allow(s); err != nil {
		t.Fatalf("with a clock that is behind, and nothing to say so: %v", err)
	}
	p.SignedAt(now.Add(72 * time.Hour))
	refused(p, s, "has ended")
	// A device that does not end is asked nothing of the clock.
	laptop := made([]string{identity.RoleClient}, now.Add(-1000*time.Hour), 3)
	if err := p.Allow(laptop); err != nil {
		t.Fatal(err)
	}
	now = now.Add(72 * time.Hour)

	// One revocation ends an issuer: by the serial of its appointment, or
	// every appointment of the key.
	now = time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	other := key()
	otherAp := appoint(other.ID(), 8, now.Add(-time.Hour))
	again := appoint(issuer.ID(), 9, now.Add(-time.Minute))
	a, b, c, d := seat(issuer, ap, now), seat(issuer, ap, now), seat(other, otherAp, now), seat(issuer, again, now)
	revoke := func(device identity.Key, serial uint64) *identity.SignedRevocation {
		r, err := identity.Revoke(f.alice, identity.Revocation{Network: "testnet", Device: device, Serial: serial, RevokedAt: now})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	p = newPolicy()
	p.AddRevocation(revoke(issuer.ID(), 7))
	refused(p, a, "issuer")
	refused(p, b, "issuer")
	for _, ok := range []identity.Peer{c, d, laptop} {
		if err := p.Allow(ok); err != nil {
			t.Fatalf("refused by a revocation that does not name it: %v", err)
		}
	}
	p.AddRevocation(revoke(issuer.ID(), 0))
	refused(p, d, "issuer")
	if err := p.Allow(c); err != nil {
		t.Fatalf("a seat of another issuer: %v", err)
	}
	// One seat is ended by its own key, as a device is.
	p = newPolicy()
	p.AddRevocation(revoke(a.Device, 0))
	refused(p, a, "is revoked")
	if err := p.Allow(b); err != nil {
		t.Fatal(err)
	}

	// One record ends every seat made before a moment, and no other
	// device.
	end := func(seed identity.Seed, network string, before time.Time) *identity.SignedSeatsEnded {
		r, err := identity.EndSeats(seed, identity.SeatsEnded{Network: network, Before: before})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	oldSeat, newSeat := made([]string{identity.RoleSeat}, now.Add(-time.Hour), 4), made([]string{identity.RoleSeat}, now, 5)
	node := made([]string{identity.RoleStorage, identity.RoleKeyless}, now.Add(-time.Hour), 6)
	after := seat(issuer, appoint(issuer.ID(), 10, now), now)
	p = newPolicy()
	p.EndSeats(end(f.alice, "testnet", now))
	refused(p, oldSeat, "made before")
	refused(p, a, "made before")
	for _, ok := range []identity.Peer{newSeat, after, laptop, node} {
		if err := p.Allow(ok); err != nil {
			t.Fatalf("refused by the record, and was not made before as a seat: %v", err)
		}
	}
	// An earlier moment after a later one changes nothing, and a later
	// one does.
	p.EndSeats(end(f.alice, "testnet", now.Add(-48*time.Hour)))
	refused(p, oldSeat, "made before")
	p.EndSeats(end(f.alice, "testnet", now.Add(time.Second)))
	refused(p, newSeat, "made before")
	refused(p, after, "made before")
	// Another member's record, and another network's, end nothing of
	// this member's.
	p = newPolicy()
	p.EndSeats(end(f.bob, "testnet", now.Add(time.Hour)))
	p.EndSeats(end(f.alice, "othernet", now.Add(time.Hour)))
	for _, ok := range []identity.Peer{oldSeat, newSeat, a} {
		if err := p.Allow(ok); err != nil {
			t.Fatalf("a record of another member or network ended a seat: %v", err)
		}
	}
	// A record that was changed is none.
	bad := end(f.alice, "testnet", now)
	bad.SeatsEnded.Before = now.Add(time.Hour)
	p.EndSeats(bad)
	if err := p.Allow(newSeat); err != nil {
		t.Fatalf("a record that does not verify ended a seat: %v", err)
	}
}

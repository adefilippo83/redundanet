package membership

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
)

func seatPeer(t *testing.T, s identity.Seed, at time.Time, serial uint64) identity.Peer {
	t.Helper()
	d, _ := identity.NewDeviceKey()
	sc, err := identity.Issue(s, identity.Certificate{Network: "testnet", Device: d.ID(), Roles: []string{identity.RoleSeat}, IssuedAt: at, Serial: serial})
	if err != nil {
		t.Fatal(err)
	}
	return identity.Peer{Device: d.ID(), Member: s.MemberKey(), Certificate: sc}
}

func endSeats(t *testing.T, s identity.Seed, network string, before time.Time) *identity.SignedSeatsEnded {
	t.Helper()
	r, err := identity.EndSeats(s, identity.SeatsEnded{Network: network, Before: before})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// A member's word that every seat it made before a moment is ended is
// kept one for a member, the latest, through a restart and a new
// manifest, and is none of the member's revocations.
func TestTheRecordThatEndsSeatsIsKeptOneForAMember(t *testing.T) {
	w := newWorld(t)
	r := newRepo(t)
	r.publish(t, w.op, w.manifestYAML(1, false, w.op), time.Now())
	dir := t.TempDir()
	applied := 0
	m, err := Open(Config{DataDir: dir, Descriptor: w.descriptor(r), Fetch: fetchFrom(r), OnApply: func(*manifest.Manifest) { applied++ }})
	if err != nil {
		t.Fatal(err)
	}
	m.Refresh(context.Background())
	now := time.Now()
	old, fresh, laptop := seatPeer(t, w.alice, now.Add(-time.Hour), 7), seatPeer(t, w.alice, now.Add(time.Minute), 8), peerFor(t, w.alice, 9)
	for _, p := range []identity.Peer{old, fresh, laptop} {
		if err := m.Allow(p); err != nil {
			t.Fatal(err)
		}
	}
	was := applied
	if added, err := m.AddSeatsEnded(endSeats(t, w.alice, "testnet", now)); err != nil || !added {
		t.Fatalf("a record of a listed member: added %v, %v", added, err)
	}
	if applied != was+1 {
		t.Fatal("the policy changed and nobody was told: a seat that is connected would stay so")
	}
	if err := m.Allow(old); err == nil {
		t.Fatal("a seat made before the moment was admitted")
	}
	for _, p := range []identity.Peer{fresh, laptop} {
		if err := m.Allow(p); err != nil {
			t.Fatalf("refused, and was not a seat made before: %v", err)
		}
	}
	// The same record again, and one with an earlier moment, change
	// nothing; a later one does.
	for _, before := range []time.Time{now, now.Add(-24 * time.Hour)} {
		if added, err := m.AddSeatsEnded(endSeats(t, w.alice, "testnet", before)); err != nil || added {
			t.Fatalf("a record that names no later moment: added %v, %v", added, err)
		}
	}
	if added, err := m.AddSeatsEnded(endSeats(t, w.alice, "testnet", now.Add(time.Hour))); err != nil || !added {
		t.Fatalf("a record with a later moment: added %v, %v", added, err)
	}
	if err := m.Allow(fresh); err == nil {
		t.Fatal("a seat made before the later moment was admitted")
	}
	if got := m.SeatsEnded(); len(got) != 1 || !got[0].SeatsEnded.Before.Equal(now.Add(time.Hour).UTC().Truncate(time.Second)) {
		t.Fatalf("%d records kept for one member", len(got))
	}
	if len(m.Revocations()) != 0 || m.Status().Revocations != 0 {
		t.Fatal("the record counts as a revocation")
	}
	// Another network's is refused; a member the manifest does not list
	// is not kept; a changed record is refused.
	if _, err := m.AddSeatsEnded(endSeats(t, w.alice, "othernet", now.Add(2*time.Hour))); err == nil {
		t.Fatal("a record for another network was taken")
	}
	if added, err := m.AddSeatsEnded(endSeats(t, w.bob, "testnet", now)); err != nil || added {
		t.Fatalf("a record of a member the manifest does not list: added %v, %v", added, err)
	}
	bad := endSeats(t, w.alice, "testnet", now.Add(3*time.Hour))
	bad.SeatsEnded.Before = now.Add(4 * time.Hour)
	if _, err := m.AddSeatsEnded(bad); err == nil {
		t.Fatal("a record that does not verify was taken")
	}
	if got := m.SeatsEnded(); len(got) != 1 {
		t.Fatalf("%d records kept", len(got))
	}

	// After a restart, and after a new manifest.
	m2, err := Open(Config{DataDir: dir, Fetch: fetchFrom(r)})
	if err != nil {
		t.Fatal(err)
	}
	if err := m2.Allow(fresh); err == nil {
		t.Fatal("an ended seat was admitted after a restart")
	}
	if err := m2.Allow(laptop); err != nil {
		t.Fatal(err)
	}
	r.publish(t, w.op, w.manifestYAML(2, true, w.op), time.Now())
	m2.Refresh(context.Background())
	if err := m2.Allow(fresh); err == nil {
		t.Fatal("a new manifest forgot the record")
	}
	// Bob is listed now, and his record is kept beside Alice's.
	if added, err := m2.AddSeatsEnded(endSeats(t, w.bob, "testnet", now)); err != nil || !added {
		t.Fatalf("a record of a member the new manifest lists: added %v, %v", added, err)
	}
	if got := m2.SeatsEnded(); len(got) != 2 {
		t.Fatalf("%d records kept for two members", len(got))
	}
	// A manifest that lists Bob no longer drops his, in memory and in
	// the file.
	r.publish(t, w.op, w.manifestYAML(3, false, w.op), time.Now())
	m2.Refresh(context.Background())
	if got := m2.SeatsEnded(); len(got) != 1 || got[0].SeatsEnded.Member != w.alice.MemberKey() {
		t.Fatalf("%d records kept after a member left the list", len(got))
	}
	m3, err := Open(Config{DataDir: dir, Fetch: fetchFrom(r)})
	if err != nil {
		t.Fatal(err)
	}
	if got := m3.SeatsEnded(); len(got) != 1 {
		t.Fatalf("%d records in the file after a member left the list", len(got))
	}
	// A file that does not read costs the records and nothing else.
	if err := os.WriteFile(filepath.Join(dir, fileSeatsEnded), []byte("not a record"), 0o644); err != nil {
		t.Fatal(err)
	}
	m4, err := Open(Config{DataDir: dir, Fetch: fetchFrom(r)})
	if err != nil {
		t.Fatal(err)
	}
	if len(m4.SeatsEnded()) != 0 {
		t.Fatal("records from a file that does not read")
	}
	if err := m4.Allow(laptop); err != nil {
		t.Fatal(err)
	}
}

// A seat that ends is refused at its end, by the clock or by the
// signature of the manifest in force when the clock is behind.
func TestASeatThatEndedIsRefused(t *testing.T) {
	w := newWorld(t)
	r := newRepo(t)
	r.publish(t, w.op, w.manifestYAML(1, false, w.op), time.Now())
	m, err := Open(Config{DataDir: t.TempDir(), Descriptor: w.descriptor(r), Fetch: fetchFrom(r)})
	if err != nil {
		t.Fatal(err)
	}
	m.Refresh(context.Background())
	issuer, _ := identity.NewDeviceKey()
	seat := func(issued time.Time, life time.Duration, serial uint64) identity.Peer {
		ap, err := identity.Appoint(w.alice, identity.Appointment{Network: "testnet", Issuer: issuer.ID(), Serial: serial, IssuedAt: issued, SeatHours: 24})
		if err != nil {
			t.Fatal(err)
		}
		d, _ := identity.NewDeviceKey()
		sc, err := identity.IssueSeat(issuer, ap, d.ID(), issued, life)
		if err != nil {
			t.Fatal(err)
		}
		return identity.Peer{Device: d.ID(), Member: sc.Certificate.Member, Certificate: sc}
	}
	good := seat(time.Now().Add(-time.Hour), 24*time.Hour, 3)
	if err := m.Allow(good); err != nil {
		t.Fatalf("a seat that has not ended: %v", err)
	}
	if err := m.Allow(seat(time.Now().Add(-2*time.Hour), time.Hour, 4)); err == nil {
		t.Fatal("a seat that ended an hour ago was admitted")
	}
	// The issuer is revoked: by its appointment's serial.
	rv, _ := identity.Revoke(w.alice, identity.Revocation{Network: "testnet", Device: issuer.ID(), Serial: 3})
	if added, err := m.AddRevocation(rv); err != nil || !added {
		t.Fatalf("the issuer's revocation: %v %v", added, err)
	}
	if err := m.Allow(good); err == nil {
		t.Fatal("a seat of a revoked issuer was admitted")
	}
	if err := m.Allow(seat(time.Now().Add(-time.Minute), time.Hour, 5)); err != nil {
		t.Fatalf("a seat under another appointment of the key: %v", err)
	}
}

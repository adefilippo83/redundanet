package engine

import (
	"bytes"
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/localdb"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/shareproto"
)

// An agent on a seat that ends (RFC 0007) stores and reads as any seat
// does, and what it signs carries the certificate it has at that
// moment: the one it was made with, and after its issuer signed it
// another, that one.
func TestTheEngineOfASeatThatEnds(t *testing.T) {
	g, alice, _ := newGrid(t)
	laptop, _ := g.engineFor(t, alice)
	dev, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	issuerKey, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	ap, err := identity.Appoint(alice.seed, identity.Appointment{Network: "testnet", Issuer: issuerKey.ID(), Serial: 40, IssuedAt: now.Add(-time.Minute), SeatHours: 6})
	if err != nil {
		t.Fatal(err)
	}
	first, err := identity.IssueSeat(issuerKey, ap, dev.ID(), now, 0)
	if err != nil {
		t.Fatal(err)
	}
	tlsID, err := identity.NewTLSIdentity(dev, first)
	if err != nil {
		t.Fatal(err)
	}
	seat := &member{seed: alice.seed, key: alice.key, dev: dev, cert: first, tls: tlsID}
	ep := g.endpoint(t, seat, nil)
	for d := range g.servers {
		ep.Connect(d)
	}
	db, err := localdb.Open(t.TempDir(), g.clock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var cur atomic.Pointer[identity.SignedCertificate]
	e, err := New(Config{Network: "testnet", Member: alice.key, Device: dev, Cert: first, CertNow: cur.Load,
		Manifest: func() *manifest.Manifest { return g.m }, Client: shareproto.NewClient(ep.OpenStream), DB: db, SpoolDir: t.TempDir(), Timeout: 5 * time.Second, Now: g.clock, Log: g.log})
	if err != nil {
		t.Fatal(err)
	}
	// With none said yet it is the one the engine was made with.
	if e.cert() != first {
		t.Fatal("an engine that was told no other certificate does not sign with its own")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	one := pattern(200_000, 0x61)
	rc1, err := e.Put(ctx, bytes.NewReader(one), int64(len(one)))
	if err != nil {
		t.Fatalf("a seat that ends stores an object: %v", err)
	}
	if desc, err := laptop.Describe(ctx, rc1); err != nil || desc.Version != object.DescriptorOwnKey {
		t.Fatalf("the object of a seat that ends: %v", err)
	}

	// Its issuer signs it another, for the same key.
	second, err := identity.IssueSeat(issuerKey, ap, dev.ID(), now.Add(time.Second), 0)
	if err != nil {
		t.Fatal(err)
	}
	cur.Store(second)
	if e.cert() != second {
		t.Fatal("the engine does not sign with the certificate the device has now")
	}
	two := pattern(200_000, 0x62)
	rc2, err := e.Put(ctx, bytes.NewReader(two), int64(len(two)))
	if err != nil {
		t.Fatalf("a seat that was signed again stores an object: %v", err)
	}
	for who, eng := range map[string]*Native{"the seat": e, "a device of the member": laptop} {
		for i, rc := range []object.ReadCap{rc1, rc2} {
			var got bytes.Buffer
			if err := eng.Get(ctx, rc, &got, nil); err != nil || !bytes.Equal(got.Bytes(), [][]byte{one, two}[i]) {
				t.Fatalf("%s reads object %d of a seat that ends: %v", who, i+1, err)
			}
		}
	}
	// It still writes no root and deletes nothing.
	if _, err := e.PutRoot(ctx, Root{}); err == nil {
		t.Fatal("a seat that ends wrote a root")
	}
	if err := e.Delete(ctx, rc1); err == nil {
		t.Fatal("a seat that ends deleted an object")
	}
}

package identity

import (
	"bytes"
	"encoding/hex"
	"testing"
	"time"
)

// A seat's certificate has that one role. The member's own signature on a
// certificate that says more is not enough: it is refused where it is
// issued and where it is read.
func TestASeatHasNoOtherRole(t *testing.T) {
	seed := testSeed()
	d, sc := issueTestCert(t, seed, RoleSeat)
	if err := sc.Verify(); err != nil {
		t.Fatal(err)
	}
	if !sc.Seat() || !sc.HasRole(RoleSeat) || sc.HasRole(RoleClient) {
		t.Fatal("a seat's certificate does not say that it is a seat's")
	}
	b, err := sc.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if back, err := DecodeCertificate(b); err != nil || !back.Seat() {
		t.Fatalf("a seat's certificate did not come back as one: %v", err)
	}
	for _, roles := range [][]string{
		{RoleSeat, RoleClient}, {RoleClient, RoleSeat}, {RoleSeat, RoleStorage}, {RoleSeat, RoleHub},
		{RoleSeat, RoleSeat}, {RoleClient, RoleStorage, RoleSeat},
	} {
		c := Certificate{Network: "testnet", Device: d.ID(), Roles: roles, IssuedAt: time.Now(), Serial: 2}
		if _, err := Issue(seed, c); err == nil {
			t.Errorf("issued with the roles %v", roles)
		}
		// Signed all the same, as a member's own program other than this
		// one could: reading it refuses it.
		c.Member = seed.MemberKey()
		c.IssuedAt = c.IssuedAt.UTC().Truncate(time.Second)
		body, err := Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		forged := &SignedCertificate{Certificate: c, Signature: signMessage(seed.SigningKey(), domainDeviceCert, body)}
		if err := forged.Verify(); err == nil {
			t.Errorf("verified with the roles %v", roles)
		}
		raw, err := forged.Encode()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := DecodeCertificate(raw); err == nil {
			t.Errorf("decoded with the roles %v", roles)
		}
	}
	for _, roles := range [][]string{{RoleClient}, {RoleStorage}, {RoleHub}, {RoleClient, RoleStorage}} {
		_, other := issueTestCert(t, seed, roles...)
		if other.Seat() {
			t.Errorf("the roles %v are taken for a seat's", roles)
		}
	}
	var none *SignedCertificate
	if none.Seat() || (Peer{}).Seat() {
		t.Fatal("no certificate is taken for a seat's")
	}
	if !(Peer{Certificate: sc}).Seat() {
		t.Fatal("a peer with a seat's certificate is not taken for a seat")
	}
}

// The role is a word in the list a certificate already has: the record
// has the form it had. The bytes of one are pinned, since every storage
// server, hub and device of a network reads them.
func TestASeatsCertificateIsPinned(t *testing.T) {
	seed := testSeed()
	dev, err := DeviceKeyFromSeed(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	sc, err := Issue(seed, Certificate{Network: "testnet", Device: dev.ID(), Roles: []string{RoleSeat},
		IssuedAt: time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC), Serial: 9})
	if err != nil {
		t.Fatal(err)
	}
	b, err := sc.Encode()
	if err != nil {
		t.Fatal(err)
	}
	const want = "a2697369676e61747572655840ac69cceaba0e6867d4e855275be944a2f7cb3b61865a053dd733963d27832d3f3830f3ef47c25dfa3110c83777ac2439c67da194f74b2d3e7078804f81fe49026b6365727469666963617465a6" +
		"65726f6c6573816473656174666465766963655820ea4a6c63e29c520abef5507b132ec5f9954776aebebe7b92421eea691446d22c666d656d626572582086b03ad28f5da3f101245aff3fd0e1afbfa2f31e98d16cbe78b5914d0d29c786" +
		"6673657269616c09676e6574776f726b67746573746e6574696973737565645f61741a6b2bb7c0"
	if got := hex.EncodeToString(b); got != want {
		t.Fatalf("a seat's certificate encodes to\n%s", got)
	}
	// The same certificate with the role of a laptop differs in the word
	// and in the signature over it, and in nothing else.
	plain, err := Issue(seed, Certificate{Network: "testnet", Device: dev.ID(), Roles: []string{RoleClient},
		IssuedAt: time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC), Serial: 9})
	if err != nil {
		t.Fatal(err)
	}
	var a, c map[string]any
	pb, _ := plain.Encode()
	if err := Unmarshal(b, &a); err != nil {
		t.Fatal(err)
	}
	if err := Unmarshal(pb, &c); err != nil {
		t.Fatal(err)
	}
	if len(a) != len(c) {
		t.Fatal("a seat's certificate has other fields than a laptop's")
	}
	ac, cc := a["certificate"].(map[any]any), c["certificate"].(map[any]any)
	if len(ac) != len(cc) {
		t.Fatal("a seat's certificate has other fields than a laptop's")
	}
	for k := range cc {
		if _, ok := ac[k]; !ok {
			t.Fatalf("a seat's certificate has no %v", k)
		}
	}
}

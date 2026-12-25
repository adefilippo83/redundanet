package identity

import (
	"bytes"
	"encoding/hex"
	"testing"
	"time"
)

// The keyless role (RFC 0006) goes with the storage role and with no
// other. The member's own signature on a certificate that says otherwise
// is not enough: it is refused where it is issued and where it is read.
func TestTheKeylessRoleGoesWithTheStorageRoleAlone(t *testing.T) {
	seed := testSeed()
	d, sc := issueTestCert(t, seed, RoleStorage, RoleKeyless)
	if err := sc.Verify(); err != nil {
		t.Fatal(err)
	}
	if !sc.Keyless() || !sc.HasRole(RoleKeyless) || !sc.HasRole(RoleStorage) || sc.HasRole(RoleClient) || sc.Seat() {
		t.Fatal("the certificate of a storage node that holds no key does not say what it is")
	}
	b, err := sc.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if back, err := DecodeCertificate(b); err != nil || !back.Keyless() {
		t.Fatalf("it did not come back as one: %v", err)
	}
	if _, other := issueTestCert(t, seed, RoleKeyless, RoleStorage); !other.Keyless() {
		t.Fatal("the two roles in the other order are not taken for the same")
	}
	for _, roles := range [][]string{
		{RoleKeyless}, {RoleKeyless, RoleClient}, {RoleClient, RoleKeyless}, {RoleClient, RoleStorage, RoleKeyless},
		{RoleKeyless, RoleHub}, {RoleKeyless, RoleSeat}, {RoleSeat, RoleKeyless}, {RoleKeyless, RoleKeyless},
		{RoleStorage, RoleKeyless, RoleKeyless}, {RoleStorage, RoleKeyless, RoleHub}, {RoleStorage, RoleStorage, RoleKeyless},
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
}

// What decides is the client role, and not the word: a device is a device
// of its member's backups only when its certificate has the client role.
// A certificate without it that is no seat's is held to be without the
// key, with the word or without, so that none is given more for leaving
// the word out.
func TestADeviceWithoutTheClientRoleIsHeldToBeWithoutTheKey(t *testing.T) {
	seed := testSeed()
	for _, c := range []struct {
		roles   []string
		keyless bool
	}{
		{[]string{RoleClient}, false},
		{[]string{RoleClient, RoleStorage}, false},
		{[]string{RoleStorage, RoleClient}, false},
		{[]string{RoleClient, RoleHub}, false},
		{[]string{RoleSeat}, false},
		{[]string{RoleStorage, RoleKeyless}, true},
		{[]string{RoleStorage}, true},
		{[]string{RoleHub}, true},
		{[]string{RoleStorage, RoleHub}, true},
	} {
		_, sc := issueTestCert(t, seed, c.roles...)
		if sc.Keyless() != c.keyless {
			t.Errorf("the roles %v: held to be without the key: %v, want %v", c.roles, sc.Keyless(), c.keyless)
		}
		if (Peer{Certificate: sc}).Keyless() != c.keyless {
			t.Errorf("a peer with the roles %v: held to be without the key: %v, want %v", c.roles, !c.keyless, c.keyless)
		}
		if sc.Keyless() && sc.Seat() {
			t.Errorf("the roles %v are taken for a seat's and for a storage node's at once", c.roles)
		}
	}
	// No certificate says nothing, as it says nothing of a seat: every
	// peer the mesh and a hub build has the certificate of its connection.
	var none *SignedCertificate
	if none.Keyless() || (Peer{}).Keyless() {
		t.Fatal("no certificate is taken for one without the client role")
	}
}

// The role is a word in the list a certificate already has: the record
// has the form it had. The bytes of one are pinned, since every storage
// server, hub and device of a network reads them.
func TestAKeylessCertificateIsPinned(t *testing.T) {
	seed := testSeed()
	dev, err := DeviceKeyFromSeed(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	sc, err := Issue(seed, Certificate{Network: "testnet", Device: dev.ID(), Roles: []string{RoleStorage, RoleKeyless}, IssuedAt: at, Serial: 9})
	if err != nil {
		t.Fatal(err)
	}
	b, err := sc.Encode()
	if err != nil {
		t.Fatal(err)
	}
	const want = "a2697369676e6174757265584030ffc1f27bff554d268421fffc792a0efccec4ec4f7c6fb203c03664e18792803dcdc2267ec06fdf358c1270a623da1026e1fadbe17a88c2513d16d4ee2474086b6365727469666963617465a665726f6c65" +
		"73826773746f72616765676b65796c657373666465766963655820ea4a6c63e29c520abef5507b132ec5f9954776aebebe7b92421eea691446d22c666d656d626572582086b03ad28f5da3f101245aff3fd0e1afbfa2f31e98d16cbe78b591" +
		"4d0d29c7866673657269616c09676e6574776f726b67746573746e6574696973737565645f61741a6b2fac40"
	if got := hex.EncodeToString(b); got != want {
		t.Fatalf("its certificate encodes to\n%s", got)
	}
	// The same certificate with the roles of a storage node that holds
	// the key differs in the words and in the signature over them, and in
	// nothing else.
	plain, err := Issue(seed, Certificate{Network: "testnet", Device: dev.ID(), Roles: []string{RoleClient, RoleStorage}, IssuedAt: at, Serial: 9})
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
	ac, cc := a["certificate"].(map[any]any), c["certificate"].(map[any]any)
	if len(a) != len(c) || len(ac) != len(cc) {
		t.Fatal("its certificate has other fields than that of a storage node with the key")
	}
	for k := range cc {
		if _, ok := ac[k]; !ok {
			t.Fatalf("its certificate has no %v", k)
		}
	}
}

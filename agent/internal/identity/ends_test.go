package identity

import (
	"bytes"
	"crypto/tls"
	"encoding/hex"
	"strings"
	"testing"
	"time"
)

// A seat that ends (RFC 0007): an issuer the member appointed signs it,
// and it carries its end and the appointment.

type endsWorld struct {
	seed   Seed
	issuer *DeviceKey
	ap     *SignedAppointment
	now    time.Time
}

func newEndsWorld(t testing.TB) *endsWorld {
	t.Helper()
	issuer, err := DeviceKeyFromSeed(bytes.Repeat([]byte{9}, 32))
	if err != nil {
		t.Fatal(err)
	}
	w := &endsWorld{seed: testSeed(), issuer: issuer, now: time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)}
	w.ap, err = Appoint(w.seed, Appointment{Network: "testnet", Issuer: issuer.ID(), Serial: 11, IssuedAt: w.now.Add(-2 * time.Hour), SeatHours: 24})
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func keyOfBytes(t testing.TB, b byte) *DeviceKey {
	t.Helper()
	k, err := DeviceKeyFromSeed(bytes.Repeat([]byte{b}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// forge is an issuer that checks nothing: it signs whatever certificate
// it is given under the seat's domain.
func forge(t testing.TB, issuer *DeviceKey, ap *SignedAppointment, c Certificate) *SignedCertificate {
	t.Helper()
	body, err := Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	return &SignedCertificate{Certificate: c, Signature: signMessage(issuer.priv, domainSeatCert, body), Appointment: ap}
}

// The bytes of an appointment, of a seat that ends and of the record that
// ends seats are pinned: every storage server, hub and device of a
// network reads them.
func TestASeatThatEndsIsPinned(t *testing.T) {
	w := newEndsWorld(t)
	sc, err := IssueSeat(w.issuer, w.ap, keyOfBytes(t, 7).ID(), w.now, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	ab, err := w.ap.Encode()
	if err != nil {
		t.Fatal(err)
	}
	sb, err := sc.Encode()
	if err != nil {
		t.Fatal(err)
	}
	ended, err := EndSeats(w.seed, SeatsEnded{Network: "testnet", Before: w.now})
	if err != nil {
		t.Fatal(err)
	}
	eb, err := ended.Encode()
	if err != nil {
		t.Fatal(err)
	}
	const wantAppointment = "a2697369676e6174757265584080a5672492d4c1ad741971433b2737eb910f73e67dcad81be1582e3947b37e81c30ad916d9d6479c9a357bc1f37c068434c86e74dbd8df80f25d8386426fd5086b6170706f696e746d656e74a6" +
		"666973737565725820fd1724385aa0c75b64fb78cd602fa1d991fdebf76b13c58ed702eac835e9f618666d656d626572582086b03ad28f5da3f101245aff3fd0e1afbfa2f31e98d16cbe78b5914d0d29c7866673657269616c0b" +
		"676e6574776f726b67746573746e6574696973737565645f61741a6b3384a06a736561745f686f7572731818"
	const wantSeat = "a3697369676e617475726558405acc21f34b663e558dd167ece0733cf0e76da5d96ffe1ab56873d785bd07f7c8a37b1f9f4666a90fea1fe813627a13163e6559fc2b4d7c690d45727bf65dd8056b6170706f696e746d656e74a2" +
		"697369676e6174757265584080a5672492d4c1ad741971433b2737eb910f73e67dcad81be1582e3947b37e81c30ad916d9d6479c9a357bc1f37c068434c86e74dbd8df80f25d8386426fd5086b6170706f696e746d656e74a666" +
		"6973737565725820fd1724385aa0c75b64fb78cd602fa1d991fdebf76b13c58ed702eac835e9f618666d656d626572582086b03ad28f5da3f101245aff3fd0e1afbfa2f31e98d16cbe78b5914d0d29c7866673657269616c0b67" +
		"6e6574776f726b67746573746e6574696973737565645f61741a6b3384a06a736561745f686f75727318186b6365727469666963617465a865726f6c6573816473656174666465766963655820ea4a6c63e29c520abef5507b13" +
		"2ec5f9954776aebebe7b92421eea691446d22c666973737565725820fd1724385aa0c75b64fb78cd602fa1d991fdebf76b13c58ed702eac835e9f618666d656d626572582086b03ad28f5da3f101245aff3fd0e1afbfa2f31e98" +
		"d16cbe78b5914d0d29c7866673657269616c0067656e64735f61741a6b34f240676e6574776f726b67746573746e6574696973737565645f61741a6b33a0c0"
	const wantEnded = "a2697369676e61747572655840f719abddd0a1fd31f61dc10682253abfd9300ec79cbc657cabeacff7f7f809d080d5497c2e8891dcff95bffa41a33f69819982157f126f66e1bbb8320bac1f036b73656174735f656e646564a3" +
		"666265666f72651a6b33a0c0666d656d626572582086b03ad28f5da3f101245aff3fd0e1afbfa2f31e98d16cbe78b5914d0d29c786676e6574776f726b67746573746e6574"
	for _, c := range []struct{ name, got, want string }{
		{"an appointment", hex.EncodeToString(ab), wantAppointment},
		{"a seat that ends", hex.EncodeToString(sb), wantSeat},
		{"the record that ends seats", hex.EncodeToString(eb), wantEnded},
	} {
		if c.got != c.want {
			t.Errorf("%s encodes to\n%s", c.name, c.got)
		}
	}
	// Each is read back and holds.
	if back, err := DecodeAppointment(ab); err != nil || back.Appointment.Serial != 11 {
		t.Fatalf("the appointment read back: %v", err)
	}
	back, err := DecodeCertificate(sb)
	if err != nil {
		t.Fatalf("the seat read back: %v", err)
	}
	if !back.Seat() || !back.Ends() || back.Keyless() || !back.Certificate.EndsAt.Equal(w.now.Add(24*time.Hour)) {
		t.Fatalf("the seat read back is not the seat: %+v", back.Certificate)
	}
	if _, err := DecodeSeatsEnded(eb); err != nil {
		t.Fatalf("the record read back: %v", err)
	}
}

// A certificate of today has the form it had: the two new fields and the
// appointment are left out of it. The pinned certificates of a laptop, a
// seat and a storage node without the key say the same of their bytes
// (TestKnownAnswers, TestASeatsCertificateIsPinned,
// TestAKeylessCertificateIsPinned); this says it of the fields.
func TestACertificateOfTodayHasNoNewField(t *testing.T) {
	for _, roles := range [][]string{{RoleClient}, {RoleStorage, RoleKeyless}, {RoleSeat}, {RoleHub}} {
		sc, err := Issue(testSeed(), Certificate{Network: "testnet", Device: keyOfBytes(t, 7).ID(), Roles: roles, IssuedAt: time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC), Serial: 9})
		if err != nil {
			t.Fatal(err)
		}
		b, err := sc.Encode()
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		if len(m) != 2 || len(m["certificate"].(map[any]any)) != 6 {
			t.Fatalf("a certificate with the roles %v has %d fields and %d in its certificate", roles, len(m), len(m["certificate"].(map[any]any)))
		}
		if sc.Ends() || sc.Ended(time.Date(2126, 1, 1, 0, 0, 0, 0, time.UTC)) {
			t.Fatalf("a certificate with the roles %v ends", roles)
		}
	}
}

// An agent from before reads neither a seat that ends nor a record that
// carries one: its records are today's without the new fields, decoded
// strictly.
func TestAnAgentFromBeforeDoesNotReadASeatThatEnds(t *testing.T) {
	type certificateBefore struct {
		Network  string    `cbor:"network"`
		Device   Key       `cbor:"device"`
		Member   Key       `cbor:"member"`
		Roles    []string  `cbor:"roles"`
		IssuedAt time.Time `cbor:"issued_at"`
		Serial   uint64    `cbor:"serial"`
	}
	type signedBefore struct {
		Certificate certificateBefore `cbor:"certificate"`
		Signature   []byte            `cbor:"signature"`
	}
	w := newEndsWorld(t)
	sc, err := IssueSeat(w.issuer, w.ap, keyOfBytes(t, 7).ID(), w.now, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	b, err := sc.Encode()
	if err != nil {
		t.Fatal(err)
	}
	var before signedBefore
	if err := Unmarshal(b, &before); err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("an agent from before read a seat that ends: %v", err)
	}
	// And it reads one of today, which is what it wrote itself.
	today, err := Issue(w.seed, Certificate{Network: "testnet", Device: keyOfBytes(t, 7).ID(), Roles: []string{RoleSeat}, IssuedAt: w.now, Serial: 3})
	if err != nil {
		t.Fatal(err)
	}
	tb, _ := today.Encode()
	if err := Unmarshal(tb, &before); err != nil {
		t.Fatalf("an agent from before does not read a certificate of today: %v", err)
	}
	t.Logf("a certificate of today is %d bytes, a seat that ends with its appointment %d", len(tb), len(b))
}

// An issuer's signature is good for a seat and for nothing else. Each of
// these is something a key at rest in a cluster could sign, or somebody
// could put together from what it signed.
func TestAnIssuersSignatureIsGoodForASeatAndNothingElse(t *testing.T) {
	w := newEndsWorld(t)
	member := w.seed.MemberKey()
	base := func() Certificate {
		return Certificate{Network: "testnet", Device: keyOfBytes(t, 7).ID(), Member: member, Roles: []string{RoleSeat},
			IssuedAt: w.now, Issuer: w.issuer.ID(), EndsAt: w.now.Add(time.Hour)}
	}
	if err := forge(t, w.issuer, w.ap, base()).Verify(); err != nil {
		t.Fatalf("the seat an honest issuer signs: %v", err)
	}
	otherSeed := testSeed()
	otherSeed[0] ^= 0xff
	otherIssuer := keyOfBytes(t, 5)
	otherAp, err := Appoint(otherSeed, Appointment{Network: "testnet", Issuer: w.issuer.ID(), Serial: 3, IssuedAt: w.now.Add(-time.Hour), SeatHours: 24})
	if err != nil {
		t.Fatal(err)
	}
	endingAp, err := Appoint(w.seed, Appointment{Network: "testnet", Issuer: w.issuer.ID(), Serial: 12, IssuedAt: w.now.Add(-time.Hour), SeatHours: 24, EndsAt: w.now.Add(30 * time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	// What the issuer signs itself in an appointment's form, for a key
	// of its own choosing.
	selfBody, _ := Marshal(Appointment{Network: "testnet", Member: member, Issuer: otherIssuer.ID(), Serial: 4, IssuedAt: w.now.Add(-time.Hour), SeatHours: 24})
	selfAp := &SignedAppointment{Appointment: Appointment{Network: "testnet", Member: member, Issuer: otherIssuer.ID(), Serial: 4, IssuedAt: w.now.Add(-time.Hour), SeatHours: 24},
		Signature: signMessage(w.issuer.priv, domainAppointment, selfBody)}
	changed := *w.ap
	changed.Appointment.SeatHours = 168

	type forgery struct {
		name string
		make func() *SignedCertificate
		why  string
	}
	with := func(change func(c *Certificate)) func() *SignedCertificate {
		return func() *SignedCertificate {
			c := base()
			change(&c)
			return forge(t, w.issuer, w.ap, c)
		}
	}
	cases := []forgery{
		{"a laptop", with(func(c *Certificate) { c.Roles = []string{RoleClient} }), "a seat and nothing else"},
		{"a storage node", with(func(c *Certificate) { c.Roles = []string{RoleStorage} }), "a seat and nothing else"},
		{"a storage node without the key", with(func(c *Certificate) { c.Roles = []string{RoleStorage, RoleKeyless} }), "a seat and nothing else"},
		{"a hub", with(func(c *Certificate) { c.Roles = []string{RoleHub} }), "a seat and nothing else"},
		{"a laptop and storage node", with(func(c *Certificate) { c.Roles = []string{RoleClient, RoleStorage} }), "a seat and nothing else"},
		{"a seat with a second role", with(func(c *Certificate) { c.Roles = []string{RoleSeat, RoleClient} }), "a seat has no other role"},
		{"a seat that lasts longer than its appointment allows", with(func(c *Certificate) { c.EndsAt = w.now.Add(25 * time.Hour) }), "lasts longer"},
		{"a seat that ends before it begins", with(func(c *Certificate) { c.EndsAt = w.now.Add(-time.Minute) }), "an end after its beginning"},
		{"a seat with no end", with(func(c *Certificate) { c.EndsAt = time.Time{} }), "an end after its beginning"},
		{"a seat older than its appointment", with(func(c *Certificate) { c.IssuedAt = w.now.Add(-3 * time.Hour) }), "older than its appointment"},
		{"a seat with a serial", with(func(c *Certificate) { c.Serial = 4 }), "no serial"},
		{"a seat of another member", with(func(c *Certificate) { c.Member = otherSeed.MemberKey() }), "another member's or another network's"},
		{"a seat of another network", with(func(c *Certificate) { c.Network = "other" }), "another member's or another network's"},
		{"a seat for the issuer's own key", with(func(c *Certificate) { c.Device = w.issuer.ID() }), "the issuer's or the member's"},
		{"a seat for the member's key", with(func(c *Certificate) { c.Device = member }), "the issuer's or the member's"},
		{"a seat that names another issuer", with(func(c *Certificate) { c.Issuer = otherIssuer.ID() }), "not signed by the issuer of its appointment"},
		{"a seat with no issuer", with(func(c *Certificate) { c.Issuer = Key{} }), "not signed by the issuer of its appointment"},
		{"a seat that ends after its appointment", func() *SignedCertificate { return forge(t, w.issuer, endingAp, base()) }, "ends after its appointment"},
		{"a seat signed by a key that was not appointed", func() *SignedCertificate { return forge(t, otherIssuer, w.ap, base()) }, "signature does not verify"},
		{"a seat under another member's appointment of the same key", func() *SignedCertificate { return forge(t, w.issuer, otherAp, base()) }, "another member's or another network's"},
		{"a seat under an appointment the issuer signed itself", func() *SignedCertificate {
			c := base()
			c.Issuer = otherIssuer.ID()
			return forge(t, otherIssuer, selfAp, c)
		}, "issuer-appointment: signature does not verify"},
		{"a seat under an appointment that was changed", func() *SignedCertificate { return forge(t, w.issuer, &changed, base()) }, "issuer-appointment: signature does not verify"},
		{"a seat with its appointment taken off", func() *SignedCertificate {
			s := forge(t, w.issuer, w.ap, base())
			s.Appointment = nil
			return s
		}, "carries no appointment"},
		{"a certificate of today's kind that the issuer signed", func() *SignedCertificate {
			c := base()
			c.Roles, c.Issuer, c.EndsAt, c.Serial = []string{RoleClient}, Key{}, time.Time{}, 4
			body, _ := Marshal(c)
			return &SignedCertificate{Certificate: c, Signature: signMessage(w.issuer.priv, domainDeviceCert, body)}
		}, "device-certificate: signature does not verify"},
		{"a seat whose signature is its appointment's", func() *SignedCertificate {
			s := forge(t, w.issuer, w.ap, base())
			s.Signature = w.ap.Signature
			return s
		}, "seat-certificate: signature does not verify"},
		{"a seat that a seat signed", func() *SignedCertificate {
			seat := keyOfBytes(t, 7)
			c := base()
			c.Device = keyOfBytes(t, 8).ID()
			return forge(t, seat, w.ap, c)
		}, "signature does not verify"},
	}
	for _, c := range cases {
		s := c.make()
		err := s.Verify()
		if err == nil {
			t.Errorf("%s was taken", c.name)
			continue
		}
		if !strings.Contains(err.Error(), c.why) {
			t.Errorf("%s is refused for another reason: %v", c.name, err)
		}
		// And it is not read off the wire either.
		if b, e := s.Encode(); e == nil {
			if _, e := DecodeCertificate(b); e == nil {
				t.Errorf("%s was decoded", c.name)
			}
		}
	}
}

// The member signs no certificate that ends, and an appointment is held
// to its shape where it is signed and where it is read.
func TestAnAppointmentAndWhatTheMemberSigns(t *testing.T) {
	w := newEndsWorld(t)
	dev := keyOfBytes(t, 7).ID()
	for _, c := range []Certificate{
		{Network: "testnet", Device: dev, Roles: []string{RoleSeat}, IssuedAt: w.now, EndsAt: w.now.Add(time.Hour)},
		{Network: "testnet", Device: dev, Roles: []string{RoleSeat}, IssuedAt: w.now, Issuer: w.issuer.ID()},
		{Network: "testnet", Device: dev, Roles: []string{RoleClient}, IssuedAt: w.now, Serial: 3, EndsAt: w.now.Add(time.Hour)},
	} {
		if _, err := Issue(w.seed, c); err == nil {
			t.Fatalf("the member signed a certificate with an issuer or an end: %+v", c)
		}
	}
	// A certificate of the member's with an end written into it after.
	sc, err := Issue(w.seed, Certificate{Network: "testnet", Device: dev, Roles: []string{RoleSeat}, IssuedAt: w.now, Serial: 3})
	if err != nil {
		t.Fatal(err)
	}
	sc.Certificate.EndsAt = w.now.Add(time.Hour)
	if err := sc.Verify(); err == nil {
		t.Fatal("a certificate of the member's with an end written into it holds")
	}

	good := Appointment{Network: "testnet", Issuer: w.issuer.ID(), Serial: 11, IssuedAt: w.now, SeatHours: 24}
	for name, change := range map[string]func(a *Appointment){
		"no network":                  func(a *Appointment) { a.Network = "" },
		"no issuer":                   func(a *Appointment) { a.Issuer = Key{} },
		"the member's key":            func(a *Appointment) { a.Issuer = w.seed.MemberKey() },
		"no serial":                   func(a *Appointment) { a.Serial = 0 },
		"no date":                     func(a *Appointment) { a.IssuedAt = time.Time{} },
		"no hours":                    func(a *Appointment) { a.SeatHours = 0 },
		"more than a week":            func(a *Appointment) { a.SeatHours = MaxSeatHours + 1 },
		"an end before its beginning": func(a *Appointment) { a.EndsAt = w.now.Add(-time.Hour) },
	} {
		a := good
		change(&a)
		if _, err := Appoint(w.seed, a); err == nil {
			t.Errorf("an appointment with %s was signed", name)
		}
		// Signed all the same, it is not taken.
		a.Member = w.seed.MemberKey()
		body, _ := Marshal(a)
		if err := (&SignedAppointment{Appointment: a, Signature: signMessage(w.seed.SigningKey(), domainAppointment, body)}).Verify(); err == nil {
			t.Errorf("an appointment with %s was taken", name)
		}
	}
	if _, err := Appoint(w.seed, good); err != nil {
		t.Fatal(err)
	}
}

// An issuer signs a seat for as long as its appointment allows and no
// longer, and a seat ends at its hour.
func TestASeatEndsAtItsHour(t *testing.T) {
	w := newEndsWorld(t)
	dev := keyOfBytes(t, 7).ID()
	sc, err := IssueSeat(w.issuer, w.ap, dev, w.now, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if sc.Ended(w.now) || sc.Ended(w.now.Add(time.Hour-time.Second)) {
		t.Fatal("the seat has ended before its hour")
	}
	if !sc.Ended(w.now.Add(time.Hour)) || !sc.Ended(w.now.Add(48*time.Hour)) {
		t.Fatal("the seat has not ended at its hour")
	}
	// Read as the signer of an object it is good at any time: Verify
	// looks at no clock.
	if err := sc.Verify(); err != nil {
		t.Fatal(err)
	}
	// Asked for longer than the appointment allows, or for no time, it
	// is given what the appointment allows.
	for _, life := range []time.Duration{0, 72 * time.Hour} {
		sc, err := IssueSeat(w.issuer, w.ap, dev, w.now, life)
		if err != nil {
			t.Fatal(err)
		}
		if got := sc.Certificate.EndsAt.Sub(sc.Certificate.IssuedAt); got != 24*time.Hour {
			t.Fatalf("asked for %v, the seat lasts %v", life, got)
		}
	}
	// An appointment that ends: no seat outlives it, and none is signed
	// after it.
	ending, err := Appoint(w.seed, Appointment{Network: "testnet", Issuer: w.issuer.ID(), Serial: 12, IssuedAt: w.now.Add(-time.Hour), SeatHours: 24, EndsAt: w.now.Add(2 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	sc, err = IssueSeat(w.issuer, ending, dev, w.now, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if !sc.Certificate.EndsAt.Equal(w.now.Add(2 * time.Hour)) {
		t.Fatalf("the seat ends at %v, after its appointment", sc.Certificate.EndsAt)
	}
	if _, err := IssueSeat(w.issuer, ending, dev, w.now.Add(2*time.Hour), time.Hour); err == nil {
		t.Fatal("a seat was signed after the appointment's end")
	}
	// Another key than the appointed one signs nothing.
	if _, err := IssueSeat(keyOfBytes(t, 5), w.ap, dev, w.now, time.Hour); err == nil {
		t.Fatal("a key that was not appointed signed a seat")
	}
	// Nor does the appointed one for its own key.
	if _, err := IssueSeat(w.issuer, w.ap, w.issuer.ID(), w.now, time.Hour); err == nil {
		t.Fatal("an issuer signed a seat for itself")
	}
}

// One revocation ends an issuer and every seat it signed: the record of
// today, with the issuer's key and the serial of its appointment.
func TestOneRevocationEndsAnIssuerAndEverySeatItSigned(t *testing.T) {
	w := newEndsWorld(t)
	a, err := IssueSeat(w.issuer, w.ap, keyOfBytes(t, 7).ID(), w.now, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	b, err := IssueSeat(w.issuer, w.ap, keyOfBytes(t, 8).ID(), w.now, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	// The same key appointed again, and another issuer of the member.
	again, err := Appoint(w.seed, Appointment{Network: "testnet", Issuer: w.issuer.ID(), Serial: 12, IssuedAt: w.now, SeatHours: 24})
	if err != nil {
		t.Fatal(err)
	}
	c, err := IssueSeat(w.issuer, again, keyOfBytes(t, 7).ID(), w.now, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	other := keyOfBytes(t, 5)
	otherAp, err := Appoint(w.seed, Appointment{Network: "testnet", Issuer: other.ID(), Serial: 13, IssuedAt: w.now, SeatHours: 24})
	if err != nil {
		t.Fatal(err)
	}
	d, err := IssueSeat(other, otherAp, keyOfBytes(t, 7).ID(), w.now, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	revoke := func(device Key, serial uint64) *SignedRevocation {
		r, err := Revoke(w.seed, Revocation{Network: "testnet", Device: device, Serial: serial, RevokedAt: w.now})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	bySerial, all, oneSeat := revoke(w.issuer.ID(), 11), revoke(w.issuer.ID(), 0), revoke(keyOfBytes(t, 7).ID(), 0)
	for _, c := range []struct {
		name string
		r    *SignedRevocation
		sc   *SignedCertificate
		want bool
	}{
		{"the appointment's serial, a seat under it", bySerial, a, true},
		{"the appointment's serial, another seat under it", bySerial, b, true},
		{"the appointment's serial, a seat under a later appointment of the key", bySerial, c, false},
		{"the appointment's serial, a seat of another issuer", bySerial, d, false},
		{"every appointment of the key, a seat under the first", all, a, true},
		{"every appointment of the key, a seat under the second", all, c, true},
		{"every appointment of the key, a seat of another issuer", all, d, false},
		{"a seat's own key, that seat", oneSeat, a, true},
		{"a seat's own key, another seat of the issuer", oneSeat, b, false},
		{"a seat's own key, the same key under another issuer", oneSeat, d, true},
	} {
		if got := c.r.Covers(c.sc); got != c.want {
			t.Errorf("%s: covered %v, want %v", c.name, got, c.want)
		}
	}
	// Another network's or another member's record names none of them.
	otherSeed := testSeed()
	otherSeed[0] ^= 0xff
	foreign, err := Revoke(otherSeed, Revocation{Network: "testnet", Device: w.issuer.ID(), RevokedAt: w.now})
	if err != nil {
		t.Fatal(err)
	}
	elsewhere, err := Revoke(w.seed, Revocation{Network: "other", Device: w.issuer.ID(), RevokedAt: w.now})
	if err != nil {
		t.Fatal(err)
	}
	if foreign.Covers(a) || elsewhere.Covers(a) {
		t.Fatal("a record of another member or network ended a seat")
	}
	// A certificate of today is covered as it was.
	laptop, err := Issue(w.seed, Certificate{Network: "testnet", Device: keyOfBytes(t, 6).ID(), Roles: []string{RoleClient}, IssuedAt: w.now, Serial: 11})
	if err != nil {
		t.Fatal(err)
	}
	if bySerial.Covers(laptop) || !revoke(keyOfBytes(t, 6).ID(), 11).Covers(laptop) || revoke(keyOfBytes(t, 6).ID(), 12).Covers(laptop) {
		t.Fatal("a certificate of today is not covered as it was")
	}
}

// One record ends every seat made before a moment, and nothing else.
func TestOneRecordEndsEverySeatMadeBefore(t *testing.T) {
	w := newEndsWorld(t)
	dev := keyOfBytes(t, 7).ID()
	ended, err := EndSeats(w.seed, SeatsEnded{Network: "testnet", Before: w.now})
	if err != nil {
		t.Fatal(err)
	}
	if err := ended.Verify(); err != nil {
		t.Fatal(err)
	}
	issue := func(roles []string, at time.Time) *SignedCertificate {
		sc, err := Issue(w.seed, Certificate{Network: "testnet", Device: dev, Roles: roles, IssuedAt: at, Serial: 3})
		if err != nil {
			t.Fatal(err)
		}
		return sc
	}
	// An appointment made before the moment, and one made at it.
	under, err := IssueSeat(w.issuer, w.ap, dev, w.now.Add(time.Hour), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	later, err := Appoint(w.seed, Appointment{Network: "testnet", Issuer: w.issuer.ID(), Serial: 12, IssuedAt: w.now, SeatHours: 24})
	if err != nil {
		t.Fatal(err)
	}
	after, err := IssueSeat(w.issuer, later, dev, w.now.Add(time.Hour), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		sc   *SignedCertificate
		want bool
	}{
		{"a seat the member made before", issue([]string{RoleSeat}, w.now.Add(-time.Second)), true},
		{"a seat the member made at the moment", issue([]string{RoleSeat}, w.now), false},
		{"a seat an issuer signed after, under an appointment made before", under, true},
		{"a seat under an appointment made at the moment", after, false},
		{"a laptop made before", issue([]string{RoleClient}, w.now.Add(-time.Hour)), false},
		{"a storage node made before", issue([]string{RoleStorage}, w.now.Add(-time.Hour)), false},
		{"a storage node without the key made before", issue([]string{RoleStorage, RoleKeyless}, w.now.Add(-time.Hour)), false},
		{"a hub made before", issue([]string{RoleHub}, w.now.Add(-time.Hour)), false},
	} {
		if got := ended.Covers(c.sc); got != c.want {
			t.Errorf("%s: ended %v, want %v", c.name, got, c.want)
		}
	}
	// Another member's record, and another network's, end nothing here.
	otherSeed := testSeed()
	otherSeed[0] ^= 0xff
	foreign, err := EndSeats(otherSeed, SeatsEnded{Network: "testnet", Before: w.now.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	elsewhere, err := EndSeats(w.seed, SeatsEnded{Network: "other", Before: w.now.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	old := issue([]string{RoleSeat}, w.now.Add(-time.Hour))
	if foreign.Covers(old) || elsewhere.Covers(old) {
		t.Fatal("a record of another member or network ended a seat")
	}
	// A record the member did not sign is none: the issuer's signature,
	// a changed moment.
	body, _ := Marshal(ended.SeatsEnded)
	if err := (&SignedSeatsEnded{SeatsEnded: ended.SeatsEnded, Signature: signMessage(w.issuer.priv, domainSeatsEnded, body)}).Verify(); err == nil {
		t.Fatal("a record the issuer signed was taken")
	}
	moved := *ended
	moved.SeatsEnded.Before = w.now.Add(24 * time.Hour)
	if err := moved.Verify(); err == nil {
		t.Fatal("a record with a changed moment was taken")
	}
	// A revocation's signature is not one of this record, nor the other
	// way round.
	rv, err := Revoke(w.seed, Revocation{Network: "testnet", Device: dev, RevokedAt: w.now})
	if err != nil {
		t.Fatal(err)
	}
	if err := (&SignedSeatsEnded{SeatsEnded: ended.SeatsEnded, Signature: rv.Signature}).Verify(); err == nil {
		t.Fatal("a revocation's signature was taken for the record's")
	}
	if _, err := EndSeats(w.seed, SeatsEnded{Network: "testnet"}); err == nil {
		t.Fatal("a record with no moment was signed")
	}
}

// A seat that ends connects as any device does: its certificate is in the
// leaf, and the other side learns from it that it is a seat and when it
// ends.
func TestASeatThatEndsConnects(t *testing.T) {
	w := newEndsWorld(t)
	seat := keyOfBytes(t, 7)
	sc, err := IssueSeat(w.issuer, w.ap, seat.ID(), w.now, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	id, err := NewTLSIdentity(seat, sc)
	if err != nil {
		t.Fatal(err)
	}
	var seen Peer
	cfg := id.ServerConfig(func(p Peer) error { seen = p; return nil })
	if cfg.MinVersion != tls.VersionTLS13 {
		t.Fatal("not TLS 1.3")
	}
	p, err := PeerFromRaw(id.cert.Certificate)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.VerifyPeerCertificate(id.cert.Certificate, nil); err != nil {
		t.Fatal(err)
	}
	for _, got := range []Peer{*p, seen} {
		if !got.Seat() || got.Keyless() || !got.Certificate.Ends() || got.Device != seat.ID() || got.Member != w.seed.MemberKey() {
			t.Fatalf("the peer is not the seat: %+v", got.Certificate.Certificate)
		}
		if got.Certificate.Ended(w.now) || !got.Certificate.Ended(w.now.Add(time.Hour)) {
			t.Fatal("the peer's certificate does not end at its hour")
		}
	}
	// The leaf of another key with the seat's certificate is refused, as
	// with any certificate.
	if _, err := NewTLSIdentity(keyOfBytes(t, 8), sc); err == nil {
		t.Fatal("a leaf was made for a key the certificate does not name")
	}
}

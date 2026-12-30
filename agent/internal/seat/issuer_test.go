package seat

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// fixedIssuer is an issuer with nothing drawn: its key, its date and its
// serial are given, so its text is the same at every run.
func fixedIssuer(t *testing.T) *Issuer {
	t.Helper()
	key, keeper := deviceOf(t, 5), deviceOf(t, 2)
	ap, err := identity.Appoint(testSeed(9), identity.Appointment{Network: "testnet", Issuer: key.ID(), Serial: 78, IssuedAt: testTime, SeatHours: 24})
	if err != nil {
		t.Fatal(err)
	}
	return &Issuer{Seed: key.Seed(), Appointment: *ap, Keeper: keeper.ID()}
}

// The text of an issuer has a version and is read strictly, as a seat's
// is: a new field is a new version. Its form is pinned by its length and
// its prefix, and by reading back to what it was made of. An error
// repeats nothing of a text.
func TestTheTextOfAnIssuerIsPinned(t *testing.T) {
	is := fixedIssuer(t)
	text, err := is.Text()
	if err != nil {
		t.Fatal(err)
	}
	again, err := is.Text()
	if err != nil || again != text {
		t.Fatal("the same issuer has two texts")
	}
	if !strings.HasPrefix(text, "rn3:issuer:") || strings.ContainsAny(text, " \n") || !IsIssuerText(" "+text+"\n") {
		t.Fatal("an issuer's text is not one line with its prefix")
	}
	back, err := ParseIssuer(text + "\n")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(back.Seed, is.Seed) || back.Keeper != is.Keeper || back.Key() != is.Key() || back.Member() != testSeed(9).MemberKey() || back.Network() != "testnet" {
		t.Fatal("an issuer's text does not read back to the issuer")
	}
	if a := back.Appointment.Appointment; a.Serial != 78 || a.SeatHours != 24 || !a.IssuedAt.Equal(testTime) || !a.EndsAt.IsZero() {
		t.Fatalf("the appointment read back: %+v", a)
	}

	// What does not read, and that nothing of the text is in what is
	// said of it.
	body := strings.TrimPrefix(text, issuerPrefix)
	at := len(body) / 2
	raw, _ := textEnc.DecodeString(body)
	record := raw[:len(raw)-textSum]
	withSum := func(b []byte) string { return issuerPrefix + textEnc.EncodeToString(append(b, issuerSum(b)...)) }
	later, err := identity.Marshal(&issuerText{V: 2, Seed: is.Seed, Appointment: is.Appointment, Keeper: is.Keeper})
	if err != nil {
		t.Fatal(err)
	}
	more, err := identity.Marshal(&struct {
		V           int                        `cbor:"v"`
		Seed        []byte                     `cbor:"seed"`
		Appointment identity.SignedAppointment `cbor:"appointment"`
		Keeper      identity.Key               `cbor:"keeper"`
		Standby     identity.Key               `cbor:"standby"`
	}{1, is.Seed, is.Appointment, is.Keeper, deviceOf(t, 8).ID()})
	if err != nil {
		t.Fatal(err)
	}
	other := *is
	other.Seed = deviceOf(t, 6).Seed()
	otherKey, _ := identity.Marshal(&issuerText{V: 1, Seed: other.Seed, Appointment: is.Appointment, Keeper: is.Keeper})
	self, _ := identity.Marshal(&issuerText{V: 1, Seed: is.Seed, Appointment: is.Appointment, Keeper: is.Key()})
	seatText, err := fixedSeat(t).Text()
	if err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]string{
		"a seat's text":                         seatText,
		"a text that was cut":                   text[:len(text)-9],
		"a text with a letter changed":          issuerPrefix + body[:at] + changed(body[at]) + body[at+1:],
		"a text of a later version":             withSum(later),
		"a text with a field more":              withSum(more),
		"a text whose key is another's":         withSum(otherKey),
		"a text that keeps its own buckets":     withSum(self),
		"a text with the sum of a seat's":       issuerPrefix + textEnc.EncodeToString(append(record, sum(record)...)),
		"a text that is too long":               text + strings.Repeat("A", issuerMax),
		"no text":                               "",
		"a text with something in front":        "x" + text,
		"a text with the prefix of a seat's":    textPrefix + body,
		"a text that is the prefix and no more": issuerPrefix,
	} {
		_, err := ParseIssuer(bad)
		if err == nil {
			t.Errorf("%s was read as an issuer", name)
			continue
		}
		for _, part := range []string{body[:24], body[len(body)-24:], textEnc.EncodeToString(is.Seed)} {
			if strings.Contains(err.Error(), part) {
				t.Errorf("%s: the error repeats a part of the text", name)
			}
		}
	}
	if _, err := ParseIssuer(withSum(later)); err == nil || !strings.Contains(err.Error(), "version 2") {
		t.Errorf("a text of a later version is not said to be one: %v", err)
	}
	if _, err := Parse(text); err == nil {
		t.Error("an issuer's text was read as a seat")
	}

	// A file holds one issuer, and nothing else.
	if one, err := ParseOneIssuer([]byte("\n" + text + "\n\n")); err != nil || one.Key() != is.Key() {
		t.Fatalf("a file with one issuer: %v", err)
	}
	for name, file := range map[string]string{"an empty file": "\n", "a file with two": text + "\n" + text + "\n", "a file with a seat": seatText + "\n", "a file with another line": text + "\nnotes\n"} {
		if _, err := ParseOneIssuer([]byte(file)); err == nil {
			t.Errorf("%s was read as an issuer's", name)
		} else if strings.Contains(err.Error(), body[:24]) {
			t.Errorf("%s: the error repeats a part of the text", name)
		}
	}
}

// An issuer is appointed with the phrase and signs seats that end: a
// seat for a key, for the hours of its appointment, which is a seat as
// a device takes one and is no text to hand over.
func TestAnIssuerSignsASeatThatEnds(t *testing.T) {
	seed, keeper := testSeed(9), deviceOf(t, 2).ID()
	now := time.Now().UTC().Truncate(time.Second)
	is, err := Appoint(seed, "testnet", keeper, 500, now, 6, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if is.Member() != seed.MemberKey() || is.Network() != "testnet" || is.Keeper != keeper || is.Key().IsZero() || is.Key() == keeper {
		t.Fatal("the issuer is not the one that was appointed")
	}
	other, err := Appoint(seed, "testnet", keeper, 501, now, 6, time.Time{})
	if err != nil || other.Key() == is.Key() {
		t.Fatal("two appointments made the same key")
	}
	for name, mk := range map[string]func() (*Issuer, error){
		"no keeper": func() (*Issuer, error) { return Appoint(seed, "testnet", identity.Key{}, 502, now, 6, time.Time{}) },
		"no hours":  func() (*Issuer, error) { return Appoint(seed, "testnet", keeper, 502, now, 0, time.Time{}) },
		"too many hours": func() (*Issuer, error) {
			return Appoint(seed, "testnet", keeper, 502, now, identity.MaxSeatHours+1, time.Time{})
		},
		"serial 0":      func() (*Issuer, error) { return Appoint(seed, "testnet", keeper, 0, now, 6, time.Time{}) },
		"an end before": func() (*Issuer, error) { return Appoint(seed, "testnet", keeper, 502, now, 6, now.Add(-time.Hour)) },
	} {
		if _, err := mk(); err == nil {
			t.Errorf("an issuer was appointed with %s", name)
		}
	}

	dev, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	sc, err := is.Sign(dev.ID(), now)
	if err != nil {
		t.Fatal(err)
	}
	if err := sc.Verify(); err != nil || !sc.Seat() || !sc.Ends() {
		t.Fatalf("what the issuer signed is no seat that ends: %v", err)
	}
	if c := sc.Certificate; c.Device != dev.ID() || c.Issuer != is.Key() || c.Member != seed.MemberKey() || !c.EndsAt.Equal(now.Add(6*time.Hour)) || c.Serial != 0 {
		t.Fatalf("the seat: %+v", c)
	}
	if _, err := is.Sign(keeper, now); err == nil {
		t.Error("the issuer signed a seat for the device that keeps the buckets")
	}
	if _, err := is.Sign(is.Key(), now); err == nil {
		t.Error("the issuer signed a seat for its own key")
	}
	if _, err := is.Sign(dev.ID(), now.Add(-time.Minute)); err == nil {
		t.Error("the issuer signed a seat older than its appointment")
	}
	// An appointment that ends signs nothing after, and no seat past it.
	short, err := Appoint(seed, "testnet", keeper, 503, now, 6, now.Add(2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if last, err := short.Sign(dev.ID(), now.Add(time.Hour)); err != nil || !last.Certificate.EndsAt.Equal(now.Add(2*time.Hour)) {
		t.Fatalf("a seat near the appointment's end: %v", err)
	}
	if _, err := short.Sign(dev.ID(), now.Add(2*time.Hour)); err == nil {
		t.Error("an appointment that ended signed a seat")
	}

	// The seat as a device takes it, and that it is no text.
	s, err := Asked(dev, sc, keeper)
	if err != nil {
		t.Fatal(err)
	}
	if s.Device() != dev.ID() || s.Keeper != keeper || s.Network() != "testnet" || s.Member() != seed.MemberKey() {
		t.Fatal("the seat a device was given is not the one the issuer signed")
	}
	if st := s.State(); st.MemberSecret != (identity.MemberSecret{}) || !st.Certificate.Ends() {
		t.Fatal("the identity of a seat that ends holds a secret of the member, or no end")
	}
	if _, err := s.Text(); err == nil {
		t.Error("a seat that ends was written as a text")
	}
	forged, err := identity.Marshal(&text{V: textVersion, DeviceSeed: s.DeviceSeed, Certificate: s.Certificate, Keeper: s.Keeper})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(textPrefix + textEnc.EncodeToString(append(forged, sum(forged)...))); err == nil || !strings.Contains(err.Error(), "ends") {
		t.Errorf("a text that holds a seat that ends was read: %v", err)
	}
	stranger, _ := identity.NewDeviceKey()
	if _, err := Asked(stranger, sc, keeper); err == nil {
		t.Error("a seat was taken with another key than the one it was signed for")
	}
	if _, err := Asked(dev, sc, dev.ID()); err == nil {
		t.Error("a seat was taken that names itself as the device that keeps it")
	}
	plain, err := Make(seed, "testnet", keeper, 504, now)
	if err != nil {
		t.Fatal(err)
	}
	pdev, _ := identity.DeviceKeyFromSeed(plain.DeviceSeed)
	if _, err := Asked(pdev, &plain.Certificate, keeper); err == nil {
		t.Error("a seat the member signed was taken as one an issuer gave")
	}
}

// issue appoints an issuer of the book's member as `seats appoint` does.
func (bt *bookTest) issue(serial uint64, hours int) *Issuer {
	bt.t.Helper()
	is, err := Appoint(bt.seed, bt.self.Network, bt.self.Device, serial, time.Now().Add(-time.Minute), hours, time.Time{})
	if err != nil {
		bt.t.Fatal(err)
	}
	return is
}

// seatOf is the certificate of a seat an issuer signed for a new device.
func seatOf(t *testing.T, is *Issuer) *identity.SignedCertificate {
	t.Helper()
	dev, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	sc, err := is.Sign(dev.ID(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return sc
}

// A bucket is lent to an issuer (RFC 0007): every seat the issuer signs
// under that appointment is lent with it, and no other seat is. The
// book that holds an issuer is version 3, which an agent from before
// does not read, and is version 1 again, byte for byte, once the issuer
// left. A name is lent one way or the other, and Lent is still the one
// answer.
func TestABucketIsLentToAnIssuer(t *testing.T) {
	ctx := context.Background()
	bt := newBookTest(t)
	seats := bt.make(2)
	if _, err := bt.b.Lend(ctx, "december", []string{"velero"}, 1); err != nil {
		t.Fatal(err)
	}
	before := bt.file()
	if !bytes.Contains(before, []byte(`"version": 1`)) {
		t.Fatal("a book with no issuer is not version 1")
	}

	is := bt.issue(900, 24)
	if err := bt.b.Appoint(ctx, "pods", []string{"restic", "velero", "velero"}, false, &is.Appointment); err != nil {
		t.Fatal(err)
	}
	raw := bt.file()
	if !bytes.Contains(raw, []byte(`"version": 3`)) || bytes.Count(raw, []byte(`"issuer"`)) != 1 {
		t.Fatalf("a book that holds an issuer is not version 3 with the one issuer")
	}
	// Nothing that signs is in the file: the public key and the serial.
	if text, _ := is.Text(); bytes.Contains(raw, []byte(strings.TrimPrefix(text, issuerPrefix)[:40])) || bytes.Contains(raw, []byte(textEnc.EncodeToString(is.Seed))) {
		t.Fatal("the book holds the issuer's text or its key")
	}
	bt.counts(1, 1, 0)
	var listed *Status
	for _, st := range bt.b.List() {
		if st.Issuer {
			st := st
			listed = &st
		}
	}
	if listed == nil || listed.Device != is.Key() || listed.State != Lent || listed.Name != "pods" || listed.Serial != 900 || listed.Hours != 24 || listed.ReadOnly ||
		len(listed.Buckets) != 2 || listed.Buckets[0] != "restic" || listed.Buckets[1] != "velero" {
		t.Fatalf("the issuer as the book lists it: %+v", listed)
	}
	if got := bt.b.Issuers(); len(got) != 1 || !got["pods"] {
		t.Fatalf("the names lent to an issuer: %v", got)
	}

	// Every seat it signs is lent with its buckets, and with no other.
	one, two := seatOf(t, is), seatOf(t, is)
	for _, sc := range []*identity.SignedCertificate{one, two} {
		for _, bk := range []string{"velero", "restic"} {
			if lent, ro := bt.b.Lent(sc, bk); !lent || ro {
				t.Fatalf("a seat of the issuer and %s: lent %v, read only %v", bk, lent, ro)
			}
		}
		if lent, _ := bt.b.Lent(sc, "other"); lent {
			t.Fatal("a seat of the issuer is lent with a bucket the issuer was not")
		}
	}
	// A seat the member signed is lent as before.
	if !isLent(bt.b, seats[0].Device(), "velero") || isLent(bt.b, seats[0].Device(), "restic") || isLent(bt.b, seats[1].Device(), "velero") {
		t.Fatal("the seats the member signed are not lent as they were")
	}
	// Who is not lent with it: a seat of an issuer the book does not
	// hold, a seat under another appointment of the same key, a seat
	// the member signed for the issuer's own key, a device that is no
	// seat, and nobody.
	stranger := bt.issue(901, 24)
	if lent, _ := bt.b.Lent(seatOf(t, stranger), "velero"); lent {
		t.Fatal("a seat of an issuer the book does not hold is lent")
	}
	key, _ := identity.DeviceKeyFromSeed(is.Seed)
	again, err := identity.Appoint(bt.seed, identity.Appointment{Network: bt.self.Network, Issuer: is.Key(), Serial: 902, IssuedAt: time.Now().Add(-time.Minute), SeatHours: 24})
	if err != nil {
		t.Fatal(err)
	}
	dev, _ := identity.NewDeviceKey()
	underOther, err := identity.IssueSeat(key, again, dev.ID(), time.Now(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if lent, _ := bt.b.Lent(underOther, "velero"); lent {
		t.Fatal("a seat under another appointment of the issuer's key is lent")
	}
	if isLent(bt.b, is.Key(), "velero") {
		t.Fatal("a seat the member signed for the issuer's key is lent with the issuer's buckets")
	}
	if lent, _ := bt.b.Lent(&identity.SignedCertificate{Certificate: identity.Certificate{Device: is.Key(), Roles: []string{identity.RoleClient}}}, "velero"); lent {
		t.Fatal("a device that is no seat is lent")
	}
	if lent, _ := bt.b.Lent(nil, "velero"); lent {
		t.Fatal("nobody is lent")
	}

	// A name is lent one way or the other, and the same name again is
	// refused: the issuer's text was written once.
	if err := bt.b.Appoint(ctx, "pods", []string{"velero"}, false, &bt.issue(903, 24).Appointment); err == nil || !strings.Contains(err.Error(), "lent already") {
		t.Fatalf("the same name appointed again: %v", err)
	}
	if err := bt.b.Appoint(ctx, "december", []string{"velero"}, false, &bt.issue(904, 24).Appointment); err == nil || !strings.Contains(err.Error(), "lent already") {
		t.Fatalf("a name lent to seats, appointed: %v", err)
	}
	if _, err := bt.b.Lend(ctx, "pods", []string{"velero"}, 1); err == nil || !strings.Contains(err.Error(), "issuer") {
		t.Fatalf("a name lent to an issuer, lent to seats: %v", err)
	}
	if err := bt.b.Appoint(ctx, "twice", []string{"velero"}, false, &is.Appointment); err == nil {
		t.Fatal("the same issuer was put in the book twice")
	}
	// What is no appointment of this device's member.
	elsewhere, err := Appoint(bt.seed, "othernet", bt.self.Device, 905, time.Now(), 24, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	others, err := Appoint(testSeed(40), bt.self.Network, bt.self.Device, 906, time.Now(), 24, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	changedAp := bt.issue(907, 24).Appointment
	changedAp.Appointment.SeatHours = 100
	for name, ap := range map[string]*identity.SignedAppointment{"of another network": &elsewhere.Appointment, "of another member": &others.Appointment, "that was changed": &changedAp, "that is none": nil} {
		if err := bt.b.Appoint(ctx, "new", []string{"velero"}, false, ap); err == nil {
			t.Errorf("an appointment %s was taken", name)
		}
	}
	if err := bt.b.Appoint(ctx, "new", []string{"nothere"}, false, &bt.issue(908, 24).Appointment); err == nil {
		t.Error("an issuer was lent a bucket this device does not keep")
	}
	if err := bt.b.Appoint(ctx, "new", nil, false, &bt.issue(909, 24).Appointment); err == nil {
		t.Error("an issuer was lent no bucket")
	}
	if got := bt.b.Issuers(); len(got) != 1 {
		t.Fatalf("a refused appointment is in the book: %v", got)
	}

	// The book reads again as it was.
	bt.open()
	if err := bt.b.Err(); err != nil {
		t.Fatal(err)
	}
	if lent, _ := bt.b.Lent(one, "restic"); !lent {
		t.Fatal("a seat of the issuer is not lent after the book was read again")
	}

	// Ended: its seats are answered nothing from that moment, the ones
	// signed afterwards too, and the questions of its seats end by its
	// key.
	bt.s3.taken()
	ended, err := bt.b.End("pods")
	if err != nil || len(ended) != 1 || ended[0] != is.Key() {
		t.Fatalf("ending the issuer's lending: %v %v", ended, err)
	}
	if got := bt.s3.taken(); len(got) != 1 || got[0] != is.Key() {
		t.Fatalf("the interface was told to end the questions of %v", got)
	}
	for _, sc := range []*identity.SignedCertificate{one, two, seatOf(t, is)} {
		if lent, _ := bt.b.Lent(sc, "velero"); lent {
			t.Fatal("a seat of an ended issuer is lent")
		}
	}
	if got := bt.b.EndedSeats(); len(got) != 1 || got[0] != is.Key() {
		t.Fatalf("what waits to be revoked: %v", got)
	}
	if raw := bt.file(); !bytes.Contains(raw, []byte(`"version": 3`)) {
		t.Fatal("a book that holds an ended issuer is not version 3: the revocation needs its serial")
	}
	// The name is free again, for seats or for another issuer.
	if err := bt.b.Appoint(ctx, "pods", []string{"velero"}, true, &bt.issue(910, 12).Appointment); err != nil {
		t.Fatalf("a name whose issuer was ended, appointed again: %v", err)
	}
	if got := bt.b.ReadOnly(); !got["pods"] {
		t.Fatal("an issuer lent to read only is not said to read only")
	}
	// Revoked: both leave, and the book is what it was before any
	// issuer, byte for byte.
	var keys []identity.Key
	for _, st := range bt.b.List() {
		if st.Issuer {
			keys = append(keys, st.Device)
		}
	}
	if n, err := bt.b.Revoked(keys); err != nil || n != 2 {
		t.Fatalf("the issuers left the book: %d %v", n, err)
	}
	if after := bt.file(); !bytes.Equal(after, before) {
		t.Fatalf("a book whose issuers left is not what it was before them:\n%s\n%s", before, after)
	}
}

// An issuer lent to read only reads: the one answer says both, for
// every seat it signs.
func TestAnIssuerLentToReadOnly(t *testing.T) {
	bt := newBookTest(t)
	is := bt.issue(900, 24)
	if err := bt.b.Appoint(context.Background(), "restore", []string{"velero"}, true, &is.Appointment); err != nil {
		t.Fatal(err)
	}
	if lent, ro := bt.b.Lent(seatOf(t, is), "velero"); !lent || !ro {
		t.Fatalf("a seat of an issuer lent to read only: lent %v, read only %v", lent, ro)
	}
	if raw := bt.file(); !bytes.Contains(raw, []byte(`"version": 3`)) || !bytes.Contains(raw, []byte(`"read_only": true`)) {
		t.Fatal("the book does not say that the issuer's seats only read")
	}
}

// The guards refuse an appointment: the one of every lending, and the
// one of a book that an earlier agent does not read.
func TestTheGuardRefusesAnAppointment(t *testing.T) {
	ctx := context.Background()
	for _, which := range []string{"lend", "issuer", "read-only"} {
		bt := newBookTest(t)
		no := errors.New("an earlier agent is kept beside this one")
		cfg := Config{Dir: bt.dir, Self: bt.self, Log: quiet()}
		switch which {
		case "lend":
			cfg.Guard = func() error { return no }
		case "issuer":
			cfg.GuardIssuer = func() error { return no }
		case "read-only":
			cfg.GuardReadOnly = func() error { return no }
		}
		bt.b = Open(cfg)
		bt.b.SetBuckets(bt.s3)
		err := bt.b.Appoint(ctx, "pods", []string{"velero"}, which == "read-only", &bt.issue(900, 24).Appointment)
		if !errors.Is(err, no) {
			t.Fatalf("%s: the guard did not refuse: %v", which, err)
		}
		if _, err := os.Stat(BookFile(bt.dir)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s: a refused appointment wrote the book", which)
		}
	}
}

// A book that holds an issuer is read strictly: an issuer in a book of
// another version, an issuer with no serial or no hours, one that is
// free or holds a text, and a version 3 with no issuer are no book.
func TestABookWithAnIssuerIsReadStrictly(t *testing.T) {
	bt := newBookTest(t)
	bt.make(1)
	is := bt.issue(900, 24)
	if err := bt.b.Appoint(context.Background(), "pods", []string{"velero"}, false, &is.Appointment); err != nil {
		t.Fatal(err)
	}
	good := string(bt.file())
	for name, bad := range map[string]string{
		"version 1 with an issuer":   strings.Replace(good, `"version": 3`, `"version": 1`, 1),
		"version 2 with an issuer":   strings.Replace(good, `"version": 3`, `"version": 2`, 1),
		"version 4":                  strings.Replace(good, `"version": 3`, `"version": 4`, 1),
		"an issuer with serial 0":    strings.Replace(good, `"serial": 900`, `"serial": 0`, 1),
		"an issuer with no hours":    strings.Replace(good, `"hours": 24`, `"hours": 0`, 1),
		"an issuer of a year":        strings.Replace(good, `"hours": 24`, `"hours": 8760`, 1),
		"an issuer with a word more": strings.Replace(good, `"serial": 900`, `"serial": 900, "seed": "x"`, 1),
		"an issuer that is free":     strings.Replace(strings.Replace(good, `"name": "pods",`, ``, 1), `"lent"`, `"was"`, 1),
	} {
		if bad == good {
			t.Fatalf("%s: the file was not changed", name)
		}
		if err := os.WriteFile(BookFile(bt.dir), []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		bt.open()
		if bt.b.Err() == nil {
			t.Errorf("%s was read as a book", name)
		}
		if lent, _ := bt.b.Lent(seatOf(t, is), "velero"); lent {
			t.Errorf("%s: a seat is lent by a book that does not read", name)
		}
		if raw, _ := os.ReadFile(BookFile(bt.dir)); string(raw) != bad {
			t.Errorf("%s: a book that does not read was written over", name)
		}
	}
	// Version 3 with no issuer in it.
	if err := os.WriteFile(BookFile(bt.dir), []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	bt.open()
	if _, err := bt.b.Revoked([]identity.Key{is.Key()}); err != nil {
		t.Fatal(err)
	}
	none := strings.Replace(string(bt.file()), `"version": 1`, `"version": 3`, 1)
	if err := os.WriteFile(BookFile(bt.dir), []byte(none), 0o600); err != nil {
		t.Fatal(err)
	}
	bt.open()
	if bt.b.Err() == nil {
		t.Error("version 3 with no issuer was read as a book")
	}
}

// The member's word that every seat made before a moment is ended takes
// out of the book what it ends: the seats whose certificate is older
// and the issuers whose appointment is, lent or not, and nothing made
// after.
func TestWhatWasMadeBeforeLeavesTheBook(t *testing.T) {
	ctx := context.Background()
	bt := newBookTest(t)
	old := bt.make(3)
	if _, err := bt.b.Lend(ctx, "december", []string{"velero"}, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := bt.b.Lend(ctx, "gone", []string{"velero"}, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := bt.b.End("gone"); err != nil {
		t.Fatal(err)
	}
	is := bt.issue(900, 24)
	if err := bt.b.Appoint(ctx, "pods", []string{"velero"}, false, &is.Appointment); err != nil {
		t.Fatal(err)
	}
	moment := time.Now().Add(2 * time.Second).UTC().Truncate(time.Second)
	// Made after the moment: a seat and an issuer.
	late, err := Make(bt.seed, bt.self.Network, bt.self.Device, 950, moment.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if err := bt.b.Add([]*Seat{late}); err != nil {
		t.Fatal(err)
	}
	lateIs, err := Appoint(bt.seed, bt.self.Network, bt.self.Device, 951, moment.Add(time.Second), 24, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if err := bt.b.Appoint(ctx, "later", []string{"velero"}, false, &lateIs.Appointment); err != nil {
		t.Fatal(err)
	}
	bt.s3.taken()
	rec, err := identity.EndSeats(bt.seed, identity.SeatsEnded{Network: bt.self.Network, Before: moment})
	if err != nil {
		t.Fatal(err)
	}
	// Another member's word, this member's for another network and a
	// record that was changed take nothing out.
	others, _ := identity.EndSeats(testSeed(40), identity.SeatsEnded{Network: bt.self.Network, Before: moment})
	elsewhere, _ := identity.EndSeats(bt.seed, identity.SeatsEnded{Network: "othernet", Before: moment})
	later := *rec
	later.SeatsEnded.Before = moment.Add(time.Hour)
	for name, bad := range map[string]*identity.SignedSeatsEnded{"another member's": others, "of another network": elsewhere, "that was changed": &later, "that is none": nil} {
		if n, err := bt.b.EndedBefore(bad); err == nil || n != 0 {
			t.Errorf("a record %s took %d out of the book", name, n)
		}
	}
	if len(bt.b.List()) != 6 {
		t.Fatalf("a record that is not this member's changed the book: %d left", len(bt.b.List()))
	}
	n, err := bt.b.EndedBefore(rec)
	if err != nil || n != 4 {
		t.Fatalf("%d left the book for what was made before, and 4 were: %v", n, err)
	}
	var left []identity.Key
	for _, st := range bt.b.List() {
		left = append(left, st.Device)
	}
	if len(left) != 2 || !sameKeys(left, []identity.Key{late.Device(), lateIs.Key()}) {
		t.Fatalf("what is left in the book: %v", left)
	}
	// The ones that were lent had their questions ended.
	if got := bt.s3.taken(); len(got) != 2 || !sameKeys(got, []identity.Key{old[0].Device(), is.Key()}) {
		t.Fatalf("the questions that were ended: %v", got)
	}
	if lent, _ := bt.b.Lent(seatOf(t, is), "velero"); lent {
		t.Fatal("a seat of an issuer that was ended with the others is lent")
	}
	if n, err := bt.b.EndedBefore(rec); err != nil || n != 0 {
		t.Fatalf("the same moment again took %d out: %v", n, err)
	}
}

// The log of the keeping device holds nothing of an issuer but the
// short name of its key and counts: no text, no name of a lending and
// no bucket.
func TestTheLogHoldsNothingOfAnIssuer(t *testing.T) {
	ctx := context.Background()
	bt := newBookTest(t)
	is := bt.issue(900, 24)
	if err := bt.b.Appoint(ctx, "secretname", []string{"velero"}, false, &is.Appointment); err != nil {
		t.Fatal(err)
	}
	if _, err := bt.b.End("secretname"); err != nil {
		t.Fatal(err)
	}
	if _, err := bt.b.Revoked([]identity.Key{is.Key()}); err != nil {
		t.Fatal(err)
	}
	log := bt.log.String()
	if !strings.Contains(log, "an issuer was appointed") || !strings.Contains(log, is.Key().Short()) {
		t.Fatalf("the log does not say that an issuer was appointed:\n%s", log)
	}
	text, _ := is.Text()
	for what, s := range map[string]string{"the name of the lending": "secretname", "a bucket": "velero", "the issuer's text": strings.TrimPrefix(text, issuerPrefix)[:32], "the whole key": is.Key().String()} {
		if strings.Contains(log, s) {
			t.Errorf("the log holds %s", what)
		}
	}
}

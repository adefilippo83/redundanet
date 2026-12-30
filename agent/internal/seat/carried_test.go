package seat

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// The lendings that come with a bucket a device takes from the one that
// kept it (RFC 0007, "Several devices that keep"): the issuers that
// device had lent the bucket to are lent with it here, each under the
// appointment the other device's root named. A seat that was lent as a
// text is not carried, an issuer that was ended here is never lent
// again, and what the book holds otherwise stops the taking.
func TestTheLendingsThatComeWithABucket(t *testing.T) {
	ctx := context.Background()
	bt := newBookTest(t)
	seats := bt.make(1)
	if _, err := bt.b.Lend(ctx, "december", []string{"velero"}, 1); err != nil {
		t.Fatal(err)
	}
	is, ro := bt.issue(900, 24), bt.issue(901, 12)
	if err := bt.b.Appoint(ctx, "pods", []string{"velero", "restic"}, false, &is.Appointment); err != nil {
		t.Fatal(err)
	}
	if err := bt.b.Appoint(ctx, "readers", []string{"velero"}, true, &ro.Appointment); err != nil {
		t.Fatal(err)
	}

	// What the keeping device's root carries of a bucket: its issuers,
	// in the order of their keys, and no seat.
	got := bt.b.Issued("velero")
	if len(got) != 2 || got[0].Issuer.String() >= got[1].Issuer.String() {
		t.Fatalf("the issuers lent with the bucket: %+v", got)
	}
	by := map[identity.Key]Carried{got[0].Issuer: got[0], got[1].Issuer: got[1]}
	if c := by[is.Key()]; c.Name != "pods" || c.Serial != 900 || c.Hours != 24 || c.ReadOnly || !c.Ends.IsZero() || c.Made.IsZero() || c.Lent.IsZero() {
		t.Fatalf("the issuer as it is carried: %+v", c)
	}
	if c := by[ro.Key()]; c.Name != "readers" || c.Serial != 901 || c.Hours != 12 || !c.ReadOnly {
		t.Fatalf("the issuer that reads as it is carried: %+v", c)
	}
	if one := bt.b.Issued("restic"); len(one) != 1 || one[0].Issuer != is.Key() {
		t.Fatalf("the issuers lent with the other bucket: %+v", one)
	}
	if none := bt.b.Issued("other"); len(none) != 0 {
		t.Fatalf("a bucket that is lent to no issuer carries %+v", none)
	}

	// Another device of the member takes the bucket.
	other := func() *bookTest {
		tk := &bookTest{t: t, dir: t.TempDir(), seed: bt.seed, s3: &s3Fake{keeps: map[string]bool{"velero": true, "restic": true, "own": true}}, log: &bytes.Buffer{}}
		tk.self = Self{Network: "testnet", Member: bt.seed.MemberKey(), Device: deviceOf(t, 3).ID()}
		tk.open()
		return tk
	}
	tk := other()
	if err := tk.b.Adopt("velero", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(BookFile(tk.dir)); err == nil {
		t.Fatal("a bucket that came with no issuer made a book")
	}
	if err := tk.b.Adopt("velero", got); err != nil {
		t.Fatal(err)
	}
	raw := tk.file()
	if !bytes.Contains(raw, []byte(`"version": 3`)) || bytes.Count(raw, []byte(`"issuer"`)) != 2 {
		t.Fatal("the book of the device that took the bucket is not version 3 with the two issuers")
	}
	one, reads := seatOf(t, is), seatOf(t, ro)
	if lent, readOnly := tk.b.Lent(one, "velero"); !lent || readOnly {
		t.Fatalf("a seat of the issuer on the device that took the bucket: lent %v, read only %v", lent, readOnly)
	}
	if lent, readOnly := tk.b.Lent(reads, "velero"); !lent || !readOnly {
		t.Fatalf("a seat of the issuer that reads on the device that took the bucket: lent %v, read only %v", lent, readOnly)
	}
	if lent, _ := tk.b.Lent(one, "restic"); lent {
		t.Fatal("a seat is lent with a bucket that was not taken")
	}
	// The seat that was lent as a text stays the one device's that made it.
	if isLent(tk.b, seats[0].Device(), "velero") {
		t.Fatal("a seat that was lent as a text came with the bucket")
	}
	names := func(b *Book) map[identity.Key]string {
		out := map[identity.Key]string{}
		for _, st := range b.List() {
			out[st.Device] = st.Name
		}
		return out
	}
	if n := names(tk.b); n[is.Key()] != "pods" || n[ro.Key()] != "readers" || len(n) != 2 {
		t.Fatalf("the names the lendings came under: %v", n)
	}

	// Taking it again changes nothing, and a second bucket of the same
	// issuer is lent with the one lending.
	if err := tk.b.Adopt("velero", got); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(tk.file(), raw) {
		t.Fatal("the lendings that were there already changed the book")
	}
	if err := tk.b.Adopt("restic", bt.b.Issued("restic")); err != nil {
		t.Fatal(err)
	}
	if lent, _ := tk.b.Lent(one, "restic"); !lent {
		t.Fatal("the second bucket is not lent to the issuer that came with it")
	}
	if bytes.Count(tk.file(), []byte(`"issuer"`)) != 2 {
		t.Fatal("a second bucket of an issuer made a second lending")
	}

	// What the book holds otherwise stops the taking, and changes
	// nothing in it.
	held := tk.file()
	wrong := func(what string, c Carried) {
		t.Helper()
		if err := tk.b.Adopt("velero", []Carried{c}); err == nil {
			t.Errorf("%s was taken", what)
		}
		if !bytes.Equal(tk.file(), held) {
			t.Fatalf("%s changed the book", what)
		}
	}
	c := by[is.Key()]
	again := c
	again.Serial = 902
	wrong("an issuer under another appointment", again)
	reading := c
	reading.ReadOnly = true
	wrong("an issuer that reads where the book says it writes", reading)
	none := c
	none.Issuer = identity.Key{}
	wrong("an issuer with no key", none)
	self := c
	self.Issuer = tk.self.Device
	wrong("the device itself as an issuer", self)
	long := c
	long.Hours = identity.MaxSeatHours + 1
	wrong("an issuer whose seats last longer than a seat may", long)
	short := c
	short.Hours = 0
	wrong("an issuer whose seats last no time", short)
	zero := c
	zero.Serial = 0
	wrong("an issuer under no appointment", zero)
	if err := tk.b.Adopt("No Bucket", got); err == nil {
		t.Error("a bucket of no bucket's name was taken")
	}
	made := tk.make(1)
	asSeat := c
	asSeat.Issuer = made[0].Device()
	held = tk.file()
	wrong("a key the book holds as a seat", asSeat)

	// An issuer that was ended here is never lent again: the bucket is
	// taken without it.
	if _, err := tk.b.End("pods"); err != nil {
		t.Fatal(err)
	}
	if err := tk.b.Adopt("velero", got); err != nil {
		t.Fatalf("a bucket whose issuer was ended here: %v", err)
	}
	if lent, _ := tk.b.Lent(one, "velero"); lent {
		t.Fatal("an issuer that was ended on this device is lent again")
	}
	if lent, _ := tk.b.Lent(reads, "velero"); !lent {
		t.Fatal("the issuer that was not ended is lent no longer")
	}

	// A name is one lending's: an issuer that comes under a name this
	// device lent already is given a name of its own.
	nm := other()
	own := nm.issue(950, 24)
	if err := nm.b.Appoint(ctx, "pods", []string{"own"}, false, &own.Appointment); err != nil {
		t.Fatal(err)
	}
	if err := nm.b.Adopt("velero", got); err != nil {
		t.Fatal(err)
	}
	if n := names(nm.b); n[own.Key()] != "pods" || n[is.Key()] != "pods-"+is.Key().Short() || n[ro.Key()] != "readers" {
		t.Fatalf("the names of the lendings beside one of that name: %v", n)
	}
	if lent, _ := nm.b.Lent(one, "velero"); !lent {
		t.Fatal("the issuer that came under a name of its own is not lent")
	}
	if lent, _ := nm.b.Lent(seatOf(t, own), "velero"); lent {
		t.Fatal("the device's own issuer of that name is lent with the bucket that came")
	}

	// A book the agent does not read lends nothing, takes nothing and
	// is not written over.
	un := other()
	junk := []byte(`{"version": 9}` + "\n")
	if err := os.WriteFile(BookFile(un.dir), junk, 0o600); err != nil {
		t.Fatal(err)
	}
	un.open()
	if err := un.b.Adopt("velero", got); err == nil {
		t.Fatal("a book that is not read took lendings")
	}
	if !bytes.Equal(un.file(), junk) {
		t.Fatal("a book that is not read was written over")
	}
	if len(un.b.Issued("velero")) != 0 {
		t.Fatal("a book that is not read carries lendings")
	}
}

// noRoom is a device whose root cannot say that a bucket is lent to one
// more issuer.
type noRoom struct{ *s3Fake }

func (noRoom) Room(context.Context, string) error {
	return errors.New("this device has no room in its root")
}

// A bucket that another device can take says in its device's root which
// issuers it is lent to. Where that root has no room for one more, the
// bucket is lent to no further issuer, and the book is as it was; a seat
// that is lent as a text, which no root names, is lent as before.
func TestABucketWithNoRoomIsLentToNoIssuer(t *testing.T) {
	ctx := context.Background()
	bt := newBookTest(t)
	bt.make(1)
	bt.b.SetBuckets(noRoom{bt.s3})
	before := bt.file()
	is := bt.issue(900, 24)
	err := bt.b.Appoint(ctx, "pods", []string{"velero"}, false, &is.Appointment)
	if err == nil || !strings.Contains(err.Error(), "velero: this device has no room in its root") {
		t.Fatalf("a bucket with no room was lent to an issuer: %v", err)
	}
	if !bytes.Equal(bt.file(), before) || len(bt.b.Issued("velero")) != 0 {
		t.Fatal("an appointment that was refused changed the book")
	}
	if _, err := bt.b.Lend(ctx, "december", []string{"velero"}, 1); err != nil {
		t.Fatalf("a seat lent as a text, where the root has no room: %v", err)
	}
}

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/api"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/issuer"
	"github.com/adefilippo83/redundanet/agent/internal/seat"
)

// noneOlder is a hub's status in which no storage device runs a version
// before the one that knows a seat that ends.
const noneOlder = `{"devices":[]}`

func phraseOf(seed identity.Seed) string { return strings.Join(seed.Phrase(), " ") + "\n" }

// gone reports whether nothing is at a path.
func gone(path string) bool {
	_, err := os.Stat(path)
	return errors.Is(err, os.ErrNotExist)
}

// endingSeat is a seat an issuer signed for a new device, now.
func endingSeat(t *testing.T, is *seat.Issuer) *identity.SignedCertificate {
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

// An issuer is appointed with the phrase and with nothing else (RFC
// 0007): the command makes its key, signs the appointment and has the
// agent lend the buckets to every seat the issuer signs. The issuer's
// text is written once, to the file --out names for its owner alone or
// to the output, and nowhere else: not in what the command says, not in
// the log, and nothing of it is with the agent.
func TestSeatsAppoint(t *testing.T) {
	r := newSeatsRig(t)
	r.status = noneOlder
	dir := t.TempDir()
	file := filepath.Join(dir, "issuer.txt")
	out, said, err := r.run(&r.seed, "appoint", "clusterseven", "--bucket", "velero", "--bucket", "restic", "--hours", "6", "--out", file)
	if err != nil {
		t.Fatal(err)
	}
	if out != "" {
		t.Fatal("with --out something was written to the output")
	}
	is, err := issuerFromFile(file)
	if err != nil {
		t.Fatal(err)
	}
	a := is.Appointment.Appointment
	if is.Keeper != r.device || is.Member() != r.seed.MemberKey() || is.Network() != "testnet" || a.SeatHours != 6 || !a.EndsAt.IsZero() || a.Serial == 0 {
		t.Fatalf("the issuer that was appointed: kept by %s, %+v", is.Keeper.Short(), a)
	}
	if !gone(file + ".new") {
		t.Fatal("the file the issuer was written to first was left behind")
	}
	if fi, err := os.Stat(file); err != nil || (runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600) {
		t.Fatalf("the issuer's file is not for its owner alone: %v", err)
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.TrimSpace(string(raw))
	secret := text[len(text)-40:]
	if !strings.Contains(said, is.Key().String()) || !strings.Contains(said, "seats of 6 hours") || !strings.Contains(said, "read, write and delete") {
		t.Fatalf("what the command says of the issuer:\n%s", said)
	}
	if strings.Contains(said, secret) {
		t.Fatal("the command said a part of the issuer's text")
	}
	// The agent lends the buckets to every seat that issuer signs.
	if got := r.book.Issuers(); len(got) != 1 || !got["clusterseven"] {
		t.Fatalf("the names lent to an issuer: %v", got)
	}
	sc := endingSeat(t, is)
	for _, bk := range []string{"velero", "restic"} {
		if lent, ro := r.book.Lent(sc, bk); !lent || ro {
			t.Fatalf("a seat of the issuer and %s: lent %v, read only %v", bk, lent, ro)
		}
	}
	// The book and the log hold nothing that signs, and the log names
	// no lending and no bucket.
	book, err := os.ReadFile(seat.BookFile(r.dir))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(book, []byte(secret)) || !bytes.Contains(book, []byte(`"version": 3`)) {
		t.Fatal("the book holds the issuer's text, or is not version 3")
	}
	log := r.log.String()
	if !strings.Contains(log, "an issuer was appointed") {
		t.Fatalf("the log does not say that an issuer was appointed:\n%s", log)
	}
	for what, s := range map[string]string{"the issuer's text": secret, "the name of the lending": "clusterseven", "a bucket": "velero", "the issuer's whole key": is.Key().String()} {
		if strings.Contains(log, s) {
			t.Errorf("the log holds %s", what)
		}
	}
	// The list has the issuer beside the seats, with its key whole:
	// that is what a device is told with --issuer.
	list, _, err := r.run(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"issuers: 1 (1 lent, 0 ended)", "--issuer " + is.Key().String(), "signs seats of 6 hours", "lent to clusterseven"} {
		if !strings.Contains(list, want) {
			t.Errorf("the list does not say %q:\n%s", want, list)
		}
	}

	// `seats show` reads an issuer's file: which key it is, on any
	// machine, and nothing of its text.
	shown, _, err := r.run(nil, "show", "--seat-file", file)
	if err != nil {
		t.Fatal(err)
	}
	if want := is.Key().String() + "  network testnet  issuer, kept by " + r.device.String() + ", signs seats of 6 hours\n"; shown != want {
		t.Fatalf("an issuer's file as seats show says it:\n%s", shown)
	}
	if strings.Contains(shown, secret) {
		t.Fatal("seats show printed a part of the issuer's text")
	}

	// To the output where no file is named: the one line, and nothing
	// else there. To read only, and until a day.
	out, said, err = r.run(&r.seed, "appoint", "second", "--bucket", "velero", "--read-only", "--days", "30")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 1 {
		t.Fatalf("the output has %d lines, and an issuer is one", len(lines))
	}
	second, err := seat.ParseIssuer(lines[0])
	if err != nil {
		t.Fatal(err)
	}
	a2 := second.Appointment.Appointment
	if until := time.Until(a2.EndsAt); a2.SeatHours != seat.DefaultSeatHours || until < 30*24*time.Hour-time.Minute || until > 30*24*time.Hour+time.Minute {
		t.Fatalf("the second appointment: %+v", a2)
	}
	if !strings.Contains(said, "to read only") || !strings.Contains(said, "until ") || !strings.Contains(said, "change nothing") || strings.Contains(said, lines[0][len(lines[0])-40:]) {
		t.Fatalf("what the command says of an issuer that only reads:\n%s", said)
	}
	if lent, ro := r.book.Lent(endingSeat(t, second), "velero"); !lent || !ro {
		t.Fatalf("a seat of an issuer lent to read only: lent %v, read only %v", lent, ro)
	}
	if lent, _ := r.book.Lent(endingSeat(t, second), "restic"); lent {
		t.Fatal("a seat of the second issuer is lent with a bucket of the first")
	}

	// What is refused, and that nothing is left of it. The same name
	// again, before the phrase is asked for.
	if _, _, err := r.run(nil, "appoint", "clusterseven", "--bucket", "velero"); err == nil || !strings.Contains(err.Error(), "lent already") {
		t.Fatalf("the same name appointed again: %v", err)
	}
	// Another member's phrase.
	other := testPhrase(9)
	third := filepath.Join(dir, "third.txt")
	if _, _, err := r.run(&other, "appoint", "third", "--bucket", "velero", "--out", third); err == nil {
		t.Fatal("an issuer was appointed with another member's phrase")
	}
	// A bucket this device does not keep.
	if _, _, err := r.run(&r.seed, "appoint", "third", "--bucket", "nothere", "--out", third); err == nil {
		t.Fatal("an issuer was lent a bucket this device does not keep")
	}
	if !gone(third) || !gone(third+".new") {
		t.Fatal("an appointment that was refused left a file")
	}
	// A file that was there is left as it was by an appointment that
	// was refused.
	if err := os.WriteFile(third, []byte("kept\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.run(&r.seed, "appoint", "third", "--bucket", "nothere", "--out", third); err == nil {
		t.Fatal("an issuer was lent a bucket this device does not keep")
	}
	if b, _ := os.ReadFile(third); string(b) != "kept\n" || !gone(third+".new") {
		t.Fatal("an appointment that was refused changed a file that was there")
	}
	for _, args := range [][]string{
		{"appoint"},
		{"appoint", "x"},
		{"appoint", "x", "y", "--bucket", "velero"},
		{"appoint", "x", "--bucket", "velero", "--hours", "0"},
		{"appoint", "x", "--bucket", "velero", "--hours", "169"},
		{"appoint", "x", "--bucket", "velero", "--days", "-1"},
		{"appoint", "x", "--bucket", "velero", "--count", "2"},
		{"appoint", "x", "--bucket", "velero", "--made-before", "now"},
		{"lend", "x", "--bucket", "velero", "--hours", "5"},
		{"lend", "x", "--bucket", "velero", "--days", "5"},
		{"lend", "x", "--bucket", "velero", "--yes"},
		{"end", "x", "--made-before", "now"},
	} {
		if _, _, err := r.run(&r.seed, args...); err == nil {
			t.Errorf("seats %s was taken", strings.Join(args, " "))
		}
	}
	if got := r.book.Issuers(); len(got) != 2 {
		t.Fatalf("a refused appointment is in the book: %v", got)
	}
}

// Before it makes anything `seats appoint` asks a hub's status which
// versions the storage devices run, says which are before the one that
// knows a seat that ends, and asks. It refuses nothing by itself.
func TestSeatsAppointSaysWhichStorageDevicesAreOlder(t *testing.T) {
	r := newSeatsRig(t)
	r.status = fmt.Sprintf(`{"devices":[
		{"device":"aaaaaaaabbbbbbbb","name":"node-old","roles":["storage"],"version":"3.0.95"},
		{"device":"ccccccccdddddddd","name":"node-new","roles":["storage","keyless"],"version":%q},
		{"device":"eeeeeeeeffffffff","name":"laptop-old","roles":["client"],"version":"3.0.90"},
		{"device":"gggggggghhhhhhhh","name":"node-silent","roles":["storage","client"],"version":""},
		{"device":"iiiiiiiijjjjjjjj","name":"node-dev","roles":["storage"],"version":"dev"}]}`, issuerRead)
	// No: nothing is appointed, and the phrase is not asked for.
	_, said, err := r.runTyped("no\n", "appoint", "one", "--bucket", "velero")
	if err == nil || !strings.Contains(err.Error(), "nothing was appointed") {
		t.Fatalf("an answer that is not yes: %v", err)
	}
	if !strings.Contains(said, "node-old (3.0.95)") || !strings.Contains(said, "node-silent (no version said)") {
		t.Fatalf("the storage devices that are older are not named:\n%s", said)
	}
	for _, not := range []string{"node-new", "laptop-old", "node-dev"} {
		if strings.Contains(said, not) {
			t.Errorf("%s is named as a storage device that is older:\n%s", not, said)
		}
	}
	if len(r.book.Issuers()) != 0 {
		t.Fatal("an issuer was appointed after a no")
	}
	// Yes, and then the phrase.
	if _, _, err := r.runTyped("yes\n"+phraseOf(r.seed), "appoint", "one", "--bucket", "velero"); err != nil {
		t.Fatal(err)
	}
	// --yes: said, and not asked.
	if _, said, err = r.run(&r.seed, "appoint", "two", "--bucket", "velero", "--yes"); err != nil || !strings.Contains(said, "node-old (3.0.95)") {
		t.Fatalf("with --yes: %v\n%s", err, said)
	}
	// No hub answers: that is said, and the issuer is appointed.
	r.status = ""
	if _, said, err = r.run(&r.seed, "appoint", "three", "--bucket", "velero"); err != nil || !strings.Contains(said, "no hub said") {
		t.Fatalf("with no hub that answers: %v\n%s", err, said)
	}
	// None is older: nothing is said of it.
	r.status = noneOlder
	if _, said, err = r.run(&r.seed, "appoint", "four", "--bucket", "velero"); err != nil || strings.Contains(said, "before "+issuerRead) {
		t.Fatalf("with no storage device that is older: %v\n%s", err, said)
	}
	if got := r.book.Issuers(); len(got) != 4 {
		t.Fatalf("the issuers in the book: %v", got)
	}
}

// An issuer is ended as a lending is, and revoked with one revocation
// of today's kind: its key and the serial of its appointment, which
// every seat it signed goes with and no other certificate.
func TestSeatsRevokeAnIssuer(t *testing.T) {
	r := newSeatsRig(t)
	r.status = noneOlder
	out, _, err := r.run(&r.seed, "appoint", "clusterseven", "--bucket", "velero")
	if err != nil {
		t.Fatal(err)
	}
	is, err := seat.ParseIssuer(strings.TrimSpace(out))
	if err != nil {
		t.Fatal(err)
	}
	sc := endingSeat(t, is)
	if _, said, err := r.run(nil, "revoke"); err != nil || !strings.Contains(said, "no seat was ended") {
		t.Fatalf("a revoke with nothing ended: %v\n%s", err, said)
	}
	_, said, err := r.run(nil, "end", "clusterseven")
	if err != nil || !strings.Contains(said, "the issuer lent to clusterseven was ended") || !strings.Contains(said, "seats revoke") {
		t.Fatalf("ending an issuer's lending: %v\n%s", err, said)
	}
	if lent, _ := r.book.Lent(sc, "velero"); lent {
		t.Fatal("a seat of an ended issuer is lent")
	}
	if list, _, _ := r.run(nil); !strings.Contains(list, "issuers: 1 (0 lent, 1 ended)") || !strings.Contains(list, "An ended issuer's seats") {
		t.Fatalf("the list of an ended issuer:\n%s", list)
	}
	if _, said, err = r.run(&r.seed, "revoke"); err != nil || !strings.Contains(said, "seats and issuers revoked: 1") {
		t.Fatalf("revoking the issuer: %v\n%s", err, said)
	}
	if len(r.revoked) != 1 {
		t.Fatalf("%d revocations were handed over, and an issuer is one", len(r.revoked))
	}
	rv := r.revoked[0]
	if err := rv.Verify(); err != nil {
		t.Fatal(err)
	}
	if rv.Revocation.Device != is.Key() || rv.Revocation.Serial != is.Appointment.Appointment.Serial || rv.Revocation.Serial == 0 {
		t.Fatalf("the revocation: %+v", rv.Revocation)
	}
	if !rv.Covers(sc) || !rv.Covers(endingSeat(t, is)) {
		t.Fatal("the revocation does not cover a seat the issuer signed")
	}
	// Another issuer of the member, and a seat the member signed, are
	// not covered.
	otherIs, err := seat.Appoint(r.seed, "testnet", r.device, 990, time.Now().Add(-time.Minute), 24, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	plain, err := seat.Make(r.seed, "testnet", r.device, 991, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if rv.Covers(endingSeat(t, otherIs)) || rv.Covers(&plain.Certificate) {
		t.Fatal("the revocation of one issuer covers another certificate of the member")
	}
	if len(r.book.List()) != 0 {
		t.Fatal("a revoked issuer is still in the book")
	}
}

// One record ends every seat and every issuer of the member made
// before a moment, the ones that are lent too. It is signed with the
// phrase, is not one of the revocations a device keeps a bounded number
// of, and what it ends leaves the book.
func TestSeatsRevokeMadeBefore(t *testing.T) {
	r := newSeatsRig(t)
	r.status = noneOlder
	if _, _, err := r.run(&r.seed, "make", "3"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.run(nil, "lend", "december", "--bucket", "velero"); err != nil {
		t.Fatal(err)
	}
	out, _, err := r.run(&r.seed, "appoint", "clusterseven", "--bucket", "velero")
	if err != nil {
		t.Fatal(err)
	}
	is, err := seat.ParseIssuer(strings.TrimSpace(out))
	if err != nil {
		t.Fatal(err)
	}
	sc := endingSeat(t, is)
	// A record ends what was made before its second.
	time.Sleep(1100 * time.Millisecond)

	other := testPhrase(9)
	if _, _, err := r.run(&other, "revoke", "--made-before", "now"); err == nil || len(r.ended) != 0 {
		t.Fatalf("a record was signed with another member's phrase: %v", err)
	}
	began := time.Now()
	_, said, err := r.run(&r.seed, "revoke", "--made-before", "now")
	if err != nil {
		t.Fatal(err)
	}
	if len(r.ended) != 1 || len(r.revoked) != 0 {
		t.Fatalf("%d records and %d revocations were handed over, and it is one record and no revocation", len(r.ended), len(r.revoked))
	}
	rec := r.ended[0]
	if err := rec.Verify(); err != nil {
		t.Fatal(err)
	}
	e := rec.SeatsEnded
	if e.Network != "testnet" || e.Member != r.seed.MemberKey() || e.Before.After(time.Now()) || e.Before.Before(began.Add(-2*time.Second)) {
		t.Fatalf("the record: %+v", e)
	}
	if !rec.Covers(sc) {
		t.Fatal("the record does not cover a seat of an issuer appointed before its moment")
	}
	for _, want := range []string{"2 of 4 storage servers", "1 of 2 hubs", "4 left this device's list", "on every device of the network"} {
		if !strings.Contains(said, want) {
			t.Errorf("the command does not say %q:\n%s", want, said)
		}
	}
	if len(r.book.List()) != 0 {
		t.Fatalf("what was made before is still in the book: %d", len(r.book.List()))
	}
	if lent, _ := r.book.Lent(sc, "velero"); lent {
		t.Fatal("a seat of an issuer that was ended with the others is lent")
	}

	// What is no moment: one that is still to come, a word, a moment
	// beside a file of seats, a moment with no flag.
	future := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	for _, args := range [][]string{
		{"revoke", "--made-before", future},
		{"revoke", "--made-before", "yesterday"},
		{"revoke", "--made-before", "now", "--seat-file", "x"},
		{"revoke", "now"},
	} {
		if _, _, err := r.run(&r.seed, args...); err == nil {
			t.Errorf("seats %s was taken", strings.Join(args, " "))
		}
	}
	if len(r.ended) != 1 {
		t.Fatal("a record was signed for what is no moment")
	}
	// A record that reached no hub and not every storage server is
	// said to be handed over again by the same command.
	r.report = api.RevokeReport{Servers: 1, ServersTotal: 4, Hubs: 0, HubsTotal: 2}
	if _, _, err := r.run(&r.seed, "revoke", "--made-before", "2026-12-01"); err == nil || !strings.Contains(err.Error(), "hands it over again") {
		t.Fatalf("a record that reached too few: %v", err)
	}
	if len(r.ended) != 2 || !r.ended[1].SeatsEnded.Before.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatal("a day was not read as the moment it begins")
	}

	// The moments as they are read.
	now := time.Date(2026, 12, 29, 12, 0, 0, 500, time.UTC)
	for in, want := range map[string]time.Time{
		"now":                       time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC),
		"2026-12-29T10:00:00Z":      time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC),
		"2026-12-29T11:00:00+01:00": time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC),
		"2026-12-29T10:00:00":       time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC),
		"2026-12-29":                time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC),
	} {
		if got, err := madeBeforeMoment(in, now); err != nil || !got.Equal(want) {
			t.Errorf("%s was read as %v: %v", in, got, err)
		}
	}
	for _, in := range []string{"", "2026-12-30", "2026-12-29T12:00:01Z", "tomorrow", "12:00"} {
		if _, err := madeBeforeMoment(in, now); err == nil {
			t.Errorf("%q was read as a moment that has passed", in)
		}
	}
}

// `seats revoke` leaves room for the revocation of a laptop or a
// storage node that is lost: it revokes nothing when the seats it was
// asked to revoke would use that room up, and names the one record that
// ends them all.
func TestRoomIsLeftForADeviceThatIsLost(t *testing.T) {
	r := newSeatsRig(t)
	if _, _, err := r.run(&r.seed, "make", "6"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.run(nil, "lend", "december", "--bucket", "velero", "--count", "5"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.run(nil, "end", "december"); err != nil {
		t.Fatal(err)
	}
	// 256 at most, 32 kept, 220 there: room for 4, and 5 to revoke.
	r.mu.Lock()
	r.kept, r.keptMost = 220, 256
	r.mu.Unlock()
	_, _, err := r.run(nil, "revoke")
	if err == nil || !strings.Contains(err.Error(), "room for 4") || !strings.Contains(err.Error(), "--made-before") || !strings.Contains(err.Error(), "None was revoked") {
		t.Fatalf("a revoke that would use the room up: %v", err)
	}
	// seats make revokes the ended ones too, and is held to the same.
	if _, _, err := r.run(nil, "make", "3"); err == nil || !strings.Contains(err.Error(), "room for 4") {
		t.Fatalf("a make that would revoke them: %v", err)
	}
	if len(r.revoked) != 0 {
		t.Fatal("a seat was revoked into the room kept for a device that is lost")
	}
	// The seats of a file are held to it too.
	one, err := seat.Make(r.seed, "testnet", r.device, 800, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	text, err := one.Text()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "seats.txt")
	if err := os.WriteFile(file, []byte(strings.Repeat(text+"\n", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	r.kept = 224
	r.mu.Unlock()
	if _, _, err := r.run(nil, "revoke", "--seat-file", file); err == nil || !strings.Contains(err.Error(), "room for 0") {
		t.Fatalf("a file of seats with no room left: %v", err)
	}
	// With room for them they are revoked.
	r.mu.Lock()
	r.kept = 219
	r.mu.Unlock()
	if _, _, err := r.run(&r.seed, "revoke"); err != nil {
		t.Fatal(err)
	}
	if len(r.revoked) != 5 {
		t.Fatalf("%d seats were revoked, and 5 were ended", len(r.revoked))
	}
	// A device that does not say how many it keeps is asked nothing.
	if err := seatsRoom(&api.SeatsList{}, 1000); err != nil {
		t.Fatal(err)
	}
	if err := seatsRoom(nil, 1000); err != nil {
		t.Fatal(err)
	}
}

// startIssuer runs `redundanet issuer --file FILE --listen ADDR --local`
// until the test ends, and gives the address it answers on. Another
// place than one machine is said in its stead.
func startIssuer(t *testing.T, file, listen string, where ...string) string {
	t.Helper()
	if len(where) == 0 {
		where = []string{"--local"}
	}
	ctx, cancel := context.WithCancel(context.Background())
	oldUntil, oldStarted := issuerUntil, issuerStarted
	started, done := make(chan string, 1), make(chan struct{})
	var runErr error
	issuerUntil = func() (context.Context, context.CancelFunc) { return ctx, func() {} }
	issuerStarted = func(a string) { started <- a }
	go func() {
		defer close(done)
		runErr = runIssuer(append([]string{"--file", file, "--listen", listen}, where...))
	}()
	t.Cleanup(func() {
		cancel()
		<-done
		issuerUntil, issuerStarted = oldUntil, oldStarted
	})
	select {
	case a := <-started:
		return a
	case <-done:
		t.Fatalf("the issuer did not start: %v", runErr)
	case <-time.After(20 * time.Second):
		t.Fatal("the issuer did not start in time")
	}
	return ""
}

// appointed appoints an issuer on the rig and gives it with its file.
func appointed(t *testing.T, r *seatsRig, name string, more ...string) (*seat.Issuer, string) {
	t.Helper()
	r.status = noneOlder
	file := filepath.Join(t.TempDir(), "issuer.txt")
	if _, _, err := r.run(&r.seed, append([]string{"appoint", name, "--bucket", "velero", "--out", file}, more...)...); err != nil {
		t.Fatal(err)
	}
	is, err := issuerFromFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return is, file
}

// The issuer is a process of its own: it is given the issuer's file and
// an address, and it is told where it runs. On one machine the address
// is a loopback one. An issuer is read from a file and never from the
// command line.
func TestTheIssuerCommand(t *testing.T) {
	r := newSeatsRig(t)
	is, file := appointed(t, r, "clusterseven")
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.TrimSpace(string(raw))
	dir := t.TempDir()
	seatFile := filepath.Join(dir, "seat.txt")
	plain, err := seat.Make(r.seed, "testnet", r.device, 800, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	plainText, err := plain.Text()
	if err != nil {
		t.Fatal(err)
	}
	two := filepath.Join(dir, "two.txt")
	big := filepath.Join(dir, "big.txt")
	for path, body := range map[string]string{seatFile: plainText + "\n", two: text + "\n" + text + "\n", big: strings.Repeat("x", issuerTextMax+1)} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, args := range map[string][]string{
		"no flag":                      {},
		"no address":                   {"--file", file, "--local"},
		"no file":                      {"--listen", "127.0.0.1:0", "--local"},
		"nothing that says where":      {"--file", file, "--listen", "127.0.0.1:0"},
		"two places":                   {"--file", file, "--listen", "127.0.0.1:0", "--local", "--kubernetes"},
		"an address of the LAN":        {"--file", file, "--listen", "0.0.0.0:0", "--local"},
		"an address that is a name":    {"--file", file, "--listen", "localhost:0", "--local"},
		"the text on the command line": {text, "--listen", "127.0.0.1:0", "--local"},
		"a file that is not there":     {"--file", filepath.Join(dir, "none"), "--listen", "127.0.0.1:0", "--local"},
		"a file with a seat":           {"--file", seatFile, "--listen", "127.0.0.1:0", "--local"},
		"a file with two issuers":      {"--file", two, "--listen", "127.0.0.1:0", "--local"},
		"a file that is too long":      {"--file", big, "--listen", "127.0.0.1:0", "--local"},
	} {
		err := runIssuer(args)
		if err == nil {
			t.Fatalf("the issuer started with %s", name)
		}
		if strings.Contains(err.Error(), text[len(text)-40:]) || strings.Contains(err.Error(), plainText[len(plainText)-40:]) {
			t.Errorf("%s: the error repeats a part of a text", name)
		}
	}
	if err := runIssuer([]string{"--file", file, "--listen", "0.0.0.0:0", "--local"}); !errors.Is(err, issuer.ErrNotLoopback) {
		t.Errorf("an address of the LAN: %v", err)
	}

	// It answers, and what it answers is a seat the keeping device
	// lends the bucket to.
	addr := startIssuer(t, file, "127.0.0.1:0")
	if host, _, err := net.SplitHostPort(addr); err != nil || !net.ParseIP(host).IsLoopback() {
		t.Fatalf("the issuer answers on %s", addr)
	}
	dev, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	got, err := issuer.Ask(context.Background(), addr, is.Key(), dev, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Keepers) != 1 || got.Keepers[0] != r.device {
		t.Fatalf("the device that keeps the buckets: %v", got.Keepers)
	}
	if lent, _ := r.book.Lent(got.Certificate, "velero"); !lent {
		t.Fatal("the seat the issuer signed is not lent with the bucket")
	}
}

// The three flags of a device that asks an issuer go together.
func TestTheFlagsOfADeviceThatAsks(t *testing.T) {
	key, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	k := key.ID().String()
	if f, err := parseSeatFrom("", "", ""); f != nil || err != nil {
		t.Fatalf("no flag: %v %v", f, err)
	}
	f, err := parseSeatFrom("10.0.0.7:4474", k, "/var/run/token")
	if err != nil || f.addr != "10.0.0.7:4474" || f.issuer != key.ID() || f.token != "/var/run/token" {
		t.Fatalf("the three flags: %+v %v", f, err)
	}
	for name, in := range map[string][3]string{
		"an address and no key": {"10.0.0.7:4474", "", ""},
		"a key and no address":  {"", k, ""},
		"a token alone":         {"", "", "/var/run/token"},
		"a key that is none":    {"10.0.0.7:4474", "notakey", ""},
		"a key that was cut":    {"10.0.0.7:4474", k[:20], ""},
	} {
		if _, err := parseSeatFrom(in[0], in[1], in[2]); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
	// pod reads them and leaves them to the agent, in both forms.
	p, err := splitPodArgs([]string{"--seat-from", "10.0.0.7:4474", "--issuer=" + k, "--seat-token", "/var/run/token", "--s3", "--s3-attach", "velero"})
	if err != nil {
		t.Fatal(err)
	}
	if p.from == nil || p.from.addr != "10.0.0.7:4474" || p.from.issuer != key.ID() || p.from.token != "/var/run/token" {
		t.Fatalf("the issuer as pod read it: %+v", p.from)
	}
	agent := strings.Join(p.agent, " ")
	for _, want := range []string{"--seat-from=10.0.0.7:4474", "--issuer=" + k, "--seat-token=/var/run/token", "--s3", "--s3-attach"} {
		if !strings.Contains(agent, want) {
			t.Errorf("the agent is not given %s: %s", want, agent)
		}
	}
	for name, args := range map[string][]string{
		"an address and no key":     {"--seat-from", "10.0.0.7:4474"},
		"an issuer beside a seat":   {"--seat-from", "10.0.0.7:4474", "--issuer", k, "--seat-file", "/seat"},
		"an issuer beside a phrase": {"--seat-from", "10.0.0.7:4474", "--issuer", k, "--phrase-file", "/phrase"},
		"an address with no value":  {"--seat-from"},
	} {
		if _, err := splitPodArgs(args); err == nil {
			t.Errorf("pod took %s", name)
		}
	}
}

// A device that has no identity makes a key and asks its issuer for a
// seat (RFC 0007): it waits while the issuer does not answer, asks with
// the same key at every asking, and takes the seat as any seat is
// taken. It holds no key of the member. At a later start it goes on
// with the seat it has, and it is held to the issuer it was told of.
func TestAPodAsksItsIssuerForASeat(t *testing.T) {
	oldEvery := podAskEvery
	podAskEvery = 50 * time.Millisecond
	defer func() { podAskEvery = oldEvery }()
	r := newSeatsRig(t)
	is, file := appointed(t, r, "clusterseven", "--hours", "6")

	// An address nothing answers on yet.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	from, err := parseSeatFrom(addr, is.Key().String(), "")
	if err != nil {
		t.Fatal(err)
	}
	d := filepath.Join(t.TempDir(), "data")
	var heard lockedLog
	lg := slog.New(slog.NewTextHandler(&heard, nil))
	done := make(chan error, 1)
	go func() { done <- podSeatFrom(d, "testnet", from, lg) }()
	// It waits, with the key it made beside the identity it has not.
	pending := filepath.Join(d, "device-key.pending")
	var keySeed []byte
	for i := 0; i < 400 && keySeed == nil; i++ {
		if b, err := os.ReadFile(pending); err == nil && len(b) > 0 && strings.Contains(heard.String(), "asks again") {
			keySeed = b
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if keySeed == nil {
		t.Fatalf("the device does not wait for its issuer with a key of its own:\n%s", heard.String())
	}
	select {
	case err := <-done:
		t.Fatalf("the device did not wait for its issuer: %v", err)
	default:
	}
	if !gone(identityPath(d)) {
		t.Fatal("a device that was given no seat has an identity")
	}
	startIssuer(t, file, addr)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the device was given no seat by an issuer that answers")
	}
	st, err := identity.Load(identityPath(d), "testnet", nil)
	if err != nil {
		t.Fatal(err)
	}
	want, err := identity.DeviceKeyFromSeed(keySeed)
	if err != nil {
		t.Fatal(err)
	}
	c := &st.Certificate
	if !c.Seat() || !c.Ends() || c.Certificate.Device != want.ID() || c.Certificate.Issuer != is.Key() || st.Member != r.seed.MemberKey() {
		t.Fatalf("the identity the device took: %+v", c.Certificate)
	}
	if life := c.Certificate.EndsAt.Sub(c.Certificate.IssuedAt); life != 6*time.Hour {
		t.Fatalf("the seat lasts %v, and the issuer signs seats of 6 hours", life)
	}
	if st.MemberSecret != (identity.MemberSecret{}) {
		t.Fatal("a device on a seat holds the member's secret")
	}
	if keeper, err := seat.Keeper(d, st); err != nil || keeper != r.device {
		t.Fatalf("the device that keeps its buckets: %v %v", keeper, err)
	}
	if !gone(pending) {
		t.Fatal("the key the device asked with was left beside its identity")
	}
	if lent, _ := r.book.Lent(c, "velero"); !lent {
		t.Fatal("the keeping device does not lend the bucket to the seat")
	}
	said := heard.String()
	if !strings.Contains(said, "runs on a seat that ends") {
		t.Fatalf("the log does not say that the device runs on a seat that ends:\n%s", said)
	}
	raw, _ := os.ReadFile(file)
	if text := strings.TrimSpace(string(raw)); strings.Contains(said, text[len(text)-40:]) || strings.Contains(said, is.Key().String()) {
		t.Fatal("the log of a device holds the issuer's text or its whole key")
	}

	// At a later start it goes on with the seat it has.
	before, err := os.ReadFile(identityPath(d))
	if err != nil {
		t.Fatal(err)
	}
	if err := podSeatFrom(d, "testnet", from, lg); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(identityPath(d)); !bytes.Equal(before, after) {
		t.Fatal("the identity was written again at a later start")
	}
	// It is held to the issuer it was told of.
	stranger, _ := identity.NewDeviceKey()
	other, err := parseSeatFrom(addr, stranger.ID().String(), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := podSeatFrom(d, "testnet", other, lg); err == nil || !strings.Contains(err.Error(), "another issuer") {
		t.Fatalf("a device on a seat of one issuer, told of another: %v", err)
	}
	// A device with an identity that is no seat an issuer signed is
	// not given one in its place.
	d2 := filepath.Join(t.TempDir(), "data")
	plain, err := seat.Make(r.seed, "testnet", r.device, 801, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := takeSeat(d2, "testnet", plain); err != nil {
		t.Fatal(err)
	}
	kept, _ := os.ReadFile(identityPath(d2))
	if err := podSeatFrom(d2, "testnet", from, lg); err == nil || !strings.Contains(err.Error(), "not replaced") {
		t.Fatalf("a device with a seat the member signed, told to ask an issuer: %v", err)
	}
	if now, _ := os.ReadFile(identityPath(d2)); !bytes.Equal(kept, now) {
		t.Fatal("an identity was written over")
	}
	// A device of another network takes no seat of this one.
	d3 := filepath.Join(t.TempDir(), "data")
	if err := podSeatFrom(d3, "othernet", from, lg); err == nil || !gone(identityPath(d3)) {
		t.Fatalf("a device of another network took the seat: %v", err)
	}
	// The token is read from its file at each asking, and a file that
	// is not there is said.
	tokenFile := filepath.Join(t.TempDir(), "token")
	withToken, _ := parseSeatFrom(addr, is.Key().String(), tokenFile)
	dev, _ := identity.NewDeviceKey()
	if _, err := withToken.ask(context.Background(), dev, time.Now()); err == nil || !strings.Contains(err.Error(), "token file") {
		t.Fatalf("a token file that is not there: %v", err)
	}
	if err := os.WriteFile(tokenFile, []byte("a token"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := withToken.ask(context.Background(), dev, time.Now()); err != nil {
		t.Fatal(err)
	}
}

// lockedLog is a log a test reads while something writes it.
type lockedLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// lifeRig is an issuer on a clock of the test's, and a device with a
// seat of it.
type lifeRig struct {
	t      *testing.T
	is     *seat.Issuer
	keeper identity.Key
	addr   string
	from   *seatFrom
	dev    *identity.DeviceKey
	st     *identity.State
	log    lockedLog
	lg     *slog.Logger

	mu  sync.Mutex
	now time.Time
}

func (r *lifeRig) clock() time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.now
}

func (r *lifeRig) forward(d time.Duration) {
	r.mu.Lock()
	r.now = r.now.Add(d)
	r.mu.Unlock()
}

func newLifeRig(t *testing.T, hours int) *lifeRig {
	t.Helper()
	r := &lifeRig{t: t, now: time.Now().UTC().Truncate(time.Second)}
	r.lg = slog.New(slog.NewTextHandler(&r.log, nil))
	keeper, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	r.keeper = keeper.ID()
	if r.is, err = seat.Appoint(testPhrase(3), "testnet", r.keeper, 600, r.now.Add(-time.Minute), hours, time.Time{}); err != nil {
		t.Fatal(err)
	}
	srv, err := issuer.New(issuer.Config{Issuer: r.is, May: issuer.Local, Now: r.clock, Log: slog.New(slog.NewTextHandler(&lockedLog{}, nil))})
	if err != nil {
		t.Fatal(err)
	}
	ln, err := issuer.Listen("127.0.0.1:0", true)
	if err != nil {
		t.Fatal(err)
	}
	r.addr = ln.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.Serve(ctx, ln) }()
	t.Cleanup(func() { cancel(); <-done })
	if r.from, err = parseSeatFrom(r.addr, r.is.Key().String(), ""); err != nil {
		t.Fatal(err)
	}
	if r.dev, err = identity.NewDeviceKey(); err != nil {
		t.Fatal(err)
	}
	got, err := r.from.ask(context.Background(), r.dev, r.clock())
	if err != nil {
		t.Fatal(err)
	}
	s, err := seat.Asked(r.dev, got.Certificate, got.Keepers[0])
	if err != nil {
		t.Fatal(err)
	}
	r.st = s.State()
	return r
}

func (r *lifeRig) life(from *seatFrom) *seatLife {
	r.t.Helper()
	l, err := newSeatLife(from, r.dev, r.st, r.keeper, r.lg)
	if err != nil {
		r.t.Fatal(err)
	}
	l.now = r.clock
	return l
}

// A device on a seat that ends asks its issuer for another at half of
// the seat's life, with the key it has, and holds the certificate it
// has now. An agent that starts with a certificate past half of its
// life asks before it connects.
func TestASeatIsSignedAgainAtHalfOfItsLife(t *testing.T) {
	r := newLifeRig(t, 2)
	l := r.life(r.from)
	first := l.Certificate()
	var took []*identity.SignedCertificate
	var tmu sync.Mutex
	l.took = func(sc *identity.SignedCertificate) { tmu.Lock(); took = append(took, sc); tmu.Unlock() }
	tookN := func() int { tmu.Lock(); defer tmu.Unlock(); return len(took) }
	if first != &r.st.Certificate || l.Ended() {
		t.Fatal("the life does not begin with the certificate of the identity")
	}
	if want := first.Certificate.IssuedAt.Add(time.Hour); !l.due().Equal(want) {
		t.Fatalf("a seat of two hours is asked again at %v, and that is %v", l.due(), want)
	}
	// Before half of its life the agent asks nothing at its start.
	ctx := context.Background()
	r.forward(59 * time.Minute)
	l.atStart(ctx)
	if l.Certificate() != first || tookN() != 0 {
		t.Fatal("a seat was asked for before half of the life of the one the device has")
	}
	// Past half it asks, and has a seat for the same key that ends
	// later.
	r.forward(2 * time.Minute)
	l.atStart(ctx)
	second := l.Certificate()
	if second == first || tookN() != 1 {
		t.Fatal("no seat was asked for past half of the life of the one the device has")
	}
	if err := second.Verify(); err != nil {
		t.Fatal(err)
	}
	if c := second.Certificate; c.Device != r.dev.ID() || c.Issuer != r.is.Key() || !c.EndsAt.Equal(r.clock().Add(2*time.Hour)) || !c.EndsAt.After(first.Certificate.EndsAt) {
		t.Fatalf("the seat that was signed again: %+v", c)
	}
	// While it runs it asks by itself.
	r.forward(61 * time.Minute)
	rctx, cancel := context.WithCancel(ctx)
	ran := make(chan struct{})
	go func() { defer close(ran); l.run(rctx) }()
	for i := 0; i < 500 && l.Certificate() == second; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-ran
	third := l.Certificate()
	if third == second || tookN() != 2 || !third.Certificate.EndsAt.Equal(r.clock().Add(2*time.Hour)) {
		t.Fatal("the running agent did not ask for another seat at half of its life")
	}
	if !strings.Contains(r.log.String(), "seat was signed again") || strings.Contains(r.log.String(), r.is.Key().String()) {
		t.Fatalf("the log of a seat that was signed again:\n%s", r.log.String())
	}

	// What is no life of a seat.
	stranger, _ := identity.NewDeviceKey()
	other, _ := parseSeatFrom(r.addr, stranger.ID().String(), "")
	if _, err := newSeatLife(other, r.dev, r.st, r.keeper, r.lg); err == nil {
		t.Error("a device asks another issuer than the one of its seat")
	}
	plain, err := seat.Make(testPhrase(3), "testnet", r.keeper, 801, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	pdev, _ := identity.DeviceKeyFromSeed(plain.DeviceSeed)
	if _, err := newSeatLife(r.from, pdev, plain.State(), r.keeper, r.lg); err == nil {
		t.Error("a seat the member signed has a life that ends")
	}
}

// While the issuer does not answer the device goes on with the seat it
// has and goes on asking, and at the seat's end it says so: the S3
// interface answers 503 from then on. An agent that was told no issuer
// asks nobody.
func TestASeatWhoseIssuerDoesNotAnswer(t *testing.T) {
	r := newLifeRig(t, 2)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	silent := ln.Addr().String()
	_ = ln.Close()
	nowhere, err := parseSeatFrom(silent, r.is.Key().String(), "")
	if err != nil {
		t.Fatal(err)
	}
	l := r.life(nowhere)
	first := l.Certificate()
	r.forward(61 * time.Minute)
	ctx, cancel := context.WithCancel(context.Background())
	ran := make(chan struct{})
	go func() { defer close(ran); l.run(ctx) }()
	for i := 0; i < 500 && !strings.Contains(r.log.String(), "asks again"); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-ran
	if !strings.Contains(r.log.String(), "asks again") || l.Certificate() != first || l.Ended() {
		t.Fatalf("a device whose issuer does not answer does not go on with the seat it has:\n%s", r.log.String())
	}
	// At the seat's end.
	r.forward(60 * time.Minute)
	if !l.Ended() {
		t.Fatal("a seat past its end is not ended")
	}
	l.atStart(context.Background())
	if !strings.Contains(r.log.String(), "seat has ended") || !strings.Contains(r.log.String(), "503") {
		t.Fatalf("the log does not say that the seat has ended:\n%s", r.log.String())
	}
	// With the issuer back the device has a seat again.
	back := r.life(r.from)
	back.atStart(context.Background())
	if back.Ended() || back.Certificate() == first {
		t.Fatal("a device whose seat ended was given no other by an issuer that answers")
	}

	// Told no issuer: it asks nobody and says so at its start.
	var quiet lockedLog
	none, err := newSeatLife(nil, r.dev, r.st, r.keeper, slog.New(slog.NewTextHandler(&quiet, nil)))
	if err != nil {
		t.Fatal(err)
	}
	none.now = r.clock
	none.atStart(context.Background())
	if !strings.Contains(quiet.String(), "was not told its issuer") || none.Certificate() != first {
		t.Fatalf("an agent that was told no issuer:\n%s", quiet.String())
	}
	done := make(chan struct{})
	go func() { defer close(done); none.run(context.Background()) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("an agent that was told no issuer goes on asking")
	}
	if err := none.ask(context.Background()); err == nil {
		t.Error("an agent that was told no issuer asked one")
	}
}

// What the status says of a seat that ends goes by whether the agent was
// told its issuer: one that was not asks nobody, and is not said to.
func TestWhatTheStatusSaysOfASeatsEnd(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	later, earlier := now.Add(time.Hour).Format(time.RFC3339), now.Add(-time.Hour).Format(time.RFC3339)
	for _, c := range []struct {
		ends       string
		asks       bool
		has, hasNo string
	}{
		{later, true, "asks its issuer for another at half", "not told"},
		{later, false, "was not told its issuer", "asks its issuer"},
		{earlier, true, "until its issuer signs it another", "not told"},
		{earlier, false, "was not told its issuer", "until its issuer"},
	} {
		line := seatEndLine(c.ends, c.asks, now)
		if !strings.Contains(line, c.has) || strings.Contains(line, c.hasNo) || !strings.Contains(line, c.ends) {
			t.Errorf("a seat that ends %s, issuer told %v: %q", c.ends, c.asks, line)
		}
		if strings.Contains(line, "ended") != (c.ends == earlier) {
			t.Errorf("a seat that ends %s is said to have ended, or the other way round: %q", c.ends, line)
		}
		if (c.ends == earlier || !c.asks) && !strings.Contains(line, "503") {
			t.Errorf("the line does not say what a program is answered: %q", line)
		}
	}
	if seatEndLine("", true, now) != "" || seatEndLine("soon", false, now) != "" {
		t.Fatal("a seat that does not end has a line of its end")
	}
}

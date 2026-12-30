package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/api"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/membership"
	"github.com/adefilippo83/redundanet/agent/internal/seat"
)

// seatBuckets is the S3 interface of the keeping device, as the book of
// seats asks it.
type seatBuckets struct {
	mu       sync.Mutex
	keeps    map[string]bool
	unseated int
}

func (b *seatBuckets) Keeps(_ context.Context, bucket string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.keeps[bucket] {
		return errors.New("this device has no bucket of that name")
	}
	return nil
}

func (b *seatBuckets) Unseat(seats []identity.Key) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.unseated += len(seats)
}

// seatsRig is a keeping device as the commands see it: an agent's local
// API with a book of seats behind it, and the network a revocation is
// handed to.
type seatsRig struct {
	t      *testing.T
	dir    string
	seed   identity.Seed
	device identity.Key
	book   *seat.Book
	log    *bytes.Buffer

	mu      sync.Mutex
	revoked []*identity.SignedRevocation
	report  api.RevokeReport
	refuse  error
	// most, when it is not 0, is how many revocations are taken before
	// each further one is refused.
	most int
	// ended is the records that end seats made before a moment, as the
	// network was handed them, and kept and keptMost what the device
	// says it keeps of the member's revocations.
	ended          []*identity.SignedSeatsEnded
	kept, keptMost int
	// status is what a hub's status says of the devices; "" is a hub
	// that does not answer.
	status string
}

// isLent is Lent's first answer: whether the seat is lent with the bucket.
func isLent(b *seat.Book, k identity.Key, bucket string) bool {
	lent, _ := b.Lent(seatCert(k), bucket)
	return lent
}

func testPhrase(b byte) identity.Seed {
	var seed identity.Seed
	for i := range seed {
		seed[i] = byte(7*i) + b
	}
	return seed
}

func newSeatsRig(t *testing.T) *seatsRig {
	t.Helper()
	r := &seatsRig{t: t, dir: t.TempDir(), seed: testPhrase(3), log: &bytes.Buffer{}, report: api.RevokeReport{Servers: 2, ServersTotal: 4, Hubs: 1, HubsTotal: 2}}
	dev, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	r.device = dev.ID()
	lg := slog.New(slog.NewTextHandler(r.log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	r.book = seat.Open(seat.Config{Dir: r.dir, Self: seat.Self{Network: "testnet", Member: r.seed.MemberKey(), Device: r.device}, Log: lg})
	r.book.SetBuckets(&seatBuckets{keeps: map[string]bool{"velero": true, "restic": true}})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	srv, err := api.Start(ctx, api.Config{Addr: "127.0.0.1:0", DataDir: r.dir, Version: "test", Log: lg, Setup: &api.SetupActions{}})
	if err != nil {
		t.Fatal(err)
	}
	srv.Attach(api.Runtime{
		Snapshot: func() api.Snapshot {
			return api.Snapshot{Network: "testnet", Member: r.seed.MemberKey().String(), Device: r.device.String()}
		},
		Seats: r.book,
		Actions: api.Actions{Revoke: func(_ context.Context, rv *identity.SignedRevocation) (api.RevokeReport, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			if r.refuse != nil {
				return api.RevokeReport{}, r.refuse
			}
			if r.most > 0 && len(r.revoked) >= r.most {
				return api.RevokeReport{}, errors.New("the storage servers did not answer")
			}
			r.revoked = append(r.revoked, rv)
			return r.report, nil
		}, EndSeats: func(_ context.Context, rec *identity.SignedSeatsEnded) (api.RevokeReport, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			if r.refuse != nil {
				return api.RevokeReport{}, r.refuse
			}
			r.ended = append(r.ended, rec)
			return r.report, nil
		}, Revocations: func() (int, int) {
			r.mu.Lock()
			defer r.mu.Unlock()
			return r.kept, r.keptMost
		}},
	})
	return r
}

// run runs `redundanet seats ...` with a phrase typed, and gives its two
// outputs.
func (r *seatsRig) run(seed *identity.Seed, args ...string) (out, said string, err error) {
	r.t.Helper()
	typed := ""
	if seed != nil {
		typed = strings.Join(seed.Phrase(), " ") + "\n"
	}
	return r.runTyped(typed, args...)
}

// runTyped is run with what is typed given whole. No hub of a network
// is asked: the hub is the rig's, and says what the rig's status says.
func (r *seatsRig) runTyped(typed string, args ...string) (out, said string, err error) {
	r.t.Helper()
	oldIn, oldOut, oldErr, oldTerm := stdin, seatsOut, seatsErr, seatsOnTerminal
	oldHubs, oldFetch := seatsHubs, seatsStatusFetch
	var o, e bytes.Buffer
	stdin, seatsOut, seatsErr = bufio.NewReader(strings.NewReader(typed)), &o, &e
	seatsOnTerminal = func() bool { return false }
	seatsHubs = func(string, string) []string { return []string{"https://hub.invalid/"} }
	seatsStatusFetch = func(_ context.Context, url string) ([]byte, error) {
		if url != "https://hub.invalid/status.json" {
			r.t.Errorf("the hub's status was asked at %s", url)
		}
		if r.status == "" {
			return nil, errors.New("the hub does not answer")
		}
		return []byte(r.status), nil
	}
	defer func() {
		stdin, seatsOut, seatsErr, seatsOnTerminal = oldIn, oldOut, oldErr, oldTerm
		seatsHubs, seatsStatusFetch = oldHubs, oldFetch
	}()
	err = runSeats(append(args, "--data-dir", r.dir))
	return o.String(), e.String(), err
}

func (r *seatsRig) counts(free, lent, ended int) {
	r.t.Helper()
	f, l, e := r.book.Count()
	if f != free || l != lent || e != ended {
		r.t.Fatalf("the book has %d free, %d lent and %d ended, and should have %d, %d and %d", f, l, e, free, lent, ended)
	}
}

func (r *seatsRig) taken() []*identity.SignedRevocation {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.revoked
	r.revoked = nil
	return out
}

// noSeatIn fails when a text holds a seat, or the end of one.
func noSeatIn(t *testing.T, where, text string, seats ...string) {
	t.Helper()
	if strings.Contains(text, "rn3:seat:") {
		t.Fatalf("%s holds a seat's text", where)
	}
	for _, s := range seats {
		if s != "" && strings.Contains(text, s[len(s)-40:]) {
			t.Fatalf("%s holds a part of a seat's text", where)
		}
	}
}

// The commands of a keeping device, from the first seat to the last
// revocation. Seats are made and revoked with the phrase and with nothing
// else; they are lent and ended without it; a seat's text is on the
// output of `lend` and nowhere else.
func TestTheSeatsCommands(t *testing.T) {
	r := newSeatsRig(t)
	other := testPhrase(90)

	out, _, err := r.run(nil)
	if err != nil || !strings.Contains(out, "no seats") {
		t.Fatalf("the list of an empty book: %q, %v", out, err)
	}

	// Made with the phrase, and with this member's.
	if _, _, err := r.run(nil, "make", "3"); err == nil {
		t.Fatal("seats were made with no phrase")
	}
	if _, _, err := r.run(&other, "make", "3"); err == nil || !strings.Contains(err.Error(), "phrase of member") {
		t.Fatalf("seats were made with another member's phrase: %v", err)
	}
	r.counts(0, 0, 0)
	for _, bad := range [][]string{{"make"}, {"make", "0"}, {"make", "-1"}, {"make", "three"}, {"make", "3", "4"}, {"make", "100000"}, {"make", "3", "--bucket", "velero"},
		{"lend"}, {"lend", "january"}, {"lend", "january", "february", "--bucket", "velero"}, {"lend", "january", "--bucket", "velero", "--count", "-2"},
		{"end"}, {"end", "a", "b"}, {"end", "january", "--count", "2"}, {"revoke", "january"}, {"end", "january", "--seat-file", "x"}, {"take"}, {"--count", "3"}, {"list"}} {
		if _, _, err := r.run(&r.seed, bad...); err == nil {
			t.Errorf("seats %s: no error", strings.Join(bad, " "))
		}
	}
	r.counts(0, 0, 0)
	out, said, err := r.run(&r.seed, "make", "3")
	if err != nil || out != "" || !strings.Contains(said, "seats made: 3") {
		t.Fatalf("make 3: %q %q %v", out, said, err)
	}
	r.counts(3, 0, 0)
	// Until N are free: nothing more, and the phrase is not asked for.
	if _, said, err = r.run(nil, "make", "2"); err != nil || !strings.Contains(said, "free already") {
		t.Fatalf("make 2 with 3 free: %q %v", said, err)
	}
	r.counts(3, 0, 0)

	// Lent without the phrase: the seats on the output, a line each, and
	// nothing of them anywhere else.
	if _, _, err := r.run(nil, "lend", "december", "--bucket", "elsewhere"); err == nil {
		t.Fatal("lent with a bucket this device does not keep")
	}
	if _, _, err := r.run(nil, "lend", "december", "--bucket", "velero", "--count", "4"); err == nil || !strings.Contains(err.Error(), "free: 3") {
		t.Fatalf("lent more than are free: %v", err)
	}
	r.counts(3, 0, 0)
	out, said, err = r.run(nil, "lend", "december", "--bucket", "velero", "--bucket", "restic", "--count", "2")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("lend wrote %d lines for two seats", len(lines))
	}
	var lent []identity.Key
	for i, line := range lines {
		s, err := seat.Parse(line)
		if err != nil || line != strings.TrimSpace(line) {
			t.Fatalf("line %d of lend is no seat: %v", i+1, err)
		}
		if s.Keeper != r.device || s.Member() != r.seed.MemberKey() || s.Network() != "testnet" || !s.Certificate.Seat() {
			t.Fatalf("line %d of lend is not a seat of this device", i+1)
		}
		if !isLent(r.book, s.Device(), "velero") || !isLent(r.book, s.Device(), "restic") {
			t.Fatalf("the seat of line %d is not lent with its buckets", i+1)
		}
		lent = append(lent, s.Device())
		if !strings.Contains(said, s.Device().Short()) {
			t.Fatalf("what lend says does not name seat %d by its short name: %q", i+1, said)
		}
	}
	noSeatIn(t, "what lend says beside its output", said, lines...)
	r.counts(1, 2, 0)
	// The same name again writes the same seats.
	again, said, err := r.run(nil, "lend", "december", "--bucket", "restic", "--bucket", "velero")
	if err != nil || again != out || !strings.Contains(said, "lent already") {
		t.Fatalf("the same name again: %v, %q", err, said)
	}
	noSeatIn(t, "what lend says the second time", said, lines...)
	r.counts(1, 2, 0)
	// On a terminal it says that the seats were shown.
	oldTerm := seatsOnTerminal
	seatsOnTerminal = func() bool { return true }
	func() {
		oldOut, oldErr := seatsOut, seatsErr
		var o, e bytes.Buffer
		seatsOut, seatsErr = &o, &e
		defer func() { seatsOut, seatsErr = oldOut, oldErr }()
		if err := runSeats([]string{"lend", "december", "--bucket", "restic", "--bucket", "velero", "--data-dir", r.dir}); err != nil || !strings.Contains(e.String(), "shown on this terminal") {
			t.Fatalf("lend on a terminal: %v, %q", err, e.String())
		}
	}()
	seatsOnTerminal = oldTerm

	// --out writes the same seats to a file for its owner alone, also
	// over one that was there for others to read, and nothing of them
	// to the output.
	outFile := filepath.Join(t.TempDir(), "seats")
	if err := os.WriteFile(outFile, []byte("what was there\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wrote, said, err := r.run(nil, "lend", "december", "--bucket", "restic", "--bucket", "velero", "--out", outFile)
	if err != nil || wrote != "" {
		t.Fatalf("lend --out: %v, and %d bytes on the output", err, len(wrote))
	}
	noSeatIn(t, "what lend --out says", said, lines...)
	if b, err := os.ReadFile(outFile); err != nil || string(b) != out {
		t.Fatalf("the file of lend --out is not the seats: %v", err)
	}
	if fi, err := os.Stat(outFile); err != nil || (runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600) {
		t.Fatalf("the file of lend --out is for others too: %v", fi.Mode())
	}
	if _, _, err := r.run(nil, "lend", "december", "--bucket", "restic", "--bucket", "velero", "--out", filepath.Join(outFile, "under-a-file")); err == nil || !strings.Contains(err.Error(), "the same command again") {
		t.Fatalf("lend --out to a file that cannot be made: %v", err)
	}
	if _, _, err := r.run(nil, "end", "december", "--out", outFile); err == nil {
		t.Fatal("--out was taken by another command than lend")
	}
	r.counts(1, 2, 0)

	// The list names seats by their short names, with name and buckets.
	out, _, err = r.run(nil)
	if err != nil || !strings.Contains(out, "seats: 3 (1 free, 2 lent, 0 ended)") || !strings.Contains(out, "to december") || !strings.Contains(out, "restic, velero") || !strings.Contains(out, lent[0].Short()) {
		t.Fatalf("the list: %q, %v", out, err)
	}
	noSeatIn(t, "the list", out, lines...)
	if strings.Contains(out, lent[0].String()) {
		t.Fatal("the list gives a seat's whole key")
	}

	// Ended without the phrase.
	if _, _, err := r.run(nil, "end", "january"); err == nil {
		t.Fatal("a name nothing is lent to was ended")
	}
	_, said, err = r.run(nil, "end", "december")
	if err != nil || !strings.Contains(said, "seats lent to december that were ended: 2") {
		t.Fatalf("end: %q, %v", said, err)
	}
	r.counts(1, 0, 2)
	for _, k := range lent {
		if isLent(r.book, k, "velero") {
			t.Fatal("an ended seat is lent with a bucket")
		}
	}
	if got := r.taken(); len(got) != 0 {
		t.Fatal("a seat was revoked without the phrase")
	}

	// Revoked with the phrase, and with this member's. A revocation that
	// reached no hub and not every storage server leaves the seat ended.
	if _, _, err := r.run(nil, "revoke"); err == nil {
		t.Fatal("seats were revoked with no phrase")
	}
	if _, _, err := r.run(&other, "revoke"); err == nil {
		t.Fatal("seats were revoked with another member's phrase")
	}
	if got := r.taken(); len(got) != 0 {
		t.Fatal("a revocation was handed over with no phrase, or with another member's")
	}
	r.report = api.RevokeReport{Servers: 3, ServersTotal: 4, Hubs: 0, HubsTotal: 2}
	if _, _, err := r.run(&r.seed, "revoke"); err == nil || !strings.Contains(err.Error(), "stay ended") {
		t.Fatalf("a revocation that reached too few: %v", err)
	}
	r.counts(1, 0, 2)
	r.taken()
	// A member whose revocations are used up: the command says the
	// bound and what it means, and goes no further.
	r.refuse = membership.ErrTooManyRevocations
	if _, _, err := r.run(&r.seed, "revoke"); err == nil || !strings.Contains(err.Error(), "at most 256 revocations of one member") || !strings.Contains(err.Error(), "no device of the member") {
		t.Fatalf("a revocation past the member's bound: %v", err)
	}
	r.counts(1, 0, 2)
	r.refuse = nil
	// The book is told of each seat as it is revoked: a command that
	// revoked one and could not revoke the next leaves one ended.
	r.report = api.RevokeReport{Servers: 4, ServersTotal: 4, Hubs: 0, HubsTotal: 2, OfMember: 7, OfMemberMost: 256}
	r.most = 1
	_, said, err = r.run(&r.seed, "revoke")
	if err == nil || !strings.Contains(err.Error(), "seats not revoked on the network: 1") || !strings.Contains(said, "seats revoked: 1") {
		t.Fatalf("a revoke that got as far as one seat: %q, %v", said, err)
	}
	if !strings.Contains(said, "Revocations of this member that this device keeps: 7, of the 256") || strings.Contains(said, "Few are left") {
		t.Fatalf("what revoke says of the member's revocations: %q", said)
	}
	r.counts(1, 0, 1)
	r.most = 0
	// Every storage server, and no hub: the other seat is revoked. Near
	// the bound the command says so.
	r.report.OfMember = 230
	_, said, err = r.run(&r.seed, "revoke")
	if err != nil || !strings.Contains(said, "seats revoked: 1") || !strings.Contains(said, "Few are left") {
		t.Fatalf("revoke: %q, %v", said, err)
	}
	r.counts(1, 0, 0)
	got := r.taken()
	if len(got) != 2 {
		t.Fatalf("%d revocations were handed over for two seats", len(got))
	}
	for i, rv := range got {
		if err := rv.Verify(); err != nil {
			t.Fatal(err)
		}
		// Every certificate of the seat's key, signed by the member.
		if rv.Revocation.Member != r.seed.MemberKey() || rv.Revocation.Network != "testnet" || rv.Revocation.Device != lent[i] || rv.Revocation.Serial != 0 {
			t.Fatalf("revocation %d: %+v", i+1, rv.Revocation)
		}
	}
	if _, said, err = r.run(nil, "revoke"); err != nil || !strings.Contains(said, "none to revoke") {
		t.Fatalf("revoke with nothing ended: %q, %v", said, err)
	}

	// `make` with the phrase there revokes the ended ones too.
	r.report = api.RevokeReport{Servers: 0, ServersTotal: 4, Hubs: 1, HubsTotal: 2}
	if _, _, err := r.run(nil, "lend", "january", "--bucket", "velero"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.run(nil, "end", "january"); err != nil {
		t.Fatal(err)
	}
	r.counts(0, 0, 1)
	_, said, err = r.run(&r.seed, "make", "2")
	if err != nil || !strings.Contains(said, "seats made: 2") || !strings.Contains(said, "seats revoked: 1") {
		t.Fatalf("make with an ended seat: %q, %v", said, err)
	}
	r.counts(2, 0, 0)
	if got := r.taken(); len(got) != 1 {
		t.Fatalf("make revoked %d seats", len(got))
	}

	// The seats of a file: those of a keeping device that is lost. They
	// are in no book here.
	lostKeeper, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	var file []string
	var lost []identity.Key
	for i := 0; i < 2; i++ {
		s, err := seat.Make(r.seed, "testnet", lostKeeper.ID(), uint64(i+1), time.Now())
		if err != nil {
			t.Fatal(err)
		}
		txt, err := s.Text()
		if err != nil {
			t.Fatal(err)
		}
		file = append(file, txt)
		lost = append(lost, s.Device())
	}
	path := filepath.Join(t.TempDir(), "seats")
	write := func(lines ...string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	foreign, err := seat.Make(other, "testnet", lostKeeper.ID(), 5, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	foreignText, _ := foreign.Text()
	elsewhere, err := seat.Make(r.seed, "othernet", lostKeeper.ID(), 5, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	elsewhereText, _ := elsewhere.Text()
	for what, lines := range map[string][]string{"another member's seat": {file[0], foreignText}, "a seat of another network": {elsewhereText}, "a line that is no seat": {file[0], "twelve words"}, "no seat": {""}} {
		write(lines...)
		_, said, err := r.run(&r.seed, "revoke", "--seat-file", path)
		if err == nil {
			t.Errorf("%s in the file: revoked", what)
			continue
		}
		noSeatIn(t, "the error of a bad seat file", err.Error()+said, file[0], foreignText, elsewhereText)
	}
	if _, _, err := r.run(&r.seed, "revoke", "--seat-file", filepath.Join(t.TempDir(), "nothing")); err == nil {
		t.Fatal("a seat file that is not there")
	}
	if got := r.taken(); len(got) != 0 {
		t.Fatal("a revocation was handed over for a file that was refused")
	}
	write(file...)
	if _, _, err := r.run(&other, "revoke", "--seat-file", path); err == nil {
		t.Fatal("the seats of a file were revoked with another member's phrase")
	}
	_, said, err = r.run(&r.seed, "revoke", "--seat-file", path)
	if err != nil || !strings.Contains(said, "seats revoked: 2") {
		t.Fatalf("revoke --seat-file: %q, %v", said, err)
	}
	got = r.taken()
	if len(got) != 2 || got[0].Revocation.Device != lost[0] || got[1].Revocation.Device != lost[1] || got[0].Verify() != nil {
		t.Fatalf("the revocations of a file's seats: %d", len(got))
	}
	r.counts(2, 0, 0)

	// The agent's log, after all of it: no seat, no bucket, no name of a
	// lending, and no word of the phrase.
	logged := r.log.String()
	noSeatIn(t, "the agent's log", logged, append(lines, file...)...)
	for _, no := range []string{"velero", "restic", "december", "january"} {
		if strings.Contains(logged, no) {
			t.Fatalf("the agent's log names %q", no)
		}
	}
	for _, w := range r.seed.Phrase() {
		if strings.Contains(" "+logged+" ", " "+w+" ") {
			t.Fatal("the agent's log holds a word of the phrase")
		}
	}
	for _, want := range []string{"seats were made", "seats were lent", "seats were ended", "seats were revoked"} {
		if !strings.Contains(logged, want) {
			t.Fatalf("the agent's log does not say %q", want)
		}
	}
}

// A book that does not read is said by every command, and none changes
// it.
func TestTheSeatsCommandsAndABookThatDoesNotRead(t *testing.T) {
	dir := t.TempDir()
	const unread = `{"version":1,"seats":[],"later":true}`
	if err := os.WriteFile(seat.BookFile(dir), []byte(unread), 0o600); err != nil {
		t.Fatal(err)
	}
	seed := testPhrase(3)
	dev, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	lg := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	book := seat.Open(seat.Config{Dir: dir, Self: seat.Self{Network: "testnet", Member: seed.MemberKey(), Device: dev.ID()}, Log: lg})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	srv, err := api.Start(ctx, api.Config{Addr: "127.0.0.1:0", DataDir: dir, Version: "test", Log: lg, Setup: &api.SetupActions{}})
	if err != nil {
		t.Fatal(err)
	}
	r := &seatsRig{t: t, dir: dir, seed: seed, device: dev.ID(), book: book}
	// An agent with no identity yet keeps no seats.
	if _, _, err := r.run(nil); err == nil || !strings.Contains(err.Error(), "keeps no seats") {
		t.Fatalf("the list on an agent with no identity: %v", err)
	}
	var revoked []*identity.SignedRevocation
	srv.Attach(api.Runtime{Snapshot: func() api.Snapshot {
		return api.Snapshot{Network: "testnet", Member: seed.MemberKey().String(), Device: dev.ID().String()}
	}, Seats: book, Actions: api.Actions{Revoke: func(_ context.Context, rv *identity.SignedRevocation) (api.RevokeReport, error) {
		revoked = append(revoked, rv)
		return api.RevokeReport{Servers: 1, ServersTotal: 4, Hubs: 1, HubsTotal: 1}, nil
	}}})
	// The seats of a file are revoked all the same: a file kept
	// elsewhere is what is left of them when the book does not read.
	s, err := seat.Make(seed, "testnet", dev.ID(), 5, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	text, err := s.Text()
	if err != nil {
		t.Fatal(err)
	}
	kept := filepath.Join(t.TempDir(), "kept")
	if err := os.WriteFile(kept, []byte(text+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, said, err := r.run(&seed, "revoke", "--seat-file", kept)
	if err != nil || len(revoked) != 1 || revoked[0].Revocation.Device != s.Device() || !strings.Contains(said, "seats revoked: 1") || !strings.Contains(said, "was not told") {
		t.Fatalf("revoke --seat-file beside a book that does not read: %q, %v", said, err)
	}
	noSeatIn(t, "what revoke --seat-file says", said, text)
	for _, args := range [][]string{nil, {"make", "2"}, {"lend", "january", "--bucket", "velero"}, {"end", "january"}, {"revoke"}} {
		_, _, err := r.run(&seed, args...)
		if err == nil || !strings.Contains(err.Error(), "seats.json") {
			t.Errorf("seats %s on a book that does not read: %v", strings.Join(args, " "), err)
		}
	}
	if b, err := os.ReadFile(seat.BookFile(dir)); err != nil || string(b) != unread {
		t.Fatal("the book that does not read was written over")
	}
	// No agent: the commands say so.
	cancel()
	if _, _, err := (&seatsRig{t: t, dir: t.TempDir()}).run(nil); err == nil {
		t.Fatal("the list with no agent")
	}
}

// No seat is lent beside an earlier agent that does not read what a seat
// writes.
func TestTheSeatsGuard(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "redundanet")
	asked := 0
	says := func(v string, err error) func(context.Context, string) (string, error) {
		return func(_ context.Context, old string) (string, error) {
			asked++
			if old != exe+".old" {
				t.Fatalf("asked %s for its version", old)
			}
			return v, err
		}
	}
	if err := seatsGuard(exe, says("3.0.1", nil)); err != nil || asked != 0 {
		t.Fatalf("no earlier agent: %v, asked %d times", err, asked)
	}
	if err := os.WriteFile(exe+".old", []byte("an earlier agent"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"3.0.83", "3.0.84", "3.1.0", "4.0.0-alpha.1", "dev"} {
		if err := seatsGuard(exe, says(v, nil)); err != nil {
			t.Fatalf("beside an earlier agent at %s: %v", v, err)
		}
	}
	for _, v := range []string{"3.0.82", "3.0.83-rc.1", "3.0.9", "2.7.40"} {
		err := seatsGuard(exe, says(v, nil))
		if err == nil || !strings.Contains(err.Error(), v) || !strings.Contains(err.Error(), exe+".old") || !strings.Contains(err.Error(), "remove that file") {
			t.Fatalf("beside an earlier agent at %s: %v", v, err)
		}
	}
	err := seatsGuard(exe, says("", errors.New("exec format error")))
	if err == nil || !strings.Contains(err.Error(), "did not say its version") || !strings.Contains(err.Error(), "remove that file") {
		t.Fatalf("beside an earlier agent that does not answer: %v", err)
	}
}

// No seat is lent to read only beside an earlier agent that does not read
// a book of seats with such a lending in it: put back, that agent would
// answer no seat at all. A seat is lent to change beside the same agent,
// as before.
func TestTheGuardOfALendingThatOnlyReads(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "redundanet")
	asked := 0
	says := func(v string, err error) func(context.Context, string) (string, error) {
		return func(_ context.Context, old string) (string, error) {
			asked++
			if old != exe+".old" {
				t.Fatalf("asked %s for its version", old)
			}
			return v, err
		}
	}
	if err := readOnlyGuard(exe, says("3.0.1", nil)); err != nil || asked != 0 {
		t.Fatalf("no earlier agent: %v, asked %d times", err, asked)
	}
	if err := os.WriteFile(exe+".old", []byte("an earlier agent"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"3.0.86", "3.0.87", "3.1.0", "4.0.0-alpha.1", "dev"} {
		if err := readOnlyGuard(exe, says(v, nil)); err != nil {
			t.Fatalf("beside an earlier agent at %s: %v", v, err)
		}
	}
	for _, v := range []string{"3.0.85", "3.0.84", "3.0.86-rc.1", "3.0.9"} {
		err := readOnlyGuard(exe, says(v, nil))
		if err == nil || !strings.Contains(err.Error(), v) || !strings.Contains(err.Error(), exe+".old") || !strings.Contains(err.Error(), "remove that file") || !strings.Contains(err.Error(), "to read only") {
			t.Fatalf("beside an earlier agent at %s: %v", v, err)
		}
	}
	// The agents that read what a seat stored, and not such a book: a
	// seat is lent beside them, and not to read only.
	for _, v := range []string{"3.0.83", "3.0.84", "3.0.85"} {
		if err := seatsGuard(exe, says(v, nil)); err != nil {
			t.Fatalf("a seat lent to change beside an earlier agent at %s: %v", v, err)
		}
	}
	err := readOnlyGuard(exe, says("", errors.New("exec format error")))
	if err == nil || !strings.Contains(err.Error(), "did not say its version") || !strings.Contains(err.Error(), "remove that file") {
		t.Fatalf("beside an earlier agent that does not answer: %v", err)
	}

	// The book asks the guard for a lending that only reads, and for no
	// other; what the guard refuses is not lent.
	r := newSeatsRig(t)
	why := errors.New("the earlier agent kept beside this one is before 3.0.86")
	guarded := 0
	lg := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	book := seat.Open(seat.Config{Dir: t.TempDir(), Self: seat.Self{Network: "testnet", Member: r.seed.MemberKey(), Device: r.device}, Log: lg,
		GuardReadOnly: func() error { guarded++; return why }})
	book.SetBuckets(&seatBuckets{keeps: map[string]bool{"velero": true}})
	one, err := seat.Make(r.seed, "testnet", r.device, 1, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := book.Add([]*seat.Seat{one}); err != nil {
		t.Fatal(err)
	}
	if _, err := book.LendReadOnly(context.Background(), "restore", []string{"velero"}, 1); !errors.Is(err, why) || guarded != 1 {
		t.Fatalf("a lending that only reads, beside an earlier agent: %v, asked %d times", err, guarded)
	}
	if f, l, e := book.Count(); f != 1 || l != 0 || e != 0 {
		t.Fatalf("what the guard refused was lent: %d free, %d lent, %d ended", f, l, e)
	}
	if _, err := book.Lend(context.Background(), "backup", []string{"velero"}, 1); err != nil || guarded != 1 {
		t.Fatalf("a lending to change, beside the same agent: %v, the guard of the other was asked %d times", err, guarded)
	}
}

// A keeping device in a container makes its seats from its phrase file:
// until N are free, at every start where the file is there, and none
// without it. Nothing stops the container, and the log holds no word of
// the phrase and nothing of a seat.
func TestAPodMakesItsSeats(t *testing.T) {
	d := filepath.Join(t.TempDir(), "data")
	podImageAt(t, "3.0.84")
	seed := testPhrase(3)
	words := seed.Phrase()
	file := filepath.Join(t.TempDir(), "phrase")
	silent := func(when, text string) {
		t.Helper()
		for _, w := range words {
			if strings.Contains(" "+text+" ", " "+w+" ") || strings.Contains(text, "="+w) {
				t.Fatalf("%s: a word of the phrase is in the log", when)
			}
		}
		noSeatIn(t, when, text)
	}
	book := func() *seat.Book {
		t.Helper()
		st, err := identity.Load(identityPath(d), defaultNetwork(), nil)
		if err != nil {
			t.Fatal(err)
		}
		b := seat.Open(seat.Config{Dir: d, Self: seat.Self{Network: st.Network, Member: st.Member, Device: st.Certificate.Certificate.Device}, Log: slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))})
		if err := b.Err(); err != nil {
			t.Fatal(err)
		}
		return b
	}
	free := func(want int) {
		t.Helper()
		if f, l, e := book().Count(); f != want || l != 0 || e != 0 {
			t.Fatalf("the device has %d free seats (%d lent, %d ended), and should have %d", f, l, e, want)
		}
	}

	// The flag's own mistakes are said before anything starts.
	for _, bad := range [][]string{{"--seats", "3"}, {"--seats", "0", "--phrase-file", file}, {"--seats", "many", "--phrase-file", file}, {"--seats", "-2", "--phrase-file", file},
		{"--seats", "100000", "--phrase-file", file}, {"--seats=", "--phrase-file", file}} {
		run, err := pod(t, append([]string{"--data-dir", d}, bad...)...)
		if err == nil || run.bin != "" {
			t.Fatalf("pod %s: ran %q, %v", strings.Join(bad, " "), run.bin, err)
		}
	}
	if _, err := os.Stat(identityPath(d)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a mistake of the flag made an identity")
	}

	// The first start: the identity, then the seats.
	if err := os.WriteFile(file, []byte(strings.Join(words, " ")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run, err := pod(t, "--data-dir", d, "--phrase-file", file, "--seats", "3", "--s3")
	if err != nil || run.bin == "" {
		t.Fatalf("the first start: %v\n%s", err, run.log)
	}
	silent("the first start", run.log)
	for _, a := range run.argv {
		if strings.Contains(a, "seats") || strings.Contains(a, "phrase") {
			t.Fatalf("the agent was given %q", a)
		}
	}
	free(3)
	if !strings.Contains(run.log, "seats were made") {
		t.Fatalf("the log does not say that seats were made:\n%s", run.log)
	}
	// The next start: it has them.
	run, err = pod(t, "--data-dir", d, "--phrase-file", file, "--seats=3")
	if err != nil || run.bin == "" || !strings.Contains(run.log, "none was made") {
		t.Fatalf("the second start: %v\n%s", err, run.log)
	}
	free(3)
	// One is lent: the next start makes one more, until three are free.
	b := book()
	b.SetBuckets(&seatBuckets{keeps: map[string]bool{"velero": true}})
	if _, err := b.Lend(context.Background(), "january", []string{"velero"}, 1); err != nil {
		t.Fatal(err)
	}
	run, err = pod(t, "--data-dir", d, "--phrase-file", file, "--seats", "3")
	if err != nil || run.bin == "" {
		t.Fatalf("the start after a lending: %v\n%s", err, run.log)
	}
	silent("the start after a lending", run.log)
	if f, l, e := book().Count(); f != 3 || l != 1 || e != 0 {
		t.Fatalf("after a lending and a start: %d free, %d lent, %d ended", f, l, e)
	}
	// More are asked for: more are made.
	if run, err = pod(t, "--data-dir", d, "--phrase-file", file, "--seats", "5"); err != nil || run.bin == "" {
		t.Fatalf("a start that asks for more: %v", err)
	}
	if f, l, _ := book().Count(); f != 5 || l != 1 {
		t.Fatalf("after a start that asks for five: %d free, %d lent", f, l)
	}

	// Another member's phrase, a phrase that is none, a file that is not
	// there: no seat is made, and the agent starts all the same.
	other := testPhrase(90)
	for what, content := range map[string]string{"another member's phrase": strings.Join(other.Phrase(), " "), "no phrase": "eleven words are not a phrase", "an empty file": ""} {
		if err := os.WriteFile(file, []byte(content+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		run, err = pod(t, "--data-dir", d, "--phrase-file", file, "--seats", "9")
		if err != nil || run.bin == "" {
			t.Fatalf("%s: the agent did not start: %v", what, err)
		}
		if !strings.Contains(run.log, "no seat is made") {
			t.Fatalf("%s: the log does not say that no seat is made:\n%s", what, run.log)
		}
		silent(what, run.log)
		for _, w := range other.Phrase() {
			if strings.Contains(" "+run.log+" ", " "+w+" ") {
				t.Fatalf("%s: a word of the file is in the log", what)
			}
		}
		if f, l, _ := book().Count(); f != 5 || l != 1 {
			t.Fatalf("%s: %d free, %d lent", what, f, l)
		}
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	run, err = pod(t, "--data-dir", d, "--phrase-file", file, "--seats", "9")
	if err != nil || run.bin == "" || !strings.Contains(run.log, "no seat is made") {
		t.Fatalf("with the phrase file gone: %v\n%s", err, run.log)
	}
	if f, l, _ := book().Count(); f != 5 || l != 1 {
		t.Fatalf("with the phrase file gone: %d free, %d lent", f, l)
	}

	// A book that does not read is not written over, and the agent starts.
	if err := os.WriteFile(file, []byte(strings.Join(words, " ")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const unread = `{"version":7}`
	if err := os.WriteFile(seat.BookFile(d), []byte(unread), 0o600); err != nil {
		t.Fatal(err)
	}
	run, err = pod(t, "--data-dir", d, "--phrase-file", file, "--seats", "9")
	if err != nil || run.bin == "" || !strings.Contains(run.log, "does not read") {
		t.Fatalf("with a book that does not read: %v\n%s", err, run.log)
	}
	if got, err := os.ReadFile(seat.BookFile(d)); err != nil || string(got) != unread {
		t.Fatal("the book that does not read was written over")
	}
}

// The agent hands the local API everything of its runtime, whichever way
// it starts: with its identity, through the server's configuration, or
// after the setup page, attached. The first names each thing, so a thing
// the runtime gains is named there too, or the commands of an agent that
// started with its identity would find it missing.
func TestTheAgentStartsItsAPIWithAllOfItsRuntime(t *testing.T) {
	src, err := os.ReadFile("run.go")
	if err != nil {
		t.Fatal(err)
	}
	i := bytes.Index(src, []byte("api.Start(ctx, api.Config{Addr: *apiAddr"))
	if i < 0 {
		t.Fatal("the agent's start of its local API is not where this test reads it")
	}
	call := string(src[i : i+bytes.IndexByte(src[i:], '\n')])
	rt := reflect.TypeOf(api.Runtime{})
	for j := 0; j < rt.NumField(); j++ {
		name := rt.Field(j).Name
		if !strings.Contains(call, name+": rt."+name) {
			t.Errorf("the agent starts its local API without the runtime's %s", name)
		}
	}
}

// show runs `seats show` with a text on its input.
func show(t *testing.T, input string, args ...string) (string, error) {
	t.Helper()
	oldIn, oldOut := stdin, seatsOut
	var out bytes.Buffer
	stdin, seatsOut = bufio.NewReader(strings.NewReader(input)), &out
	defer func() { stdin, seatsOut = oldIn, oldOut }()
	err := runSeats(append([]string{"show"}, args...))
	return out.String(), err
}

// `seats show` says which seats a file or the input holds: a line each,
// in the order they were read, that begins with the device's key. It
// needs no device and no agent, takes nothing, and prints nothing of a
// text: whoever hands seats out goes by it.
func TestSeatsShow(t *testing.T) {
	seed := testPhrase(9)
	first, a := lentSeat(t, seed, "testnet", 1)
	second, b := lentSeat(t, seed, "testnet", 2)
	third, c := lentSeat(t, testPhrase(10), "othernet", 3)
	quiet := func(what, said string, err error) {
		t.Helper()
		all := said
		if err != nil {
			all += err.Error()
		}
		noSeatIn(t, what, all, a, b, c)
	}
	// No device is here: a data directory that is not there, with no
	// agent behind it.
	nowhere := filepath.Join(t.TempDir(), "no", "device")
	lines := func(said string) []string {
		t.Helper()
		said = strings.TrimSuffix(said, "\n")
		if said == "" {
			return nil
		}
		return strings.Split(said, "\n")
	}
	want := func(what, said string, seats ...*seat.Seat) {
		t.Helper()
		got := lines(said)
		if len(got) != len(seats) {
			t.Fatalf("%s: %d lines for %d seats: %q", what, len(got), len(seats), said)
		}
		for i, s := range seats {
			f := strings.Fields(got[i])
			if len(f) != 6 || f[0] != s.Device().String() || f[1] != "network" || f[2] != s.Network() || f[3] != "made" || f[4] != "by" || f[5] != s.Keeper.String() {
				t.Fatalf("%s, line %d: %q", what, i+1, got[i])
			}
		}
	}

	// From the input: in the order read, empty lines passed over, and a
	// seat that is there twice said once.
	said, err := show(t, "\n"+b+"\n\n"+a+"\n"+c+"\n"+b+"\n", "--data-dir", nowhere)
	if err != nil {
		t.Fatal(err)
	}
	quiet("seats show", said, nil)
	want("from the input", said, second, first, third)

	// One line on the input is one line on the output: this is how a
	// script learns the device a line is.
	if said, err = show(t, a); err != nil {
		t.Fatal(err)
	}
	want("one seat", said, first)

	// From a file.
	file := filepath.Join(t.TempDir(), "pool")
	if err := os.WriteFile(file, []byte(a+"\n"+b+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if said, err = show(t, "", "--seat-file", file, "--data-dir", nowhere); err != nil {
		t.Fatal(err)
	}
	quiet("seats show --seat-file", said, nil)
	want("from a file", said, first, second)
	// The file is as it was, and nothing was taken.
	if raw, err := os.ReadFile(file); err != nil || string(raw) != a+"\n"+b+"\n" {
		t.Fatalf("the file after seats show: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(nowhere)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("seats show made a data directory")
	}

	for what, input := range map[string]string{
		"nothing":           "",
		"empty lines":       "\n \n",
		"a seat cut short":  a[:len(a)-20] + "\n",
		"a phrase":          strings.Join(seed.Phrase(), " ") + "\n",
		"a seat and a word": a + "\nmore\n",
	} {
		said, err := show(t, input)
		if err == nil || said != "" {
			t.Fatalf("seats show with %s on its input: %q, %v", what, said, err)
		}
		quiet("seats show with "+what, said, err)
	}
	// An error names the line by its number.
	if _, err := show(t, a+"\n"+b[:len(b)-9]+"\n"); err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("a second line that is cut: %v", err)
	}
	// Never from the command line, and a file that is not there says so.
	if said, err := show(t, "", a); err == nil || !strings.Contains(err.Error(), "never from the command line") {
		t.Fatalf("a seat on the command line: %v", err)
	} else {
		quiet("a seat on the command line", said, err)
	}
	if _, err := show(t, "", "--seat-file", filepath.Join(t.TempDir(), "none")); err == nil || !strings.Contains(err.Error(), "does not read") {
		t.Fatalf("a file that is not there: %v", err)
	}
	// The flag of show and revoke is no other subcommand's.
	if _, _, err := newSeatsRig(t).run(nil, "end", "january", "--seat-file", file); err == nil || !strings.Contains(err.Error(), "--seat-file is for") {
		t.Fatalf("--seat-file with seats end: %v", err)
	}
}

// `seats lend NAME --bucket B --read-only` lends seats that read the
// bucket and change nothing in it (RFC 0005, step 6). The command says
// so, the list says so, and a name is lent one way or the other.
func TestSeatsLendReadOnly(t *testing.T) {
	r := newSeatsRig(t)
	if _, _, err := r.run(&r.seed, "make", "3"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]string{{"--read-only"}, {"make", "3", "--read-only"}, {"end", "restore", "--read-only"}, {"revoke", "--read-only"}, {"show", "--read-only"}, {"lend", "restore", "--read-only"}} {
		if _, _, err := r.run(&r.seed, bad...); err == nil {
			t.Errorf("seats %s: no error", strings.Join(bad, " "))
		}
	}
	r.counts(3, 0, 0)

	out, said, err := r.run(nil, "lend", "restore", "--bucket", "velero", "--read-only")
	if err != nil {
		t.Fatal(err)
	}
	line := strings.TrimSuffix(out, "\n")
	s, err := seat.Parse(line)
	if err != nil || strings.Contains(line, "\n") {
		t.Fatalf("lend --read-only wrote no one seat: %v", err)
	}
	if lent, ro := r.book.Lent(seatCert(s.Device()), "velero"); !lent || !ro {
		t.Fatalf("the seat of lend --read-only: lent %v, read only %v", lent, ro)
	}
	if lent, _ := r.book.Lent(seatCert(s.Device()), "restic"); lent {
		t.Fatal("the seat is lent with a bucket that was not named")
	}
	if !strings.Contains(said, "with velero, to read only") || !strings.Contains(said, "changes nothing in them") || strings.Contains(said, "writes and deletes") || !strings.Contains(said, s.Device().Short()) {
		t.Fatalf("what lend --read-only says: %q", said)
	}
	noSeatIn(t, "what lend --read-only says", said, line)
	r.counts(2, 1, 0)

	// A seat lent to change says what it said before.
	out2, said, err := r.run(nil, "lend", "backup", "--bucket", "velero")
	if err != nil || !strings.Contains(said, "reads, writes and deletes") || strings.Contains(said, "read only") {
		t.Fatalf("what lend says without --read-only: %q, %v", said, err)
	}
	other, err := seat.Parse(strings.TrimSuffix(out2, "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if lent, ro := r.book.Lent(seatCert(other.Device()), "velero"); !lent || ro {
		t.Fatalf("the seat of lend: lent %v, read only %v", lent, ro)
	}

	// The list says which.
	list, _, err := r.run(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(list, "\n") {
		switch {
		case strings.Contains(l, " to restore "):
			if !strings.HasSuffix(l, "with velero, to read only") {
				t.Errorf("the list of a seat lent to read only: %q", l)
			}
		case strings.Contains(l, "read only"):
			t.Errorf("the list says of another seat that it only reads: %q", l)
		}
	}
	if !strings.Contains(list, " to restore ") || !strings.Contains(list, " to backup ") {
		t.Fatalf("the list: %q", list)
	}

	// The name again: the same seat, the same way, and not the other.
	again, said, err := r.run(nil, "lend", "restore", "--bucket", "velero", "--read-only")
	if err != nil || again != out || !strings.Contains(said, "is lent already") || !strings.Contains(said, "to read only") {
		t.Fatalf("the name again: %q, %v", said, err)
	}
	if _, _, err := r.run(nil, "lend", "restore", "--bucket", "velero"); err == nil || !strings.Contains(err.Error(), "to read only") {
		t.Fatalf("a name lent to read only, lent again to change: %v", err)
	}
	if _, _, err := r.run(nil, "lend", "backup", "--bucket", "velero", "--read-only"); err == nil || !strings.Contains(err.Error(), "A lending is not changed") {
		t.Fatalf("a name lent to change, lent again to read only: %v", err)
	}
	r.counts(1, 2, 0)
	if lent, ro := r.book.Lent(seatCert(other.Device()), "velero"); !lent || ro {
		t.Fatal("what was refused changed what a seat may do")
	}

	// To a file, for its owner alone, as any lending.
	file := filepath.Join(t.TempDir(), "restore.seat")
	out, _, err = r.run(nil, "lend", "restore", "--bucket", "velero", "--read-only", "--out", file)
	if err != nil || out != "" {
		t.Fatalf("lend --read-only --out: %q, %v", out, err)
	}
	if b, err := os.ReadFile(file); err != nil || strings.TrimSuffix(string(b), "\n") != line {
		t.Fatalf("the file of lend --read-only --out: %v", err)
	}

	// Ended as any lending, without the phrase.
	if _, _, err := r.run(nil, "end", "restore"); err != nil {
		t.Fatal(err)
	}
	if lent, ro := r.book.Lent(seatCert(s.Device()), "velero"); lent || ro {
		t.Fatal("an ended seat is lent")
	}
	if strings.Contains(r.log.String(), "rn3:seat:") || strings.Contains(r.log.String(), "restore") || strings.Contains(r.log.String(), "velero") {
		t.Fatal("the log holds a seat's text, a lending's name or a bucket's")
	}
}

// seatCert is the certificate of a seat the member signed, as the mesh
// hands it to the book once it verified it: the book goes by the key
// and the role, and verifies nothing again.
func seatCert(k identity.Key) *identity.SignedCertificate {
	return &identity.SignedCertificate{Certificate: identity.Certificate{Device: k, Roles: []string{identity.RoleSeat}}}
}

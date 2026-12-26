package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/seat"
)

// heardLog is a log that one goroutine writes and another reads.
type heardLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *heardLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *heardLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// lentSeat is a seat as `seats lend` prints it: made with a member's
// phrase by a device of that member.
func lentSeat(t *testing.T, seed identity.Seed, network string, serial uint64) (*seat.Seat, string) {
	t.Helper()
	keeper, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	s, err := seat.Make(seed, network, keeper.ID(), serial, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	text, err := s.Text()
	if err != nil {
		t.Fatal(err)
	}
	return s, text
}

// take runs `identity take` with a text on its input.
func take(t *testing.T, input string, args ...string) (string, error) {
	t.Helper()
	oldIn, oldOut := stdin, seatsOut
	var out bytes.Buffer
	stdin, seatsOut = bufio.NewReader(strings.NewReader(input)), &out
	defer func() { stdin, seatsOut = oldIn, oldOut }()
	err := runIdentity(append([]string{"take"}, args...))
	return out.String(), err
}

// A hub and the commands that speak as a device of the member do not
// run on a seat's identity. An agent does, and only when the device
// took the seat whole: its identity holds no secret of the member, and
// the file that names the device that made the seat is there.
func TestWhatRunsOnASeat(t *testing.T) {
	seed := testPhrase(6)
	for _, roles := range [][]string{{identity.RoleClient}, {identity.RoleClient, identity.RoleStorage}, {identity.RoleHub}} {
		dev, err := identity.NewDeviceKey()
		if err != nil {
			t.Fatal(err)
		}
		cert, err := identity.Issue(seed, identity.Certificate{Network: "testnet", Device: dev.ID(), Roles: roles, IssuedAt: time.Now(), Serial: 1})
		if err != nil {
			t.Fatal(err)
		}
		st := &identity.State{Network: "testnet", Member: seed.MemberKey(), MemberSecret: seed.Secret(), DeviceSeed: dev.Seed(), Certificate: *cert}
		if err := noSeat(st); err != nil {
			t.Errorf("the roles %v are refused as a seat's: %v", roles, err)
		}
		if k, err := seatKeeper(t.TempDir(), st); err != nil || !k.IsZero() {
			t.Errorf("a device with the roles %v has a keeper: %v", roles, err)
		}
	}
	s, _ := lentSeat(t, seed, "testnet", 1)
	if err := noSeat(s.State()); err == nil {
		t.Fatal("a hub would start on a seat's identity")
	}
	// The identity alone, as an agent from before the seat's keeper was
	// written down would have left it: no agent starts.
	dir := t.TempDir()
	if err := identity.Save(identityPath(dir), s.State(), nil); err != nil {
		t.Fatal(err)
	}
	if rc, err := loadRuntime(context.Background(), dir, "testnet", "", "", false, nil); !errors.Is(err, seat.ErrNoKeeper) || rc != nil {
		t.Fatalf("an agent started on a seat's identity with no keeper: %v", err)
	}
	// Taken whole, the keeper is the seat's.
	if err := seat.SaveKeeper(dir, s); err != nil {
		t.Fatal(err)
	}
	if k, err := seatKeeper(dir, s.State()); err != nil || k != s.Keeper {
		t.Fatalf("the keeper of a seat that was taken: %v", err)
	}
	// A seat's certificate beside a secret of the member is no seat.
	with := s.State()
	with.MemberSecret = seed.Secret()
	if _, err := seatKeeper(dir, with); err == nil || !strings.Contains(err.Error(), "no key of the member") {
		t.Fatalf("an agent would start on a seat that holds the member's secret: %v", err)
	}
}

// `identity take` makes the seat on its input the identity of a device
// that has none: the seat's device key and certificate, no secret of the
// member, and the device that made it. It writes over no identity, takes
// one seat and not several, none of another network, and none from the
// command line; nothing it prints or says of a seat it refuses holds a
// part of the text.
func TestIdentityTake(t *testing.T) {
	seed := testPhrase(8)
	s, text := lentSeat(t, seed, "testnet", 1)
	_, second := lentSeat(t, seed, "testnet", 2)
	_, elsewhere := lentSeat(t, seed, "othernet", 3)
	quiet := func(what, said string, err error) {
		t.Helper()
		all := said
		if err != nil {
			all += err.Error()
		}
		noSeatIn(t, what, all, text, second, elsewhere)
	}
	empty := func(dir string) {
		t.Helper()
		for _, f := range []string{identityPath(dir), seat.KeeperFile(dir)} {
			if _, err := os.Stat(f); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("%s is there after a seat that was not taken", filepath.Base(f))
			}
		}
	}
	dir := t.TempDir()
	for what, input := range map[string]string{
		"nothing":           "",
		"an empty line":     "\n\n",
		"two seats":         text + "\n" + second + "\n",
		"a seat cut short":  text[:len(text)-20] + "\n",
		"a phrase":          strings.Join(seed.Phrase(), " ") + "\n",
		"another network's": elsewhere + "\n",
		"a seat and a word": text + "\nmore\n",
	} {
		said, err := take(t, input, "--data-dir", dir, "--network", "testnet")
		if err == nil {
			t.Fatalf("identity take with %s on its input took a seat", what)
		}
		quiet("identity take with "+what, said, err)
		empty(dir)
	}
	// Never from the command line.
	if said, err := take(t, "", text, "--data-dir", dir, "--network", "testnet"); err == nil || !strings.Contains(err.Error(), "never from the command line") {
		t.Fatalf("a seat on the command line: %v", err)
	} else {
		quiet("a seat on the command line", said, err)
	}
	empty(dir)

	said, err := take(t, text+"\n", "--data-dir", dir, "--network", "testnet")
	if err != nil {
		t.Fatal(err)
	}
	quiet("identity take", said, nil)
	if !strings.Contains(said, s.Device().String()) || !strings.Contains(said, s.Keeper.String()) || !strings.Contains(said, "no key of the member") {
		t.Fatalf("what identity take says: %q", said)
	}
	st, err := identity.Load(identityPath(dir), "testnet", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Certificate.Seat() || st.MemberSecret != (identity.MemberSecret{}) || st.Member != seed.MemberKey() || st.Certificate.Certificate.Device != s.Device() {
		t.Fatalf("the identity of a device that took a seat: %+v", st.Certificate.Certificate)
	}
	if k, err := seatKeeper(dir, st); err != nil || k != s.Keeper {
		t.Fatalf("the keeper of a device that took a seat: %v", err)
	}
	// Nothing on the disk holds the text.
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if b, rerr := os.ReadFile(path); rerr == nil && bytes.Contains(b, []byte("rn3:seat:")) {
				t.Errorf("%s holds a seat's text", filepath.Base(path))
			}
		}
		return nil
	})

	// It writes over no identity: not a seat's, and not a member's own.
	before, err := os.ReadFile(identityPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if said, err := take(t, second+"\n", "--data-dir", dir, "--network", "testnet"); err == nil || !strings.Contains(err.Error(), "already has an identity") {
		t.Fatalf("a second seat was taken over the first: %v", err)
	} else {
		quiet("a second take", said, err)
	}
	if after, _ := os.ReadFile(identityPath(dir)); !bytes.Equal(before, after) {
		t.Fatal("the identity changed at a take that was refused")
	}
	if k, _ := seatKeeper(dir, st); k != s.Keeper {
		t.Fatal("the keeper changed at a take that was refused")
	}
	own := t.TempDir()
	if _, err := createIdentity(own, "testnet", seed, false, 1, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := take(t, text+"\n", "--data-dir", own, "--network", "testnet"); err == nil {
		t.Fatal("a seat was taken over a member's own identity")
	}
	if _, err := os.Stat(seat.KeeperFile(own)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a keeper was written beside a member's own identity")
	}
	// takeSeat itself holds the rule, whoever calls it: the command and
	// the pod both look first, and neither look is what keeps an
	// identity from being written over.
	another, _ := lentSeat(t, seed, "testnet", 4)
	for what, d := range map[string]string{"a seat's identity": dir, "a member's own identity": own} {
		was, err := os.ReadFile(identityPath(d))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := takeSeat(d, "testnet", another); err == nil {
			t.Fatalf("takeSeat wrote over %s", what)
		}
		if now, _ := os.ReadFile(identityPath(d)); !bytes.Equal(was, now) {
			t.Fatalf("%s changed at a seat that was not taken", what)
		}
	}
	if k, _ := seatKeeper(dir, st); k != s.Keeper {
		t.Fatal("the keeper changed at a seat that was not taken")
	}
	if _, err := os.Stat(seat.KeeperFile(own)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a keeper was written beside a member's own identity by takeSeat")
	}

	// From a file, for a device nobody types at.
	fromFile := t.TempDir()
	file := filepath.Join(t.TempDir(), "seat")
	if err := os.WriteFile(file, []byte(second+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := take(t, "", "--seat-file", file, "--data-dir", fromFile, "--network", "testnet"); err != nil {
		t.Fatal(err)
	}
	if st, err := identity.Load(identityPath(fromFile), "testnet", nil); err != nil || !st.Certificate.Seat() {
		t.Fatalf("a seat taken from a file: %v", err)
	}
}

// `redundanet pod --seat-file FILE` takes the seat in the file at a
// start where the device has no identity, and waits while the file is
// not there. At a later start it goes on with the seat it took; where
// the file then holds another seat it stops, since a device that takes
// a seat starts with an empty data directory. The log holds nothing of
// a seat.
func TestAPodTakesItsSeat(t *testing.T) {
	podImageAt(t, "3.0.84")
	seed := testPhrase(4)
	network := defaultNetwork()
	s, text := lentSeat(t, seed, network, 1)
	_, other := lentSeat(t, seed, network, 2)
	d := filepath.Join(t.TempDir(), "data")
	file := filepath.Join(t.TempDir(), "seat")
	every := podPhraseEvery
	podPhraseEvery = 10 * time.Millisecond
	t.Cleanup(func() { podPhraseEvery = every })

	// The two identities are not given together.
	if _, err := pod(t, "--data-dir", d, "--seat-file", file, "--phrase-file", file); err == nil || !strings.Contains(err.Error(), "two identities") {
		t.Fatalf("a seat file and a phrase file: %v", err)
	}
	// The file comes later, as a Secret does: the container waits, and
	// says so once. The file is written when it has said so and not
	// after a time, so that a slow machine sees the same.
	third, thirdText := lentSeat(t, seed, network, 3)
	waiting, late := filepath.Join(t.TempDir(), "data"), filepath.Join(t.TempDir(), "seat")
	var heard heardLog
	wrote, ended := make(chan error, 1), make(chan struct{})
	go func() {
		for !strings.Contains(heard.String(), "the container waits for the file") {
			select {
			case <-ended:
				wrote <- errors.New("the start ended before it said that it waits")
				return
			case <-time.After(time.Millisecond):
			}
		}
		// Whole at once, as a cluster puts a Secret's file in place.
		tmp := late + ".tmp"
		err := os.WriteFile(tmp, []byte(thirdText+"\n"), 0o600)
		if err == nil {
			err = os.Rename(tmp, late)
		}
		wrote <- err
	}()
	err := podSeat(waiting, network, late, slog.New(slog.NewTextHandler(&heard, nil)))
	close(ended)
	if werr := <-wrote; werr != nil {
		t.Fatal(werr)
	}
	if err != nil {
		t.Fatalf("after the file came: %v", err)
	}
	noSeatIn(t, "the log of the start that waited", heard.String(), thirdText, text, other)
	if n := strings.Count(heard.String(), "the container waits for the file"); n != 1 || !strings.Contains(heard.String(), "runs on a seat") {
		t.Fatalf("it said that it waits %d times:\n%s", n, heard.String())
	}
	if st, err := identity.Load(identityPath(waiting), network, nil); err != nil || st.Certificate.Certificate.Device != third.Device() {
		t.Fatalf("the seat taken after the wait: %v", err)
	}

	// With the file there, the whole start: the seat is taken and the
	// agent is started with what was asked of it.
	if err := os.WriteFile(file, []byte(text+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run, err := pod(t, "--data-dir", d, "--seat-file", file, "--s3", "--s3-attach", "velero")
	if err != nil {
		t.Fatal(err)
	}
	noSeatIn(t, "the log of the start that took the seat", run.log, text, other)
	if strings.Contains(run.log, "the container waits for the file") || !strings.Contains(run.log, "runs on a seat") {
		t.Fatalf("the log of the start that took the seat:\n%s", run.log)
	}
	if got := strings.Join(run.argv, " "); !strings.Contains(got, "agent --data-dir "+d) || !strings.Contains(got, "--s3 --s3-attach velero") || strings.Contains(got, "seat-file") {
		t.Fatalf("the agent's command line: %s", got)
	}
	st, err := identity.Load(identityPath(d), network, nil)
	if err != nil {
		t.Fatal(err)
	}
	if k, err := seatKeeper(d, st); err != nil || k != s.Keeper || st.Certificate.Certificate.Device != s.Device() {
		t.Fatalf("the seat a pod took: %v", err)
	}
	// The next start, with the same file and with none: it goes on.
	if _, err := pod(t, "--data-dir", d, "--seat-file", file); err != nil {
		t.Fatalf("the next start with the same seat: %v", err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if run, err := pod(t, "--data-dir", d, "--seat-file", file); err != nil || !strings.Contains(run.log, "goes on with it") {
		t.Fatalf("a start with the file gone: %v", err)
	}
	// The seats were changed under a volume that stayed: the start
	// stops, and the identity is the one it was.
	if err := os.WriteFile(file, []byte(other+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run, err = pod(t, "--data-dir", d, "--seat-file", file)
	if err == nil || !strings.Contains(err.Error(), "empty data directory") || run.bin != "" {
		t.Fatalf("a start with another seat in the file: %v", err)
	}
	noSeatIn(t, "the error of a start with another seat", err.Error()+run.log, text, other)
	if again, err := identity.Load(identityPath(d), network, nil); err != nil || again.Certificate.Certificate.Device != s.Device() {
		t.Fatalf("the identity after a start that stopped: %v", err)
	}
	// A file that holds no seat, or two, stops a start that has no
	// identity to go on with, and says nothing of the text.
	for what, content := range map[string]string{"two seats": text + "\n" + other + "\n", "half a seat": text[:200] + "\n", "nothing": "\n"} {
		fresh := filepath.Join(t.TempDir(), "data")
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		run, err := pod(t, "--data-dir", fresh, "--seat-file", file)
		if err == nil || run.bin != "" {
			t.Fatalf("a start with %s in the seat file went on", what)
		}
		noSeatIn(t, "a start with "+what+" in the seat file", err.Error()+run.log, text, other)
		if _, serr := os.Stat(identityPath(fresh)); !errors.Is(serr, os.ErrNotExist) {
			t.Fatalf("a start with %s in the seat file left an identity", what)
		}
	}
	// A device with an identity of its own is given no seat.
	own := filepath.Join(t.TempDir(), "data")
	if _, err := createIdentity(own, network, seed, false, 1, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if run, err := pod(t, "--data-dir", own, "--seat-file", file); err == nil || !strings.Contains(err.Error(), "no seat's") || run.bin != "" {
		t.Fatalf("a seat file beside a member's own identity: %v", err)
	}
}

// The agent on a seat is built by seatAgent, and that function has no
// head, no job, no book of seats and no secret of the member in it: a
// seat writes no root, runs no backup and no cleanup, lends nothing and
// holds no key of the member.
func TestASeatsAgentHasNoHeadAndNoJobs(t *testing.T) {
	src, err := os.ReadFile("run.go")
	if err != nil {
		t.Fatal(err)
	}
	i := bytes.Index(src, []byte("\nfunc seatAgent("))
	if i < 0 {
		t.Fatal("seatAgent is not where this test reads it")
	}
	body := string(src[i+1:])
	if j := strings.Index(body, "\n}\n"); j >= 0 {
		body = body[:j]
	}
	for _, not := range []string{"head.", "jobs.", "seat.Open", "MemberSecret", "Secret:", "Seats:", "Head:", "repair.", "statement."} {
		if strings.Contains(body, not) {
			t.Errorf("seatAgent has %q in it: an agent on a seat has none of that", not)
		}
	}
	for _, has := range []string{"Keeper: rc.keeper", "engine.New(", "s3.NewService("} {
		if !strings.Contains(body, has) {
			t.Errorf("seatAgent no longer has %q in it, and this test no longer reads what it thinks", has)
		}
	}
}

// Every place that touches the member's secret is on this list, with
// how many lines of it do. A seat holds no key of the member: not the
// member secret, and nothing made from it. A line that is added
// anywhere fails here, and whoever adds it says what an agent on a seat
// does there, where the secret is all zero.
func TestTheMemberSecretIsUsedWhereTheListSays(t *testing.T) {
	want := map[string]int{
		// The identity a member's device hands a device it certifies is
		// made with it, in one place (certifiedState), and without it
		// for a storage node that holds no key (RFC 0006).
		"cmd/redundanet/device.go": 1,
		// A storage node that gives up the key refuses an identity that
		// carries one (withoutKey). A seat is refused before that.
		"cmd/redundanet/dropkey.go": 1,
		// The identity of a new member's first device is made with it,
		// a phrase is compared with it, and a device refuses the
		// identity of a storage node without the key that carries one.
		"cmd/redundanet/identity.go": 3,
		// The `object` command, which a seat's identity is refused, and
		// that of a storage node without the key.
		"cmd/redundanet/object.go": 1,
		// The agent: a seat's identity is refused if it holds one, and
		// so is that of a storage node without the key; the engine of a
		// device that is neither is given it.
		"cmd/redundanet/run.go": 3,
		// The engine: its configuration, the refusal on a seat, and the
		// two keys made from it.
		"internal/engine/engine.go": 4,
		// What an object's key is made from on a member's device.
		"internal/object/object.go": 1,
	}
	word := regexp.MustCompile(`\bMemberSecret\b`)
	got := map[string]int{}
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			return nil
		}
		// The package that defines the secret and keeps it at rest is
		// not a use of it.
		if !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go") || strings.HasPrefix(rel, "internal/identity/") {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, line := range strings.Split(string(b), "\n") {
			if code := strings.TrimSpace(line); !strings.HasPrefix(code, "//") && word.MatchString(code) {
				got[rel]++
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for file, n := range got {
		if want[file] != n {
			t.Errorf("%s touches the member's secret on %d lines, and the list says %d: say here what an agent on a seat does there, and one on a storage node that holds no key", file, n, want[file])
		}
	}
	for file := range want {
		if got[file] == 0 {
			t.Errorf("%s no longer touches the member's secret: take it off the list", file)
		}
	}
}

// What an agent on a seat leaves out is left out where the agent
// starts, a line each, and nothing runs an agent in a test: so the lines
// are held here. One that goes fails this test, and so does a hub or the
// `object` command that no longer refuses a seat's identity.
func TestWhatAnAgentOnASeatLeavesOut(t *testing.T) {
	read := func(file string) string {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		// A checkout on Windows ends its lines with CR LF, and the lines
		// below are held whole.
		return strings.ReplaceAll(string(b), "\r\n", "\n")
	}
	// body is a function of a file, from its first line to the next
	// function.
	body := func(src, name string) string {
		i := strings.Index(src, "\nfunc "+name+"(")
		if i < 0 {
			t.Fatalf("%s is not where this test reads it", name)
		}
		rest := src[i+1:]
		if j := strings.Index(rest, "\nfunc "); j >= 0 {
			rest = rest[:j]
		}
		return rest
	}
	run := read("run.go")
	agent := body(run, "runAgent")
	for what, line := range map[string]string{
		"it is told from the keeper of its seat":      "\tisSeat := !rc.keeper.IsZero()\n",
		"it answers none of the member's devices":     "\tif !*noRemote && !isSeat {\n\t\tremote = answers.handler(rc.state.Member)\n",
		"it keeps no statements of backups":           "\tif !*probation && !isSeat {\n\t\tstatements := statement.Open(",
		"it is built by seatAgent":                    "\tif !*probation && isSeat {\n",
		"it has no book, no head, no jobs, no store":  "\tif !*probation && !isSeat && !isKeyless {\n\t\tseats = seat.Open(",
		"it sends a hub no census":                    "\tif isSeat {\n\t\ttoHubs = nil\n\t}\n",
		"the census it does not send is the one sent": "Census: toHubs,",
		"it runs no jobs":                             "\tif runner != nil {\n\t\tgo runner.Run(ctx)\n\t}\n",
		"it answers for no bucket":                    "\t\tif !isSeat {\n\t\t\tanswers.keep(buckets.Kept)\n\t\t}\n",
		"it pairs and revokes nothing":                "\t\tpair = func(context.Context, string, string, bool, bool) (api.Device, error) {\n\t\t\treturn api.Device{}, errSeatAsks\n\t\t}\n",
	} {
		if strings.Count(agent, line) != 1 {
			t.Errorf("an agent on a seat: %s. The line that does it is no longer in runAgent, or is there twice", what)
		}
	}
	for name, src := range map[string]string{"runHub": body(run, "runHub"), "runObject": body(read("object.go"), "runObject")} {
		if !strings.Contains(src, "\tif err := noSeat(rc.state); err != nil {\n\t\treturn err\n\t}\n") {
			t.Errorf("%s no longer refuses a seat's identity", name)
		}
	}
	// And nothing else loads a device's identity to speak as it with
	// all a device may ask: loadRuntime is called where this test knows.
	calls := map[string]int{}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if n := e.Name(); strings.HasSuffix(n, ".go") && !strings.HasSuffix(n, "_test.go") {
			if c := strings.Count(read(n), "loadRuntime(ctx,"); c > 0 {
				calls[n] = c
			}
		}
	}
	want := map[string]int{"run.go": 2, "object.go": 1}
	for n, c := range calls {
		if want[n] != c {
			t.Errorf("%s loads a device's runtime %d times, and this test knows of %d: say here what it does on a seat's identity", n, c, want[n])
		}
	}
}

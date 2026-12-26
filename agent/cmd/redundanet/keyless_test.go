package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/api"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/jobs"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/pairing"
)

// keylessState is the identity of a storage node that holds no key
// (RFC 0006), as a device of the member with the phrase would hand it
// over: the device's key, a certificate with the roles given, and no
// secret of the member.
func keylessState(t *testing.T, seed identity.Seed, roles ...string) (*identity.State, *identity.DeviceKey) {
	t.Helper()
	dev, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	cert, err := identity.Issue(seed, identity.Certificate{Network: "testnet", Device: dev.ID(), Roles: roles, IssuedAt: time.Now(), Serial: 21})
	if err != nil {
		t.Fatal(err)
	}
	return &identity.State{Network: "testnet", Member: seed.MemberKey(), DeviceSeed: dev.Seed(), Certificate: *cert}, dev
}

// holdsSecret says whether a file or a message has the member's secret
// in it, as its bytes.
func holdsSecret(b []byte, seed identity.Seed) bool {
	secret := seed.Secret()
	return bytes.Contains(b, secret[:])
}

// A device takes the identity of a storage node that holds no key as its
// makers make it and no other way: with the word in the certificate and
// with no secret of the member. What it writes holds none. The storage
// role alone is taken by no device, and neither is such a certificate
// beside the secret; a storage node with the key is taken as before.
func TestAnIdentityWithoutTheKeyIsTakenAsItsMakersMakeIt(t *testing.T) {
	seed := testPhrase(9)
	st, dev := keylessState(t, seed, identity.RoleStorage, identity.RoleKeyless)
	dir := t.TempDir()
	handed := *st
	handed.DeviceSeed = nil
	if err := acceptState(dir, "testnet", dev, &handed); err != nil {
		t.Fatalf("the identity of a storage node without the key: %v", err)
	}
	raw, err := os.ReadFile(identityPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if holdsSecret(raw, seed) {
		t.Fatal("the identity file of a storage node without the key holds the member's secret")
	}
	got, err := loadState(identityPath(dir), "testnet")
	if err != nil {
		t.Fatal(err)
	}
	if got.MemberSecret != (identity.MemberSecret{}) || !keylessNode(got) || got.Member != seed.MemberKey() {
		t.Fatalf("the identity that was written: member %s, a node without the key %v", got.Member.Short(), keylessNode(got))
	}

	for name, c := range map[string]struct {
		roles  []string
		secret bool
		words  string
	}{
		"the storage role alone":          {[]string{identity.RoleStorage}, false, "does not say keyless"},
		"the storage role and the secret": {[]string{identity.RoleStorage}, true, "does not say keyless"},
		"the word beside the secret":      {[]string{identity.RoleStorage, identity.RoleKeyless}, true, "carries a secret of the member"},
	} {
		st, dev := keylessState(t, seed, c.roles...)
		if c.secret {
			st.MemberSecret = seed.Secret()
		}
		dir := t.TempDir()
		if err := acceptState(dir, "testnet", dev, st); err == nil || !strings.Contains(err.Error(), c.words) {
			t.Errorf("%s: the identity was taken: %v", name, err)
		}
		if _, err := os.Stat(identityPath(dir)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: an identity file was written: %v", name, err)
		}
	}

	with, dev := keylessState(t, seed, identity.RoleClient, identity.RoleStorage)
	with.MemberSecret = seed.Secret()
	dir = t.TempDir()
	if err := acceptState(dir, "testnet", dev, with); err != nil {
		t.Fatalf("the identity of a storage node with the key: %v", err)
	}
	if raw, err := os.ReadFile(identityPath(dir)); err != nil || !holdsSecret(raw, seed) {
		t.Fatalf("the identity file of a storage node with the key: %v", err)
	}
}

// An agent runs on the identity of a storage node that holds no key, and
// nothing else does: no hub and no command that speaks as a device of
// the member. An identity file that says such a node and holds the
// member's secret starts nothing at all. The identities there were
// before are told as they were.
func TestWhatRunsOnAnIdentityWithoutTheKey(t *testing.T) {
	seed := testPhrase(9)
	for name, roles := range map[string][]string{
		"with the word":    {identity.RoleStorage, identity.RoleKeyless},
		"the storage role": {identity.RoleStorage},
	} {
		st, _ := keylessState(t, seed, roles...)
		if !keylessNode(st) {
			t.Errorf("%s: not told as a storage node without the key", name)
		}
		if err := noKeyless(st); err == nil || !strings.Contains(err.Error(), "runs the agent") {
			t.Errorf("%s: a hub or a command would start: %v", name, err)
		}
		if err := keylessHolds(st); err != nil {
			t.Errorf("%s: an agent would not start: %v", name, err)
		}
		// With the secret beside it: nothing starts, an agent included,
		// and it is said before anything of the network is read.
		with := *st
		with.MemberSecret = seed.Secret()
		if err := keylessHolds(&with); err == nil {
			t.Errorf("%s: an agent would start beside the member's secret", name)
		}
		dir := t.TempDir()
		if err := identity.Save(identityPath(dir), &with, nil); err != nil {
			t.Fatal(err)
		}
		if rc, err := loadRuntime(context.Background(), dir, "testnet", "", "", false, nil); err == nil || !strings.Contains(err.Error(), "holds a secret of the member") || rc != nil {
			t.Errorf("%s: an agent started on the identity beside the member's secret: %v", name, err)
		}
	}
	for _, roles := range [][]string{{identity.RoleClient}, {identity.RoleClient, identity.RoleStorage}, {identity.RoleHub}, {identity.RoleSeat}} {
		st, _ := keylessState(t, seed, roles...)
		st.MemberSecret = seed.Secret()
		if keylessNode(st) || noKeyless(st) != nil || keylessHolds(st) != nil {
			t.Errorf("the roles %v are taken for those of a storage node that holds no key", roles)
		}
	}
}

// waiting is a new device that shows its pairing code, over loopback.
func waiting(t *testing.T) (*pairing.Listener, string, *identity.DeviceKey) {
	t.Helper()
	key, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	l, err := pairing.Listen("testnet", key, "127.0.0.1:0", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	c, err := pairing.Parse(l.Code())
	if err != nil {
		t.Fatal(err)
	}
	c.Addrs = []string{fmt.Sprintf("127.0.0.1:%d", l.Port())}
	return l, c.String(), key
}

// A storage device is paired without the key unless the member asks for
// one that holds it: its certificate says storage and keyless, and the
// identity handed to it has no secret of the member in it, nor has what
// the new device writes. Asked for, it is the storage node there was
// before. A device that is no storage node holds the key always.
func TestAStorageNodeIsPairedWithoutTheKey(t *testing.T) {
	seed := testPhrase(4)
	phrase := strings.Join(seed.Phrase(), " ")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for name, c := range map[string]struct {
		storage, withKey bool
		roles            string
		keyless          bool
	}{
		"a storage node":              {true, false, "storage, keyless", true},
		"a storage node with the key": {true, true, "client, storage", false},
		"a computer":                  {false, false, "client", false},
		"a computer, the key asked":   {false, true, "client", false},
	} {
		dd := t.TempDir()
		rc := &runtimeConfig{dataDir: dd, state: &identity.State{Network: "testnet", Member: seed.MemberKey()}}
		l, code, key := waiting(t)
		got := make(chan *pairing.Offer, 1)
		go func() {
			o, _ := l.Wait(ctx)
			got <- o
		}()
		d, err := pairFromPage(ctx, rc, code, phrase, c.storage, c.withKey)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if strings.Join(d.Roles, ", ") != c.roles || d.Key != key.ID().String() {
			t.Fatalf("%s: paired with the roles %v", name, d.Roles)
		}
		o := <-got
		if o == nil {
			t.Fatalf("%s: the new device got no offer", name)
		}
		if holdsSecret(o.State, seed) == c.keyless {
			t.Fatalf("%s: the identity handed over holds the member's secret: %v", name, !c.keyless)
		}
		var st identity.State
		if err := identity.Unmarshal(o.State, &st); err != nil {
			t.Fatal(err)
		}
		if keylessNode(&st) != c.keyless || (st.MemberSecret == identity.MemberSecret{}) != c.keyless {
			t.Fatalf("%s: the identity handed over: roles %v", name, st.Certificate.Certificate.Roles)
		}
		// The new device takes it, and its file is as the offer was.
		nd := t.TempDir()
		if err := acceptState(nd, "testnet", key, &st); err != nil {
			t.Fatalf("%s: the new device did not take its identity: %v", name, err)
		}
		if raw, err := os.ReadFile(identityPath(nd)); err != nil || holdsSecret(raw, seed) == c.keyless {
			t.Fatalf("%s: the new device's identity file holds the member's secret: %v (%v)", name, !c.keyless, err)
		}
		// And it is on record where it was paired, with its roles.
		devices, err := loadDevices(dd)
		if err != nil || len(devices) != 1 || strings.Join(devices[0].Roles, ", ") != c.roles || devices[0].Certificate == "" {
			t.Fatalf("%s: the record of the paired device: %+v %v", name, devices, err)
		}
	}
}

// `identity certify --storage` writes the identity of a storage node
// without the key, which carries no secret, and says so; with --with-key
// it writes the one there was before and says that it is a secret.
// --with-key is of a storage node alone.
func TestIdentityCertifyWithoutTheKey(t *testing.T) {
	seed := testPhrase(5)
	phrase := strings.Join(seed.Phrase(), " ") + "\n"
	key, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("REDUNDANET_DATA_DIR", t.TempDir())
	certify := func(args ...string) (*identity.State, []byte) {
		t.Helper()
		answer(t, phrase)
		out, err := printed(t, func() error {
			return identityCertify(append([]string{"--network", "testnet", "--device", key.ID().String()}, args...))
		})
		if err != nil {
			t.Fatalf("certify %v: %v", args, err)
		}
		var st identity.State
		if err := identity.Unmarshal([]byte(out), &st); err != nil {
			t.Fatalf("certify %v wrote no identity: %v", args, err)
		}
		return &st, []byte(out)
	}
	st, raw := certify("--storage")
	if !keylessNode(st) || !st.Certificate.HasRole(identity.RoleKeyless) || holdsSecret(raw, seed) {
		t.Fatalf("certify --storage: roles %v, the secret in it %v", st.Certificate.Certificate.Roles, holdsSecret(raw, seed))
	}
	st, raw = certify("--storage", "--with-key")
	if keylessNode(st) || !st.Certificate.HasRole(identity.RoleClient) || !st.Certificate.HasRole(identity.RoleStorage) || !holdsSecret(raw, seed) {
		t.Fatalf("certify --storage --with-key: roles %v", st.Certificate.Certificate.Roles)
	}
	st, raw = certify()
	if keylessNode(st) || len(st.Certificate.Certificate.Roles) != 1 || !holdsSecret(raw, seed) {
		t.Fatalf("certify: roles %v", st.Certificate.Certificate.Roles)
	}
	answer(t, phrase)
	if err := identityCertify([]string{"--network", "testnet", "--device", key.ID().String(), "--with-key"}); err == nil || !strings.Contains(err.Error(), "--with-key goes with --storage") {
		t.Fatalf("--with-key without --storage: %v", err)
	}
	if err := devicePair([]string{"--network", "testnet", "--with-key"}); err == nil || !strings.Contains(err.Error(), "--with-key goes with --storage") {
		t.Fatalf("device pair --with-key without --storage: %v", err)
	}
}

// never is an input that fails the test when it is read: a command that
// refuses before it asks for the phrase reads nothing.
type never struct{ t *testing.T }

func (n never) Read([]byte) (int, error) {
	n.t.Error("the command read its input: it asked for the phrase or for a code")
	return 0, io.EOF
}

// The recovery phrase is not typed on a storage node that holds no key:
// the commands that take it say so there before they ask for anything.
// On a device with the key, and on one with no identity, they ask.
func TestThePhraseIsNotTypedOnANodeWithoutTheKey(t *testing.T) {
	seed := testPhrase(3)
	st, _ := keylessState(t, seed, identity.RoleStorage, identity.RoleKeyless)
	dir := t.TempDir()
	if err := identity.Save(identityPath(dir), st, nil); err != nil {
		t.Fatal(err)
	}
	other, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	const words = "the recovery phrase is not typed on it"
	old := stdin
	t.Cleanup(func() { stdin = old })
	for name, run := range map[string]func() error{
		"device pair": func() error { return devicePair([]string{"--network", "testnet", "--data-dir", dir, "--storage"}) },
		"device revoke": func() error {
			return deviceRevoke([]string{"--network", "testnet", "--data-dir", dir, "--device", other.ID().String()})
		},
		"identity certify": func() error {
			return identityCertify([]string{"--network", "testnet", "--data-dir", dir, "--device", other.ID().String()})
		},
		"identity check": func() error { return identityCheck([]string{"--network", "testnet", "--data-dir", dir}) },
	} {
		stdin = bufio.NewReader(never{t})
		if _, err := printed(t, run); err == nil || !strings.Contains(err.Error(), words) {
			t.Errorf("%s on a storage node without the key: %v", name, err)
		}
	}
	// Where there is the key, or no identity yet, it is no such node.
	with, _ := keylessState(t, seed, identity.RoleClient, identity.RoleStorage)
	with.MemberSecret = seed.Secret()
	has := t.TempDir()
	if err := identity.Save(identityPath(has), with, nil); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{has, t.TempDir()} {
		if err := noPhraseHere(d, "testnet"); err != nil {
			t.Errorf("the phrase is refused on a device that is no such node: %v", err)
		}
	}
}

// All of the agent of a storage node that holds no key, beyond its
// store, is the repair worker: keylessAgent builds nothing that reads or
// writes an object, and is given no secret.
func TestAKeylessAgentHasNoEngineAndNoJobs(t *testing.T) {
	b, err := os.ReadFile("run.go")
	if err != nil {
		t.Fatal(err)
	}
	src := strings.ReplaceAll(string(b), "\r\n", "\n")
	i := strings.Index(src, "\nfunc keylessAgent(")
	if i < 0 {
		t.Fatal("keylessAgent is not where this test reads it")
	}
	body := src[i+1:]
	if j := strings.Index(body, "\nfunc "); j >= 0 {
		body = body[:j]
	}
	if j := strings.Index(body, "\n// "); j >= 0 {
		body = body[:j]
	}
	if !strings.Contains(body, "repair.New(") {
		t.Fatal("keylessAgent no longer builds the repair worker")
	}
	for _, word := range []string{"engine.", "head.", "jobs.", "s3.", "seat.", "object.", "MemberSecret", "Secret:", "statement."} {
		if strings.Contains(body, word) {
			t.Errorf("keylessAgent has %q in it: a storage node that holds no key has no engine, no head, no job, no S3 interface and no book of seats", word)
		}
	}
}

// What an agent on a storage node without the key leaves out is left out
// where the agent starts, a line each, and nothing runs an agent in a
// test: so the lines are held here. One that goes fails this test, and
// so does a hub or the `object` command that no longer refuses such an
// identity, or an agent that no longer refuses one beside the secret.
func TestWhatAnAgentWithoutTheKeyLeavesOut(t *testing.T) {
	read := func(file string) string {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		return strings.ReplaceAll(string(b), "\r\n", "\n")
	}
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
		"it is told from its certificate":                "\tisKeyless := keylessNode(rc.state)\n",
		"it has no S3 interface to turn on at start":     "\t\tif *s3On || len(attachAtStart) > 0 || *s3Credentials != \"\" {\n\t\t\treturn errors.New(",
		"it is built by keylessAgent":                    "\tif !*probation && isKeyless && st != nil {\n",
		"it has no engine, no head, no jobs and no book": "\tif !*probation && !isSeat && !isKeyless {\n\t\tseats = seat.Open(",
		"it runs no jobs":                                "\tif runner != nil {\n\t\tgo runner.Run(ctx)\n\t}\n",
		"it asks the member's devices nothing":           "\t\tviewRemote = func(context.Context, string) (*api.RemoteView, error) { return nil, errKeyless }\n",
		"it starts nothing on the member's devices":      "\t\tactRemote = func(context.Context, string, string) error { return errKeyless }\n",
		"it revokes nothing":                             "\t\t\treturn api.RevokeReport{}, errKeyless\n",
		"it pairs nothing":                               "\t\tpair = func(context.Context, string, string, bool, bool) (api.Device, error) { return api.Device{}, errKeyless }\n",
		"its caps are its own, read with no jobs":        "\t\tlimits, setLimits = caps.get, caps.set\n",
		"what it starts for its member is the update's":  "\t\treturn remoteAct(action, runner, getU(), rc.log)\n",
	} {
		if strings.Count(agent, line) != 1 {
			t.Errorf("an agent on a storage node without the key: %s. The line that does it is no longer in runAgent, or is there twice", what)
		}
	}
	for name, src := range map[string]string{"runHub": body(run, "runHub"), "runObject": body(read("object.go"), "runObject")} {
		if !strings.Contains(src, "\tif err := noKeyless(rc.state); err != nil {\n\t\treturn err\n\t}\n") {
			t.Errorf("%s no longer refuses the identity of a storage node without the key", name)
		}
	}
	if !strings.Contains(body(run, "loadRuntime"), "\tif err := keylessHolds(st); err != nil {\n\t\treturn nil, err\n\t}\n") {
		t.Error("an agent no longer refuses the identity of a storage node without the key that holds the member's secret")
	}
}

// Of what a member starts on a device of theirs from another, a storage
// node that holds no key checks for an update and starts nothing else.
func TestWhatANodeWithoutTheKeyStartsForItsMember(t *testing.T) {
	for _, action := range []string{api.RemoteBackup, api.RemoteVerify} {
		if err := remoteAct(action, nil, nil, nil); err == nil || !strings.Contains(err.Error(), "runs no backups") {
			t.Errorf("%s on a device that runs no jobs: %v", action, err)
		}
	}
	if err := remoteAct(api.RemoteUpdateCheck, nil, nil, nil); err == nil || !strings.Contains(err.Error(), "updates are off") {
		t.Errorf("an update check where updates are off: %v", err)
	}
	if err := remoteAct("format-the-disk", nil, nil, nil); err == nil {
		t.Error("an action nobody knows was taken")
	}
}

// The bandwidth caps of a storage node without the key are the two
// lines of the file every device keeps them in: read at start, set and
// read back without a job, and in force at once.
func TestTheCapsOfANodeWithoutTheKey(t *testing.T) {
	dir := t.TempDir()
	var up, down, applied int
	caps := &nodeLimits{dir: dir, apply: func(u, d int) { up, down, applied = u, d, applied+1 }}
	if err := caps.load(); err != nil || applied != 1 || up != 0 || down != 0 {
		t.Fatalf("with no file: %v, %d and %d", err, up, down)
	}
	if err := caps.set(api.Limits{UploadKBps: -1}); err == nil || applied != 1 {
		t.Fatalf("a cap below zero: %v", err)
	}
	if err := caps.set(api.Limits{UploadKBps: 2000, DownloadKBps: 300}); err != nil || up != 2000 || down != 300 {
		t.Fatalf("setting the caps: %v, %d and %d", err, up, down)
	}
	if l, err := caps.get(); err != nil || l.UploadKBps != 2000 || l.DownloadKBps != 300 {
		t.Fatalf("reading them back: %+v %v", l, err)
	}
	// They are where a device with jobs has them, so a start reads them.
	f, err := jobs.Load(dir)
	if err != nil || f.UploadKBps != 2000 || f.DownloadKBps != 300 {
		t.Fatalf("the file: %v", err)
	}
	up, down = 0, 0
	again := &nodeLimits{dir: dir, apply: func(u, d int) { up, down = u, d }}
	if err := again.load(); err != nil || up != 2000 || down != 300 {
		t.Fatalf("at the next start: %v, %d and %d", err, up, down)
	}
	// A file that does not read sets nothing, and says so.
	bad := t.TempDir()
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if err := os.WriteFile(filepath.Join(bad, e.Name()), []byte("upload_kbps: [1, 2\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := (&nodeLimits{dir: bad, apply: func(int, int) { t.Error("caps were applied from a file that does not read") }}).load(); err == nil {
		t.Fatal("a file that does not read was read")
	}
}

// A device that has just become a storage node without the key says so
// when the earlier agent kept beside it is from before such a node: that
// agent would not start on this identity. It is a note: the identity is
// written all the same.
func TestTheNoteBesideAnEarlierAgent(t *testing.T) {
	d := t.TempDir()
	if note := earlierAgentNote(d, func(context.Context, string) (string, error) {
		t.Error("an earlier agent that is not there was asked")
		return "", nil
	}); note != "" {
		t.Fatalf("with no earlier agent: %q", note)
	}
	if err := os.MkdirAll(filepath.Join(d, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(d, "bin", "redundanet.old")
	if err := os.WriteFile(old, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	says := func(v string, err error) string {
		return earlierAgentNote(d, func(_ context.Context, exe string) (string, error) {
			if exe != old {
				return "", errors.New("not this one")
			}
			return v, err
		})
	}
	for _, v := range []string{"3.0.90", "3.0.91", "3.0.92-alpha.1"} {
		if note := says(v, nil); !strings.Contains(note, old) || !strings.Contains(note, v) || !strings.Contains(note, "cannot be put back") {
			t.Errorf("beside %s: %q", v, note)
		}
	}
	for _, v := range []string{keylessRuns, "3.0.93", "3.1.0", "dev"} {
		if note := says(v, nil); note != "" {
			t.Errorf("beside %s, which runs such a node: %q", v, note)
		}
	}
	if note := says("", errors.New("it does not run")); !strings.Contains(note, "did not say its version") || !strings.Contains(note, old) {
		t.Errorf("beside one that does not say its version: %q", note)
	}
}

// A new device that runs a version from before a storage node without the
// key gives no answer to the pairing that makes one. The command then
// says what to do, and nothing is on record, since no device was
// certified. Only that pairing asks in that way: a computer and a storage
// node with the key are paired by the exchange there was.
func TestADeviceFromBeforeIsNotPairedWithoutTheKey(t *testing.T) {
	seed := testPhrase(5)
	ctx := context.Background()
	type certify = func(identity.Key, string) (*pairing.Offer, error)
	with, without := pairExchange, pairExchangeWithoutKey
	t.Cleanup(func() { pairExchange, pairExchangeWithoutKey = with, without })
	asked := map[string]int{}
	pairExchange = func(context.Context, string, string, certify) (identity.Key, string, error) {
		asked["as before"]++
		return identity.Key{}, "", errors.New("the stand-in pairs nothing")
	}
	pairExchangeWithoutKey = func(context.Context, string, string, func(pairing.Hello) (*pairing.Offer, error)) (identity.Key, string, error) {
		asked["without the key"]++
		return identity.Key{}, "", fmt.Errorf("%w: the device did not answer the code", pairing.ErrKeylessUnanswered)
	}
	dd := t.TempDir()
	_, _, err := pairDevice(ctx, dd, "testnet", "a code", seed, true, false, 7, true)
	if !errors.Is(err, pairing.ErrKeylessUnanswered) {
		t.Fatalf("a storage node from before, paired without the key: %v", err)
	}
	for _, want := range []string{"a version before " + keylessRuns, "update it and pair again", "--storage --with-key"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the command does not say %q: %v", want, err)
		}
	}
	if asked["without the key"] != 1 || asked["as before"] != 0 {
		t.Fatalf("a storage node without the key was asked for %v", asked)
	}
	if devices, err := loadDevices(dd); err != nil || len(devices) != 0 {
		t.Fatalf("a device that gave no answer is on record: %+v %v", devices, err)
	}
	for _, c := range []struct{ storage, withKey bool }{{true, true}, {false, false}} {
		_, _, err := pairDevice(ctx, dd, "testnet", "a code", seed, c.storage, c.withKey, 7, true)
		if err == nil || errors.Is(err, pairing.ErrKeylessUnanswered) || strings.Contains(err.Error(), "--with-key") {
			t.Errorf("a device that holds the key (storage %v) is paired as before, and the command says: %v", c.storage, err)
		}
	}
	if asked["without the key"] != 1 || asked["as before"] != 2 {
		t.Fatalf("the devices that hold the key were asked for %v", asked)
	}
}

// What the agent shows of itself says that the device holds no key, to
// the page, to `status` and to the member's computer that asks: for a
// storage node without the key, and for no other device.
func TestTheStatusSaysTheDeviceHoldsNoKey(t *testing.T) {
	seed := testPhrase(6)
	for name, c := range map[string]struct {
		roles   []string
		keyless bool
	}{
		"a storage node without the key": {[]string{identity.RoleStorage, identity.RoleKeyless}, true},
		"a storage node with the key":    {[]string{identity.RoleClient, identity.RoleStorage}, false},
		"a computer":                     {[]string{identity.RoleClient}, false},
	} {
		st, dev := keylessState(t, seed, c.roles...)
		rc := &runtimeConfig{dataDir: t.TempDir(), state: st, device: dev.ID(), started: time.Now(),
			current: func() *manifest.Manifest { return nil }}
		if s := rc.snapshot(nil, nil, nil); s.Keyless != c.keyless {
			t.Errorf("%s: the status says keyless %v", name, s.Keyless)
		}
	}
}

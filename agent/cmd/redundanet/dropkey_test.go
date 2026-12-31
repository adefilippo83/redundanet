package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/api"
	"github.com/adefilippo83/redundanet/agent/internal/backup"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/jobs"
	"github.com/adefilippo83/redundanet/agent/internal/pairing"
)

// nodeOf is the identity of a device of a member, as a file in a new data
// directory: a storage node that holds the key when the roles say so.
func nodeOf(t *testing.T, seed identity.Seed, serial uint64, roles ...string) (string, *identity.State, *identity.DeviceKey) {
	t.Helper()
	dev, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	sc, err := identity.Issue(seed, identity.Certificate{Network: "testnet", Device: dev.ID(), Roles: roles, IssuedAt: time.Now(), Serial: serial})
	if err != nil {
		t.Fatal(err)
	}
	st := &identity.State{Network: "testnet", Member: seed.MemberKey(), DeviceSeed: dev.Seed(), Certificate: *sc}
	if sc.HasRole(identity.RoleClient) {
		st.MemberSecret = seed.Secret()
	}
	d := t.TempDir()
	if err := identity.Save(identityPath(d), st, nil); err != nil {
		t.Fatal(err)
	}
	return d, st, dev
}

// offeredTo is the identity a member's device makes for a device, as the
// exchange carries it, changed by the test.
func offeredTo(t *testing.T, seed identity.Seed, device identity.Key, serial uint64, change func(*identity.State), roles ...string) *identity.State {
	t.Helper()
	sc, err := identity.Issue(seed, identity.Certificate{Network: "testnet", Device: device, Roles: roles, IssuedAt: time.Now(), Serial: serial})
	if err != nil {
		t.Fatal(err)
	}
	st := &identity.State{Network: "testnet", Member: sc.Certificate.Member, Certificate: *sc}
	if change != nil {
		change(st)
	}
	return st
}

// The one place an identity is written over another takes one identity
// and no other: a certificate with storage and keyless for the device's
// own key, by the device's own member, on its network, with another
// serial, and with no secret of the member. What comes out is the old
// identity with that certificate and without the secret.
func TestAnIdentityIsWrittenAgainForOneChange(t *testing.T) {
	seed, other := testPhrase(11), testPhrase(12)
	_, has, dev := nodeOf(t, seed, 5, identity.RoleClient, identity.RoleStorage)
	storageKeyless := []string{identity.RoleStorage, identity.RoleKeyless}
	good := offeredTo(t, seed, dev.ID(), 9, nil, storageKeyless...)
	next, err := withoutKey(has, "testnet", good)
	if err != nil {
		t.Fatalf("the one change: %v", err)
	}
	if next.MemberSecret != (identity.MemberSecret{}) || !bytes.Equal(next.DeviceSeed, has.DeviceSeed) || next.Member != has.Member || next.Network != has.Network {
		t.Fatalf("the identity that comes out is not the old one without the secret")
	}
	if !keylessNode(next) || next.Certificate.Certificate.Serial != 9 || next.Certificate.Certificate.Device != dev.ID() {
		t.Fatalf("the identity that comes out has the certificate %+v", next.Certificate.Certificate)
	}
	if has.MemberSecret == (identity.MemberSecret{}) {
		t.Fatal("the identity the node had was changed")
	}
	stranger, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		offered *identity.State
		says    string
	}{
		"another device's":        {offeredTo(t, seed, stranger.ID(), 9, nil, storageKeyless...), "is for device"},
		"another member's":        {offeredTo(t, other, dev.ID(), 9, nil, storageKeyless...), "another member"},
		"the member only said":    {offeredTo(t, seed, dev.ID(), 9, func(s *identity.State) { s.Member = other.MemberKey() }, storageKeyless...), "another member"},
		"with the key":            {offeredTo(t, seed, dev.ID(), 9, nil, identity.RoleClient, identity.RoleStorage), "storage and keyless, and no other"},
		"storage alone":           {offeredTo(t, seed, dev.ID(), 9, nil, identity.RoleStorage), "storage and keyless, and no other"},
		"a computer's":            {offeredTo(t, seed, dev.ID(), 9, nil, identity.RoleClient), "storage and keyless, and no other"},
		"with a secret":           {offeredTo(t, seed, dev.ID(), 9, func(s *identity.State) { s.MemberSecret = seed.Secret() }, storageKeyless...), "carries a secret"},
		"the serial it has":       {offeredTo(t, seed, dev.ID(), 5, nil, storageKeyless...), "serial"},
		"no serial":               {offeredTo(t, seed, dev.ID(), 0, nil, storageKeyless...), "serial"},
		"another network, said":   {offeredTo(t, seed, dev.ID(), 9, func(s *identity.State) { s.Network = "elsewhere" }, storageKeyless...), "network"},
		"a signature that is not": {offeredTo(t, seed, dev.ID(), 9, func(s *identity.State) { s.Certificate.Certificate.Serial = 10 }, storageKeyless...), ""},
	} {
		next, err := withoutKey(has, "testnet", c.offered)
		if err == nil || next != nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v, %v", name, next, err)
		}
	}
	if _, err := withoutKey(has, "elsewhere", good); err == nil {
		t.Error("an identity for another network than the one asked for is written again")
	}
	// And only a storage node that holds the key is one that asks.
	for name, roles := range map[string][]string{
		"a computer":              {identity.RoleClient},
		"a node without the key":  {identity.RoleStorage, identity.RoleKeyless},
		"a node of storage alone": {identity.RoleStorage},
		"a seat":                  {identity.RoleSeat},
		"a hub":                   {identity.RoleClient, identity.RoleStorage, identity.RoleHub},
	} {
		_, has, dev := nodeOf(t, seed, 5, roles...)
		if next, err := withoutKey(has, "testnet", offeredTo(t, seed, dev.ID(), 9, nil, storageKeyless...)); err == nil || next != nil {
			t.Errorf("%s is written an identity again: %v", name, err)
		}
		if err := holdsKeyAsNode(has); err == nil {
			t.Errorf("%s is taken for a storage node that holds the key", name)
		}
	}
	_, zero, _ := nodeOf(t, seed, 0, identity.RoleClient, identity.RoleStorage)
	if err := holdsKeyAsNode(zero); err == nil || !strings.Contains(err.Error(), "serial 0") {
		t.Errorf("a node whose certificate no revocation names alone: %v", err)
	}
}

// asking is a storage node that holds the key and shows a code to go on
// without it, over loopback, as the command does.
func asking(t *testing.T, d string, has *identity.State, dev *identity.DeviceKey) (code string, done chan error, next **identity.State) {
	t.Helper()
	l, err := pairing.Listen("testnet", dev, "127.0.0.1:0", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	next = new(*identity.State)
	l.Again(&has.Certificate, takeWithoutKey(d, "testnet", has, next))
	c, err := pairing.Parse(l.Code())
	if err != nil {
		t.Fatal(err)
	}
	c.Addrs = []string{fmt.Sprintf("127.0.0.1:%d", l.Port())}
	done = make(chan error, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	go func() {
		_, err := l.Wait(ctx)
		done <- err
	}()
	return c.String(), done, next
}

// A storage node that holds the key goes on without it: the computer
// gives it a certificate with storage and keyless for the key it has,
// the node writes its identity again with no secret in it, and the
// revocation that comes back names the certificate the node had and that
// one alone.
func TestAStorageNodeGoesOnWithoutTheKey(t *testing.T) {
	seed := testPhrase(13)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	d, has, dev := nodeOf(t, seed, 5, identity.RoleClient, identity.RoleStorage)
	code, done, next := asking(t, d, has, dev)
	computer := t.TempDir()
	pd, rv, err := pairDevice(ctx, computer, "testnet", code, seed, true, false, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("the node's side: %v", err)
	}
	if pd.Device != dev.ID().String() || strings.Join(pd.Roles, ", ") != "storage, keyless" {
		t.Fatalf("the computer says it made %+v", pd)
	}
	onDisk, err := identity.Load(identityPath(d), "testnet", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !keylessNode(onDisk) || onDisk.MemberSecret != (identity.MemberSecret{}) || keylessHolds(onDisk) != nil {
		t.Fatalf("the node's identity file is not that of a node without the key")
	}
	if !bytes.Equal(onDisk.DeviceSeed, has.DeviceSeed) || onDisk.Member != has.Member || *next == nil {
		t.Fatal("the node's identity file is not the old one with another certificate")
	}
	raw, err := os.ReadFile(identityPath(d))
	if err != nil {
		t.Fatal(err)
	}
	if holdsSecret(raw, seed) {
		t.Fatal("the member's secret is in the node's identity file")
	}
	if _, err := os.Stat(filepath.Join(d, keyDroppedFile)); err != nil {
		t.Fatalf("no note for the agent's start: %v", err)
	}
	// The revocation: the certificate the node had, by its serial.
	if rv == nil || rv.Verify() != nil {
		t.Fatalf("the revocation: %+v", rv)
	}
	if rv.Revocation.Serial != 5 || rv.Revocation.Device != dev.ID() || rv.Revocation.Member != seed.MemberKey() || rv.Revocation.Network != "testnet" {
		t.Fatalf("the revocation names %+v", rv.Revocation)
	}
	if !rv.Covers(&has.Certificate) || rv.Covers(&onDisk.Certificate) {
		t.Fatalf("the revocation ends the old certificate: %v, and the new one: %v", rv.Covers(&has.Certificate), rv.Covers(&onDisk.Certificate))
	}
	// The computer has the node on record with the certificate it has now.
	devices, err := loadDevices(computer)
	if err != nil || len(devices) != 1 || devices[0].Device != dev.ID().String() {
		t.Fatalf("on record: %+v %v", devices, err)
	}
	if sc, err := decodeCertificate(devices[0].Certificate); err != nil || sc.Certificate.Serial != onDisk.Certificate.Certificate.Serial {
		t.Fatalf("the certificate on record is not the one the node has: %v", err)
	}
}

// The serial the computer picks is never the one the node has, whatever
// its clock says: the revocation would end both.
func TestTheNewCertificateHasAnotherSerial(t *testing.T) {
	seed := testPhrase(14)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	d, has, dev := nodeOf(t, seed, 7, identity.RoleClient, identity.RoleStorage)
	code, done, _ := asking(t, d, has, dev)
	_, rv, err := pairDevice(ctx, t.TempDir(), "testnet", code, seed, true, false, 7, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	onDisk, err := identity.Load(identityPath(d), "testnet", nil)
	if err != nil {
		t.Fatal(err)
	}
	if onDisk.Certificate.Certificate.Serial == 7 || rv.Covers(&onDisk.Certificate) {
		t.Fatalf("the new certificate has serial %d, and the revocation of 7 ends it: %v", onDisk.Certificate.Certificate.Serial, rv.Covers(&onDisk.Certificate))
	}
}

// Every pairing that is not that of a storage node without the key
// leaves such a node as it was: one with the key, a computer's, and the
// page's, which does not answer it. So does a phrase of another member.
func TestANodeThatAsksIsLeftAsItWasByEveryOtherPairing(t *testing.T) {
	seed, other := testPhrase(15), testPhrase(16)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	for name, c := range map[string]struct {
		seed             identity.Seed
		storage, withKey bool
		again            bool
		says             string
	}{
		"a storage node with the key": {seed, true, true, true, "without --with-key"},
		"a computer":                  {seed, false, false, true, "without --with-key"},
		"the page":                    {seed, true, false, false, "from a terminal"},
		"another member's phrase":     {other, true, false, true, "another member's"},
	} {
		d, has, dev := nodeOf(t, seed, 5, identity.RoleClient, identity.RoleStorage)
		before, err := os.ReadFile(identityPath(d))
		if err != nil {
			t.Fatal(err)
		}
		code, done, next := asking(t, d, has, dev)
		computer := t.TempDir()
		_, rv, err := pairDevice(ctx, computer, "testnet", code, c.seed, c.storage, c.withKey, 0, c.again)
		if err == nil || rv != nil || !strings.Contains(err.Error(), c.says) {
			t.Fatalf("%s: %v, a revocation: %v", name, err, rv != nil)
		}
		after, err := os.ReadFile(identityPath(d))
		if err != nil || !bytes.Equal(before, after) || *next != nil {
			t.Fatalf("%s: the node's identity file changed", name)
		}
		if _, err := os.Stat(filepath.Join(d, keyDroppedFile)); err == nil {
			t.Fatalf("%s: a note was written", name)
		}
		if devices, _ := loadDevices(computer); len(devices) != 0 {
			t.Fatalf("%s: the node is on record: %+v", name, devices)
		}
		select {
		case err := <-done:
			t.Fatalf("%s: the node stopped waiting: %v", name, err)
		default:
		}
	}
}

// A device that asks and is no storage node of the member with the key
// is given nothing, whatever it says of itself.
func TestOnlyANodeWithTheKeyIsAnsweredAgain(t *testing.T) {
	seed, other := testPhrase(17), testPhrase(18)
	hello := func(st *identity.State) pairing.Hello {
		return pairing.Hello{Device: st.Certificate.Certificate.Device, Name: "node", Again: &st.Certificate}
	}
	_, good, _ := nodeOf(t, seed, 5, identity.RoleClient, identity.RoleStorage)
	if err := againFits(seed, "testnet", hello(good)); err != nil {
		t.Fatalf("a storage node of the member that holds the key: %v", err)
	}
	if err := againFits(seed, "elsewhere", hello(good)); err == nil {
		t.Error("a node of another network is answered")
	}
	if err := againFits(other, "testnet", hello(good)); err == nil || !strings.Contains(err.Error(), "another member's") {
		t.Errorf("a node of another member: %v", err)
	}
	stranger, _ := identity.NewDeviceKey()
	h := hello(good)
	h.Device = stranger.ID()
	if err := againFits(seed, "testnet", h); err == nil {
		t.Error("a certificate of another device is answered")
	}
	h = hello(good)
	spoiled := *h.Again
	spoiled.Certificate.Serial++
	h.Again = &spoiled
	if err := againFits(seed, "testnet", h); err == nil {
		t.Error("a certificate whose signature does not hold is answered")
	}
	for name, c := range map[string]struct {
		serial uint64
		roles  []string
	}{
		"a computer":              {5, []string{identity.RoleClient}},
		"a node without the key":  {5, []string{identity.RoleStorage, identity.RoleKeyless}},
		"a node of storage alone": {5, []string{identity.RoleStorage}},
		"a seat":                  {5, []string{identity.RoleSeat}},
		"a hub":                   {5, []string{identity.RoleClient, identity.RoleStorage, identity.RoleHub}},
		"a node of serial 0":      {0, []string{identity.RoleClient, identity.RoleStorage}},
	} {
		_, st, _ := nodeOf(t, seed, c.serial, c.roles...)
		if err := againFits(seed, "testnet", hello(st)); err == nil {
			t.Errorf("%s is answered", name)
		}
	}
}

// The node confirms only what it put in force. An identity it does not
// take is not confirmed, so the computer revokes nothing, and the node
// stops waiting with the reason.
func TestAnOfferTheNodeDoesNotTakeIsNotConfirmed(t *testing.T) {
	seed := testPhrase(19)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	d, has, dev := nodeOf(t, seed, 5, identity.RoleClient, identity.RoleStorage)
	before, err := os.ReadFile(identityPath(d))
	if err != nil {
		t.Fatal(err)
	}
	code, done, _ := asking(t, d, has, dev)
	// A computer that hands the node an identity with the key in it.
	_, _, err = pairing.PairNode(ctx, code, "testnet", func(h pairing.Hello) (*pairing.Offer, error) {
		st, err := certifiedState(seed, "testnet", h.Device, []string{identity.RoleClient, identity.RoleStorage}, 9)
		if err != nil {
			return nil, err
		}
		b, err := identity.Marshal(st)
		return &pairing.Offer{State: b}, err
	})
	if !errors.Is(err, pairing.ErrUnconfirmed) {
		t.Fatalf("the computer's side: %v", err)
	}
	var refused *pairing.NotTaken
	if err := <-done; !errors.As(err, &refused) || !strings.Contains(err.Error(), "storage and keyless") {
		t.Fatalf("the node's side: %v", err)
	}
	after, err := os.ReadFile(identityPath(d))
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("the node's identity file changed")
	}
}

// What the agent does at its start with the note: on an identity without
// the key, everything a device with the key kept goes and what a storage
// node needs stays, with the caps on its traffic; on an identity with
// the key the note goes and nothing else; without a note nothing is
// touched.
func TestTheAgentFinishesAtItsStart(t *testing.T) {
	seed := testPhrase(20)
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	goes := []string{"local.sqlite", "local.sqlite-shm", "local.sqlite-wal", "runs.json", "cleanup.json", "conversion.json", "s3.json", "s3-shared.json", "s3-unsharing.json", "seats.json", "a-file-of-a-later-version"}
	goesDirs := []string{"spool", "s3-listings"}
	stays := []string{"manifest.yaml", "manifest.sig", "operators.yaml", "anchor.yaml", "revocations.cbor", "seats-ended.cbor", "network.yaml", "api.addr", "api.token", "statements.json", "devices.yaml", "storage-server", "storage-id", "service.log"}
	staysDirs := []string{"redundanet3", "bin", "versions", "updates", "store"}
	fill := func(d string) {
		for _, n := range append(append([]string{}, goes...), stays...) {
			if err := os.WriteFile(filepath.Join(d, n), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		for _, n := range append(append([]string{}, goesDirs...), staysDirs...) {
			if err := os.MkdirAll(filepath.Join(d, n, "in"), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		f, err := jobs.Load(d)
		if err != nil {
			t.Fatal(err)
		}
		f.UploadKBps, f.DownloadKBps = 900, 400
		f.Sets = []backup.Set{{Name: "docs", Folders: []string{d}}}
		if err := f.Save(d); err != nil {
			t.Fatal(err)
		}
	}
	names := func(d string) []string {
		entries, err := os.ReadDir(d)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, e := range entries {
			out = append(out, e.Name())
		}
		sort.Strings(out)
		return out
	}
	note := func(d string) {
		if err := os.WriteFile(filepath.Join(d, keyDroppedFile), []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Without the key, with the note.
	d, st, _ := nodeOf(t, seed, 9, identity.RoleStorage, identity.RoleKeyless)
	fill(d)
	note(d)
	if err := finishWithoutKey(d, st, quiet, "store"); err != nil {
		t.Fatal(err)
	}
	want := append(append([]string{"identity", "backup.yaml"}, stays...), staysDirs...)
	sort.Strings(want)
	if got := names(d); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("after the start the directory holds\n%v\nand not\n%v", got, want)
	}
	f, err := jobs.Load(d)
	if err != nil || f.UploadKBps != 900 || f.DownloadKBps != 400 || len(f.Sets) != 0 {
		t.Fatalf("the backup settings after: %+v %v", f, err)
	}
	if _, err := os.Stat(filepath.Join(d, "store", "in")); err != nil {
		t.Fatalf("the store in the data directory: %v", err)
	}
	// A second start finds no note and touches nothing.
	if err := os.WriteFile(filepath.Join(d, "local.sqlite"), []byte("the node's own, after"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := finishWithoutKey(d, st, quiet, "store"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(d, "local.sqlite")); err != nil {
		t.Fatal("a start without the note removed a file")
	}

	// With the key, with a note the change left behind.
	d, st, _ = nodeOf(t, seed, 5, identity.RoleClient, identity.RoleStorage)
	fill(d)
	before := names(d)
	note(d)
	if err := finishWithoutKey(d, st, quiet); err != nil {
		t.Fatal(err)
	}
	if got := names(d); strings.Join(got, " ") != strings.Join(before, " ") {
		t.Fatalf("on an identity with the key the start changed the directory:\n%v\n%v", got, before)
	}
	if f, err := jobs.Load(d); err != nil || len(f.Sets) != 1 {
		t.Fatalf("the backup settings of a device with the key: %+v %v", f, err)
	}
}

// keeping stands in for the agent's answers about what a node keeps.
type keeping struct {
	devices           []restoreOf
	answered, servers int
	err               error
	seats             *api.SeatsList
	seatsErr          error
}

func (k keeping) RestoreListing(context.Context) ([]restoreOf, int, int, error) {
	return k.devices, k.answered, k.servers, k.err
}
func (k keeping) Seats(context.Context) (*api.SeatsList, error) { return k.seats, k.seatsErr }

// The change is not begun while the node keeps a bucket or has a seat
// that is not ended, nor when that cannot be said: too few servers
// answered, the node's index did not read, the book did not read.
func TestTheChangeIsRefusedWhileTheNodeKeepsABucketOrHasSeats(t *testing.T) {
	ctx := context.Background()
	me, _ := identity.NewDeviceKey()
	laptop, _ := identity.NewDeviceKey()
	none := &api.SeatsList{}
	ended := &api.SeatsList{Seats: []api.SeatStatus{{Device: "a", Ended: time.Now()}}}
	live := &api.SeatsList{Seats: []api.SeatStatus{{Device: "a", Ended: time.Now()}, {Device: "b"}}}
	for name, c := range map[string]struct {
		k    keeping
		says string
	}{
		"nothing of the key in use":      {keeping{devices: []restoreOf{{Device: me.ID(), Sets: []string{"docs", "photos"}}}, answered: 3, servers: 4, seats: none}, ""},
		"no root of its own":             {keeping{devices: []restoreOf{{Device: laptop.ID(), Sets: []string{"s3:theirs"}}}, answered: 3, servers: 4, seats: none}, ""},
		"only seats that are ended":      {keeping{answered: 3, servers: 4, seats: ended}, ""},
		"only the states of a bucket":    {keeping{devices: []restoreOf{{Device: me.ID(), Sets: []string{"s3:.before.gone"}}}, answered: 3, servers: 4, seats: none}, ""},
		"a bucket":                       {keeping{devices: []restoreOf{{Device: me.ID(), Sets: []string{"docs", "s3:velero", "s3:velero", "s3:restic"}}}, answered: 3, servers: 4, seats: none}, "keeps 2 bucket(s): restic, velero"},
		"a seat that is not ended":       {keeping{answered: 3, servers: 4, seats: live}, "1 seat(s) that are not ended"},
		"too few servers":                {keeping{answered: 2, servers: 4, seats: none}, "too few"},
		"no server":                      {keeping{seats: none}, "too few"},
		"the listing did not come":       {keeping{err: errors.New("not now"), seats: none}, "could not be read"},
		"its index did not read":         {keeping{devices: []restoreOf{{Device: me.ID(), Err: "it does not open"}}, answered: 4, servers: 4, seats: none}, "is not known"},
		"the book did not read":          {keeping{answered: 4, servers: 4, seats: &api.SeatsList{Error: "version 9"}}, "is not known"},
		"the book could not be asked of": {keeping{answered: 4, servers: 4, seatsErr: errors.New("no")}, "could not be asked"},
	} {
		err := keyInUseOf(ctx, c.k, me.ID())
		if (c.says == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), c.says)) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// An identity is written in four places, and one of them writes over
// another: the node that gives up its member's key, in the function that
// holds the offer to the one change. A fifth place fails here, and
// whoever adds it says why a device's identity is written there.
func TestTheIdentityIsWrittenWhereTheListSays(t *testing.T) {
	want := map[string]int{
		// A seat taken on a device that has no identity.
		"take.go": 1,
		// The first device of a member, and a device that takes the
		// identity another device of its member made for it.
		"identity.go": 2,
		// A storage node that goes on without its member's key.
		"dropkey.go": 1,
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		b, err := os.ReadFile(e.Name())
		if err != nil {
			t.Fatal(err)
		}
		if n := strings.Count(string(b), "identity.Save("); n > 0 {
			got[e.Name()] = n
		}
	}
	for name, n := range got {
		if want[name] != n {
			t.Errorf("%s writes an identity in %d places, and the list says %d", name, n, want[name])
		}
	}
	for name, n := range want {
		if got[name] != n {
			t.Errorf("%s writes an identity in %d places, and the list says %d", name, got[name], n)
		}
	}
	// The one that writes over another is held to the one change first.
	b, err := os.ReadFile("dropkey.go")
	if err != nil {
		t.Fatal(err)
	}
	src := strings.ReplaceAll(string(b), "\r\n", "\n")
	i := strings.Index(src, "func takeWithoutKey(")
	if i < 0 {
		t.Fatal("takeWithoutKey is gone, and this test no longer reads what it thinks")
	}
	body := src[i:]
	if j := strings.Index(body, "\n}\n"); j >= 0 {
		body = body[:j]
	}
	held, saved := strings.Index(body, "withoutKey(has, network, &offered)"), strings.Index(body, "identity.Save(")
	if held < 0 || saved < 0 || saved < held {
		t.Errorf("takeWithoutKey writes the identity before it holds the offer to the one change (held at %d, written at %d)", held, saved)
	}
}

// The page's pairing does not answer a node that asks to go on without
// the key, with either box: the change is a member's at a terminal, who
// is shown the certificate that is revoked. The node is left as it was,
// and nothing is put on record.
func TestThePageDoesNotAnswerANodeThatAsksAgain(t *testing.T) {
	seed := testPhrase(21)
	phrase := strings.Join(seed.Phrase(), " ")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	for _, withKey := range []bool{false, true} {
		d, has, dev := nodeOf(t, seed, 5, identity.RoleClient, identity.RoleStorage)
		before, err := os.ReadFile(identityPath(d))
		if err != nil {
			t.Fatal(err)
		}
		code, _, next := asking(t, d, has, dev)
		computer := t.TempDir()
		rc := &runtimeConfig{dataDir: computer, state: &identity.State{Network: "testnet", Member: seed.MemberKey()}}
		if _, err := pairFromPage(ctx, rc, code, phrase, true, withKey); err == nil {
			t.Fatalf("the page answered a node that asks again (the key asked for: %v)", withKey)
		}
		after, err := os.ReadFile(identityPath(d))
		if err != nil || !bytes.Equal(before, after) || *next != nil {
			t.Fatal("the node's identity file changed")
		}
		if devices, _ := loadDevices(computer); len(devices) != 0 {
			t.Fatalf("the node is on record: %+v", devices)
		}
	}
}

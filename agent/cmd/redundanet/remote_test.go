package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/api"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/s3"
	"github.com/adefilippo83/redundanet/agent/internal/shareproto"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

func aKey(t *testing.T) identity.Key {
	t.Helper()
	k, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	return k.ID()
}

// The three actions are all a device starts for another; anything else,
// and anything before the device is ready, is refused.
func TestRemoteActKnowsThreeActions(t *testing.T) {
	lg := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, a := range []string{"restore-start", "update-apply", "backup-remove", "settings", ""} {
		if err := remoteAct(a, nil, nil, lg); err == nil || !strings.Contains(err.Error(), "unknown action") {
			t.Errorf("action %q: %v", a, err)
		}
	}
	for _, a := range []string{api.RemoteBackup, api.RemoteVerify, api.RemoteUpdateCheck} {
		if err := remoteAct(a, nil, nil, lg); err == nil || strings.Contains(err.Error(), "unknown") {
			t.Errorf("action %q on a device that cannot do it: %v", a, err)
		}
	}
	answers := &remoteAnswers{}
	h := answers.handler(aKey(t))
	if _, err := h.View(); err == nil {
		t.Error("a device that is starting gave a view")
	}
	if err := h.Act(api.RemoteBackup); err == nil {
		t.Error("a device that is starting took an action")
	}
	answers.set(func() ([]byte, error) { return []byte("{}"), nil }, func(string) error { return nil })
	if b, err := h.View(); err != nil || string(b) != "{}" {
		t.Errorf("view once ready: %q %v", b, err)
	}
}

func TestRemoteErrorNamesAnOlderDevice(t *testing.T) {
	for _, se := range []*shareproto.StatusError{
		{Status: shareproto.StatusBad, Message: "unknown request view"},
		{Status: shareproto.StatusRefused, Message: "this device is not a storage node"},
	} {
		if err := remoteError(se); !strings.Contains(err.Error(), "version that does not offer this") {
			t.Errorf("%v became %v", se, err)
		}
	}
	if err := remoteError(&shareproto.StatusError{Status: shareproto.StatusRefused, Message: "this device answers only its own member's devices"}); !strings.Contains(err.Error(), "own member") {
		t.Errorf("a refusal lost its reason: %v", err)
	}
	plain := errors.New("no connection")
	if remoteError(plain) != plain || remoteError(nil) != nil {
		t.Error("another error was changed")
	}
}

func TestOwnDeviceByNameOrKey(t *testing.T) {
	a, b, self := aKey(t).String(), aKey(t).String(), aKey(t).String()
	devs := []api.Device{{Key: a, Name: "falcon"}, {Key: b}}
	for word, want := range map[string]string{"falcon": a, "FALCON": a, a: a, b[:10]: b, strings.ToUpper(b[:10]): b} {
		if got, err := ownDevice(devs, self, word); err != nil || got != want {
			t.Errorf("%q: %q %v", word, got, err)
		}
	}
	other := aKey(t).String()
	if got, err := ownDevice(devs, self, other); err != nil || got != other {
		t.Errorf("a whole key not listed here: %q %v", got, err)
	}
	for _, word := range []string{"nothing", self, ""} {
		if got, err := ownDevice(devs, self, word); err == nil && word != "" {
			t.Errorf("%q found %q", word, got)
		}
	}
}

func TestListedNodesJoinTheDevices(t *testing.T) {
	me, self, paired, node, theirs := aKey(t), aKey(t), aKey(t), aKey(t), aKey(t)
	m := &manifest.Manifest{
		Members: []manifest.Member{{Name: "me", Key: me}, {Name: "them", Key: aKey(t)}},
		Storage: []manifest.StorageDevice{{Member: "me", Device: self, Name: "this"}, {Member: "me", Device: paired, Name: "pi"}, {Member: "me", Device: node, Name: "falcon"}, {Member: "them", Device: theirs, Name: "other"}},
	}
	got := withListedNodes([]api.Device{{Key: paired.String(), Name: "pi"}}, m, me, self)
	if len(got) != 2 || got[1].Key != node.String() || got[1].Name != "falcon" {
		t.Fatalf("devices: %+v", got)
	}
	if out := withListedNodes(nil, m, aKey(t), self); len(out) != 0 {
		t.Fatalf("a member the manifest does not list got devices: %+v", out)
	}
}

// A device hands a question about a bucket to its S3 interface, with the
// device the connection verified; without the interface it answers none.
// The asking side reads a device from before the question as one that
// keeps no bucket, and any other refusal in its own words.
func TestTheQuestionAboutABucketBetweenDevices(t *testing.T) {
	ctx := context.Background()
	member, asker, far := aKey(t), aKey(t), aKey(t)
	answers := &remoteAnswers{}
	h := answers.handler(member)
	peer := identity.Peer{Device: asker, Member: member}
	if _, err := h.Bucket(ctx, peer, []byte("q")); err == nil || !strings.Contains(err.Error(), "keeps no bucket") {
		t.Fatalf("a device without the interface: %v", err)
	}
	var from identity.Key
	var asSeat bool
	answers.keep(func(_ context.Context, p identity.Peer, ask []byte) ([]byte, error) {
		from, asSeat = p.Device, p.Seat()
		return append([]byte("heard "), ask...), nil
	})
	over := func(handle func(identity.Peer, string, wire.Stream), m identity.Key) func(context.Context, identity.Key, []byte) ([]byte, error) {
		return askKeeper(shareproto.NewClient(shareproto.LocalOpener(identity.Peer{Device: asker, Member: m}, handle)))
	}
	if b, err := over(shareproto.Serve(nil, h, nil), member)(ctx, far, []byte("q")); err != nil || string(b) != "heard q" || from != asker {
		t.Fatalf("a question to the keeping device: %q %v, from %s", b, err, from.Short())
	}
	if asSeat {
		t.Fatal("a device that is no seat was handed to the interface as a seat")
	}
	// A seat's question goes on with the seat's certificate: the
	// interface answers a seat for less than a device.
	var seed identity.Seed
	seed[0] = 5
	seatDev, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	seatCert, err := identity.Issue(seed, identity.Certificate{Network: "testnet", Device: seatDev.ID(), Roles: []string{identity.RoleSeat}, IssuedAt: time.Now(), Serial: 3})
	if err != nil {
		t.Fatal(err)
	}
	seatsOwn := answers.handler(seed.MemberKey())
	seat := identity.Peer{Device: seatDev.ID(), Member: seed.MemberKey(), Certificate: seatCert}
	ask := askKeeper(shareproto.NewClient(shareproto.LocalOpener(seat, shareproto.Serve(nil, seatsOwn, nil))))
	if b, err := ask(ctx, far, []byte("q")); err != nil || string(b) != "heard q" || from != seatDev.ID() || !asSeat {
		t.Fatalf("a seat's question to the keeping device: %q %v, from %s, as a seat %v", b, err, from.Short(), asSeat)
	}
	from = identity.Key{}
	if _, err := over(shareproto.Serve(nil, h, nil), aKey(t))(ctx, far, []byte("q")); !errors.Is(err, s3.ErrRefuses) || !strings.Contains(err.Error(), "own member") || !from.IsZero() {
		t.Fatalf("a question by another member's device: %v", err)
	}
	// From before the question: with a store it does not know the
	// request, without one it is no storage node.
	if _, err := over(shareproto.RefuseAll, member)(ctx, far, []byte("q")); !errors.Is(err, s3.ErrNotOffered) {
		t.Fatalf("a device from before: %v", err)
	}
	if !olderDevice(&shareproto.StatusError{Status: shareproto.StatusBad, Message: "unknown request bucket"}) || olderDevice(errors.New("no connection")) ||
		olderDevice(&shareproto.StatusError{Status: shareproto.StatusRefused, Message: "this device does not answer its member's other devices"}) {
		t.Fatal("what an older device answers is not told from the rest")
	}
	// Started with --no-remote: refused, with the device's own words,
	// and told from a device that is away.
	if _, err := over(shareproto.Serve(nil, nil, nil), member)(ctx, far, []byte("q")); !errors.Is(err, s3.ErrRefuses) || errors.Is(err, s3.ErrNotOffered) || !strings.Contains(err.Error(), "does not answer its member's other devices") {
		t.Fatalf("a device that answers nobody: %v", err)
	}
}

// A device is named to the S3 commands as to `redundanet open`, and
// --device may be given more than once.
func TestTheDevicesOfTheS3Commands(t *testing.T) {
	a, b, self := aKey(t).String(), aKey(t).String(), aKey(t).String()
	known := &s3Devices{list: []api.Device{{Key: a, Name: "falcon"}, {Key: b}, {Key: self, Name: "this"}}, self: self}
	for word, want := range map[string]string{"falcon": a, "FALCON": a, a: a, b[:12]: b} {
		if got, err := known.key(word); err != nil || got != want {
			t.Errorf("%q: %q %v", word, got, err)
		}
	}
	for _, word := range []string{"", self, "this", self[:12], "nobody"} {
		if got, err := known.key(word); err == nil {
			t.Errorf("%q named %q", word, got)
		}
	}
	if got := known.show(a); got != "falcon ("+a[:12]+")" {
		t.Errorf("a device with a name is shown as %q", got)
	}
	if got := known.showAll([]string{b, a}); got != b[:12]+", falcon ("+a[:12]+")" {
		t.Errorf("two devices are shown as %q", got)
	}
	var devices words
	fs := flag.NewFlagSet("s3 share", flag.ContinueOnError)
	fs.Var(&devices, "device", "")
	pos, err := parseInterspersed(fs, []string{"bucket", "--device", "falcon", "--device=" + b[:12]})
	if err != nil || len(pos) != 1 || pos[0] != "bucket" || len(devices) != 2 || devices[0] != "falcon" || devices[1] != b[:12] {
		t.Fatalf("--device given twice: %v %v %v", pos, devices, err)
	}
}

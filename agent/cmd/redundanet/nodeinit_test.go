package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/node"
)

// nodeSystem stands in for what `node init` asks of the machine: root,
// the node's layout, the service user and systemd. It records, in order,
// what was asked: "user ARGS" for a command run as the service user,
// "start" for the service.
type nodeSystem struct {
	calls []string
	fail  map[string]error // by the first word of a call: "identity", "start", "join-request"
}

func stubNode(t *testing.T, st node.Status) *nodeSystem {
	t.Helper()
	sys := &nodeSystem{fail: map[string]error{}}
	root, user, start, inspect := needRoot, runAsServiceUser, startNodeService, inspectNode
	needRoot = func() error { return nil }
	runAsServiceUser = func(bin string, args ...string) error {
		sys.calls = append(sys.calls, "user "+strings.Join(args, " "))
		return sys.fail[args[0]]
	}
	startNodeService = func() error {
		sys.calls = append(sys.calls, "start")
		return sys.fail["start"]
	}
	inspectNode = func() node.Status { return st }
	t.Cleanup(func() { needRoot, runAsServiceUser, startNodeService, inspectNode = root, user, start, inspect })
	return sys
}

func laidOut(identity bool) node.Status {
	return node.Status{Installed: true, Identity: identity, Env: map[string]string{"NETWORK": "testnet"}}
}

// A node with no other device of its member makes its identity itself: as
// the service user, with the storage role, on the node's network and in
// the node's directory; then the node asks for its place and the service
// is started, in that order: the request and a starting agent both fetch
// the member list into the same file.
func TestANodeMakesItsOwnIdentityThenAsksForItsPlaceAndStarts(t *testing.T) {
	sys := stubNode(t, laidOut(false))
	if _, err := printed(t, func() error { return nodeInit(nil) }); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"user identity init --storage --network testnet --data-dir " + node.DataDir,
		"user join-request --print --data-dir " + node.DataDir,
		"start",
	}
	if !slices.Equal(sys.calls, want) {
		t.Fatalf("asked of the machine:\n%s\nwant:\n%s", strings.Join(sys.calls, "\n"), strings.Join(want, "\n"))
	}
}

// A member who has their phrase types it on the node instead.
func TestANodeTakesAMembersPhrase(t *testing.T) {
	sys := stubNode(t, laidOut(false))
	if _, err := printed(t, func() error { return nodeInit([]string{"--from-phrase"}) }); err != nil {
		t.Fatal(err)
	}
	if len(sys.calls) == 0 || sys.calls[0] != "user identity init --storage --network testnet --data-dir "+node.DataDir+" --from-phrase" {
		t.Fatalf("the identity was asked for with %q", sys.calls)
	}
}

// An identity that was not made is the end of it: nothing is started and
// nothing is requested for a node that has no key.
func TestAnIdentityThatWasNotMadeStartsNothing(t *testing.T) {
	sys := stubNode(t, laidOut(false))
	sys.fail["identity"] = errors.New("the phrase was not confirmed")
	_, err := printed(t, func() error { return nodeInit(nil) })
	if err == nil || !strings.Contains(err.Error(), "the phrase was not confirmed") {
		t.Fatalf("got %v", err)
	}
	if len(sys.calls) != 1 {
		t.Fatalf("after the identity failed, the machine was still asked: %q", sys.calls)
	}
}

// On the Raspberry Pi image the agent waits for its disk: a service that
// does not start is said, and the command has not failed.
func TestAServiceThatDoesNotStartIsSaidAndIsNoFailure(t *testing.T) {
	sys := stubNode(t, laidOut(false))
	sys.fail["start"] = errors.New("dependency failed")
	out, err := printed(t, func() error { return nodeInit(nil) })
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "did not start") || !strings.Contains(out, "dependency failed") {
		t.Fatalf("the service that did not start is not said:\n%s", out)
	}
}

// A request that was not made (no network, a hub that refuses) is the
// command's failure, and the node is started all the same: it has its
// identity, and the request is made again with the same command.
func TestARequestThatWasNotMadeStillStartsTheNode(t *testing.T) {
	sys := stubNode(t, laidOut(false))
	sys.fail["join-request"] = errors.New("no route to host")
	_, err := printed(t, func() error { return nodeInit(nil) })
	if err == nil || !strings.Contains(err.Error(), "no route to host") {
		t.Fatalf("got %v", err)
	}
	if got := sys.calls[len(sys.calls)-1]; got != "start" {
		t.Fatalf("the last thing asked was %q, not the service", got)
	}
}

// An identity is never replaced in place. Run again on a node that has
// one, the command makes the request again and nothing else.
func TestANodeThatHasItsIdentityOnlyAsksAgain(t *testing.T) {
	sys := stubNode(t, laidOut(true))
	out, err := printed(t, func() error { return nodeInit(nil) })
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"user join-request --print --data-dir " + node.DataDir}
	if !slices.Equal(sys.calls, want) {
		t.Fatalf("asked of the machine: %q, want %q", sys.calls, want)
	}
	if !strings.Contains(out, "node reset") {
		t.Fatalf("the way to start over is not named:\n%s", out)
	}
}

// A machine the installer did not lay out is told how to be one, and is
// asked nothing.
func TestAMachineThatIsNoNodeIsNotGivenAnIdentity(t *testing.T) {
	sys := stubNode(t, node.Status{Env: map[string]string{}})
	_, err := printed(t, func() error { return nodeInit(nil) })
	if err == nil || !strings.Contains(err.Error(), "--node") {
		t.Fatalf("got %v", err)
	}
	if len(sys.calls) != 0 {
		t.Fatalf("a machine that is no node was asked: %q", sys.calls)
	}
}

// On a laptop the identity's last line names the service to install. On a
// node that service is the node's unit, which `node init` starts: the
// line would send the member to a command that is not for a node.
func TestAnIdentityMadeOnANodeDoesNotNameTheLaptopsService(t *testing.T) {
	old := nodeDir
	t.Cleanup(func() { nodeDir = old })
	for _, onNode := range []bool{true, false} {
		dd := t.TempDir()
		nodeDir = old
		if onNode {
			nodeDir = dd
		}
		out, err := printed(t, func() error {
			return identityInit([]string{"--network", "testnet", "--data-dir", dd, "--storage", "--yes"})
		})
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(out, "service install"); got == onNode {
			t.Errorf("on a node %v: the laptop's service named %v:\n%s", onNode, got, out)
		}
		if yes, known := serverChoice(dd); !yes || !known {
			t.Errorf("on a node %v: the identity is not on record as its member's storage server", onNode)
		}
	}
}

// A node that showed a pairing code first kept a device key for it, and
// on the Raspberry Pi image the code's secret. Once the identity is made
// on the node they are of no use and go; while it is not, they stay, so
// that a pairing under way is not broken by a phrase that was mistyped.
func TestAnIdentityMadeOnANodeLeavesNoPendingKey(t *testing.T) {
	old := nodeDir
	t.Cleanup(func() { nodeDir = old })
	for _, made := range []bool{false, true} {
		nodeDir = t.TempDir()
		for _, name := range []string{"device-key.pending", pairingStateFile} {
			if err := os.WriteFile(filepath.Join(nodeDir, name), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		sys := stubNode(t, laidOut(false))
		if !made {
			sys.fail["identity"] = errors.New("no input")
		}
		_, err := printed(t, func() error { return nodeInit(nil) })
		if (err == nil) != made {
			t.Fatalf("identity made %v: %v", made, err)
		}
		for _, name := range []string{"device-key.pending", pairingStateFile} {
			if exists(nodeDir, name) == made {
				t.Errorf("identity made %v: %s is there %v", made, name, !made)
			}
		}
	}
}

// A pairing code that is answered after the device was given its identity
// another way does not replace that identity: it is never replaced in
// place, whoever comes second.
func TestAPairingAnsweredLateDoesNotReplaceAnIdentity(t *testing.T) {
	d := t.TempDir()
	dev, err := pendingDeviceKey(d)
	if err != nil {
		t.Fatal(err)
	}
	var mine, theirs identity.Seed
	mine[0], theirs[0] = 5, 6
	first, err := createIdentity(d, "testnet", mine, true, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	sc, err := identity.Issue(theirs, identity.Certificate{Network: "testnet", Device: dev.ID(), Member: theirs.MemberKey(), Roles: []string{identity.RoleClient}, IssuedAt: time.Now(), Serial: 1})
	if err != nil {
		t.Fatal(err)
	}
	offer := &identity.State{Network: "testnet", Member: theirs.MemberKey(), MemberSecret: theirs.Secret(), Certificate: *sc}
	if err := acceptState(d, "testnet", dev, offer); err == nil {
		t.Fatal("an identity was written over another")
	}
	st, err := identity.Load(identityPath(d), "testnet", nil)
	if err != nil {
		t.Fatal(err)
	}
	if st.Member != first.Member || st.Certificate.Certificate.Device != first.Certificate.Certificate.Device {
		t.Fatal("the identity on disk is no longer the one made first")
	}
}

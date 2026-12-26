package main

import (
	"context"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/membership"
	"github.com/adefilippo83/redundanet/agent/internal/pairing"
)

// `device` is what a member does about their own devices. Revocation
// travels in the signed manifest (RFC 0001, "Losing a device", the
// distribution the hub and the peers add later): the member signs the
// record here, the operator appends it and signs, every agent and server
// applies it with the revision.

func runDevice(args []string) error {
	if len(args) == 0 {
		return errors.New("device: a subcommand is needed: pair, revoke")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "revoke":
		return deviceRevoke(rest)
	case "pair":
		return devicePair(rest)
	}
	return fmt.Errorf("device: unknown subcommand %q", sub)
}

// devicePair is the existing device's side of pairing: with the phrase typed
// here, it reaches the new device through its code, certifies its key and
// hands over the identity and this network's descriptor. The code is asked
// for, like the phrase: on the command line every user of this machine
// could read it while the command runs, and whoever holds a code can
// answer the new device in the member's place.
func devicePair(args []string) error {
	fs := flag.NewFlagSet("device pair", flag.ContinueOnError)
	dir, network := commonFlags(fs)
	storage := fs.Bool("storage", false, "the new device is a storage node: it stores for the network and holds no key of yours, so it backs up nothing of its own")
	withKey := fs.Bool("with-key", false, "with --storage: the storage node holds your key too, as your computers do, and backs up its own files; encrypt its disk")
	serial := fs.Uint64("serial", 0, "certificate serial for this member (default: seconds since 2026-01-01)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *network == "" || fs.NArg() > 1 {
		return errors.New("usage: device pair [--network NAME] [--storage [--with-key]]; it asks for the code the new device shows, then for the phrase")
	}
	if *withKey && !*storage {
		return errors.New("--with-key goes with --storage: a device that is no storage node holds your key always")
	}
	d, err := dataDir(*dir)
	if err != nil {
		return err
	}
	if err := noPhraseHere(d, *network); err != nil {
		return err
	}
	code := fs.Arg(0)
	if code != "" {
		fmt.Fprintln(os.Stderr, "note: a code on the command line can be read by other users of this machine while this runs; leave it out and paste it when asked")
	} else if code, err = readLine("Pairing code shown by the new device: "); err != nil {
		return err
	}
	parsed, err := pairing.Parse(code)
	if err != nil {
		return err
	}
	if !parsed.Bound() {
		fmt.Fprintln(os.Stderr, "note: this code comes from a version before 3.0.15 and does not name the new device's key; make sure nobody else has seen it")
	}
	seed, err := readPhrase()
	if err != nil {
		return err
	}
	defer seed.Zero()
	if err := ownPhrase(d, *network, seed); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	pd, replaced, err := pairDevice(ctx, d, *network, code, seed, *storage, *withKey, *serial, true)
	if err != nil {
		return err
	}
	if replaced != nil {
		// A storage node that held the key and goes on without it: the
		// certificate with the key ends here, by its serial.
		fmt.Printf("storage node %s of member %s goes on without your key: it has a certificate with the roles %s, and its identity file holds no key of yours any more\n", short(pd.Device), seed.MemberKey().Short(), strings.Join(pd.Roles, ", "))
		fmt.Println("what it backed up of its own stays on the network, and your other devices read it: the node itself does not. The key was on its disk until now: this takes it from the file, not from what was copied before")
		fmt.Fprintf(os.Stderr, "the certificate it had, serial %d, is revoked\n", replaced.Revocation.Serial)
		spreadRevocation(*dir, replaced)
		return nil
	}
	fmt.Printf("paired device %s for member %s (%s); it holds its identity and the network now, and can install its service\n", short(pd.Device), seed.MemberKey().Short(), strings.Join(pd.Roles, ", "))
	if *storage && !*withKey {
		fmt.Println("it holds no key of yours: it stores for the network and repairs, and backs up nothing of its own. A node that should back up its own files is paired with --storage --with-key, on an encrypted disk")
	}
	if *storage {
		fmt.Printf("storage node %s is on record here: redundanet join-request puts it in the join form, or send its storage: lines to the maintainer\n", pd.Name)
	}
	return nil
}

// ownPhrase refuses a phrase that is not the one of this device's member:
// twelve valid words of somebody else would certify the new device for
// that member, from this one's device, which nobody means and nothing
// would say. The page's form refuses the same (pairFromPage). A device
// without an identity for the network has nothing to compare with, and
// one whose identity file is sealed is not opened for this.
func ownPhrase(dd, network string, seed identity.Seed) error {
	path := identityPath(dd)
	sealed, err := identity.IsSealed(path)
	if err != nil {
		return nil
	}
	if sealed {
		fmt.Fprintln(os.Stderr, "note: this device's identity is sealed with a passphrase, so the phrase is not compared with its member")
		return nil
	}
	st, err := identity.Load(path, network, nil)
	if err != nil {
		return nil
	}
	if seed.MemberKey() != st.Member {
		return fmt.Errorf("these twelve words are the phrase of member %s, and this device belongs to member %s: nothing was paired; run it on a device of the new device's member", seed.MemberKey().Short(), st.Member.Short())
	}
	return nil
}

func short(key string) string {
	if len(key) > 8 {
		return key[:8]
	}
	return key
}

// pairDevice is the existing device's side of a pairing, for the command
// and for the page: it reaches the new device through the code, certifies
// it from the seed, hands it the identity and the network, and puts it on
// record in the data directory dd with its certificate, so the join
// request can name a storage node and prove it is the member's without
// anything copied by hand. A serial of 0 is the seconds since 2026-01-01.
//
// What the new device is made (pairedRoles): a device of the member's
// backups, with the client role and the member's secret; a storage node
// that holds no key (RFC 0006), with the roles storage and keyless and an
// identity that has no secret of the member in it; or, withKey, a storage
// node that is both, as every storage node was before.
//
// With again, the pairing of a storage node without the key also answers
// a storage node of the member that holds the key and asks to go on
// without it (RFC 0006, step 4; againFits says which). It is handed the
// same identity a new node is, for the key it has, and the revocation of
// the certificate it had comes back with the device: by that
// certificate's serial, so that it ends the one certificate. The caller
// sends it. Without again such a node is told where that is done.
func pairDevice(ctx context.Context, dd, network, code string, seed identity.Seed, storage, withKey bool, serial uint64, again bool) (pairedDevice, *identity.SignedRevocation, error) {
	// The descriptor handed over: the one this device joined with, else the
	// network built into this binary when that is the one.
	descriptor := ""
	desc, err := membership.LoadDescriptor(filepath.Join(dd, membership.DescriptorFile))
	if err != nil || desc.Network != network {
		desc, err = builtinDescriptor()
		if err != nil || desc.Network != network {
			desc = nil
		}
	}
	if desc != nil {
		if descriptor, err = desc.Encode(); err != nil {
			descriptor = ""
		}
	}
	if descriptor == "" {
		fmt.Fprintln(os.Stderr, "this device has no descriptor for that network; the new device will need `network join <descriptor>` by hand")
	}
	if serial == 0 {
		serial = uint64(time.Since(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)).Seconds())
	}
	roles, keyless := pairedRoles(storage, withKey)
	var issued, had *identity.SignedCertificate
	certify := func(h pairing.Hello) (*pairing.Offer, error) {
		if h.Again != nil {
			if !again {
				return nil, errors.New("the device that shows this code is a storage node that has an identity and asks to go on without your key: that is answered from a terminal, with `redundanet device pair --storage`")
			}
			if err := againFits(seed, network, h); err != nil {
				return nil, err
			}
			had = h.Again
			if serial == had.Certificate.Serial {
				serial++ // a new serial: the revocation names the old one alone
			}
		}
		st, err := certifiedState(seed, network, h.Device, roles, serial)
		if err != nil {
			return nil, err
		}
		issued = &st.Certificate
		b, err := identity.Marshal(st)
		if err != nil {
			return nil, err
		}
		return &pairing.Offer{State: b, Descriptor: descriptor}, nil
	}
	var dev identity.Key
	var name string
	if keyless {
		// The exchange says what is being made, and a device that runs
		// a version from before such a node does not answer it.
		dev, name, err = pairExchangeWithoutKey(ctx, code, network, certify)
	} else {
		dev, name, err = pairExchange(ctx, code, network, func(device identity.Key, name string) (*pairing.Offer, error) {
			return certify(pairing.Hello{Device: device, Name: name})
		})
	}
	if errors.Is(err, pairing.ErrKeylessUnanswered) {
		return pairedDevice{}, nil, fmt.Errorf("%w. If the code is right, the new device runs a version before %s, which does not run a storage node without the key: update it and pair again, or pair it as a storage node that holds your key (--storage --with-key; on the page, the second box)", err, keylessRuns)
	}
	if errors.Is(err, pairing.ErrAgain) {
		return pairedDevice{}, nil, fmt.Errorf("%w: that is asked of `device pair --storage`, without --with-key. A storage node is not given the key in place, and a device that is no storage node keeps it", err)
	}
	if had != nil && errors.Is(err, pairing.ErrUnconfirmed) {
		return pairedDevice{}, nil, fmt.Errorf("%w. The node may have put its new identity in force or not: `identity show` on it says which. If it says that the node holds no key, end the certificate it had: redundanet device revoke --device %s --serial %d", err, had.Certificate.Device, had.Certificate.Serial)
	}
	if err != nil {
		return pairedDevice{}, nil, err
	}
	cert, _ := encodeCertificate(issued)
	pd := pairedDevice{Device: dev.String(), Name: name, Roles: roles, Certificate: cert, PairedAt: time.Now()}
	if err := recordDevice(dd, pd); err != nil {
		fmt.Fprintln(os.Stderr, "could not record the device:", err)
	}
	if had == nil {
		return pd, nil, nil
	}
	rv, err := identity.Revoke(seed, identity.Revocation{Network: network, Device: dev, Serial: had.Certificate.Serial})
	if err != nil {
		return pd, nil, fmt.Errorf("the node has its new identity, and the certificate it had was not revoked: %w. End it with: redundanet device revoke --device %s --serial %d", err, dev, had.Certificate.Serial)
	}
	return pd, rv, nil
}

// againFits says whether a device that shows a code and has an identity
// is one this member's phrase gives a certificate without the key, for
// the key it has (RFC 0006, step 4): a storage node of this member, on
// this network, whose certificate says that it holds the key, and whose
// certificate a revocation can name alone. Nothing else is answered: a
// node of another member, a device that is no storage node, a seat, a
// hub, and a node that holds no key already.
func againFits(seed identity.Seed, network string, h pairing.Hello) error {
	if err := h.Again.Verify(); err != nil {
		return fmt.Errorf("the certificate the device says it has does not hold: %w", err)
	}
	c := h.Again.Certificate
	switch {
	case c.Member != seed.MemberKey():
		return errors.New("the device that shows this code is another member's: its certificate was not made with this phrase")
	case c.Device != h.Device:
		return errors.New("the certificate the device says it has is another device's")
	case c.Network != network:
		return fmt.Errorf("the certificate the device has is for network %q", c.Network)
	case h.Again.Seat() || h.Again.HasRole(identity.RoleHub):
		return errors.New("the device that shows this code is no storage node of yours: a seat and a hub are given no certificate in place")
	case h.Again.Keyless():
		return errors.New("the storage node that shows this code holds no key of yours already")
	case !h.Again.HasRole(identity.RoleStorage):
		return errors.New("the device that shows this code is no storage node: a device that backs up keeps your key, and is given no other certificate in place")
	case c.Serial == 0:
		return errors.New("the certificate the node has is of serial 0, which a revocation cannot name alone: reset the node and pair it again")
	}
	return nil
}

// The two exchanges of a pairing. They are variables so that a test can
// stand in for a new device that runs a version from before a storage
// node without the key, which no test can start.
var (
	pairExchange           = pairing.Pair
	pairExchangeWithoutKey = pairing.PairNode
)

// keylessRuns is the first version that runs a storage node which holds
// no key of its member, and whose devices make one (RFC 0006, release B).
// A device from before it does not answer a pairing for such a node.
const keylessRuns = "3.0.92"

// pairedRoles is what a pairing or `identity certify` makes of a device:
// its roles, and whether it is a storage node that holds no key. A
// storage node holds none unless the member asks for one that does; a
// device that is no storage node is a device of the member's backups and
// holds it always.
func pairedRoles(storage, withKey bool) (roles []string, keyless bool) {
	switch {
	case storage && !withKey:
		return []string{identity.RoleStorage, identity.RoleKeyless}, true
	case storage:
		return []string{identity.RoleClient, identity.RoleStorage}, false
	}
	return []string{identity.RoleClient}, false
}

// certifiedState is the identity a member's device hands a device it
// certifies, without the device's own key, which stays where it was
// made. Every device of the member's backups is handed the member's
// secret with its certificate. A storage node that holds no key
// (RFC 0006) is handed none: the secret is left out here, the one place
// an identity is made for another device, by what the certificate says.
func certifiedState(seed identity.Seed, network string, device identity.Key, roles []string, serial uint64) (*identity.State, error) {
	sc, err := identity.Issue(seed, identity.Certificate{Network: network, Device: device, Roles: roles, IssuedAt: time.Now(), Serial: serial})
	if err != nil {
		return nil, err
	}
	st := &identity.State{Network: network, Member: sc.Certificate.Member, Certificate: *sc}
	if !sc.Keyless() {
		st.MemberSecret = seed.Secret()
	}
	return st, nil
}

// noPhraseHere refuses a command that takes the recovery phrase on a
// storage node that holds no key (RFC 0006), before the phrase is asked
// for: the phrase is typed on a device that holds the key, never on one
// that was made not to. A device with no identity for the network, or
// one whose identity file is sealed, is not such a node.
func noPhraseHere(dd, network string) error {
	path := identityPath(dd)
	if sealed, err := identity.IsSealed(path); err != nil || sealed {
		return nil
	}
	st, err := identity.Load(path, network, nil)
	if err != nil || !keylessNode(st) {
		return nil
	}
	return errors.New("this device is a storage node that holds no key of its member, and the recovery phrase is not typed on it: run this on a device that holds the key, one of your computers")
}

func deviceRevoke(args []string) error {
	fs := flag.NewFlagSet("device revoke", flag.ContinueOnError)
	dir, network := commonFlags(fs)
	deviceStr := fs.String("device", "", "the device key to revoke, as `status` and the status page show it")
	serial := fs.Uint64("serial", 0, "the certificate serial to revoke; 0 revokes every certificate of the device, the case of a lost one")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *network == "" || *deviceStr == "" {
		return errors.New("--network and --device are required")
	}
	device, err := identity.ParseKey(*deviceStr)
	if err != nil {
		return err
	}
	if d, err := dataDir(*dir); err == nil {
		if err := noPhraseHere(d, *network); err != nil {
			return err
		}
	}
	seed, err := readPhrase()
	if err != nil {
		return err
	}
	defer seed.Zero()
	rv, err := identity.Revoke(seed, identity.Revocation{Network: *network, Device: device, Serial: *serial})
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "revocation of device %s signed by member %s\n", device.Short(), rv.Revocation.Member.Short())
	spreadRevocation(*dir, rv)
	return nil
}

// spreadRevocation hands a signed revocation to the agent that runs
// here, which applies it and sends it on, and prints the lines that put
// it in the manifest for good.
func spreadRevocation(dir string, rv *identity.SignedRevocation) {
	// The direct path first: the running agent applies the record here and
	// hands it to every storage server and hub, seconds instead of the next
	// signed manifest. Without an agent the record still goes by hand.
	if c, err := localClient(dir); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if rep, err := c.Revoke(ctx, rv); err != nil {
			fmt.Fprintf(os.Stderr, "the running agent did not send it: %v\n", err)
		} else {
			fmt.Fprintf(os.Stderr, "applied on this device and sent to %d of %d storage servers and %d of %d hubs; servers that were offline learn it from a hub\n", rep.Servers, rep.ServersTotal, rep.Hubs, rep.HubsTotal)
		}
	} else {
		fmt.Fprintln(os.Stderr, "no running agent here, so nothing was sent; the manifest carries it")
	}
	fmt.Fprintln(os.Stderr, "for the record, add this under `revocations:` in manifests/manifest.yaml, raise the revision by one and open a pull request; the operator signs and merges.")
	fmt.Printf("revocations:\n  - member: %s\n    device: %s\n    serial: %d\n    revoked_at: %s\n    signature: %s\n",
		rv.Revocation.Member, rv.Revocation.Device, rv.Revocation.Serial, rv.Revocation.RevokedAt.UTC().Format(time.RFC3339), base64.StdEncoding.EncodeToString(rv.Signature))
}

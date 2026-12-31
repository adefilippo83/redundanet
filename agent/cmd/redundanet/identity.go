package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/membership"
	"github.com/adefilippo83/redundanet/agent/internal/pairing"
	"github.com/adefilippo83/redundanet/agent/internal/release"
	"github.com/adefilippo83/redundanet/agent/internal/version"
)

// The identity commands cover the RFC's first-run and headless flows:
//
//	identity init          this device joins as a new member: phrase, keys, certificate
//	identity show          what this device is
//	identity device-key    a headless node makes its device key and prints it
//	identity certify       on a laptop with the phrase: certify a device key, print the certificate
//	identity accept-certificate   the headless node installs the certificate
//
// The phrase never reaches a headless node: device-key runs there, certify
// runs where the member types the phrase, and the certificate travels back
// as a file.
func runIdentity(args []string) error {
	if len(args) == 0 {
		return errors.New("identity: a subcommand is needed: init, show, check, pair, take, drop-key, device-key, certify, accept-certificate")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "init":
		return identityInit(rest)
	case "show":
		return identityShow(rest)
	case "check":
		return identityCheck(rest)
	case "pair":
		return identityPair(rest)
	case "take":
		return identityTake(rest)
	case "drop-key":
		return identityDropKey(rest)
	case "device-key":
		return identityDeviceKey(rest)
	case "certify":
		return identityCertify(rest)
	case "verify-certificate":
		return identityVerifyCertificate(args[1:])
	case "accept-certificate":
		return identityAcceptCertificate(rest)
	}
	return fmt.Errorf("identity: unknown subcommand %q", sub)
}

// dataDir is the platform's per-user directory for the agent's own files.
func dataDir(override string) (string, error) {
	if override != "" {
		return override, nil
	}
	if d := os.Getenv("REDUNDANET_DATA_DIR"); d != "" {
		return d, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "redundanet"), nil
}

func identityPath(dir string) string { return filepath.Join(dir, "identity") }

// hasIdentity is the refusal to write an identity over another, with the
// way out: an identity is replaced by starting over, never in place.
func hasIdentity(path string) error {
	return fmt.Errorf("%s exists: this device already has an identity. An identity is not replaced in place: to give the device a new one, `redundanet reset` (on a storage node `sudo redundanet3 node reset`) and set it up again", path)
}

// commonFlags are the two flags most commands take. The default of
// --network is the network the data directory has joined, so it follows
// --data-dir: whichever of the two is typed first, a network that was
// named stays and one that was not is the directory's.
func commonFlags(fs *flag.FlagSet) (dir *string, network *string) {
	n := &networkFlag{name: deviceNetwork()}
	d := &dirFlag{network: n}
	fs.Var(d, "data-dir", "data `directory` (default: the platform's user config directory, or $REDUNDANET_DATA_DIR)")
	fs.Var(n, "network", "network `name`, as in the manifest (default: the network the data directory has joined, else the one built in)")
	return &d.dir, &n.name
}

// networkFlag is --network: a name, and whether it was typed.
type networkFlag struct {
	name  string
	given bool
}

func (f *networkFlag) String() string { return f.name }

func (f *networkFlag) Set(v string) error {
	f.name, f.given = v, true
	return nil
}

// dirFlag is --data-dir. Naming a directory names its network too, unless
// --network did.
type dirFlag struct {
	dir     string
	network *networkFlag
}

func (f *dirFlag) String() string { return f.dir }

func (f *dirFlag) Set(v string) error {
	f.dir = v
	if f.network != nil && !f.network.given {
		f.network.name = networkOf(v)
	}
	return nil
}

// nodeDir and isRoot are variables for the tests, which are not root and
// run where there is no node.
var (
	nodeDir = nodeDataDir
	isRoot  = func() bool { return runtime.GOOS == "linux" && os.Geteuid() == 0 }
)

// nodeForRoot points a command that root runs with no flags at the node's
// data. On a machine the node installer set up, root has no device of its
// own, and `sudo redundanet3 identity show` means the node's, as `sudo
// redundanet3 status` does. Only a command that writes nothing takes it:
// a file root leaves in the node's directory is one the service cannot
// replace.
func nodeForRoot(fs *flag.FlagSet, dir, network *string) {
	if *dir != "" || os.Getenv("REDUNDANET_DATA_DIR") != "" || !isRoot() {
		return
	}
	if own, err := dataDir(""); err == nil {
		if _, err := os.Stat(identityPath(own)); err == nil {
			return
		}
	}
	if _, err := os.Stat(identityPath(nodeDir)); err != nil {
		return
	}
	*dir = nodeDir
	named := false
	fs.Visit(func(f *flag.Flag) { named = named || f.Name == "network" })
	if !named {
		*network = networkOf(nodeDir)
	}
}

func identityInit(args []string) error {
	fs := flag.NewFlagSet("identity init", flag.ContinueOnError)
	dir, network := commonFlags(fs)
	storage := fs.Bool("storage", false, "this computer is my storage server: a machine that stays on all day, named in the join request")
	yes := fs.Bool("yes", false, "skip typing three words back (scripts only)")
	passphrase := fs.Bool("passphrase", false, "seal the identity file with a passphrase")
	fromPhrase := fs.Bool("from-phrase", false, "an existing member on a new device: type the recovery phrase instead of making one")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *network == "" {
		return errors.New("--network is required")
	}
	d, err := dataDir(*dir)
	if err != nil {
		return err
	}
	path := identityPath(d)
	if _, err := os.Stat(path); err == nil {
		return hasIdentity(path)
	}

	// A new member draws a seed and must write the phrase down; an existing
	// member types it, and this device gets a certificate of its own with a
	// serial no other device of the member has.
	var seed identity.Seed
	serial := uint64(1)
	if *fromPhrase {
		if seed, err = readPhrase(); err != nil {
			return err
		}
		serial = restoreSerial()
	} else {
		if seed, err = identity.NewSeed(); err != nil {
			return err
		}
		words := seed.Phrase()
		fmt.Println("Your recovery phrase. Write it down and keep it where you keep your passport;")
		fmt.Println("it is the only thing that restores your data on another machine, and nobody")
		fmt.Println("can recover it for you.")
		fmt.Println()
		printPhrase(words)
		fmt.Println()
		if !*yes {
			if err := confirmPhrase(words); err != nil {
				return err
			}
		}
	}
	defer seed.Zero()

	var pass []byte
	if *passphrase {
		if pass, err = readNewPassphrase(); err != nil {
			return err
		}
	}
	st, err := createIdentity(d, *network, seed, *storage, serial, pass)
	if err != nil {
		return err
	}
	if *fromPhrase {
		fmt.Printf("Member %s restored on this device; identity written to %s\n", identity.DisplayCode(st.Member), path)
	} else {
		fmt.Printf("Identity written to %s\n", path)
	}
	printState(st)
	if d != nodeDir {
		// On a storage node the service is the node's unit, which
		// `node init` starts next.
		fmt.Printf("next: redundanet service install%s\n", networkArg(*network))
	}
	return nil
}

// createIdentity makes this device's identity from a member's seed: a new
// device key, a certificate with the roles, the file in the data directory.
// It refuses to overwrite one. The CLI's init and the page's wizard share
// it; the seed is the caller's to wipe.
func createIdentity(d, network string, seed identity.Seed, storage bool, serial uint64, pass []byte) (*identity.State, error) {
	path := identityPath(d)
	if _, err := os.Stat(path); err == nil {
		return nil, hasIdentity(path)
	}
	dev, err := identity.NewDeviceKey()
	if err != nil {
		return nil, err
	}
	roles := []string{identity.RoleClient}
	if storage {
		roles = append(roles, identity.RoleStorage)
	}
	sc, err := identity.Issue(seed, identity.Certificate{Network: network, Device: dev.ID(), Roles: roles, IssuedAt: time.Now(), Serial: serial})
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(d, 0o700); err != nil {
		return nil, err
	}
	st := &identity.State{Network: network, Member: seed.MemberKey(), MemberSecret: seed.Secret(), DeviceSeed: dev.Seed(), Certificate: *sc}
	if err := identity.Save(path, st, pass); err != nil {
		return nil, err
	}
	if storage {
		// Asked for in so many words, on the page or by the flag: this
		// computer is its member's storage server, and a request names it.
		_ = recordServerChoice(d, true)
	}
	return st, nil
}

// restoreSerial is the certificate serial of a device an existing member
// adds: seconds since 2026, so no two devices of the member share one.
func restoreSerial() uint64 {
	return uint64(time.Since(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)).Seconds())
}

func identityShow(args []string) error {
	fs := flag.NewFlagSet("identity show", flag.ContinueOnError)
	dir, network := commonFlags(fs)
	cert := fs.Bool("certificate", false, "print this device's certificate instead, as one line: the proof the join form takes when a member adds a storage node")
	if err := fs.Parse(args); err != nil {
		return err
	}
	nodeForRoot(fs, dir, network)
	d, err := dataDir(*dir)
	if err != nil {
		return err
	}
	st, err := loadState(identityPath(d), *network)
	if err != nil {
		return err
	}
	if *cert {
		s, err := encodeCertificate(&st.Certificate)
		if err != nil {
			return err
		}
		fmt.Println(s)
		return nil
	}
	printState(st)
	return nil
}

// encodeCertificate is the certificate as one line of text, base64url of
// its encoding: what devices.yaml records, what the join form carries, and
// what verify-certificate reads back.
func encodeCertificate(sc *identity.SignedCertificate) (string, error) {
	b, err := sc.Encode()
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// certificateInfo is what verify-certificate prints: the facts a reviewer
// or the join workflow needs, never the signature itself.
type certificateInfo struct {
	Network  string   `json:"network"`
	Member   string   `json:"member"`
	Device   string   `json:"device"`
	Roles    []string `json:"roles"`
	Serial   uint64   `json:"serial"`
	IssuedAt string   `json:"issued_at"`
}

// decodeCertificate reads the one-line form and verifies the member's
// signature; it says nothing about the manifest.
func decodeCertificate(s string) (*identity.SignedCertificate, error) {
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil {
		return nil, fmt.Errorf("certificate: not base64url: %w", err)
	}
	return identity.DecodeCertificate(b)
}

// identityVerifyCertificate checks a certificate given as a file (or - for
// standard input) and prints what it certifies as JSON. The join workflow
// runs it on the certificate a member attaches when adding a storage node,
// then checks the member and device keys against the manifest itself.
func identityVerifyCertificate(args []string) error {
	fs := flag.NewFlagSet("identity verify-certificate", flag.ContinueOnError)
	_, network := commonFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: identity verify-certificate [--network NAME] FILE|-")
	}
	var raw []byte
	var err error
	if fs.Arg(0) == "-" {
		raw, err = io.ReadAll(io.LimitReader(os.Stdin, 1<<16))
	} else {
		raw, err = os.ReadFile(fs.Arg(0))
	}
	if err != nil {
		return err
	}
	sc, err := decodeCertificate(string(raw))
	if err != nil {
		return err
	}
	c := sc.Certificate
	if *network != "" && c.Network != *network {
		return fmt.Errorf("the certificate is for network %q, not %q", c.Network, *network)
	}
	info := certificateInfo{Network: c.Network, Member: c.Member.String(), Device: c.Device.String(), Roles: c.Roles, Serial: c.Serial, IssuedAt: c.IssuedAt.UTC().Format(time.RFC3339)}
	b, _ := json.MarshalIndent(info, "", "  ")
	fmt.Println(string(b))
	return nil
}

// identityCheck is the RFC's "check my recovery phrase": the phrase typed
// here must derive the member key this device was certified under. Nothing
// is written; the seed is wiped afterwards.
func identityCheck(args []string) error {
	fs := flag.NewFlagSet("identity check", flag.ContinueOnError)
	dir, network := commonFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	d, err := dataDir(*dir)
	if err != nil {
		return err
	}
	st, err := loadState(identityPath(d), *network)
	if err != nil {
		return err
	}
	// A storage node that holds no key has nothing of the phrase to
	// compare it with but the member's key, and the phrase is not typed
	// on it.
	if keylessNode(st) {
		return noPhraseHere(d, *network)
	}
	seed, err := readPhrase()
	if err != nil {
		return err
	}
	defer seed.Zero()
	if !phraseMatches(seed, st) {
		return fmt.Errorf("the phrase does not match this identity: it derives member %s, this device belongs to %s", identity.DisplayCode(seed.MemberKey()), identity.DisplayCode(st.Member))
	}
	fmt.Printf("the phrase matches: member %s (%s)\n", st.Member, identity.DisplayCode(st.Member))
	return nil
}

// phraseMatches reports whether a seed is the one this identity came from.
func phraseMatches(seed identity.Seed, st *identity.State) bool {
	return seed.MemberKey() == st.Member && seed.Secret() == st.MemberSecret
}

func identityDeviceKey(args []string) error {
	fs := flag.NewFlagSet("identity device-key", flag.ContinueOnError)
	dir, network := commonFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *network == "" {
		return errors.New("--network is required")
	}
	d, err := dataDir(*dir)
	if err != nil {
		return err
	}
	dev, err := pendingDeviceKey(d)
	if err != nil {
		return err
	}
	fmt.Printf("device key: %s\n", dev.ID())
	fmt.Printf("network:    %s\n", *network)
	fmt.Println()
	fmt.Println("On a machine where you can type your phrase, run:")
	fmt.Printf("  redundanet identity certify%s --device %s --storage > certificate\n", networkArg(*network), dev.ID())
	fmt.Println("then copy the certificate file here and run:")
	fmt.Printf("  redundanet identity accept-certificate%s certificate\n", networkArg(*network))
	fmt.Println("With --storage alone this device holds no key of yours: it stores for the network and backs up nothing of its own. For one that also backs up its own files, add --with-key there, and encrypt this device's disk.")
	return nil
}

func identityCertify(args []string) error {
	fs := flag.NewFlagSet("identity certify", flag.ContinueOnError)
	dir, network := commonFlags(fs)
	deviceStr := fs.String("device", "", "the device key to certify, as printed by device-key")
	storage := fs.Bool("storage", false, "the device is a storage node: it stores for the network and holds no key of yours, so it backs up nothing of its own")
	withKey := fs.Bool("with-key", false, "with --storage: the storage node holds your key too, as your computers do, and backs up its own files; encrypt its disk")
	serial := fs.Uint64("serial", 0, "certificate serial for this member (default: seconds since 2026-01-01)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *network == "" || *deviceStr == "" {
		return errors.New("--network and --device are required")
	}
	if *withKey && !*storage {
		return errors.New("--with-key goes with --storage: a device that is no storage node holds your key always")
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
	if *serial == 0 {
		*serial = uint64(time.Since(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)).Seconds())
	}
	// What the device lacks travels as one file: the certificate, and the
	// member secret for a device that holds the key, which is every
	// device but a storage node made without it. The device seed stays
	// where it was made. With the secret in it the file is a secret until
	// the device has accepted it, and the message says so.
	roles, keyless := pairedRoles(*storage, *withKey)
	st, err := certifiedState(seed, *network, device, roles, *serial)
	if err != nil {
		return err
	}
	out, err := identity.Marshal(st)
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "certified device %s for member %s (%s)\n", device.Short(), st.Member.Short(), strings.Join(roles, ", "))
	if keyless {
		fmt.Fprintf(os.Stderr, "the output is the certificate of a storage node that holds no key of yours, and carries no secret: copy it to the node and accept it there. The node has to run %s or later\n", keylessRuns)
	} else {
		fmt.Fprintln(os.Stderr, "the output carries your member secret: copy it to the device over SSH, accept it there, then delete both copies")
	}
	_, err = os.Stdout.Write(out)
	return err
}

// pendingDeviceKey is this device's key before it has an identity: made
// once and kept in device-key.pending until a certificate arrives.
func pendingDeviceKey(d string) (*identity.DeviceKey, error) {
	path := filepath.Join(d, "device-key.pending")
	if _, err := os.Stat(identityPath(d)); err == nil {
		return nil, hasIdentity(identityPath(d))
	}
	if b, err := os.ReadFile(path); err == nil {
		return identity.DeviceKeyFromSeed(b)
	}
	dev, err := identity.NewDeviceKey()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(d, 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, dev.Seed(), 0o600); err != nil {
		return nil, err
	}
	return dev, nil
}

// acceptState checks an identity made for this device's pending key and
// writes it: the common end of accept-certificate and pair. It writes
// over none: a device that showed a pairing code and was then given its
// identity another way (the page's wizard, `node init`) keeps that one
// when the code is answered after all.
func acceptState(d, network string, dev *identity.DeviceKey, st *identity.State) error {
	if _, err := os.Stat(identityPath(d)); err == nil {
		return hasIdentity(identityPath(d))
	}
	if err := st.Certificate.Verify(); err != nil {
		return err
	}
	// The identity of a storage node that holds no key (RFC 0006) is
	// taken as its makers make it and no other way: with the word in its
	// certificate, which keeps an agent from before such a node from
	// taking the device for a whole one, and with no secret of the member
	// in it. A device does not become such a node by being handed the
	// secret all the same.
	if keylessNode(st) {
		if !st.Certificate.HasRole(identity.RoleKeyless) {
			return errors.New("the certificate has no client role and does not say keyless: no version of the agent makes one, and this device does not take it")
		}
		if st.MemberSecret != (identity.MemberSecret{}) {
			return errors.New("the identity is that of a storage node that holds no key, and it carries a secret of the member: this device does not take it")
		}
	}
	if st.Certificate.Certificate.Device != dev.ID() {
		return fmt.Errorf("the certificate is for device %s, this device is %s", st.Certificate.Certificate.Device.Short(), dev.ID().Short())
	}
	if st.Network != network || st.Certificate.Certificate.Network != network {
		return fmt.Errorf("the certificate is for network %q", st.Certificate.Certificate.Network)
	}
	st.DeviceSeed = dev.Seed()
	if err := identity.Save(identityPath(d), st, nil); err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(d, "device-key.pending"))
	if keylessNode(st) {
		if note := earlierAgentNote(d, versionOf); note != "" {
			fmt.Fprintln(os.Stderr, "note:", note)
		}
	}
	return nil
}

// earlierAgentNote says, for a device that has just become a storage node
// without the key, that the earlier agent kept beside the running one is
// from before such a node, when it is: that agent does not start on this
// identity, so the device cannot be put back to it. It is a note and no
// refusal. An earlier agent that is put back reads nothing wrongly: one
// from before the role refuses the certificate, and the one that knows
// the role and does not run it says so. The file is looked for beside the
// running program and where the service's own copy lives.
func earlierAgentNote(d string, ask func(ctx context.Context, exe string) (string, error)) string {
	var olds []string
	if exe, err := os.Executable(); err == nil {
		if exe, err = filepath.EvalSymlinks(exe); err == nil {
			olds = append(olds, exe+".old")
		}
	}
	if kept := filepath.Join(d, "bin", "redundanet.old"); !slices.Contains(olds, kept) {
		olds = append(olds, kept)
	}
	for _, old := range olds {
		if _, err := os.Stat(old); err != nil {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		v, err := ask(ctx, old)
		cancel()
		if err != nil {
			return fmt.Sprintf("the earlier agent kept beside this one, %s, did not say its version: if it is from before %s it does not run a storage node without the key, and this device cannot be put back to it", old, keylessRuns)
		}
		if v != "dev" && release.Less(v, keylessRuns) {
			return fmt.Sprintf("the earlier agent kept beside this one, %s, is %s, which is before %s: it does not run a storage node without the key, and this device cannot be put back to it", old, v, keylessRuns)
		}
	}
	return ""
}

// identityPair is the new device's side of pairing: a one-time code shown
// here, an existing device of the member certifies this one through it and
// hands over the identity and the network, so the phrase stays where it is.
func identityPair(args []string) error {
	fs := flag.NewFlagSet("identity pair", flag.ContinueOnError)
	dir, network := commonFlags(fs)
	wait := fs.Duration("wait", 10*time.Minute, "how long the code stays valid")
	codeFile := fs.String("code-file", "", "also write the code to this file, for a device whose code is read from a file rather than a screen; the same code is then shown again after a restart, until pairing completes")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *network == "" {
		return errors.New("--network is required")
	}
	d, err := dataDir(*dir)
	if err != nil {
		return err
	}
	dev, err := pendingDeviceKey(d)
	if err != nil {
		return err
	}
	l, err := pairingListener(d, *network, dev, *codeFile != "")
	if err != nil {
		return err
	}
	defer l.Close()
	if *codeFile != "" {
		if err := os.WriteFile(*codeFile, []byte(l.Code()+"\n"), 0o600); err != nil {
			return fmt.Errorf("writing the code file: %w", err)
		}
	}
	fmt.Printf("device key: %s\n\n", dev.ID())
	fmt.Println("On a device of yours that already has its identity, within", wait.String()+", run (on this network or anywhere: the hub relays the exchange when the two cannot reach each other):")
	fmt.Printf("  redundanet device pair%s\n", networkArg(*network))
	fmt.Println("add --storage there if this device contributes disk: it then holds no key of yours and backs up nothing of its own, unless you add --with-key too. It asks for this code, then for your phrase:")
	fmt.Printf("\n  %s\n\n", l.Code())
	fmt.Println("The code is for your eyes until the pairing is done. Waiting...")
	ctx, cancel := context.WithTimeout(context.Background(), *wait)
	defer cancel()
	offer, err := l.Wait(ctx)
	if err != nil {
		return fmt.Errorf("pairing did not complete: %w", err)
	}
	var st identity.State
	if err := identity.Unmarshal(offer.State, &st); err != nil {
		return fmt.Errorf("the offer did not carry an identity: %w", err)
	}
	if err := acceptState(d, *network, dev, &st); err != nil {
		return err
	}
	if *codeFile != "" {
		_ = os.Remove(*codeFile)
		_ = os.Remove(filepath.Join(d, pairingStateFile))
	}
	fmt.Printf("Identity written to %s\n", identityPath(d))
	printState(&st)
	if msg, err := joinFromOffer(d, *network, offer.Descriptor); err != nil {
		return err
	} else if msg != "" {
		fmt.Println(msg)
	}
	fmt.Printf("next: redundanet service install%s\n", networkArg(*network))
	return nil
}

// pairingStateFile keeps a code's secret and port between runs of
// `identity pair --code-file`: a device that shows its code in a file
// shows the same one after a restart, until pairing completes and the file
// goes. The secret stays in the data directory, as private as the pending
// device key beside it.
const pairingStateFile = "pairing.state"

type pairingState struct {
	Secret []byte `json:"secret"`
	Port   int    `json:"port"`
}

// pairingListener makes the code's listener: a fresh code, or with keep,
// the code kept from an earlier run when there is one and its port is
// still free, else a fresh one that is kept for the next run.
func pairingListener(d, network string, dev *identity.DeviceKey, keep bool) (*pairing.Listener, error) {
	relays := pairingRelays(d, network)
	if !keep {
		return pairing.Listen(network, dev, "", relays)
	}
	path := filepath.Join(d, pairingStateFile)
	if b, err := os.ReadFile(path); err == nil {
		var st pairingState
		if json.Unmarshal(b, &st) == nil && st.Port > 0 {
			// The port may still be closing from the previous run (Windows
			// keeps it a moment), so a few tries before the kept code is
			// given up for a new one.
			var lastErr error
			for attempt := 0; attempt < 8; attempt++ {
				if attempt > 0 {
					time.Sleep(500 * time.Millisecond)
				}
				l, err := pairing.Resume(network, dev, fmt.Sprintf(":%d", st.Port), relays, st.Secret)
				if err == nil {
					return l, nil
				}
				lastErr = err
			}
			fmt.Fprintf(os.Stderr, "the kept code's port %d is not available (%v); making a new code\n", st.Port, lastErr)
		}
	}
	l, err := pairing.Listen(network, dev, "", relays)
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(pairingState{Secret: l.Secret(), Port: l.Port()})
	if err == nil {
		err = os.WriteFile(path, b, 0o600)
	}
	if err != nil {
		_ = l.Close()
		return nil, fmt.Errorf("keeping the code for the next run: %w", err)
	}
	return l, nil
}

// pairingRelays is where the hubs relay a pairing for two devices that
// cannot reach each other: the status page URLs of the hubs in the manifest
// this device knows, fetched once from the built-in network if it has none
// yet. Empty when nothing is known: the code then works directly only.
func pairingRelays(d, network string) []string {
	m, err := membership.Open(membershipConfig(d, network))
	if err != nil {
		return nil
	}
	man := m.Manifest()
	if man == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		m.Refresh(ctx)
		cancel()
		man = m.Manifest()
	}
	if man == nil {
		return nil
	}
	var out []string
	for _, h := range man.Hubs {
		if u := strings.TrimRight(h.Status, "/"); u != "" {
			out = append(out, u)
		}
	}
	return out
}

// joinFromOffer joins the network a pairing offer names, or the built-in
// one when it names none and that is the network paired for. A descriptor
// that is the built-in one, from either source, is followed across releases
// like a seeded one; any other is pinned. The message says what happened,
// and is empty when there was no descriptor to join with.
//
// The descriptor an offer brings is held to the network paired for, which
// the identity this device just took is for: a device follows no network
// but the one its certificate names.
func joinFromOffer(d, network, offered string) (string, error) {
	var desc *membership.Descriptor
	var err error
	if offered != "" {
		if desc, err = membership.ParseDescriptor(offered); err != nil {
			return "", fmt.Errorf("the offer's network descriptor: %w", err)
		}
		if desc.Network != network {
			return "", fmt.Errorf("the offer's network descriptor is for the network %s, and the pairing is for %s: not joined", desc.Network, network)
		}
	} else if b, err := builtinDescriptor(); err == nil && b.Network == network {
		desc = b
	}
	if desc == nil {
		return "", nil
	}
	m, err := membership.Open(membership.Config{DataDir: d, Descriptor: desc, Version: version.Version, Log: quietLog()})
	if err != nil {
		return "", err
	}
	if version.Network != "" && (offered == "" || offered == version.Network) {
		_ = os.WriteFile(filepath.Join(d, builtinMarker), []byte(version.Network), 0o644)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	m.Refresh(ctx)
	ms := m.Status()
	if ms.LastError != "" {
		return fmt.Sprintf("joined %s, but the first manifest fetch failed: %s", desc.Network, ms.LastError), nil
	}
	return fmt.Sprintf("joined %s: manifest revision %d", ms.Network, ms.Revision), nil
}

func identityAcceptCertificate(args []string) error {
	fs := flag.NewFlagSet("identity accept-certificate", flag.ContinueOnError)
	dir, network := commonFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *network == "" || fs.NArg() != 1 {
		return errors.New("usage: identity accept-certificate [--network NAME] <file>")
	}
	d, err := dataDir(*dir)
	if err != nil {
		return err
	}
	seedBytes, err := os.ReadFile(filepath.Join(d, "device-key.pending"))
	if err != nil {
		return fmt.Errorf("no pending device key here; run identity device-key first (%w)", err)
	}
	dev, err := identity.DeviceKeyFromSeed(seedBytes)
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(fs.Arg(0))
	if err != nil {
		return err
	}
	var st identity.State
	if err := identity.Unmarshal(raw, &st); err != nil {
		return fmt.Errorf("certificate file: %w", err)
	}
	if err := acceptState(d, *network, dev, &st); err != nil {
		return err
	}
	fmt.Printf("Identity written to %s\n", identityPath(d))
	printState(&st)
	return nil
}

func loadState(path, network string) (*identity.State, error) {
	if network == "" {
		return nil, errors.New("--network is required")
	}
	sealed, err := identity.IsSealed(path)
	if err != nil {
		return nil, err
	}
	var pass []byte
	if sealed {
		if pass, err = readSecret("Passphrase: "); err != nil {
			return nil, err
		}
	}
	return identity.Load(path, network, pass)
}

func printState(st *identity.State) {
	dev, _ := st.Device()
	fmt.Printf("network:     %s\n", st.Network)
	fmt.Printf("member key:  %s\n", st.Member)
	fmt.Printf("member code: %s\n", identity.DisplayCode(st.Member))
	if dev != nil {
		fmt.Printf("device key:  %s\n", dev.ID())
	}
	fmt.Printf("roles:       %s\n", strings.Join(st.Certificate.Certificate.Roles, ", "))
	fmt.Printf("certified:   %s, serial %d\n", st.Certificate.Certificate.IssuedAt.UTC().Format(time.RFC3339), st.Certificate.Certificate.Serial)
	if keylessNode(st) {
		fmt.Println("key:         none. This storage node holds no key of its member: it stores and repairs for the network, and backs up nothing of its own")
	}
}

func printPhrase(words []string) {
	for i, w := range words {
		fmt.Printf("  %2d. %-12s", i+1, w)
		if i%3 == 2 {
			fmt.Println()
		}
	}
}

// confirmPhrase asks for three words at random positions, the RFC's check
// that the phrase was written down.
func confirmPhrase(words []string) error {
	in := stdin
	for _, i := range threeIndices(len(words)) {
		for attempt := 0; ; attempt++ {
			fmt.Printf("Word %d: ", i+1)
			line, err := in.ReadString('\n')
			if err != nil && line == "" {
				return errors.New("no input")
			}
			if strings.TrimSpace(strings.ToLower(line)) == words[i] {
				break
			}
			if attempt == 2 {
				return errors.New("the phrase was not confirmed; nothing was written, run init again")
			}
			fmt.Println("That is not the word. Look at what you wrote down.")
		}
	}
	return nil
}

func threeIndices(n int) []int {
	seen := map[int]bool{}
	var out []int
	for len(out) < 3 {
		v, _ := rand.Int(rand.Reader, big.NewInt(int64(n)))
		i := int(v.Int64())
		if !seen[i] {
			seen[i] = true
			out = append(out, i)
		}
	}
	return out
}

func readPhrase() (identity.Seed, error) {
	line, err := readSecret("Recovery phrase (12 words): ")
	if err != nil {
		return identity.Seed{}, err
	}
	return identity.ParsePhrase(strings.Fields(string(line)))
}

func readNewPassphrase() ([]byte, error) {
	a, err := readSecret("New passphrase: ")
	if err != nil {
		return nil, err
	}
	b, err := readSecret("Again: ")
	if err != nil {
		return nil, err
	}
	if string(a) != string(b) {
		return nil, errors.New("the passphrases differ")
	}
	if len(a) == 0 {
		return nil, errors.New("empty passphrase; omit --passphrase for an unsealed file")
	}
	return a, nil
}

// readSecret reads a line without echo on a terminal, and plainly from a pipe.
func readSecret(prompt string) ([]byte, error) {
	fmt.Fprint(os.Stderr, prompt)
	if term.IsTerminal(int(os.Stdin.Fd())) {
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		return b, err
	}
	line, err := stdin.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return []byte(strings.TrimRight(line, "\r\n")), nil
}

// stdin is the one buffered reader of the input for answers read a line
// at a time, so two answers piped in one after the other both arrive.
var stdin = bufio.NewReader(os.Stdin)

// readLine asks for one line that is not a secret from the person typing.
func readLine(prompt string) (string, error) {
	fmt.Fprint(os.Stderr, prompt)
	line, err := stdin.ReadString('\n')
	if err != nil && !(errors.Is(err, io.EOF) && line != "") {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/api"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/jobs"
	"github.com/adefilippo83/redundanet/agent/internal/node"
	"github.com/adefilippo83/redundanet/agent/internal/pairing"
	"github.com/adefilippo83/redundanet/agent/internal/reset"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// `identity drop-key`, on a storage node `sudo redundanet3 node drop-key`
// (RFC 0006, step 4): a storage node that holds its member's key goes on
// without it. It keeps its device key, and with it its place in the
// manifest and the shares it stores; it is given a certificate with the
// roles storage and keyless for that key by a computer of the member,
// which has the phrase, and its identity file is written again with no
// secret of the member in it.
//
// It is the one command that writes an identity over another, and it is
// held to that one change (withoutKey). Nothing goes the other way: a
// node without the key is given it by a reset and a new start.
//
// The command writes the identity and a note beside it. The agent, at
// its next start, finds the note and removes what a device with the key
// left in the data directory (finishWithoutKey): that is done in one
// place, by the program that is about to open those files.

// keyDroppedFile is the note that the identity was written again without
// the key and that what a device with the key kept is still there.
const keyDroppedFile = "key-dropped"

func identityDropKey(args []string) error {
	fs := flag.NewFlagSet("identity drop-key", flag.ContinueOnError)
	dir, network := commonFlags(fs)
	wait := fs.Duration("wait", 10*time.Minute, "how long the code stays valid")
	codeFile := fs.String("code-file", "", "also write the code to this file; the same code is then shown again after a restart, until the change is made")
	yes := fs.Bool("yes", false, "do not ask")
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
	if sealed, err := identity.IsSealed(path); err != nil {
		return fmt.Errorf("this device has no identity to write again: %w", err)
	} else if sealed {
		return errors.New("this identity is sealed with a passphrase, which a storage node's is not: it is not written again in place. `redundanet reset` and a new pairing make the device a storage node without the key")
	}
	st, err := identity.Load(path, *network, nil)
	if err != nil {
		return err
	}
	if err := holdsKeyAsNode(st); err != nil {
		return err
	}
	dev, err := st.Device()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), *wait)
	defer cancel()
	if err := nothingOfTheKeyInUse(ctx, *dir, dev.ID()); err != nil {
		return err
	}
	fmt.Println("This storage node goes on without your key.")
	fmt.Println("  It keeps its device key, its place in the manifest and every share it stores.")
	fmt.Println("  It backs up nothing from then on. What it backed up stays on the network as it is now, and your other devices restore it: this node does not.")
	fmt.Println("  Nothing prunes those backups any more and no command removes them later: they go on counting against your allocation.")
	fmt.Println("  Its backup settings, its local database and its S3 interface go from", d+".")
	fmt.Println("  It is not undone in place: a node is given the key again by a reset and a new pairing.")
	fmt.Println("The key was on this disk until now. This takes it from the identity file, not from a copy that was made before.")
	fmt.Println("Look at the hub's page first. It says which version the hub runs, and a hub from before this change says none: such a hub takes this node for gone each time it is off its channel, and has what it stores repaired onto other servers.")
	if err := confirmDropKey(*yes); err != nil {
		return err
	}
	l, err := pairingListener(d, *network, dev, *codeFile != "")
	if err != nil {
		return err
	}
	defer l.Close()
	var next *identity.State
	l.Again(&st.Certificate, takeWithoutKey(d, *network, st, &next))
	if *codeFile != "" {
		if err := os.WriteFile(*codeFile, []byte(l.Code()+"\n"), 0o600); err != nil {
			return fmt.Errorf("writing the code file: %w", err)
		}
	}
	fmt.Println()
	fmt.Println("On a computer of yours that holds the key, within", wait.String()+", run:")
	fmt.Printf("  redundanet device pair --storage%s\n", networkArg(*network))
	fmt.Println("It asks for this code, then for your recovery phrase, and revokes the certificate this node has now:")
	fmt.Printf("\n  %s\n\n", l.Code())
	fmt.Println("The code is for your eyes until the change is made. Waiting...")
	if _, err := l.Wait(ctx); err != nil {
		var refused *pairing.NotTaken
		if errors.As(err, &refused) {
			return fmt.Errorf("the identity that was offered is not taken, and this node is as it was: %w", err)
		}
		return fmt.Errorf("the change was not made, and this node is as it was: %w", err)
	}
	if *codeFile != "" {
		_ = os.Remove(*codeFile)
		_ = os.Remove(filepath.Join(d, pairingStateFile))
	}
	fmt.Printf("Identity written again to %s\n", path)
	printState(next)
	fmt.Println("At its next start the agent removes what this node kept as a device with the key: until then that is still in", d+".")
	fmt.Println("`sudo redundanet3 node drop-key` starts the service again by itself. Run otherwise, start the agent again now.")
	return nil
}

// takeWithoutKey is what the node does with the identity it is offered,
// before it confirms the exchange: the computer that offered it revokes
// the certificate the node had on that confirmation, so the new identity
// is in the file by then. An offer that is not the one change is refused
// and nothing is written.
func takeWithoutKey(d, network string, has *identity.State, next **identity.State) func(*pairing.Offer) error {
	return func(offer *pairing.Offer) error {
		var offered identity.State
		if err := identity.Unmarshal(offer.State, &offered); err != nil {
			return fmt.Errorf("the offer did not carry an identity: %w", err)
		}
		n, err := withoutKey(has, network, &offered)
		if err != nil {
			return err
		}
		// The note first: an agent that starts on the new identity finds
		// it, and one that starts on the old one drops it.
		note := fmt.Sprintf("the certificate before: serial %d\n", has.Certificate.Certificate.Serial)
		if err := os.WriteFile(filepath.Join(d, keyDroppedFile), []byte(note), 0o600); err != nil {
			return err
		}
		if err := identity.Save(identityPath(d), n, nil); err != nil {
			return err
		}
		*next = n
		return nil
	}
}

// confirmDropKey asks before the code is shown.
func confirmDropKey(yes bool) error {
	if yes {
		return nil
	}
	answer, err := readLine("Type yes to go on: ")
	if err != nil {
		return err
	}
	if strings.TrimSpace(answer) != "yes" {
		return errors.New("nothing was changed")
	}
	return nil
}

// holdsKeyAsNode says whether an identity is one that goes on without
// the key: a storage node's that holds it. A device that is no storage
// node keeps the key, since backing up is what it is for; a seat and a
// hub have none to give up; a node without the key has done it.
func holdsKeyAsNode(st *identity.State) error {
	c := &st.Certificate
	switch {
	case c.Seat():
		return errors.New("this device runs on a seat: it holds no key of the member")
	case c.HasRole(identity.RoleHub):
		return errors.New("this device is a hub: its identity is not written again in place")
	case keylessNode(st):
		return errors.New("this device is a storage node that holds no key of its member already")
	case !c.HasRole(identity.RoleStorage):
		return errors.New("this device is no storage node: it backs up with your key and keeps it. A storage node is what goes on without it")
	case c.Certificate.Serial == 0:
		return errors.New("this device's certificate is of serial 0, which a revocation cannot name alone: `redundanet reset` (on a storage node `sudo redundanet3 node reset`) and a new pairing make it a storage node without the key")
	}
	return nil
}

// nothingOfTheKeyInUse asks the agent that runs here whether this node
// keeps a bucket or has seats, and refuses the change while it does: a
// bucket is kept by a device that holds the key, and a seat is answered
// by one. Only the running agent can say, since a bucket is in the
// device's root on the network, so without an agent the change is not
// begun.
func nothingOfTheKeyInUse(ctx context.Context, dir string, device identity.Key) error {
	c, err := localClient(dir)
	if err != nil {
		return fmt.Errorf("no agent runs here to say whether this node keeps a bucket or has seats (%v): start it, then run this again", err)
	}
	return keyInUseOf(ctx, apiAsked{c}, device)
}

// asked is what nothingOfTheKeyInUse needs of the local API.
type asked interface {
	RestoreListing(ctx context.Context) (devices []restoreOf, answered, servers int, err error)
	Seats(ctx context.Context) (*api.SeatsList, error)
}

// restoreOf is one device of the member in a restore's listing: its key,
// the sets its root names, and why its index did not read.
type restoreOf struct {
	Device identity.Key
	Sets   []string
	Err    string
}

type apiAsked struct{ c *api.Client }

func (a apiAsked) Seats(ctx context.Context) (*api.SeatsList, error) { return a.c.Seats(ctx) }

func (a apiAsked) RestoreListing(ctx context.Context) ([]restoreOf, int, int, error) {
	l, err := a.c.RestoreList(ctx)
	if err != nil {
		return nil, 0, 0, err
	}
	var out []restoreOf
	for _, d := range l.Devices {
		r := restoreOf{Device: d.Device, Err: d.Err}
		if d.Index != nil {
			for i := range d.Index.Snapshots {
				r.Sets = append(r.Sets, d.Index.Snapshots[i].Set)
			}
		}
		out = append(out, r)
	}
	return out, l.Answered, l.Servers, nil
}

func keyInUseOf(ctx context.Context, a asked, device identity.Key) error {
	devices, answered, servers, err := a.RestoreListing(ctx)
	if err != nil {
		return fmt.Errorf("what this node keeps on the network could not be read: %w", err)
	}
	if servers == 0 || answered < servers/2+1 {
		return fmt.Errorf("%d of %d storage servers answered, too few to say whether this node keeps a bucket: try again when more are reached", answered, servers)
	}
	for _, d := range devices {
		if d.Device != device {
			continue
		}
		if d.Err != "" {
			return fmt.Errorf("this node's own index could not be read, so whether it keeps a bucket is not known: %s", d.Err)
		}
		buckets := map[string]bool{}
		for _, set := range d.Sets {
			if snapshot.IsBucketSet(set) && !snapshot.IsHiddenSet(set) {
				buckets[strings.TrimPrefix(set, snapshot.BucketSetPrefix)] = true
			}
		}
		if len(buckets) > 0 {
			var names []string
			for b := range buckets {
				names = append(names, b)
			}
			sort.Strings(names)
			return fmt.Errorf("this node keeps %d bucket(s): %s. A bucket is kept by a device that holds the key: take each over on another device of yours (`redundanet s3 copy NAME NAME --device` with this node's key), delete it here with the tool that uses it, then run this again", len(names), strings.Join(names, ", "))
		}
	}
	seats, err := a.Seats(ctx)
	if err != nil {
		return fmt.Errorf("the book of seats could not be asked for: %w", err)
	}
	if seats.Error != "" {
		return fmt.Errorf("the book of seats does not read, so whether this node has seats is not known: %s", seats.Error)
	}
	live := 0
	for _, s := range seats.Seats {
		if s.Ended.IsZero() {
			live++
		}
	}
	if live > 0 {
		return fmt.Errorf("this node has %d seat(s) that are not ended. A seat is answered by a device that holds the key: end them (`redundanet seats end`, `redundanet seats revoke`), then run this again", live)
	}
	return nil
}

// withoutKey is the one place an identity is written over another: it
// answers the identity a storage node goes on with when it gives up its
// member's key, or why what was offered is not that. The new identity is
// the old one in everything but two things: the certificate, which is
// one for the same device key, member and network, with the roles storage
// and keyless and no other and with another serial; and the member's
// secret, which is not there. It gives the device nothing it did not
// have, and nothing offered is taken beyond the certificate.
func withoutKey(has *identity.State, network string, offered *identity.State) (*identity.State, error) {
	if err := holdsKeyAsNode(has); err != nil {
		return nil, err
	}
	if err := offered.Certificate.Verify(); err != nil {
		return nil, err
	}
	was, c := has.Certificate.Certificate, offered.Certificate.Certificate
	switch {
	case has.Network != network || was.Network != network:
		return nil, fmt.Errorf("this device's identity is for network %q", was.Network)
	case offered.Network != network || c.Network != network:
		return nil, fmt.Errorf("the certificate is for network %q", c.Network)
	case c.Device != was.Device:
		return nil, fmt.Errorf("the certificate is for device %s, this device is %s", c.Device.Short(), was.Device.Short())
	case c.Member != was.Member || offered.Member != has.Member || has.Member != was.Member:
		return nil, errors.New("the certificate was made by another member than this device's: it is not taken")
	case len(c.Roles) != 2 || !offered.Certificate.HasRole(identity.RoleStorage) || !offered.Certificate.HasRole(identity.RoleKeyless):
		return nil, fmt.Errorf("the certificate has the roles %s: a storage node that gives up the key takes one with storage and keyless, and no other", strings.Join(c.Roles, ", "))
	case offered.MemberSecret != (identity.MemberSecret{}):
		return nil, errors.New("the identity that was offered carries a secret of the member: this device does not take it")
	case c.Serial == was.Serial || c.Serial == 0:
		return nil, errors.New("the certificate has the serial of the one this device has, or none: a revocation could not end the old one alone")
	}
	return &identity.State{Network: has.Network, Member: has.Member, DeviceSeed: has.DeviceSeed, Certificate: offered.Certificate}, nil
}

// finishWithoutKey is what the agent does at its start when the note is
// there. On an identity without the key it removes from the data
// directory everything a device with the key left (internal/reset says
// what stays), and keeps the two caps on the device's traffic, which a
// node without the key has too. On an identity with the key the note is
// one the change left when it did not write the identity: it goes, and
// nothing else. keep names what the agent was told to hold in the data
// directory beside the list: its store, when that is there.
func finishWithoutKey(dir string, st *identity.State, log *slog.Logger, keep ...string) error {
	note := filepath.Join(dir, keyDroppedFile)
	if _, err := os.Stat(note); err != nil {
		return nil
	}
	if !keylessNode(st) {
		log.Warn("a note says this device gave up its member's key, and its identity holds it: the note is removed and nothing else")
		return os.Remove(note)
	}
	var up, down int
	if f, err := jobs.Load(dir); err == nil {
		up, down = f.UploadKBps, f.DownloadKBps
	}
	removed, err := reset.ClearKey(dir, append(keep, keyDroppedFile)...)
	if err != nil {
		return fmt.Errorf("this device gave up its member's key, and what it kept with the key was not all removed from %s (%d entries were): %w", dir, len(removed), err)
	}
	if up != 0 || down != 0 {
		// As the node itself sets them (nodeLimits): the file a device
		// without settings has, with the two caps.
		f, err := jobs.Load(dir)
		if err == nil {
			f.UploadKBps, f.DownloadKBps = up, down
			err = f.Save(dir)
		}
		if err != nil {
			log.Warn("the caps on this device's traffic were not kept", "err", err)
		}
	}
	if err := os.Remove(note); err != nil {
		return err
	}
	log.Info("this device gave up its member's key: what it kept as a device with the key is removed", "entries", len(removed))
	return nil
}

// nodeDropKey is `identity drop-key` for a storage node, run by root: the
// service user makes the change, and the service is started again so
// that the agent finishes it.
func nodeDropKey(args []string) error {
	fs := flag.NewFlagSet("node drop-key", flag.ContinueOnError)
	yes := fs.Bool("yes", false, "do not ask")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := needRoot(); err != nil {
		return err
	}
	cfg := nodeConfig()
	st := node.Inspect(cfg)
	if !st.Installed {
		return errors.New("node drop-key: this machine is not laid out as a storage node (sudo redundanet3 node status); elsewhere the command is `redundanet identity drop-key`")
	}
	network := st.Env["NETWORK"]
	if network == "" {
		network = defaultNetwork()
	}
	run := []string{"identity", "drop-key", "--network", network, "--data-dir", node.DataDir}
	if *yes {
		run = append(run, "--yes")
	}
	if err := asServiceUser(filepath.Join(node.DataDir, "bin", "redundanet"), run...); err != nil {
		return err
	}
	if _, err := cfg.Run("systemctl", "restart", node.UnitName); err != nil {
		return fmt.Errorf("the identity is written again, and the service was not started again: %w. Start it: sudo systemctl restart %s", err, node.UnitName)
	}
	fmt.Println("the service runs again, as a storage node that holds no key: sudo redundanet3 node status")
	return nil
}

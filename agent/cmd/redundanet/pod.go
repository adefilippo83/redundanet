package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/enrol"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/membership"
	"github.com/adefilippo83/redundanet/agent/internal/release"
	"github.com/adefilippo83/redundanet/agent/internal/seat"
	"github.com/adefilippo83/redundanet/agent/internal/version"
)

// runPod is `redundanet pod`: the agent as a container runs it, and what
// the image starts. A container has no installer, no service manager and
// often no terminal, so what those do for a laptop is done here, at every
// start, and then the agent takes this process's place:
//
//   - The network, when it is not the one built in: --join DESCRIPTOR is
//     taken once, by a volume that has joined none. It is never taken
//     again: a descriptor given at every start would put back, at every
//     start, the operator keys of the day it was written.
//   - The identity, where nobody types: --phrase-file FILE makes this
//     device one more device of the member whose phrase the file holds,
//     once, when the volume has no identity. While that file is not
//     there the container waits for it (podAwaitPhrase), and does not
//     end. Without the flag the agent waits,
//     as it does on a laptop, for `redundanet identity pair` or `identity
//     init --from-phrase` run in the container from a terminal: a pairing
//     code is shown there and not in the log, which more people read.
//   - A seat that ends (RFC 0007): --seat-from ADDRESS with --issuer KEY
//     has a device that has no identity make a key and ask that issuer
//     for its seat, and wait while the issuer does not answer. The three
//     flags are the agent's too, which asks again at half of the seat's
//     life, so they are read here and given to it as they are.
//   - The seats of a device that keeps buckets for devices that come and
//     go (RFC 0005): --seats N, with --phrase-file, makes seats until the
//     device has N that are free, at every start where the phrase file is
//     there. Seats are made with the phrase and with nothing else, so at
//     a start without the file none is made, and the device goes on with
//     the ones it has.
//   - The agent's own copy. An agent updates itself by replacing the file
//     it runs from, and an image's file is the image's. So the device
//     keeps its copy on its volume, DATA/bin/redundanet, put there from
//     the image the first time and again when the image's is the later
//     one, and that copy is what runs. With --no-update the image's runs
//     and nothing is copied, for whoever pins the image; it refuses a
//     volume whose copy is the later one, since a device is not put back
//     to an earlier agent without a word.
//   - A place for temporary files, which an empty image does not have:
//     DATA/tmp, when the container has no other.
//
// Before any of it the container takes the volume for itself, and waits
// while another container has it (podLock): a device is one agent.
//
// Every other argument is the agent's and is given to it as it is.
func runPod(args []string) error {
	p, err := splitPodArgs(args)
	if err != nil {
		return err
	}
	d, err := dataDir(p.dir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(d, 0o700); err != nil {
		return fmt.Errorf("pod: the device's volume: %w", err)
	}
	lg := slog.New(slog.NewTextHandler(os.Stderr, nil))
	// Before anything on the volume is read or changed.
	if err := podLock(d, lg); err != nil {
		return err
	}
	if p.join != "" {
		if err := podJoin(d, p.join, lg); err != nil {
			return err
		}
	}
	network := p.network
	if network == "" {
		network = networkOf(d)
	}
	if network == "" {
		return errors.New("this build has no network built in: --join DESCRIPTOR names the one to join")
	}
	if _, err := os.Stat(identityPath(d)); p.from != nil && (err == nil || errors.Is(err, os.ErrNotExist)) {
		// A seat that ends: asked of its issuer at a start where the
		// device has no identity, and held to that issuer at every
		// other.
		if err := podSeatFrom(d, network, p.from, lg); err != nil {
			return err
		}
	} else if p.seatFile != "" && (err == nil || errors.Is(err, os.ErrNotExist)) {
		// A seat: taken at a start where the device has no identity, and
		// held to at every other.
		if err := podSeat(d, network, p.seatFile, lg); err != nil {
			return err
		}
	} else if errors.Is(err, os.ErrNotExist) {
		if p.phraseFile != "" {
			made, err := podAwaitPhrase(d, p.phraseFile, lg)
			if err != nil {
				return err
			}
			if !made {
				if err := podIdentity(d, network, p.phraseFile, p.seats > 0, lg); err != nil {
					return err
				}
			}
		} else {
			const how = "this device has no identity yet, and the agent waits for one. From a terminal, in this container: `redundanet identity pair` shows a code for a device of yours that has its identity, and `redundanet identity init --from-phrase` asks for your phrase"
			if host, err := os.Hostname(); err == nil && os.Getenv("KUBERNETES_SERVICE_HOST") != "" {
				lg.Info(how, "kubernetes", "kubectl exec -it "+host+" -c CONTAINER -- redundanet identity pair")
			} else {
				lg.Info(how)
			}
		}
	} else if err != nil {
		return err
	}
	if p.seats > 0 {
		podSeats(d, network, p.phraseFile, p.seats, lg)
	}
	bin, err := podBinary(d, p.noUpdate, lg)
	if err != nil {
		return err
	}
	argv := []string{bin, "agent", "--data-dir", d}
	if p.network != "" {
		argv = append(argv, "--network", p.network)
	}
	if p.noUpdate {
		argv = append(argv, "--no-update")
	}
	argv = append(argv, p.agent...)
	return podExec(bin, argv, podEnv(d, os.Environ(), lg))
}

// podArgs is the command line of `pod`: its own flags, the three it
// shares with the agent, and every other argument, which is the agent's.
type podArgs struct {
	dir, network     string
	join, phraseFile string
	// seatFile is the file of the seat this device takes (RFC 0005).
	seatFile string
	// from is the issuer this device asks for a seat that ends (RFC
	// 0007): --seat-from, --issuer and --seat-token, which stay among
	// the agent's arguments too.
	from *seatFrom
	// seats is how many free seats the device is to have (--seats).
	seats    int
	noUpdate bool
	agent    []string
}

// splitPodArgs takes `pod`'s flags out of a command line and leaves the
// rest for the agent, so a flag the agent gains later needs nothing here.
// A flag may come as --name value or --name=value.
func splitPodArgs(args []string) (podArgs, error) {
	var p podArgs
	seats := ""
	values := map[string]*string{"data-dir": &p.dir, "network": &p.network, "join": &p.join, "phrase-file": &p.phraseFile, "seat-file": &p.seatFile, "seats": &seats}
	// The agent's own, read here too and left to it.
	var seatAddr, seatIssuer, seatToken string
	shared := map[string]*string{"seat-from": &seatAddr, "issuer": &seatIssuer, "seat-token": &seatToken}
	for i := 0; i < len(args); i++ {
		a := args[i]
		name, value, has := "", "", false
		if strings.HasPrefix(a, "-") && a != "-" && a != "--" {
			name = strings.TrimPrefix(strings.TrimPrefix(a, "-"), "-")
			if eq := strings.IndexByte(name, '='); eq >= 0 {
				name, value, has = name[:eq], name[eq+1:], true
			}
		}
		switch {
		case values[name] != nil || shared[name] != nil:
			if !has {
				if i+1 >= len(args) {
					return p, fmt.Errorf("pod: --%s needs a value", name)
				}
				i++
				value = args[i]
			}
			if value == "" {
				return p, fmt.Errorf("pod: --%s needs a value", name)
			}
			if shared[name] != nil {
				*shared[name] = value
				p.agent = append(p.agent, "--"+name+"="+value)
				continue
			}
			*values[name] = value
		case name == "no-update":
			p.noUpdate = true
			if has {
				b, err := strconv.ParseBool(value)
				if err != nil {
					return p, fmt.Errorf("pod: --no-update=%s is neither true nor false", value)
				}
				p.noUpdate = b
			}
		case name == "probation" || name == "probation-peers":
			// The agent gives these to the candidate of an update, which
			// it runs as `agent`: nobody starts a container as one.
			return p, fmt.Errorf("pod: --%s is the agent's own, for the candidate of an update", name)
		default:
			p.agent = append(p.agent, a)
		}
	}
	from, err := parseSeatFrom(seatAddr, seatIssuer, seatToken)
	if err != nil {
		return p, fmt.Errorf("pod: %w", err)
	}
	if p.from = from; from != nil && (p.seatFile != "" || p.phraseFile != "") {
		return p, errors.New("pod: --seat-from with --seat-file or --phrase-file is two identities: a device that asks an issuer for its seat holds no key of the member, and is given no seat ahead")
	}
	if p.seatFile != "" && p.phraseFile != "" {
		return p, errors.New("pod: --seat-file and --phrase-file are two identities: a device that takes a seat holds no key of the member, and is given no phrase")
	}
	if seats != "" {
		n, err := strconv.Atoi(seats)
		if err != nil || n < 1 || n > seat.MaxSeats {
			return p, fmt.Errorf("pod: --seats is how many free seats the device is to have, 1 to %d", seat.MaxSeats)
		}
		if p.phraseFile == "" {
			return p, errors.New("pod: --seats needs --phrase-file: a seat is made with the phrase")
		}
		p.seats = n
	}
	return p, nil
}

// podJoin takes a network's descriptor on a volume that has joined none.
// On one that has joined that network it does nothing, and on one that
// has joined another it refuses.
func podJoin(d, text string, lg *slog.Logger) error {
	text = strings.TrimSpace(text)
	if enrol.IsInvite(text) {
		return errors.New("pod: --join takes a network's descriptor, and this is an invite: a device that joins by invite asks for its place, which a container does not do yet")
	}
	desc, err := membership.ParseDescriptor(text)
	if err != nil {
		return fmt.Errorf("pod: --join: %w", err)
	}
	have, err := membership.LoadDescriptor(filepath.Join(d, membership.DescriptorFile))
	switch {
	case err == nil && have.Network == desc.Network:
		return nil
	case err == nil:
		return fmt.Errorf("pod: this device's volume has joined %q, and --join names %q: a device belongs to one network", have.Network, desc.Network)
	case !errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("pod: the network this device's volume has joined does not read: %w", err)
	}
	st, err := anchorNetwork(d, desc, false)
	if err != nil {
		return err
	}
	if st.LastError != "" {
		lg.Warn("the network's descriptor is saved, and its member list could not be fetched yet; the agent fetches it again", "network", desc.Network, "err", st.LastError)
		return nil
	}
	lg.Info("joined the network", "network", st.Network, "revision", st.Revision, "members", st.Members, "hubs", st.Hubs)
	return nil
}

// podPhraseEvery is how often a container that waits for its phrase
// file looks again.
var podPhraseEvery = 2 * time.Second

// podAwaitPhrase waits while the device has no identity and the phrase
// file is not there, and says which of the two came: made is true when
// the device was given its identity another way meanwhile. A container
// that ended here instead would be started again and again, and that is
// the state of a device restored without its phrase: the Secret that
// held it was deleted after the first start, as it should be. The file
// is looked for again because a cluster puts a Secret made later into a
// volume that is already mounted.
func podAwaitPhrase(d, file string, lg *slog.Logger) (made bool, err error) {
	for said := false; ; {
		if _, err := os.Stat(identityPath(d)); err == nil {
			return true, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
		if _, err := os.Stat(file); err == nil {
			return false, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			// A file that is there and does not read is a mistake to
			// say, and no state to wait in.
			return false, nil
		}
		if !said {
			said = true
			const how = "this device has no identity, and the phrase file is not there: the container waits for the file, or for an identity given from a terminal in this container, where `redundanet identity pair` shows a code for a device of yours that has its identity and `redundanet identity init --from-phrase` asks for your phrase. The agent is not running meanwhile"
			if host, err := os.Hostname(); err == nil && os.Getenv("KUBERNETES_SERVICE_HOST") != "" {
				lg.Warn(how, "file", file, "kubernetes", "kubectl exec -it "+host+" -c CONTAINER -- redundanet identity pair")
			} else {
				lg.Warn(how, "file", file)
			}
		}
		time.Sleep(podPhraseEvery)
	}
}

// podIdentity makes this device one more device of the member whose
// phrase a file holds, as `identity init --from-phrase` does of a phrase
// typed. Nothing of the phrase is logged, and an error names the file and
// never a word of it.
func podIdentity(d, network, file string, seats bool, lg *slog.Logger) error {
	b, err := os.ReadFile(file)
	if err != nil {
		return fmt.Errorf("pod: this device has no identity, and the phrase file does not read: %w", err)
	}
	seed, err := identity.ParsePhrase(strings.Fields(string(b)))
	for i := range b {
		b[i] = 0
	}
	if err != nil {
		return fmt.Errorf("pod: the phrase in %s: %w", file, err)
	}
	defer seed.Zero()
	st, err := createIdentity(d, network, seed, false, restoreSerial(), nil)
	if err != nil {
		return err
	}
	// With --seats the file is read at every start while it is there
	// (podSeats), so nothing is said here of its being read no more.
	said := "this device has its identity, made from the member's phrase. The phrase is not read again: it need not stay where this container can read it"
	if seats {
		said = "this device has its identity, made from the member's phrase. For the identity the phrase is not read again; with --seats it is read at each start while the file is there, to make the seats that are missing"
	}
	lg.Info(said, "network", network, "member", identity.DisplayCode(st.Member), "device", st.Certificate.Certificate.Device.String())
	return nil
}

// podSeat gives a device the seat a file holds (RFC 0005), as `identity
// take` does of a seat on its input. While the device has no identity
// and the file is not there the container waits, as it does for a
// phrase file: a cluster puts a Secret made later into a volume that is
// mounted. A device that has its identity keeps it: where the file is
// there and holds another seat than the one the device runs on, the
// start stops, because a device that takes a seat starts with an empty
// data directory, and the agent would otherwise go on with a seat that
// was replaced. Nothing of the seat is logged, and an error names the
// file and never a part of its text.
func podSeat(d, network, file string, lg *slog.Logger) error {
	read := func() (*seat.Seat, error) {
		f, err := os.Open(file)
		if err != nil {
			return nil, err
		}
		raw, err := io.ReadAll(io.LimitReader(f, seatTextMax))
		_ = f.Close()
		if err != nil {
			return nil, err
		}
		s, err := oneSeat(raw)
		if err != nil {
			return nil, fmt.Errorf("the seat in %s: %w", file, err)
		}
		return s, nil
	}
	for said := false; ; {
		_, err := os.Stat(identityPath(d))
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if _, ferr := os.Stat(file); errors.Is(ferr, os.ErrNotExist) {
			if !said {
				said = true
				lg.Warn("this device has no identity, and the seat file is not there: the container waits for the file. A seat is lent by the device that keeps the bucket, with redundanet seats lend, and its output is what the file holds", "file", file)
			}
			time.Sleep(podPhraseEvery)
			continue
		}
		s, err := read()
		if err != nil {
			return fmt.Errorf("pod: this device has no identity, and it was given no seat: %w", err)
		}
		st, err := takeSeat(d, network, s)
		if err != nil {
			return fmt.Errorf("pod: the seat in %s was not taken: %w", file, err)
		}
		lg.Info("this device runs on a seat: it holds no key of the member, and reads and writes the buckets the seat was lent with",
			"network", network, "member", identity.DisplayCode(st.Member), "device", st.Certificate.Certificate.Device.Short(), "made_by", s.Keeper.Short())
		return nil
	}
	// The device has its identity. It is held to the seat in the file.
	st, err := identity.Load(identityPath(d), network, nil)
	if err != nil {
		return fmt.Errorf("pod: --seat-file was given, and this device's identity does not read: %w", err)
	}
	if !st.Certificate.Seat() {
		return errors.New("pod: --seat-file was given, and this device has an identity that is no seat's: an identity is not replaced in place, and a device that takes a seat starts with an empty data directory")
	}
	s, err := read()
	if errors.Is(err, os.ErrNotExist) {
		lg.Info("the seat file is not there, and this device has the seat it took at an earlier start: it goes on with it", "device", st.Certificate.Certificate.Device.Short())
		return nil
	}
	if err != nil {
		return fmt.Errorf("pod: this device runs on a seat, and the seat file does not say whether it is still that one: %w", err)
	}
	if s.Device() != st.Certificate.Certificate.Device {
		return fmt.Errorf("pod: the seat in %s is not the one this device runs on (%s): the seats were changed. A device that takes a seat starts with an empty data directory: give this container a new volume, or remove this one's", file, st.Certificate.Certificate.Device.Short())
	}
	return nil
}

// podSeats makes seats until the device has n that are free, with the
// phrase a file holds, as `seats make` does of a phrase typed. It is run
// before the agent, which is the book's one writer once it runs: the
// container has the volume to itself by then (podLock).
//
// Nothing here stops the container. A device that keeps buckets goes on
// keeping them when its seats could not be made: the log says why, and
// the seats it has are the ones it lends. Nothing of the phrase and
// nothing of a seat is logged.
func podSeats(d, network, file string, n int, lg *slog.Logger) {
	b, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		lg.Info("the phrase file is not there, so no seat is made at this start: a seat is made with the phrase. The device lends the seats it has", "file", file)
		return
	}
	if err != nil {
		lg.Error("the phrase file does not read, so no seat is made at this start", "file", file, "err", err)
		return
	}
	seed, err := identity.ParsePhrase(strings.Fields(string(b)))
	for i := range b {
		b[i] = 0
	}
	if err != nil {
		lg.Error("the phrase file holds no phrase, so no seat is made at this start", "file", file, "err", err)
		return
	}
	defer seed.Zero()
	// No passphrase is asked for: nobody types in a container.
	st, err := identity.Load(identityPath(d), network, nil)
	if err != nil {
		lg.Error("this device's identity does not read, so no seat is made at this start", "err", err)
		return
	}
	switch {
	case st.Certificate.Seat():
		lg.Error("this device is a seat itself, and a seat makes no seats (--seats)")
		return
	case seed.MemberKey() != st.Member:
		lg.Error("the phrase in the file is another member's than this device's, so no seat is made at this start", "file", file, "member", st.Member.Short())
		return
	}
	self := seat.Self{Network: st.Network, Member: st.Member, Device: st.Certificate.Certificate.Device}
	book := seat.Open(seat.Config{Dir: d, Self: self, Log: lg})
	if err := book.Err(); err != nil {
		lg.Error("the book of seats does not read, so no seat is made at this start and none is lent", "err", err)
		return
	}
	free, lent, ended := book.Count()
	need := n - free
	if need <= 0 {
		lg.Info("this device has its free seats; none was made", "free", free, "lent", lent, "ended", ended)
		return
	}
	made := make([]*seat.Seat, 0, need)
	serial, now := restoreSerial(), time.Now()
	for i := 0; i < need; i++ {
		s, err := seat.Make(seed, self.Network, self.Device, serial+uint64(i), now)
		if err != nil {
			lg.Error("a seat could not be made", "err", err)
			return
		}
		made = append(made, s)
	}
	if err := book.Add(made); err != nil {
		lg.Error("the seats that were made could not be kept, and are none", "err", err)
		return
	}
	lg.Info("seats were made from the member's phrase. The phrase is needed again only to make more, and to revoke the ones that were ended", "made", need, "free", free+need, "lent", lent, "ended", ended)
}

// The image's agent, its version and the question put to a copy of it
// are variables for the tests, which run no program of their own.
var (
	podSelf = func() (string, error) {
		exe, err := os.Executable()
		if err != nil {
			return "", err
		}
		return filepath.EvalSymlinks(exe)
	}
	podVersionOf = func(exe string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return versionOf(ctx, exe)
	}
	podImage = func() string { return version.Version }
)

// podBinary is the agent a container runs: the device's own copy on its
// volume, which is the image's the first time and whenever the image's is
// the later one, or with --no-update the image's.
func podBinary(d string, noUpdate bool, lg *slog.Logger) (string, error) {
	self, err := podSelf()
	if err != nil {
		return "", err
	}
	image := podImage()
	own := filepath.Join(d, "bin", "redundanet")
	a, errA := os.Stat(self)
	b, errB := os.Stat(own)
	if errA == nil && errB == nil && os.SameFile(a, b) {
		return own, nil // started from the volume: there is no other copy
	}
	if errB != nil && !errors.Is(errB, os.ErrNotExist) {
		return "", fmt.Errorf("pod: the agent's copy on this device's volume: %w", errB)
	}
	has := errB == nil
	// A build of the source tree never updates itself: it runs as it is.
	if noUpdate || image == "dev" {
		if has && image != "dev" {
			if v, err := podVersionOf(own); err == nil && v != "dev" && release.Less(image, v) {
				return "", fmt.Errorf("pod: this device has run agent %s, which it keeps at %s, and this image's is %s: a device is not put back to an earlier agent. Use an image of %s or later, or start without --no-update and the device's own copy runs", v, own, image, v)
			}
		}
		return self, nil
	}
	if has {
		v, err := podVersionOf(own)
		switch {
		case err != nil:
			// One made for another kind of machine, on a volume that
			// moved, or one that was cut short: it runs nowhere.
			lg.Warn("the agent's copy on this device's volume did not say its version, and the image's takes its place", "copy", own, "image", image, "err", err)
		case v == "dev" || release.Less(v, image):
			lg.Info("the image's agent is later than the device's own copy and takes its place", "copy", v, "image", image)
		default:
			if v != image {
				lg.Info("the device's own copy of the agent is later than the image's, and runs", "copy", v, "image", image)
			}
			return own, nil
		}
		// The copy that is replaced stays beside the new one as the
		// version before it, as after an update the agent made itself.
		_ = os.Remove(own + ".old")
		if err := os.Rename(own, own+".old"); err != nil {
			return "", fmt.Errorf("pod: move the device's copy of the agent aside: %w", err)
		}
	}
	if err := copyExecutable(self, own); err != nil {
		if has {
			_ = os.Rename(own+".old", own)
		}
		return "", fmt.Errorf("pod: the agent's copy on this device's volume, which is what updates itself (--no-update runs the image's and needs none): %w", err)
	}
	if !has {
		lg.Info("the agent is copied to this device's volume, where it updates itself", "copy", own, "version", image)
	}
	return own, nil
}

// podTempOK says whether the container has a place for temporary files.
var podTempOK = func() bool {
	t, err := os.MkdirTemp("", "rn-pod-")
	if err != nil {
		return false
	}
	_ = os.Remove(t)
	return true
}

// podEnv is the agent's environment: the container's, with a directory of
// the device's volume for temporary files when the container has none, as
// an empty image has not. What an earlier run left there is removed: the
// directory is this command's and holds nothing that is kept.
func podEnv(d string, env []string, lg *slog.Logger) []string {
	if podTempOK() {
		return env
	}
	tmp := filepath.Join(d, "tmp")
	_ = os.RemoveAll(tmp)
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		lg.Warn("this container has no place for temporary files and one could not be made on the device's volume; a restore test will fail", "err", err)
		return env
	}
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if !strings.HasPrefix(kv, "TMPDIR=") {
			out = append(out, kv)
		}
	}
	return append(out, "TMPDIR="+tmp)
}

// podAskEvery is how often a device that has no seat yet asks its
// issuer again.
var podAskEvery = 5 * time.Second

// podAskFirst is how soon it asks the second time, and twice as long
// each time after that, up to podAskEvery. Where a network policy says
// which pods reach the issuer's port, the cluster lets a new pod through
// a moment after it starts, and the first question is the one that comes
// too early.
var podAskFirst = time.Second

// podSeatFrom has a device ask an issuer for its seat (RFC 0007), at a
// start where it has no identity, and holds it to that issuer at every
// other. The device makes its key, keeps it beside the identity it does
// not have yet, and asks with it until the issuer answers: the same key
// at every asking, since an issuer gives one pod one key. The seat is
// taken as any seat is (takeSeat), and nothing of the member is typed
// or read here: the device holds no key of the member.
func podSeatFrom(d, network string, from *seatFrom, lg *slog.Logger) error {
	if _, err := os.Stat(identityPath(d)); err == nil {
		st, err := identity.Load(identityPath(d), network, nil)
		if err != nil {
			return fmt.Errorf("pod: --seat-from was given, and this device's identity does not read: %w", err)
		}
		c := &st.Certificate
		if !c.Seat() || !c.Ends() {
			return errors.New("pod: --seat-from was given, and this device has an identity that is no seat an issuer signed: an identity is not replaced in place, and a device that asks for a seat starts with an empty data directory")
		}
		if c.Certificate.Issuer != from.issuer {
			return fmt.Errorf("pod: this device runs on a seat that another issuer signed (%s), and --issuer names %s: a device that asks for a seat starts with an empty data directory", c.Certificate.Issuer.Short(), from.issuer.Short())
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	dev, err := pendingDeviceKey(d)
	if err != nil {
		return fmt.Errorf("pod: the key of this device: %w", err)
	}
	var said time.Time
	for wait := min(podAskFirst, podAskEvery); ; wait = min(2*wait, podAskEvery) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		got, err := from.ask(ctx, dev, time.Now())
		cancel()
		if err != nil {
			// Said at once and then once a minute: a container's log is
			// read by people.
			if time.Since(said) >= time.Minute {
				said = time.Now()
				lg.Warn("this device has no identity, and its issuer gave it no seat: the container asks again until it does", "device", dev.ID().Short(), "issuer", from.issuer.Short(), "err", err)
			}
			time.Sleep(wait)
			continue
		}
		s, err := seat.Asked(dev, got.Certificate, got.Keepers[0])
		if err != nil {
			return fmt.Errorf("pod: what the issuer answered is no seat: %w", err)
		}
		st, err := takeSeat(d, network, s)
		if err != nil {
			return fmt.Errorf("pod: the seat the issuer signed was not taken: %w", err)
		}
		// The devices that stand by for the one that keeps the buckets,
		// as the issuer names them: the device follows a bucket to one
		// of them.
		if err := seat.SaveStandbys(d, standbysOf(got.Keepers, s.Keeper, dev.ID())); err != nil {
			lg.Warn("the devices that stand by for the one that keeps this seat's buckets could not be written down: the device follows a bucket to none of them until its seat is signed again", "err", err)
		}
		_ = os.Remove(filepath.Join(d, "device-key.pending"))
		lg.Info("this device runs on a seat that ends: it holds no key of the member, reads and writes the buckets its issuer was lent with, and asks for another seat at half of this one's life",
			"network", network, "member", identity.DisplayCode(st.Member), "device", dev.ID().Short(), "issuer", from.issuer.Short(), "kept_by", s.Keeper.Short(),
			"ends", got.Certificate.Certificate.EndsAt.UTC().Format(time.RFC3339))
		return nil
	}
}

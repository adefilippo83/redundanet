package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/api"
	"github.com/adefilippo83/redundanet/agent/internal/collector"
	"github.com/adefilippo83/redundanet/agent/internal/diskfree"
	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/head"
	"github.com/adefilippo83/redundanet/agent/internal/hub"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/jobs"
	"github.com/adefilippo83/redundanet/agent/internal/localdb"
	"github.com/adefilippo83/redundanet/agent/internal/logbuf"
	"github.com/adefilippo83/redundanet/agent/internal/logfile"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/membership"
	"github.com/adefilippo83/redundanet/agent/internal/pairing"
	"github.com/adefilippo83/redundanet/agent/internal/portmap"
	"github.com/adefilippo83/redundanet/agent/internal/ratelimit"
	"github.com/adefilippo83/redundanet/agent/internal/release"
	"github.com/adefilippo83/redundanet/agent/internal/repair"
	"github.com/adefilippo83/redundanet/agent/internal/s3"
	"github.com/adefilippo83/redundanet/agent/internal/seat"
	"github.com/adefilippo83/redundanet/agent/internal/shareproto"
	"github.com/adefilippo83/redundanet/agent/internal/statement"
	"github.com/adefilippo83/redundanet/agent/internal/store"
	"github.com/adefilippo83/redundanet/agent/internal/transport"
	"github.com/adefilippo83/redundanet/agent/internal/update"
	"github.com/adefilippo83/redundanet/agent/internal/version"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// `hub` and `agent` run the two long-lived modes against a signed manifest
// on disk. Fetching the manifest from the repository and the hub mirror,
// the local API and the service integration come in later steps; until
// then these commands are for the first tests on real machines.

type runtimeConfig struct {
	state  *identity.State
	tlsID  *identity.TLSIdentity
	device identity.Key
	member *membership.Membership // nil when running from a manifest file
	// keeper is the device that made the seat this device runs on (RFC
	// 0005), and the zero key on a device that is no seat.
	keeper  identity.Key
	allow   identity.Allow
	current func() *manifest.Manifest
	log     *slog.Logger
	logs    *logbuf.Buffer
	dataDir string
	started time.Time
}

// snapshot is what the local API shows.
func (rc *runtimeConfig) snapshot(ep *transport.Endpoint, u *update.Updater, w *repair.Worker) api.Snapshot {
	s := api.Snapshot{Version: version.Version, Uptime: time.Since(rc.started).Round(time.Second).String(), DataDir: rc.dataDir,
		Device: rc.device.String(), Member: rc.state.Member.String(), MemberCode: identity.DisplayCode(rc.state.Member),
		Roles: rc.state.Certificate.Certificate.Roles, Keyless: keylessNode(rc.state), Generated: time.Now()}
	if m := rc.current(); m != nil {
		s.Network = m.Network.Name
		if e := m.Network.Encoding; e.K > 0 && e.N > 0 {
			s.Placement = &api.Placement{K: e.K, N: e.N, Servers: len(m.Storage)}
		}
		s.Admission = "waiting"
		devices, _ := loadDevices(rc.dataDir)
		for _, d := range devices {
			s.Devices = append(s.Devices, api.Device{Key: d.Device, Name: d.Name, Roles: d.Roles, PairedAt: d.PairedAt})
		}
		s.Devices = withListedNodes(s.Devices, m, rc.state.Member, rc.device)
		// The join form, filled in from here: a member not listed yet asks
		// to join; a listed one has a storage node the manifest lacks. This
		// device is among the nodes only when its member said it is their
		// storage server.
		devices = withSelf(rc.dataDir, rc.state, devices)
		// The form is the community network's. On another network a
		// member is told who admits them, and is not sent to it.
		way := wayIn(rc.dataDir, m.Network.Name)
		if memberListed(m, rc.state.Member) {
			s.Admission = "listed"
			if p := devicePrefill(m, rc.state.Member, devices); p != nil {
				s.JoinDevice = p.DeviceName
				if way == askByForm {
					s.JoinURL = joinRequestURL(*p)
				}
			}
			s.StorageNote = storageNote(m, rc.device, s.Roles, rc.dataDir)
		} else {
			s.Request = way
			if way == askByForm {
				s.JoinURL = joinRequestURL(prefillFor(rc.state, devices))
			}
		}
	}
	if ep != nil {
		t := ep.Status()
		s.Transport = &t
	}
	if rc.member != nil {
		m := rc.member.Status()
		s.Membership = &m
	}
	if u != nil {
		st := u.Status()
		s.Update = &st
	}
	if w != nil {
		st := w.Status()
		s.Repair = &st
	}
	sv := serviceStatus()
	s.Service = &sv
	return s
}

// noSeat refuses to run a hub, or a command that speaks as a device of
// the member with all a device may ask, on a seat's identity (RFC 0005).
// A seat runs an agent, which keeps to the seat's list (seatAgent), and
// nothing else: a hub's certificate is no seat's.
func noSeat(st *identity.State) error {
	if st.Certificate.Seat() {
		return errors.New("this device's certificate is a seat's: a seat runs the agent, for the S3 interface beside a program, and nothing else")
	}
	return nil
}

// keylessNode says whether an identity is that of a storage node that
// holds no key of its member (RFC 0006): its certificate has no client
// role and is no seat's. A certificate with the hub role is a hub's, as
// it was: a hub starts on it, and the engine refuses it to an agent.
func keylessNode(st *identity.State) bool {
	return st.Certificate.Keyless() && !st.Certificate.HasRole(identity.RoleHub)
}

// noKeyless refuses to run a hub, or a command that speaks as a device of
// the member with all a device may ask, on the identity of a storage node
// that holds no key (RFC 0006). Such a node runs an agent, which stores
// and repairs and is built with no engine (keylessAgent), and nothing
// else: every storage server, hub and device would refuse it the rest.
func noKeyless(st *identity.State) error {
	if keylessNode(st) {
		return errors.New("this device is a storage node that holds no key of its member: it runs the agent, which stores and repairs for the network, and nothing else")
	}
	return nil
}

// keylessHolds refuses an identity file that is a storage node's without
// the key and has a secret of the member in it all the same. No maker
// writes one, and an agent that started on it would be a node that says
// it holds no key and holds it.
func keylessHolds(st *identity.State) error {
	if keylessNode(st) && st.MemberSecret != (identity.MemberSecret{}) {
		return errors.New("this device's certificate is that of a storage node that holds no key, and its identity file holds a secret of the member: the agent does not start on this file")
	}
	return nil
}

// errKeyless is what a storage node that holds no key says of what it
// does not do: back up, restore, test a restore, keep a bucket, lend a
// seat, pair or revoke a device, ask the member's other devices.
var errKeyless = errors.New("this device is a storage node that holds no key of its member: it stores and repairs for the network, and what you ask is done on a device that holds the key, one of your computers")

// keylessAgent is all of the agent of a storage node that holds no key
// (RFC 0006) beyond the store itself: the repair worker, which takes a
// hub's signed tasks and moves shares it cannot read. There is no engine
// on such a node, no head, no job, no S3 interface and no book of seats,
// and nothing here is given a secret: TestAKeylessAgentHasNoEngineAndNoJobs
// keeps this function to that.
func keylessAgent(rc *runtimeConfig, client *shareproto.Client, st *store.Store) (*repair.Worker, error) {
	return repair.New(repair.Config{Device: rc.device, Manifest: rc.current, Client: client, Store: st, Log: rc.log})
}

// nodeLimits keeps the bandwidth caps of a storage node that holds no
// key. Every other device keeps them with its backup settings, which
// such a node has none of; the file and its two lines are the same, so
// that the caps are where the documents say whatever the device is.
type nodeLimits struct {
	mu    sync.Mutex
	dir   string
	apply func(up, down int)
}

// load applies the caps the file has, at start.
func (n *nodeLimits) load() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	f, err := jobs.Load(n.dir)
	if err != nil {
		return err
	}
	n.apply(f.UploadKBps, f.DownloadKBps)
	return nil
}

func (n *nodeLimits) get() (api.Limits, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	f, err := jobs.Load(n.dir)
	if err != nil {
		return api.Limits{}, err
	}
	return api.Limits{UploadKBps: f.UploadKBps, DownloadKBps: f.DownloadKBps}, nil
}

func (n *nodeLimits) set(l api.Limits) error {
	if l.UploadKBps < 0 || l.DownloadKBps < 0 {
		return errors.New("a bandwidth cap is 0 or a number of kilobytes per second")
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	f, err := jobs.Load(n.dir)
	if err != nil {
		return err
	}
	f.UploadKBps, f.DownloadKBps = l.UploadKBps, l.DownloadKBps
	if err := f.Save(n.dir); err != nil {
		return err
	}
	n.apply(l.UploadKBps, l.DownloadKBps)
	return nil
}

// seatKeeper reads, for a device whose certificate is a seat's, the
// device that made the seat, and holds the identity file to what a seat
// is: it has no secret of the member. For any other device it is the
// zero key.
func seatKeeper(d string, st *identity.State) (identity.Key, error) {
	if !st.Certificate.Seat() {
		return identity.Key{}, nil
	}
	if st.MemberSecret != (identity.MemberSecret{}) {
		return identity.Key{}, errors.New("this device's certificate is a seat's, and its identity file holds a secret of the member: a seat holds no key of the member, and the agent does not start on this file")
	}
	return seat.Keeper(d, st)
}

// loadRuntime builds what agent and hub share. With a descriptor in the
// data directory (after `network join`) the manifest comes from the network
// and refreshes itself; with --manifest it comes from a file, trusting the
// operators that file lists, which is for tests and for a hub that serves
// the repository it is listed in.
func loadRuntime(ctx context.Context, dir, network, mPath, sigPath string, verbose bool, onApply func(*manifest.Manifest)) (*runtimeConfig, error) {
	if network == "" {
		return nil, errors.New("--network is required")
	}
	d, err := dataDir(dir)
	if err != nil {
		return nil, err
	}
	st, err := loadState(identityPath(d), network)
	if err != nil {
		return nil, err
	}
	if err := keylessHolds(st); err != nil {
		return nil, err
	}
	keeper, err := seatKeeper(d, st)
	if err != nil {
		return nil, err
	}
	dev, err := st.Device()
	if err != nil {
		return nil, err
	}
	tlsID, err := identity.NewTLSIdentity(dev, &st.Certificate)
	if err != nil {
		return nil, err
	}
	level := slog.LevelInfo
	if verbose {
		level = slog.LevelDebug
	}
	ring := logbuf.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}), 500)
	lg := slog.New(ring)
	rc := &runtimeConfig{state: st, tlsID: tlsID, device: dev.ID(), log: lg, logs: ring, dataDir: d, started: time.Now(), keeper: keeper}

	if mPath == "" {
		m, err := openMembership(ctx, d, network, onApply)
		if err != nil {
			return nil, err
		}
		if m.Descriptor().Network != network {
			return nil, fmt.Errorf("this device joined network %q", m.Descriptor().Network)
		}
		rc.member, rc.allow, rc.current = m, m.Allow, m.Manifest
		return rc, nil
	}

	data, err := os.ReadFile(mPath)
	if err != nil {
		return nil, err
	}
	if sigPath == "" {
		sigPath = filepath.Join(filepath.Dir(mPath), "manifest.sig")
	}
	sigData, err := os.ReadFile(sigPath)
	if err != nil {
		return nil, fmt.Errorf("a signed manifest is required: %w", err)
	}
	sig, err := manifest.ParseSignature(sigData)
	if err != nil {
		return nil, err
	}
	// As a device that joins with this file would count: against the
	// operators the file lists itself, as many as it asks.
	m, err := sig.Joins(data)
	if err != nil {
		return nil, err
	}
	if m.Network.Name != network {
		return nil, fmt.Errorf("the manifest is for network %q", m.Network.Name)
	}
	lg.Warn("running from a manifest file: trusting the operator keys it lists itself, and it will not refresh")
	pol := manifest.NewPolicy(m, nil)
	rc.allow, rc.current = pol.Allow, func() *manifest.Manifest { return m }
	return rc, nil
}

func runHub(args []string) error {
	fs := flag.NewFlagSet("hub", flag.ContinueOnError)
	dir, network := commonFlags(fs)
	mPath := fs.String("manifest", "", "run from this signed manifest file instead of the joined network")
	sigPath := fs.String("sig", "", "signature file (default: manifest.sig beside the manifest)")
	udp := fs.String("udp", ":4433", "QUIC listener")
	tcp := fs.String("tcp", ":4443", "TLS listener for UDP-blocked devices; empty disables")
	probeUDP := fs.String("probe-udp", "", "a second UDP port, such as :655, from which devices learn how their routers behave; empty for none")
	status := fs.String("status", "127.0.0.1:4480", "status page and status.json; empty disables")
	every := fs.Duration("status-every", time.Hour, "log a status line this often: a minute after start, then at this interval")
	channel := fs.String("channel", release.ChannelStable, "release channel for self-update: stable or early")
	noUpdate := fs.Bool("no-update", false, "do not check for releases")
	probation := fs.Bool("probation", false, "run as an update candidate: report on stdout when healthy, for the supervising hub")
	probationPeers := fs.String("probation-peers", "", "device keys the previous hub had; the candidate passes when they are back: all of them, or after 30 s every storage device among them and at least half of all")
	trialDay := fs.Duration("trial-day", 0, trialDayUsage)
	verbose := fs.Bool("v", false, "debug logging")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// The hub that runs now. A revision that is applied is held against
	// the channels that are open: a device the new list does not admit
	// loses its channel then, and not when it next connects.
	var live atomic.Pointer[hub.Server]
	rc, err := loadRuntime(ctx, *dir, *network, *mPath, *sigPath, *verbose, func(*manifest.Manifest) {
		if h := live.Load(); h != nil {
			h.Recheck()
		}
	})
	if err != nil {
		return err
	}
	// A seat that ends (RFC 0007) ends by the clock: no manifest and no
	// revocation says so, so the channels are held to the rule again
	// every half minute.
	go recheckEvery(ctx, seatRecheck, func() {
		if h := live.Load(); h != nil {
			h.Recheck()
		}
	})
	if err := noSeat(rc.state); err != nil {
		return err
	}
	if err := noKeyless(rc.state); err != nil {
		return err
	}
	if err := checkTrialDay(*trialDay, rc.state.Network, rc.log); err != nil {
		return err
	}
	if rc.current().HubByKey(rc.device) == nil {
		return fmt.Errorf("device %s is not listed as a hub in the manifest", rc.device.Short())
	}
	var wanted []identity.Key
	for _, c := range strings.Split(*probationPeers, ",") {
		if c = strings.TrimSpace(c); c != "" {
			k, err := identity.ParseKey(c)
			if err != nil {
				return err
			}
			wanted = append(wanted, k)
		}
	}

	// Everything a self-update hands over lives in one bundle: the relay,
	// the status listener and the collector's loops. The census on disk is
	// what the candidate inherits.
	type bundle struct {
		h        *hub.Server
		col      *collector.Collector
		cancel   context.CancelFunc
		stopHTTP func()
	}
	var (
		mu  sync.Mutex
		cur *bundle
	)
	hubKey, err := rc.state.Device()
	if err != nil {
		return err
	}
	// The pairing mailbox outlives a self-update handover like the census:
	// a pairing in progress is not lost when the bundle restarts.
	pairRelay := pairing.NewRelay(rc.log)
	// The census drops a device its member revoked.
	var revocations func() []*identity.SignedRevocation
	if rc.member != nil {
		revocations = rc.member.Revocations
	}
	start := func() (*bundle, error) {
		bctx, cancel := context.WithCancel(ctx)
		col, err := collector.New(collector.Config{Device: rc.device, Signer: hubKey, Manifest: rc.current, Path: filepath.Join(rc.dataDir, "census.json"),
			Placement: filepath.Join(rc.dataDir, "placement.sqlite"),
			History:   filepath.Join(rc.dataDir, "history.sqlite"), Started: rc.started, Version: version.Version, Log: rc.log,
			Pair: pairRelay, Revocations: revocations, Day: *trialDay})
		if err != nil {
			cancel()
			return nil, err
		}
		hcfg := hub.Config{Identity: rc.tlsID, Device: rc.device, Allow: rc.allow, UDP: *udp, TCP: *tcp, Probe: *probeUDP, OnCensus: col.Record, OnShares: col.RecordShares, OnTaskReport: col.RecordTaskReport, Log: rc.log}
		if rc.member != nil {
			// The hub keeps a revocation of a listed member, once per
			// certificate, passes on what was new, and sends the list to
			// each device that connects.
			hcfg.OnRevocation = func(from identity.Peer, r *identity.SignedRevocation) bool {
				added, err := rc.member.AddRevocation(r)
				if err != nil {
					rc.log.Warn("revocation not kept", "err", err, "from", from.Device.Short(), "member", r.Revocation.Member.Short())
				}
				return added
			}
			hcfg.Revocations = rc.member.Revocations
			// The same for a member's word that its seats are ended.
			hcfg.OnSeatsEnded = func(from identity.Peer, r *identity.SignedSeatsEnded) bool {
				added, err := rc.member.AddSeatsEnded(r)
				if err != nil {
					rc.log.Warn("record that ends seats not kept", "err", err, "from", from.Device.Short(), "member", r.SeatsEnded.Member.Short())
				}
				return added
			}
			hcfg.SeatsEnded = rc.member.SeatsEnded
		}
		h, err := hub.Start(bctx, hcfg)
		if err != nil {
			cancel()
			return nil, err
		}
		live.Store(h)
		col.SetLive(h.Status)
		col.SetSend(h.Send)
		go col.Run(bctx)
		b := &bundle{h: h, col: col, cancel: cancel, stopHTTP: func() {}}
		if *status != "" {
			_, stopHTTP, err := col.Serve(bctx, *status)
			if err != nil {
				live.CompareAndSwap(h, nil)
				_ = h.Close()
				cancel()
				return nil, err
			}
			b.stopHTTP = stopHTTP
		}
		return b, nil
	}
	stopBundle := func(b *bundle) {
		// Before a channel is closed: a sample of the hub closing is a
		// sample of nothing.
		b.col.Stopping()
		b.stopHTTP()
		live.CompareAndSwap(b.h, nil)
		_ = b.h.Close()
		b.cancel()
		if err := b.col.Save(); err != nil {
			rc.log.Warn("census not saved at handover", "err", err)
		}
		_ = b.col.Close()
	}
	cur, err = start()
	if err != nil {
		return err
	}
	defer func() {
		mu.Lock()
		defer mu.Unlock()
		if cur != nil {
			stopBundle(cur)
		}
	}()
	current := func() *bundle { mu.Lock(); defer mu.Unlock(); return cur }

	if *probation {
		return runHubProbation(ctx, func() hub.Status { return current().h.Status() }, wanted, storageDevices(rc.current()))
	}

	if !*noUpdate && *mPath == "" {
		var peersMu sync.Mutex
		var lastPeers []string
		probe := func(pctx context.Context, exe string) error {
			peersMu.Lock()
			peers := append([]string(nil), lastPeers...)
			peersMu.Unlock()
			return probeAgent(pctx, exe, candidateArgs(os.Args[1:], peers))
		}
		handover := func(stopIt bool) {
			mu.Lock()
			defer mu.Unlock()
			if stopIt {
				if cur != nil {
					var peers []string
					for _, c := range cur.h.Status().Clients {
						peers = append(peers, c.Device)
					}
					peersMu.Lock()
					lastPeers = peers
					peersMu.Unlock()
					stopBundle(cur)
					cur = nil
				}
				return
			}
			if cur == nil {
				if b, err := start(); err == nil {
					cur = b
				} else {
					rc.log.Error("could not restart the hub after a failed probation", "err", err)
				}
			}
		}
		u, err := newUpdater(rc.dataDir, *channel, probe, handover, update.HubRetryAfter...)
		if err != nil {
			return err
		}
		u.MinVersionFrom(func() string {
			if m := rc.current(); m != nil {
				return m.Network.MinVersion
			}
			return ""
		})
		u.ManifestRevisionFrom(func() uint64 {
			if m := rc.current(); m != nil {
				return m.Revision
			}
			return 0
		})
		go func() {
			if err := u.Run(ctx); errors.Is(err, update.ErrRestart) {
				rc.log.Info("new version installed, exiting so the service starts it")
				stop()
				os.Exit(0)
			}
		}()
		logEvery(ctx, *every, func() any {
			st := map[string]any{"update": u.Status()}
			if b := current(); b != nil {
				st["hub"], st["collector"] = b.h.Status(), b.col.Health()
			}
			if rc.member != nil {
				st["membership"] = rc.member.Status()
			}
			return st
		}, rc.log)
		return nil
	}

	logEvery(ctx, *every, func() any {
		st := map[string]any{}
		if b := current(); b != nil {
			st["hub"], st["collector"] = b.h.Status(), b.col.Health()
		}
		if rc.member != nil {
			st["membership"] = rc.member.Status()
		}
		return st
	}, rc.log)
	return nil
}

// A candidate, hub or agent, has probationDeadline to prove itself. It
// passes as soon as every device the previous process had is back; after
// probationGrace it also passes with at least half of all back and at
// least half of the storage devices among them, since a laptop may have
// closed its lid in the meantime and must not fail the update. Storage
// devices are always on, so when most of them stay away that points at
// the candidate; one alone that stays away points at that device, and no
// single device decides whether another one updates, unless it is the
// only storage device the previous process had.
const (
	probationDeadline = 110 * time.Second
	probationGrace    = 30 * time.Second
)

// peersBack applies that rule: wanted are the devices to see again, have
// the ones seen now, storage the devices the manifest lists under storage.
// It also returns the devices still missing, for the message when the
// deadline passes.
func peersBack(wanted []identity.Key, have map[string]bool, storage map[string]bool, elapsed time.Duration) (bool, []string) {
	var missing []string
	for _, p := range wanted {
		if k := p.String(); !have[k] {
			if storage[k] {
				missing = append(missing, p.Short()+" (storage)")
			} else {
				missing = append(missing, p.Short())
			}
		}
	}
	if len(missing) == 0 {
		return true, nil
	}
	if elapsed < probationGrace {
		return false, missing
	}
	storageWanted, storageBack := 0, 0
	for _, p := range wanted {
		if k := p.String(); storage[k] {
			storageWanted++
			if have[k] {
				storageBack++
			}
		}
	}
	if storageBack < (storageWanted+1)/2 {
		return false, missing
	}
	back := len(wanted) - len(missing)
	return back >= (len(wanted)+1)/2, missing
}

// hubsBack is the rule for the hubs of a network that lists several:
// every one answers, or, once probationGrace has passed, one of them does.
// A hub that is down is not the candidate's doing, and a device with one
// hub is on the network; held to every hub, no device would take an
// update for as long as one hub stayed away, which is when a second hub
// is there for.
func hubsBack(hubs []transport.HubStatus, elapsed time.Duration) bool {
	up := 0
	for _, h := range hubs {
		if h.Up {
			up++
		}
	}
	return up > 0 && (up == len(hubs) || elapsed >= probationGrace)
}

// storageDevices is the set of device keys the manifest lists under
// storage, as strings; empty when there is no manifest yet.
func storageDevices(m *manifest.Manifest) map[string]bool {
	out := map[string]bool{}
	if m == nil {
		return out
	}
	for _, s := range m.Storage {
		out[s.Device.String()] = true
	}
	return out
}

// hubHealthy is a candidate hub's health: it is serving, and the devices
// the previous hub had are back on a channel, by the rule above.
func hubHealthy(st hub.Status, peers []identity.Key, storage map[string]bool, elapsed time.Duration) (bool, []string) {
	have := map[string]bool{}
	for _, c := range st.Clients {
		have[c.Device] = true
	}
	return peersBack(peers, have, storage, elapsed)
}

// runHubProbation is the candidate hub's side of a self-update.
func runHubProbation(ctx context.Context, status func() hub.Status, peers []identity.Key, storage map[string]bool) error {
	start := time.Now()
	deadline := time.After(probationDeadline)
	t := time.NewTicker(500 * time.Millisecond)
	defer t.Stop()
	var missing []string
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline:
			return fmt.Errorf("probation: %d of %d devices did not come back within the deadline: %s", len(missing), len(peers), strings.Join(missing, ", "))
		case <-t.C:
		}
		var ok bool
		if ok, missing = hubHealthy(status(), peers, storage, time.Since(start)); ok {
			fmt.Println(probationOK)
			<-ctx.Done() // keep serving until the supervisor stops us
			return nil
		}
	}
}

func runAgent(args []string) error {
	fs := flag.NewFlagSet("agent", flag.ContinueOnError)
	dir, network := commonFlags(fs)
	mPath := fs.String("manifest", "", "run from this signed manifest file instead of the joined network")
	sigPath := fs.String("sig", "", "signature file (default: manifest.sig beside the manifest)")
	listen := fs.String("listen", ":0", "UDP address to bind")
	connect := fs.String("connect", "", "comma-separated device keys to keep sessions with")
	portMap := fs.Bool("portmap", false, "ask the router for a port mapping")
	tcpOnly := fs.Bool("tcp-only", false, "reach hubs over TCP only")
	loopback := fs.Bool("loopback-candidates", false, "advertise 127.0.0.1 too, for tests on one machine")
	every := fs.Duration("status-every", time.Hour, "log a status line this often: a minute after start, then at this interval")
	apiAddr := fs.String("api", "127.0.0.1:4470", "local API and page; loopback only")
	storagePath := fs.String("storage-path", "", "the disk a storage device stores on; the store lives in its redundanet3 directory (default: the data directory)")
	storageFloor := fs.Int64("storage-floor-gb", 10, "free gigabytes below which the store refuses writes")
	channel := fs.String("channel", release.ChannelStable, "release channel for self-update: stable or early")
	noUpdate := fs.Bool("no-update", false, "do not check for releases")
	noRemote := fs.Bool("no-remote", false, "do not answer the member's other devices: no status, no action from afar and no bucket kept for them")
	s3On := fs.Bool("s3", false, "turn the S3 interface on at start, as `redundanet s3 on` does: for a device set up by its command line, such as a container")
	s3Credentials := fs.String("s3-credentials", "", "also write the S3 key pair to this `file`, as an AWS credentials file for the owner alone: for a program of this machine that is not given the data directory")
	var s3Attach words
	fs.Var(&s3Attach, "s3-attach", "attach at start to this `bucket`, which another device of yours keeps and shares, and keep to it: for a device nobody types at, such as a container that lives for an hour. Until it is attached a tool that asks for it is told to ask again, and `redundanet s3 ready` says no. BUCKET=DEVICE names the device that keeps it by its key; the flag again for another bucket")
	seatAddr := fs.String("seat-from", "", "on a seat that ends: the `address` of the issuer that signed it, which the agent asks for another at half of the seat's life; with --issuer")
	seatIssuer := fs.String("issuer", "", "the public `key` of that issuer: the agent talks to the issuer with that key and to no other")
	seatToken := fs.String("seat-token", "", "a `file` with the token that tells the issuer who asks, where the issuer wants one; read at each asking")
	probation := fs.Bool("probation", false, "run as an update candidate: report on stdout when healthy, for the supervising agent")
	probationPeers := fs.String("probation-peers", "", "device keys the previous agent had sessions with; the candidate passes when it reaches them: all, or after 30 s at least half of all and at least half of the storage devices among them")
	trialDay := fs.Duration("trial-day", 0, trialDayUsage)
	verbose := fs.Bool("v", false, "debug logging")
	if err := fs.Parse(args); err != nil {
		return err
	}
	asked, err := parseSeatFrom(*seatAddr, *seatIssuer, *seatToken)
	if err != nil {
		return err
	}
	// The buckets to attach to at start: a name that cannot be one is a
	// mistake of the command line, and is said before anything starts.
	var attachAtStart []s3.AutoAttach
	for _, word := range s3Attach {
		a, err := s3.ParseAutoAttach(word)
		if err != nil {
			return err
		}
		for _, have := range attachAtStart {
			if have.Bucket == a.Bucket {
				return errors.New("--s3-attach names a bucket once")
			}
		}
		attachAtStart = append(attachAtStart, a)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Before this device has an identity the agent serves the setup page
	// alone and waits; the page or the CLI makes the identity, and the agent
	// continues with it in this process, the page's session intact.
	var setupSrv *api.Server
	if *mPath == "" {
		d0, err := dataDir(*dir)
		if err != nil {
			return err
		}
		if setupSrv, err = runSetupMode(ctx, d0, *network, *apiAddr, slog.New(slog.NewTextHandler(os.Stderr, nil))); err != nil {
			return err
		}
	}

	var (
		epMu sync.Mutex
		ep   *transport.Endpoint
	)
	current := func() *transport.Endpoint { epMu.Lock(); defer epMu.Unlock(); return ep }
	// A storage device's store, once it is open: a revision that sets or
	// raises the retention lock is told to it as it is applied, not at the
	// next tick of its maintenance.
	var locked atomic.Pointer[store.Store]
	rc, err := loadRuntime(ctx, *dir, *network, *mPath, *sigPath, *verbose, func(man *manifest.Manifest) {
		if e := current(); e != nil {
			e.Recheck()
			// The hubs are the manifest's as well: a revision that lists
			// one more is dialled now, not at the agent's next start.
			e.SetHubs(hubAddrs(man))
		}
		if s := locked.Load(); s != nil {
			_, _ = s.ApplyLock(man.LockDays())
		}
	})
	if err != nil {
		return err
	}
	if err := checkTrialDay(*trialDay, rc.state.Network, rc.log); err != nil {
		return err
	}
	// A seat that ends (RFC 0007) ends by the clock, with no word from
	// anybody: the connections that are up are held to the rule again
	// every half minute.
	go recheckEvery(ctx, seatRecheck, func() {
		if e := current(); e != nil {
			e.Recheck()
		}
	})
	// An agent on a seat (RFC 0005) is the S3 interface beside a program
	// and nothing else. It keeps no bucket and no backup, writes no
	// root, runs no cleanup and no restore test, answers none of the
	// member's devices, lends no seat, tells a hub nothing and is no
	// storage node: each of those is left out below where isSeat says
	// so, and the storage servers and hubs would refuse it each anyway.
	isSeat := !rc.keeper.IsZero()
	if isSeat {
		rc.log.Info("this device runs on a seat: it holds no key of the member, keeps no bucket and no backup, and reads and writes the buckets its seat was lent with",
			"device", rc.device.Short(), "made_by", rc.keeper.Short())
	}
	// An agent on a storage node that holds no key (RFC 0006) is the
	// store, its repair worker and what a storage device says of what
	// it holds. It has no engine, so it backs up, restores and tests
	// nothing, keeps no bucket and lends no seat; it answers its
	// member's devices with its status and an update check, and asks
	// them nothing: each of those is left out below where isKeyless
	// says so, and the storage servers, hubs and devices would refuse
	// it each anyway.
	isKeyless := keylessNode(rc.state)
	if !*probation {
		// A storage node that gave up its member's key (RFC 0006, step 4)
		// has what it kept with the key removed here, before anything in
		// the data directory is opened. A candidate on probation leaves
		// it to the agent it runs beside.
		var keep []string
		if rel, err := filepath.Rel(rc.dataDir, *storagePath); *storagePath != "" && err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
			keep = append(keep, strings.Split(filepath.ToSlash(rel), "/")[0])
		}
		if err := finishWithoutKey(rc.dataDir, rc.state, rc.log, keep...); err != nil {
			return err
		}
	}
	if isKeyless {
		if *s3On || len(attachAtStart) > 0 || *s3Credentials != "" {
			return errors.New("a storage node that holds no key has no S3 interface: --s3, --s3-attach and --s3-credentials are not for it")
		}
		rc.log.Info("this device is a storage node that holds no key of its member: it stores and repairs for the network, and backs up nothing of its own",
			"device", rc.device.Short())
	}
	var (
		uMu sync.Mutex
		u   *update.Updater
	)
	getU := func() *update.Updater { uMu.Lock(); defer uMu.Unlock(); return u }
	// A storage device opens its store once; the endpoint may restart
	// around it during a self-update.
	var st *store.Store
	// What is done with the days a storage device's scrub closed: set
	// once the statements are there to sign them, below.
	var daysClosed atomic.Pointer[func([]store.ScrubDay)]
	isStorage := slices.Contains(rc.state.Certificate.Certificate.Roles, identity.RoleStorage)
	storeErr := ""
	if isStorage {
		disk := *storagePath
		if disk == "" {
			disk = rc.dataDir
		}
		day := 24 * time.Hour
		if *trialDay != 0 {
			day = *trialDay
		}
		st, err = openStoreDay(disk, rc.dataDir, *storageFloor, day, rc.log)
		if err != nil {
			storeErr = err.Error()
			rc.log.Error("storage unavailable: this device will not serve shares until the disk is back", "disk", disk, "err", err)
		} else {
			defer st.Close()
			acceptSecondOwners(st, *probation, rc.log)
			pol := &manifestPolicy{rc: rc}
			// The retention lock of the manifest in hand, before a share
			// is served or a root taken; then with every revision applied
			// and at every tick.
			if days, ok := pol.lockDays(); ok {
				if _, err := st.ApplyLock(days); err != nil {
					rc.log.Warn("the retention lock not noted", "err", err)
				}
			}
			locked.Store(st)
			go storeMaintenance(ctx, st, pol.memberActive, pol.grace, pol.storageListed, pol.lockDays, func(days []store.ScrubDay) {
				if f := daysClosed.Load(); f != nil {
					(*f)(days)
				}
			}, rc.log)
		}
	}
	// A device answers its member's other devices with its status and the
	// three actions of remoteAct, unless --no-remote.
	answers := &remoteAnswers{}
	var remote *shareproto.Remote
	if !*noRemote && !isSeat {
		remote = answers.handler(rc.state.Member)
		// A seat that ended is answered nothing more on a connection it
		// made while it was good.
		remote.Admit = rc.allow
	}
	var storageServer *shareproto.Server
	if st != nil {
		storageServer = shareproto.NewServer(st, &manifestPolicy{rc: rc}, rc.log)
	}
	onStream := shareproto.Serve(storageServer, remote, rc.log)

	// The engine and the jobs: over whatever endpoint is current, so a
	// self-update's handover does not strand them.
	ldb, err := localdb.Open(rc.dataDir, nil)
	if err != nil {
		return err
	}
	defer ldb.Close()
	switch found, err := ldb.Bind(rc.state.Member.String(), rc.device.String()); {
	case err != nil:
		return err
	case found == localdb.BoundDevice:
		rc.log.Info("the local database served another device key of this member; this device's root starts again")
	case found == localdb.BoundMember:
		rc.log.Info("the local database served another member; its cache is dropped and the next backup reads every file again")
	}
	devKey, err := rc.state.Device()
	if err != nil {
		return err
	}
	spoolDir := filepath.Join(rc.dataDir, "spool")
	_ = os.MkdirAll(spoolDir, 0o700)
	// What this device signs for a hub that asks for it: each restore
	// test, kept until a hub of the manifest says it has it. A device
	// nobody asked signs nothing and keeps no file. A candidate on
	// probation leaves it to the agent it runs beside.
	var statementsFor func(map[string]uint64) [][]byte
	var onStatementAck func(wire.StatementAck)
	var onVerification func(jobs.Tested)
	var onBackup func(jobs.Ran)
	if !*probation && !isSeat {
		statements := statement.Open(rc.dataDir, rc.device)
		statementsFor, onStatementAck = statementHooks(statements, rc.log)
		// A storage device's days: what its scrub did on each, and what
		// it holds, for a hub that asked.
		if st != nil {
			closed := func(days []store.ScrubDay) {
				signed, err := storageStatements(statements, devKey, &rc.state.Certificate, st, days, time.Now())
				if err != nil {
					rc.log.Warn("the storage statements of the day were not all signed", "err", err)
				}
				e := current()
				for _, s := range signed {
					sent := 0
					if e != nil {
						sent = e.SendStatement(s.kind, s.signed)
					}
					rc.log.Info("storage statement signed", "kind", s.kind, "hubs_sent", sent)
				}
			}
			daysClosed.Store(&closed)
			// And the retention lock the store enforces, once a day and
			// when it changes: a report states only what a device signed.
			go retentionStatements(ctx, lockLooks, func() (store.Lock, bool) {
				if !statements.Wanted(statement.KindRetention) {
					return store.Lock{}, false // no hub asked for it
				}
				l, err := st.Lock()
				if err != nil {
					rc.log.Warn("the retention lock was not read for its statement", "err", err)
				}
				return l, err == nil
			}, func(now time.Time, l store.Lock) bool {
				signed, err := retentionStatement(statements, devKey, &rc.state.Certificate, l, now)
				if err != nil || signed == nil {
					rc.log.Warn("the statement of the retention lock was not signed", "err", err)
					return false
				}
				sent := 0
				if e := current(); e != nil {
					sent = e.SendStatement(statement.KindRetention, signed)
				}
				rc.log.Info("storage statement signed", "kind", statement.KindRetention, "hubs_sent", sent)
				return true
			})
		}
		onBackup = func(ran jobs.Ran) {
			signed, err := backupStatement(statements, devKey, &rc.state.Certificate, ran)
			if err != nil {
				rc.log.Warn("backup: its statement was not signed", "err", err)
				return
			}
			if signed == nil {
				return // no hub asked for it
			}
			sent := 0
			if e := current(); e != nil {
				sent = e.SendStatement(statement.KindBackup, signed)
			}
			rc.log.Info("backup: statement signed", "hubs_sent", sent)
		}
		onVerification = func(t jobs.Tested) {
			signed, err := restoreTestStatement(statements, devKey, &rc.state.Certificate, t)
			if err != nil {
				rc.log.Warn("restore test: its statement was not signed", "err", err)
				return
			}
			if signed == nil {
				return // no hub asked for it
			}
			sent := 0
			if e := current(); e != nil {
				sent = e.SendStatement(statement.KindRestoreTest, signed)
			}
			rc.log.Info("restore test: statement signed", "hubs_sent", sent)
		}
	}
	// This device's own server is reached in process, whatever the mesh is
	// doing: a storage node never dials itself.
	local := shareproto.LocalOpener(identity.Peer{Device: rc.device, Member: rc.state.Member, Certificate: &rc.state.Certificate}, onStream)
	// The bandwidth caps pace every mesh stream, opened or accepted; the
	// in-process path to this device's own store is never paced. The jobs
	// file holds the caps and feeds them in.
	upCap, downCap := ratelimit.New(0), ratelimit.New(0)
	// A storage node that holds no key has no jobs file of its own to
	// feed them: it reads the same two lines itself.
	var caps *nodeLimits
	if isKeyless {
		caps = &nodeLimits{dir: rc.dataDir, apply: func(up, down int) { upCap.SetKBps(up); downCap.SetKBps(down) }}
		if err := caps.load(); err != nil {
			rc.log.Warn("the bandwidth caps did not read; none is in force until they are set again", "err", err)
		}
	}
	pacedOnStream := func(p identity.Peer, path string, st wire.Stream) {
		onStream(p, path, ratelimit.Stream(st, upCap, downCap))
	}
	client := shareproto.NewClient(func(ctx context.Context, peer identity.Key) (wire.Stream, string, error) {
		if peer == rc.device {
			return local(ctx, peer)
		}
		e := current()
		if e == nil {
			return nil, "", errors.New("the endpoint is handing over")
		}
		st, path, err := e.OpenStream(ctx, peer)
		if err != nil {
			return nil, "", err
		}
		return ratelimit.Stream(st, upCap, downCap), path, nil
	})
	// A revocation a hub pushes is kept like one a peer delivers.
	onRevocation := func(r *identity.SignedRevocation) {
		if rc.member == nil {
			return
		}
		if _, err := rc.member.AddRevocation(r); err != nil {
			rc.log.Warn("revocation not kept", "err", err)
		}
	}
	onSeatsEnded := func(r *identity.SignedSeatsEnded) {
		if rc.member == nil {
			return
		}
		if _, err := rc.member.AddSeatsEnded(r); err != nil {
			rc.log.Warn("record that ends seats not kept", "err", err)
		}
	}
	// The direct path of "Losing a device": applied here, then handed to
	// every storage server and every hub; the signed manifest carries it
	// to whoever was not reachable.
	revokeAction := func(ctx context.Context, r *identity.SignedRevocation) (api.RevokeReport, error) {
		var rep api.RevokeReport
		if rc.member == nil {
			return rep, errors.New("no membership on this device")
		}
		if r.Revocation.Member != rc.state.Member {
			return rep, errors.New("the record is another member's")
		}
		if _, err := rc.member.AddRevocation(r); err != nil {
			return rep, err
		}
		man := rc.current()
		if man == nil {
			return rep, errors.New("no manifest yet")
		}
		var mu sync.Mutex
		var wg sync.WaitGroup
		for _, s := range man.Storage {
			rep.ServersTotal++
			wg.Add(1)
			go func(dev identity.Key) {
				defer wg.Done()
				cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
				defer cancel()
				if err := client.Revoke(cctx, dev, r); err != nil {
					rc.log.Info("revocation not delivered", "server", dev.Short(), "err", err)
					return
				}
				mu.Lock()
				rep.Servers++
				mu.Unlock()
			}(s.Device)
		}
		wg.Wait()
		rep.HubsTotal = len(man.Hubs)
		if e := current(); e != nil {
			rep.Hubs = e.SendRevocation(r)
		}
		for _, have := range rc.member.Revocations() {
			if have.Revocation.Member == rc.state.Member {
				rep.OfMember++
			}
		}
		rep.OfMemberMost = membership.MaxRevocations
		rc.log.Info("device revoked", "device", r.Revocation.Device.Short(), "servers", rep.Servers, "of", rep.ServersTotal, "hubs", rep.Hubs, "of_member", rep.OfMember)
		return rep, nil
	}
	// The member's word that every seat it made before a moment is ended
	// (RFC 0007) goes the way a revocation goes: applied here, then
	// handed to every storage server and every hub.
	endSeatsAction := func(ctx context.Context, r *identity.SignedSeatsEnded) (api.RevokeReport, error) {
		var rep api.RevokeReport
		if rc.member == nil {
			return rep, errors.New("no membership on this device")
		}
		if r.SeatsEnded.Member != rc.state.Member {
			return rep, errors.New("the record is another member's")
		}
		if _, err := rc.member.AddSeatsEnded(r); err != nil {
			return rep, err
		}
		man := rc.current()
		if man == nil {
			return rep, errors.New("no manifest yet")
		}
		var mu sync.Mutex
		var wg sync.WaitGroup
		for _, s := range man.Storage {
			rep.ServersTotal++
			wg.Add(1)
			go func(dev identity.Key) {
				defer wg.Done()
				cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
				defer cancel()
				if err := client.EndSeats(cctx, dev, r); err != nil {
					rc.log.Info("record that ends seats not delivered", "server", dev.Short(), "err", err)
					return
				}
				mu.Lock()
				rep.Servers++
				mu.Unlock()
			}(s.Device)
		}
		wg.Wait()
		rep.HubsTotal = len(man.Hubs)
		if e := current(); e != nil {
			rep.Hubs = e.SendSeatsEnded(r)
		}
		rc.log.Info("seats made before a moment were ended", "servers", rep.Servers, "of", rep.ServersTotal, "hubs", rep.Hubs)
		return rep, nil
	}
	revocationsOf := func() (int, int) {
		n := 0
		if rc.member != nil {
			for _, have := range rc.member.Revocations() {
				if have.Revocation.Member == rc.state.Member {
					n++
				}
			}
		}
		return n, membership.MaxRevocations
	}
	var runner *jobs.Runner
	// The S3 interface, off until `redundanet s3 on`. It stays nil, and
	// its commands say so, where its settings did not read.
	var buckets *s3.Service
	// The book of the seats this device lends (RFC 0005). It is read
	// once, here, and this process is its one writer.
	var seats *seat.Book
	// A storage node volunteers as a repair worker: it takes the hub's
	// signed tasks and answers its surplus hints.
	var worker *repair.Worker
	// A seat that ends (RFC 0007) is signed again by its issuer while
	// the agent runs: life holds the certificate the device has now.
	var life *seatLife
	switch {
	case isSeat && rc.state.Certificate.Ends():
		if life, err = newSeatLife(asked, devKey, rc.state, rc.keeper, rc.log); err != nil {
			return err
		}
		// Before anything connects: the certificate of the identity
		// file is the one of the device's first start.
		life.atStart(ctx)
		if c := life.Certificate(); c != &rc.state.Certificate {
			if rc.tlsID, err = identity.NewTLSIdentity(devKey, c); err != nil {
				return err
			}
		}
	case asked != nil:
		return errors.New("--seat-from and --issuer are for a device that runs on a seat an issuer signed, and this device's identity is not one: redundanet pod --seat-from asks for the seat at a start with no identity")
	}
	if !*probation && isSeat {
		// The engine with a key of the seat's own, and the interface
		// with no head: seatAgent is all of a seat's agent that stores.
		var err error
		if buckets, err = seatAgent(rc, client, ldb, devKey, spoolDir, current, *s3Credentials, attachAtStart, life); err != nil {
			return err
		}
	}
	if !*probation && isKeyless && st != nil {
		// The repair worker, and nothing that reads or writes an
		// object: keylessAgent is all of such a node's agent.
		var err error
		if worker, err = keylessAgent(rc, client, st); err != nil {
			return err
		}
		go worker.Run(ctx)
	}
	if !*probation && !isSeat && !isKeyless {
		seats = seat.Open(seat.Config{Dir: rc.dataDir, Self: seat.Self{Network: rc.state.Network, Member: rc.state.Member, Device: rc.device}, Log: rc.log,
			Guard: func() error {
				exe, err := os.Executable()
				if err == nil {
					exe, err = filepath.EvalSymlinks(exe)
				}
				if err != nil {
					return err
				}
				return seatsGuard(exe, versionOf)
			},
			GuardReadOnly: func() error {
				exe, err := os.Executable()
				if err == nil {
					exe, err = filepath.EvalSymlinks(exe)
				}
				if err != nil {
					return err
				}
				return readOnlyGuard(exe, versionOf)
			},
			GuardIssuer: func() error {
				exe, err := os.Executable()
				if err == nil {
					exe, err = filepath.EvalSymlinks(exe)
				}
				if err != nil {
					return err
				}
				return issuerGuard(exe, versionOf)
			}})
		if err := seats.Err(); err != nil {
			rc.log.Error("the book of seats did not read: no seat is lent and none is answered, and the agent goes on", "err", err)
		}
		eng, err := engine.New(engine.Config{Network: rc.state.Network, Member: rc.state.Member, Secret: rc.state.MemberSecret, Device: devKey, Cert: &rc.state.Certificate,
			Manifest: rc.current, Client: client, DB: ldb, SpoolDir: spoolDir, Store: st, Log: rc.log,
			NoPath: func(peer identity.Key) bool {
				e := current()
				return e != nil && e.NoPath(peer)
			},
			Connected: func(peer identity.Key) bool {
				e := current()
				return e != nil && e.Connected(peer)
			}})
		if err != nil {
			return err
		}
		var revocations func() []*identity.SignedRevocation
		if rc.member != nil {
			revocations = rc.member.Revocations
		}
		// The one writer of this device's root: whatever in this process
		// changes the device's index publishes through it.
		hd := head.New(head.Config{Engine: eng, Member: rc.state.Member, Device: rc.device, Log: rc.log})
		// The interface holds that head while it is on, so its buckets,
		// the backup runs and the conversions change one root between
		// them.
		buckets, err = s3.NewService(s3.ServiceConfig{DataDir: rc.dataDir, Engine: eng, Head: hd, Member: rc.state.Member, Device: rc.device, Log: rc.log,
			// A bucket shared by the member's devices: what this device
			// asks the one that keeps a bucket, and whether it answers
			// the others at all.
			Ask: askKeeper(client), NoRemote: *noRemote,
			// The root of a device the member revoked says nothing of
			// who keeps a bucket.
			Revoked: revokedDevice(rc.state.Member, revocations),
			// A seat is answered for the buckets the book says it was
			// lent with, and for no other.
			Seats:       seats,
			Credentials: *s3Credentials, AttachAtStart: attachAtStart,
			// A bucket of this device is given a number, and this device
			// stands by for another's, only where it could not be put
			// back to an agent that knows no number.
			GuardSwitch: func() error {
				exe, err := os.Executable()
				if err == nil {
					exe, err = filepath.EvalSymlinks(exe)
				}
				if err != nil {
					return err
				}
				return standbyGuard(exe, versionOf)
			},
			Budget: func(ctx context.Context) error {
				if runner == nil {
					return nil
				}
				return runner.Allowed(ctx)
			},
			CleanupWaits: func() bool { return runner != nil && runner.CleanupWaits() },
			Guard: func() error {
				exe, err := os.Executable()
				if err == nil {
					exe, err = filepath.EvalSymlinks(exe)
				}
				if err != nil {
					return err
				}
				return s3Guard(exe, versionOf)
			},
			Pages: func() bool {
				exe, err := os.Executable()
				if err == nil {
					exe, err = filepath.EvalSymlinks(exe)
				}
				if err == nil {
					err = pagesGuard(exe, versionOf)
				}
				if err != nil {
					rc.log.Info("the S3 interface stores a folder as one listing, not in pages, until the next update of this device", "why", err.Error())
				}
				return err == nil
			}})
		if err != nil {
			rc.log.Error("the S3 interface's settings did not read; it stays off, and the agent goes on", "err", err)
			buckets = nil
		}
		var readBack func(context.Context, time.Duration) (int, int, int64, []string)
		if buckets != nil {
			// What a seat is lent with is a bucket the interface keeps.
			seats.SetBuckets(buckets)
			b := buckets
			readBack = func(ctx context.Context, lasting time.Duration) (int, int, int64, []string) {
				rep, err := b.ReadBack(ctx, lasting)
				if err != nil {
					return rep.Objects, rep.OK, rep.Bytes, append(rep.Failed, "buckets: "+err.Error())
				}
				return rep.Objects, rep.OK, rep.Bytes, rep.Failed
			}
		}
		runner, err = jobs.New(jobs.Config{DataDir: rc.dataDir, Engine: eng, DB: ldb, Member: rc.state.Member, Device: rc.device, Revocations: revocations, Head: hd, Buckets: readBack,
			OnLimits: func(up, down int) { upCap.SetKBps(up); downCap.SetKBps(down) },
			Manifest: rc.current, OnVerification: onVerification, OnBackup: onBackup, SpoolDir: spoolDir, Log: rc.log,
			Room: func(dir string) (int64, error) {
				free, _, err := diskfree.Free(dir)
				return int64(free), err
			}})
		if err != nil {
			return err
		}
		if st != nil {
			worker, err = repair.New(repair.Config{Device: rc.device, Manifest: rc.current, Client: client, Store: st, Log: rc.log})
			if err != nil {
				return err
			}
			go worker.Run(ctx)
		}
	}
	var onTask func(*wire.RepairTask, func(*wire.TaskReport) error)
	var onRelease func(*wire.ReleaseHint)
	if worker != nil {
		onTask, onRelease = worker.Handle, worker.Release
	}

	// census is the heartbeat each hub gets: no address and no path in it.
	census := func() wire.Census {
		cs := wire.Census{Version: version.Version, Uptime: uint64(time.Since(rc.started).Seconds()), OS: runtime.GOOS + "/" + runtime.GOARCH, Roles: rc.state.Certificate.Certificate.Roles}
		if m := rc.current(); m != nil {
			cs.Manifest = m.Revision
		}
		if isStorage {
			p := *storagePath
			if p == "" {
				p = rc.dataDir
			}
			cs.Storage = &wire.CensusStorage{State: "unavailable"}
			if free, total, err := diskfree.Free(p); err == nil {
				cs.Storage.FreeBytes, cs.Storage.TotalBytes = free, total
			}
			switch {
			case st == nil:
				cs.Storage.State = "unavailable: " + storeErr
			case st.Available() != nil:
				cs.Storage.State = "unavailable: disk or marker missing"
			default:
				cs.Storage.State = "ok"
				cs.Storage.Floor = uint64(st.Floor())
				cs.Worker = worker != nil
				if shares, bytes, err := st.Totals(); err == nil {
					cs.Storage.Shares, cs.Storage.Bytes = uint64(shares), uint64(bytes)
				}
				if t, err := st.VerifiedSince(); err == nil {
					cs.Storage.Verified = t
				}
				if n, err := st.Checked(); err == nil {
					cs.Storage.Checked = &wire.CensusChecked{Shares: uint64(n), Days: store.CheckedDays}
				}
			}
		}
		if runner != nil {
			at, partial := runner.LastBackup()
			cb := &wire.CensusBackup{LastBackup: at, Partial: partial}
			if v := runner.LastVerify(); v != nil {
				cb.LastVerify, cb.VerifyOK = v.At, len(v.Failed) == 0 && v.Verified > 0
				cb.VerifyStreak = runner.VerifyStreak()
			}
			// How far the conversion is, while the manifest declares the
			// change of encoding the last run converted to.
			if m := rc.current(); m != nil && m.Network.EncodingTransition != nil {
				t := m.Network.EncodingTransition
				if done, of, to, ok := runner.Conversion(); ok && to == fmt.Sprintf("%d-of-%d", t.To.K, t.To.N) {
					cb.ConvertDone, cb.ConvertOf = done, of
				}
			}
			if !at.IsZero() || !cb.LastVerify.IsZero() || cb.ConvertOf > 0 {
				cs.Backup = cb
			}
		}
		if u := getU(); u != nil {
			st := u.Status()
			switch {
			case len(st.Failed) > 0:
				cs.Update = st.Failed[len(st.Failed)-1] + " failed probation"
				if at := st.FailedDetail[len(st.FailedDetail)-1].RetryAt; !at.IsZero() {
					cs.Update += ", next attempt " + at.UTC().Format("2006-01-02 15:04") + " UTC"
				}
			case st.Available != "":
				cs.Update = st.Available + " available"
			case st.LastError != "":
				cs.Update = "check failed"
			}
		}
		return cs
	}
	// A hub takes no census from a seat, and a seat sends none.
	toHubs := census
	if isSeat {
		toHubs = nil
	}
	var wanted []identity.Key
	for _, c := range strings.Split(*connect+","+*probationPeers, ",") {
		if c = strings.TrimSpace(c); c != "" {
			k, err := identity.ParseKey(c)
			if err != nil {
				return err
			}
			wanted = append(wanted, k)
		}
	}
	start := func() (*transport.Endpoint, error) {
		man := rc.current()
		hubs := hubAddrs(man)
		udpPort := 0
		for _, s := range man.Storage {
			if s.Device == rc.device {
				udpPort = s.UDPPort
			}
		}
		e, err := transport.Start(ctx, transport.Config{
			Identity: rc.tlsID, Device: rc.device, Allow: rc.allow, Hubs: hubs, Listen: *listen,
			UDPPort: udpPort, PortMap: *portMap, RouterAddress: portmap.External, CarrierPCP: portmap.Upstream, TCPOnly: *tcpOnly, LoopbackCandidates: *loopback, Seat: isSeat,
			OnStream: pacedOnStream, Census: toHubs, ShareCensus: shareCensus(st), OnTask: onTask, OnRelease: onRelease, OnRevocation: onRevocation, OnSeatsEnded: onSeatsEnded,
			Statements: statementsFor, OnStatementAck: onStatementAck, Log: rc.log,
		})
		if err != nil {
			return nil, err
		}
		for _, k := range wanted {
			e.Connect(k)
		}
		return e, nil
	}
	ep, err = start()
	if err != nil {
		return err
	}
	defer func() {
		if e := current(); e != nil {
			_ = e.Close()
		}
	}()

	if *probation {
		return runProbation(ctx, ep, wanted, storageDevices(rc.current()))
	}
	if life != nil {
		// A certificate signed again is presented on the connections
		// made from then on, so the endpoint is closed and started
		// again, as it is around the candidate of an update: at a moment
		// when no request of a program is being answered, or after ten
		// minutes of waiting for one. While an update's candidate has
		// the device's place there is no endpoint, and the one started
		// afterwards has the new certificate.
		life.took = func(sc *identity.SignedCertificate) {
			id, err := identity.NewTLSIdentity(devKey, sc)
			if err != nil {
				rc.log.Error("the seat that was signed again could not be presented; the agent goes on with the one before", "err", err)
				return
			}
			for waited := time.Duration(0); buckets != nil && !buckets.Quiet() && waited < 10*time.Minute && ctx.Err() == nil; waited += time.Second {
				time.Sleep(time.Second)
			}
			epMu.Lock()
			defer epMu.Unlock()
			rc.tlsID = id
			if ep == nil {
				return
			}
			_ = ep.Close()
			ep = nil
			e, err := start()
			if err != nil {
				rc.log.Error("could not start the endpoint again with the seat that was signed again", "err", err)
				return
			}
			ep = e
		}
		go life.run(ctx)
	}

	go keepLog(ctx, rc.dataDir, rc.log)
	if runner != nil {
		go runner.Run(ctx)
	}
	// The S3 interface comes up if the device's settings say it is on. It
	// does nothing when the agent stops but close its port: the root
	// carries the changes that wait, and the next start reads them.
	var s3Commands api.S3
	if buckets != nil {
		buckets.Start(ctx)
		defer buckets.Stop()
		s3Commands = buckets
		if *s3On {
			// As `redundanet s3 on` with no address: where it was last,
			// or the default, and the same refusals.
			if _, _, err := buckets.On(""); err != nil {
				rc.log.Error("the S3 interface could not be turned on at start (--s3); the agent goes on", "err", err)
			}
		}
		// It answers the member's other devices about the buckets it
		// shares with them, and about no other. A seat answers none.
		if !isSeat {
			answers.keep(buckets.Kept)
		}
	} else if *s3On || len(attachAtStart) > 0 {
		rc.log.Error("the S3 interface is not turned on at start (--s3) and attaches to no bucket (--s3-attach): its settings did not read")
	}
	answers.set(func() ([]byte, error) {
		s := rc.snapshot(current(), getU(), worker)
		if runner != nil {
			js := runner.Status()
			s.Jobs = &js
		}
		return remoteView(s, rc.logs)
	}, func(action string) error {
		// A device that runs no jobs starts none: of the three, a
		// storage node that holds no key checks for an update.
		return remoteAct(action, runner, getU(), rc.log)
	})
	viewRemote, actRemote := askRemote(client, rc.device)
	pair := func(ctx context.Context, code, phrase string, storage, withKey bool) (api.Device, error) {
		return pairFromPage(ctx, rc, code, phrase, storage, withKey)
	}
	if isSeat {
		// What a device of the member does with the phrase or asks of
		// the member's other devices, a seat does not: it holds no
		// secret to hand a new device, and every device and storage
		// server refuses it the rest.
		viewRemote = func(context.Context, string) (*api.RemoteView, error) { return nil, errSeatAsks }
		actRemote = func(context.Context, string, string) error { return errSeatAsks }
		revokeAction = func(context.Context, *identity.SignedRevocation) (api.RevokeReport, error) {
			return api.RevokeReport{}, errSeatAsks
		}
		pair = func(context.Context, string, string, bool, bool) (api.Device, error) {
			return api.Device{}, errSeatAsks
		}
	}
	var limits func() (api.Limits, error)
	var setLimits func(api.Limits) error
	if isKeyless {
		// The phrase is not typed on a node made to hold no key, and
		// every device and storage server refuses it what a device of
		// the member's backups asks.
		viewRemote = func(context.Context, string) (*api.RemoteView, error) { return nil, errKeyless }
		actRemote = func(context.Context, string, string) error { return errKeyless }
		revokeAction = func(context.Context, *identity.SignedRevocation) (api.RevokeReport, error) {
			return api.RevokeReport{}, errKeyless
		}
		pair = func(context.Context, string, string, bool, bool) (api.Device, error) { return api.Device{}, errKeyless }
		limits, setLimits = caps.get, caps.set
	}
	var seatsCommands api.Seats
	if seats != nil {
		seatsCommands = seats
	}
	rt := api.Runtime{
		Logs: rc.logs, Jobs: runner, S3: s3Commands, Seats: seatsCommands, Limits: limits, SetLimits: setLimits,
		Snapshot: func() api.Snapshot {
			s := rc.snapshot(current(), getU(), worker)
			if runner != nil {
				js := runner.Status()
				s.Jobs = &js
			}
			return s
		},
		Actions: api.Actions{
			RemoteView: viewRemote, RemoteAct: actRemote,
			Revoke:   revokeAction,
			EndSeats: endSeatsAction, Revocations: revocationsOf,
			PairDevice: pair,
			SetChannel: func(channel string) error {
				u := getU()
				if u == nil {
					return errors.New("updates are off")
				}
				return u.SetChannel(channel)
			},
			CheckUpdate: func(ctx context.Context) (string, error) {
				u := getU()
				if u == nil {
					return "", errors.New("updates are off")
				}
				rel, err := u.Check(ctx)
				if err != nil || rel == nil {
					return "", err
				}
				return rel.Version, nil
			},
			RetryUpdate: func(ctx context.Context, v string) error {
				u := getU()
				if u == nil {
					return errors.New("updates are off")
				}
				return u.Retry(v)
			},
			ApplyUpdate: func(ctx context.Context) error {
				u := getU()
				if u == nil {
					return errors.New("updates are off")
				}
				rel, err := u.Check(ctx)
				if err != nil {
					return err
				}
				if rel == nil {
					return errors.New("nothing to apply")
				}
				go func() {
					if err := u.Apply(context.Background(), rel); errors.Is(err, update.ErrRestart) {
						rc.log.Info("new version installed, exiting so the service starts it")
						stop()
						os.Exit(0)
					} else if err != nil {
						rc.log.Warn("update failed", "err", err)
					}
				}()
				return nil
			},
		},
	}
	var apiSrv *api.Server
	if setupSrv != nil {
		setupSrv.Attach(rt)
		apiSrv = setupSrv
	} else if apiSrv, err = api.Start(ctx, api.Config{Addr: *apiAddr, DataDir: rc.dataDir, Log: rc.log, Snapshot: rt.Snapshot, Actions: rt.Actions, Jobs: rt.Jobs, S3: rt.S3, Seats: rt.Seats, Logs: rt.Logs, Limits: rt.Limits, SetLimits: rt.SetLimits}); err != nil {
		return err
	}
	_ = apiSrv

	if !*noUpdate && *mPath == "" {
		d, _ := dataDir(*dir)
		// The peers this agent has are noted when the endpoint is handed
		// over, since by the time the candidate runs the endpoint is gone.
		var peersMu sync.Mutex
		var lastPeers []string
		probe := func(pctx context.Context, exe string) error {
			// The candidate takes over this device's place on the mesh and
			// must reach the hubs and the peers this agent had.
			peersMu.Lock()
			peers := append([]string(nil), lastPeers...)
			peersMu.Unlock()
			// The candidate runs with this process's own flags, so it opens
			// the same store on the same disk and listens where this one
			// did; only the probation flags differ.
			return probeAgent(pctx, exe, candidateArgs(os.Args[1:], peers))
		}
		handover := func(stopIt bool) {
			// The jobs hear of it first: what fails from here on fails for
			// the endpoint's going, and is set aside.
			if runner != nil && stopIt {
				runner.HandingOver(true)
			}
			epMu.Lock()
			defer epMu.Unlock()
			if stopIt {
				if ep != nil {
					var peers []string
					for _, s := range ep.Status().Sessions {
						if s.Relay || s.Direct != "" {
							peers = append(peers, s.Peer)
						}
					}
					peersMu.Lock()
					lastPeers = peers
					peersMu.Unlock()
					_ = ep.Close()
					ep = nil
				}
				return
			}
			if ep == nil {
				if e, err := start(); err == nil {
					ep = e
				} else {
					rc.log.Error("could not restart the endpoint after a failed probation", "err", err)
				}
			}
			if runner != nil {
				runner.HandingOver(false)
			}
		}
		nu, err := newUpdater(d, *channel, probe, handover)
		if err != nil {
			return err
		}
		uMu.Lock()
		u = nu
		uMu.Unlock()
		nu.MinVersionFrom(func() string {
			if m := rc.current(); m != nil {
				return m.Network.MinVersion
			}
			return ""
		})
		nu.ManifestRevisionFrom(func() uint64 {
			if m := rc.current(); m != nil {
				return m.Revision
			}
			return 0
		})
		go func() {
			if err := nu.Run(ctx); errors.Is(err, update.ErrRestart) {
				rc.log.Info("new version installed, exiting so the service starts it")
				stop()
				os.Exit(0)
			}
		}()
		logEvery(ctx, *every, func() any {
			st := map[string]any{"update": nu.Status()}
			if e := current(); e != nil {
				st["transport"] = e.Status()
			}
			if rc.member != nil {
				st["membership"] = rc.member.Status()
			}
			return st
		}, rc.log)
		return nil
	}

	logEvery(ctx, *every, func() any {
		st := map[string]any{}
		if e := current(); e != nil {
			st["transport"] = e.Status()
		}
		if rc.member != nil {
			st["membership"] = rc.member.Status()
		}
		return st
	}, rc.log)
	return nil
}

// candidateArgs is the command line of an update candidate: the running
// process's own arguments with the probation flags replaced, so a flag
// added later never has to be threaded through by hand. A flag may come
// as --name value or --name=value.
func candidateArgs(args []string, peers []string) []string {
	skipValue := map[string]bool{"--probation-peers": true, "-probation-peers": true}
	skip := map[string]bool{"--probation": true, "-probation": true, "--no-update": true, "-no-update": true}
	out := make([]string, 0, len(args)+4)
	for i := 0; i < len(args); i++ {
		a := args[i]
		name := a
		if eq := strings.IndexByte(a, '='); eq > 0 {
			name = a[:eq]
		}
		switch {
		case skip[name]:
			continue
		case skipValue[name]:
			if name == a && i+1 < len(args) {
				i++ // the value is the next argument
			}
			continue
		}
		out = append(out, a)
	}
	out = append(out, "--probation", "--no-update")
	if len(peers) > 0 {
		out = append(out, "--probation-peers", strings.Join(peers, ","))
	}
	return out
}

// acceptSecondOwners turns on, once and for good, the store's acceptance
// of a second member under a storage index another member uses here. An
// update candidate on probation leaves the store as it found it: the
// version that started it is still the one in place, and takes the store
// back if the candidate fails. The first run after that, as the installed
// version, makes the change. A store that cannot record it keeps refusing
// and the next start tries again.
func acceptSecondOwners(st *store.Store, probation bool, lg *slog.Logger) {
	if probation || st.SecondOwners() {
		return
	}
	if err := st.AcceptSecondOwners(); err != nil {
		lg.Error("the store still refuses a second owner under a storage index: the change could not be recorded", "err", err)
		return
	}
	lg.Info("the store accepts a second owner under a storage index from now on")
}

// openStore opens the share store under the storage disk. The disk itself
// must exist, which the store checks; its redundanet3 directory is ours to
// create.
func openStore(disk, dataDir string, floorGB int64, lg *slog.Logger) (*store.Store, error) {
	return openStoreDay(disk, dataDir, floorGB, 0, lg)
}

// openStoreDay opens the store with the day it counts by: the agent's, 24
// hours or what --trial-day gave it, which the store keeps and never
// takes a shorter one after; zero, from a command beside the agent, is
// the day the store has.
func openStoreDay(disk, dataDir string, floorGB int64, day time.Duration, lg *slog.Logger) (*store.Store, error) {
	if fi, err := os.Stat(disk); err != nil || !fi.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", disk)
	}
	root := filepath.Join(disk, "redundanet3")
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, err
	}
	return store.Open(store.Config{Root: root, RecordPath: filepath.Join(dataDir, "storage-id"), Floor: floorGB << 30, Day: day, Log: lg})
}

const trialDayUsage = "for a trial, on a network that is not the one built in: how long a day is taken to be for everything a storage device keeps for a number of days, as 10m; 24 hours when not given"

// checkTrialDay refuses --trial-day where it would cost anyone data. A
// short day shortens every wait a storage device keeps data for (the
// immunity, the 30 days after a deletion, the grace, the retention lock),
// so it is for a network made to try those waits, never for the one this
// binary was built for; and the device says at every start that it runs
// with one.
func checkTrialDay(day time.Duration, network string, lg *slog.Logger) error {
	if day == 0 {
		return nil
	}
	if day < time.Second || day > 24*time.Hour || day%time.Second != 0 {
		return errors.New("--trial-day: a whole number of seconds, from 1s to 24h")
	}
	if d, err := builtinDescriptor(); err == nil && d.Network == network {
		return fmt.Errorf("--trial-day is refused on the network %q, which this binary was built for: a short day would drop its data early", network)
	}
	lg.Warn("started for a trial: a day is shorter than 24 hours for everything kept for a number of days. Not for data anyone needs", "day", day)
	return nil
}

// storeMaintenance drops the index rows whose file is gone (once a day),
// expires stale partial shares, scrubs complete ones at
// a rate that covers the store about once a month, purges the shares of
// tombstones past the window, applies membership-driven deletion on
// this server's own clock, notes since when each storage device has
// been on the list, and tells the store the retention lock the manifest
// asks for.
func storeMaintenance(ctx context.Context, st *store.Store, active func(identity.Key) bool, grace func() time.Duration, listed func() ([]identity.Key, bool), lock func() (int, bool), closed func([]store.ScrubDay), lg *slog.Logger) {
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	var looked time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if st.Available() != nil {
			continue
		}
		// Once a day, and ten minutes after a start: rows without a file.
		if time.Since(looked) >= 24*time.Hour {
			looked = time.Now()
			if checked, dropped, err := st.DropMissing(ctx); err != nil && ctx.Err() == nil {
				lg.Warn("shares without a file not dropped", "checked", checked, "err", err)
			} else if dropped > 0 {
				lg.Warn("shares dropped from the index: their files are not on the disk", "checked", checked, "dropped", dropped)
			}
			// And what the index keeps of each owner's shares against the
			// shares themselves: a quota is measured by it.
			if differed, err := st.CheckHeld(); err != nil {
				lg.Warn("what each owner holds was not counted again", "err", err)
			} else if differed {
				lg.Warn("what the index kept of each owner's shares did not match the shares; it was counted again")
			}
		}
		storeTick(ctx, st, active, grace, listed, lock, closed, lg)
	}
}

// storeTick is what the store's maintenance does every ten minutes.
func storeTick(ctx context.Context, st *store.Store, active func(identity.Key) bool, grace func() time.Duration, listed func() ([]identity.Key, bool), lock func() (int, bool), closed func([]store.ScrubDay), lg *slog.Logger) {
	// The retention lock first, so that nothing below drops what a lock
	// set since the last tick keeps. Also the moment a weaker lock that
	// has waited its time comes into force.
	if lock != nil {
		if days, ok := lock(); ok {
			if _, err := st.ApplyLock(days); err != nil {
				lg.Warn("the retention lock not noted", "err", err)
			}
		}
	}
	// The storage devices of the list, each with the day this node first
	// saw it there: a surplus share is given up on the word of those that
	// have been on it for a week (surplus.Settled), and of no other.
	if listed != nil {
		if keys, ok := listed(); ok {
			if err := st.NoteStorage(keys); err != nil {
				lg.Warn("the list of storage devices not noted", "err", err)
			}
		}
	}
	if n, err := st.ExpirePartials(7 * 24 * time.Hour); err != nil {
		lg.Warn("partial shares not expired", "err", err)
	} else if n > 0 {
		lg.Info("partial shares expired", "count", n)
	}
	if n, err := st.PurgeTombstones(); err != nil {
		lg.Warn("tombstones not purged", "err", err)
	} else if n > 0 {
		lg.Info("tombstoned objects purged after the window", "count", n)
	}
	if active != nil {
		if purged, err := st.ApplyMembership(active, grace()); err != nil {
			lg.Warn("membership not applied to the store", "err", err)
		} else if len(purged) > 0 {
			lg.Info("members' data purged after the grace period", "members", len(purged))
		}
	}
	shares, _, err := st.Totals()
	if err != nil {
		return
	}
	limit := int(shares/4320) + 1 // 4320 ticks a month
	if checked, failed, err := st.Scrub(ctx, limit); err != nil && ctx.Err() == nil {
		lg.Warn("scrub failed", "err", err)
	} else if failed > 0 {
		lg.Warn("scrub removed corrupt shares", "checked", checked, "failed", failed)
	}
	// The days that ended since the last look, with what the scrub
	// did on each: what a hub that asks is told of them.
	if days, err := st.CloseDays(); err != nil {
		lg.Warn("the scrub's days not closed", "err", err)
	} else if len(days) > 0 && closed != nil {
		closed(days)
	}
}

// shareCensus adapts the store's census to the wire for the hub channel.
// The store is read a page at a time and each page goes to the hub before
// the next is read: a store's whole list, which every new hub channel
// asks for, is never in memory at once.
func shareCensus(st *store.Store) func(since uint64, frame func(*wire.ShareCensus) error) (uint64, error) {
	if st == nil {
		return nil
	}
	return func(since uint64, frame func(*wire.ShareCensus) error) (uint64, error) {
		if since > 0 {
			if g, err := st.Generation(); err != nil || g == since {
				return since, err
			}
		}
		return st.CensusPages(since, wire.ShareChunk, func(d *store.CensusDelta) error {
			out := &wire.ShareCensus{Since: d.Since, Generation: d.Generation, Added: make([]wire.ShareEntry, 0, len(d.Added)), Removed: make([]wire.ShareKey, 0, len(d.Removed)), Tombstones: make([]wire.TombstoneEntry, 0, len(d.Tombstones))}
			for _, e := range d.Added {
				out.Added = append(out.Added, wire.ShareEntry{StorageIndex: e.StorageIndex, Number: e.Number, Owner: e.Owner, Size: e.Size, K: e.K, N: e.N, DescriptorHash: e.DescriptorHash})
			}
			for _, k := range d.Removed {
				out.Removed = append(out.Removed, wire.ShareKey{StorageIndex: k.StorageIndex, Number: k.Number, Owner: k.Owner})
			}
			for _, t := range d.Tombstones {
				out.Tombstones = append(out.Tombstones, wire.TombstoneEntry{StorageIndex: t.StorageIndex, Owner: t.Owner, DescriptorHash: t.DescriptorHash, Purged: t.Purged})
			}
			return frame(out)
		})
	}
}

// manifestPolicy answers the storage server's questions from the manifest.
type manifestPolicy struct{ rc *runtimeConfig }

func (p *manifestPolicy) Network() string { return p.rc.state.Network }

// Revoke keeps a revocation a peer delivered: applied, persisted, and the
// connections of the revoked device closed through the recheck.
func (p *manifestPolicy) Revoke(r *identity.SignedRevocation) error {
	if p.rc.member == nil {
		return errors.New("no membership on this device")
	}
	_, err := p.rc.member.AddRevocation(r)
	return err
}

// EndSeats keeps a member's word that every seat it made before a moment
// is ended (RFC 0007), as Revoke keeps a revocation.
func (p *manifestPolicy) EndSeats(r *identity.SignedSeatsEnded) error {
	if p.rc.member == nil {
		return errors.New("no membership on this device")
	}
	_, err := p.rc.member.AddSeatsEnded(r)
	return err
}

// Admit is the rule a connection is made by, asked again for a seat at
// every request: a seat ends by the clock, with no word from anybody.
func (p *manifestPolicy) Admit(peer identity.Peer) error { return p.rc.allow(peer) }

func (p *manifestPolicy) Device() identity.Key { return p.rc.device }

func (p *manifestPolicy) Converting() (int, int, bool) {
	m := p.rc.current()
	if m == nil {
		return 0, 0, false
	}
	e, ok := m.Converting(time.Now())
	return e.K, e.N, ok
}

// revokedDevice says whether a member revoked a device: every
// certificate of it, which is a revocation with serial 0. One that names
// a serial ends a certificate, and the device goes on with another.
func revokedDevice(member identity.Key, revocations func() []*identity.SignedRevocation) func(identity.Key) bool {
	return func(device identity.Key) bool {
		if revocations == nil {
			return false
		}
		for _, r := range revocations() {
			if r.Revocation.Member == member && r.Revocation.Device == device && r.Revocation.Serial == 0 {
				return true
			}
		}
		return false
	}
}

// A storage server asks a policy that is a shareproto.Encoder and no
// other what it stores under: this line keeps the agent's policy one
// that is asked.
var _ shareproto.Encoder = (*manifestPolicy)(nil)

// Stores, Repairs and PerServer are shareproto.Encoder: the manifest's
// own rules for the encoding of what this server stores. With no
// manifest in hand nothing is stored, as no member is active then.
func (p *manifestPolicy) Stores(k, n int) bool {
	m := p.rc.current()
	return m != nil && m.Stores(k, n)
}

func (p *manifestPolicy) Repairs(k, n int) bool {
	m := p.rc.current()
	return m != nil && m.Repairs(k, n)
}

func (p *manifestPolicy) PerServer(k, n int) int {
	m := p.rc.current()
	if m == nil {
		return 1
	}
	return m.PerServer(k, n)
}

// memberActive says whether a member is listed and active: what starts
// and clears the store's grace clock for membership-driven deletion.
func (p *manifestPolicy) memberActive(k identity.Key) bool {
	m := p.rc.current()
	if m == nil {
		return true // no manifest in hand is no reason to start a clock
	}
	mem := m.MemberByKey(k)
	return mem != nil && mem.Status == manifest.StatusActive
}

// storageListed is the storage devices of the list in force, which the
// store keeps the days of. False with no list in hand: that is no reason
// to forget who was on the last one.
func (p *manifestPolicy) storageListed() ([]identity.Key, bool) {
	m := p.rc.current()
	if m == nil {
		return nil, false
	}
	keys := make([]identity.Key, 0, len(m.Storage))
	for _, s := range m.Storage {
		keys = append(keys, s.Device)
	}
	return keys, true
}

// lockDays is the retention lock the manifest in force asks for, 0 for
// none. False with no manifest in hand, which asks for nothing: the store
// goes on with the lock it has.
func (p *manifestPolicy) lockDays() (int, bool) {
	m := p.rc.current()
	if m == nil {
		return 0, false
	}
	return m.LockDays(), true
}

// grace is the manifest's grace_days, and 0 with no manifest in hand,
// which names none: the store goes on with the grace it has in force
// (store.ApplyGrace).
func (p *manifestPolicy) grace() time.Duration {
	if m := p.rc.current(); m != nil && m.Network.GraceDays > 0 {
		return time.Duration(m.Network.GraceDays) * 24 * time.Hour
	}
	return 0
}

func (p *manifestPolicy) IsHub(k identity.Key) bool {
	m := p.rc.current()
	return m != nil && m.HubByKey(k) != nil
}

func (p *manifestPolicy) MemberStatus(k identity.Key) (bool, bool) {
	m := p.rc.current()
	if m == nil {
		return false, false
	}
	mem := m.MemberByKey(k)
	if mem == nil {
		return false, false
	}
	return mem.Status == "active", mem.Status == "leaving"
}

// OwnerCap is the RFC's per-server bound, by the manifest's formula.
func (p *manifestPolicy) OwnerCap(owner identity.Key) int64 {
	m := p.rc.current()
	if m == nil {
		return 0
	}
	return m.OwnerCap(owner, p.rc.device)
}

// hubAddrs is where a manifest's hubs are reached, in its order.
func hubAddrs(man *manifest.Manifest) []transport.HubAddr {
	var hubs []transport.HubAddr
	for _, h := range man.Hubs {
		hubs = append(hubs, transport.HubAddr{Key: h.Key, UDP: h.Relay, TCP: h.TCPAddr()})
	}
	return hubs
}

// runProbation is the candidate agent's side of a self-update: the hubs
// answer, by the rule hubsBack applies, and the peers the previous agent
// had are back, by the rule peersBack applies.
func runProbation(ctx context.Context, ep *transport.Endpoint, peers []identity.Key, storage map[string]bool) error {
	start := time.Now()
	deadline := time.After(probationDeadline)
	t := time.NewTicker(500 * time.Millisecond)
	defer t.Stop()
	var missing []string
	hubsUp := false
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline:
			if !hubsUp {
				return errors.New("probation: no hub answered within the deadline")
			}
			return fmt.Errorf("probation: %d of %d peers did not come back within the deadline: %s", len(missing), len(peers), strings.Join(missing, ", "))
		case <-t.C:
		}
		st := ep.Status()
		hubsUp = hubsBack(st.Hubs, time.Since(start))
		have := map[string]bool{}
		for _, s := range st.Sessions {
			if s.Relay || s.Direct != "" {
				have[s.Peer] = true
			}
		}
		var ok bool
		if ok, missing = peersBack(peers, have, storage, time.Since(start)); ok && hubsUp {
			fmt.Println(probationOK)
			<-ctx.Done() // keep serving until the supervisor stops us
			return nil
		}
	}
}

// keepLog keeps the service log bounded where this process's output is
// that file, as a launch agent's on macOS is: at start, and once a day.
// The log goes to os.Stderr.
func keepLog(ctx context.Context, dataDir string, lg *slog.Logger) {
	path := filepath.Join(dataDir, logfile.Name)
	if !logfile.Writing(os.Stderr, path) {
		return
	}
	trim := func() {
		done, err := logfile.Trim(path, logfile.Most, logfile.Keep)
		switch {
		case err != nil:
			lg.Warn("the service log was not trimmed", "err", err)
		case done:
			lg.Info("the service log was trimmed: its newest part is in "+logfile.Name+".1", "kept_mb", logfile.Keep>>20)
		}
	}
	trim()
	t := time.NewTicker(24 * time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			trim()
		}
	}
}

// logEvery logs the status as a line: a minute after start, once the
// device has had time to find its peers, and then at every interval. The
// line lists every session the device holds, tens of kilobytes on a
// network of a few dozen devices, so the interval is an hour by default.
func logEvery(ctx context.Context, every time.Duration, status func() any, lg *slog.Logger) {
	first := min(time.Minute, every)
	t := time.NewTimer(first)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			b, _ := json.Marshal(status())
			lg.Info("status", "snapshot", string(b))
			t.Reset(every)
		}
	}
}

// pairFromPage pairs a new device with the phrase typed on the page. The
// words must be this member's: a phrase of another member would certify
// the new device for that member from this one's page, which nobody means.
func pairFromPage(ctx context.Context, rc *runtimeConfig, code, phrase string, storage, withKey bool) (api.Device, error) {
	seed, err := identity.ParsePhrase(strings.Fields(phrase))
	if err != nil {
		return api.Device{}, err
	}
	defer seed.Zero()
	if seed.MemberKey() != rc.state.Member {
		return api.Device{}, errors.New("these twelve words are not the recovery phrase of this device's member")
	}
	// A storage node that asks to go on without the key is answered from
	// a terminal, where the revocation of its certificate is shown.
	pd, _, err := pairDevice(ctx, rc.dataDir, rc.state.Network, strings.TrimSpace(code), seed, storage, withKey, 0, false)
	if err != nil {
		return api.Device{}, err
	}
	return api.Device{Key: pd.Device, Name: pd.Name, Roles: pd.Roles, PairedAt: pd.PairedAt}, nil
}

// errSeatAsks is what the commands of a device on a seat say of what a
// seat does not do.
var errSeatAsks = errors.New("this device runs on a seat: it holds no key of the member, pairs and revokes no device, and asks the member's other devices nothing but its buckets")

// seatAgent is what an agent on a seat (RFC 0005) stores with: the
// engine, which makes an object's key from a secret of the seat's own
// and is given no secret of the member, and the S3 interface with no
// head, which keeps no bucket and attaches to the device that made the
// seat. There is no head, no job and no book of seats on a seat, and
// TestASeatsAgentHasNoHeadAndNoJobs keeps this function to that.
func seatAgent(rc *runtimeConfig, client *shareproto.Client, ldb *localdb.DB, dev *identity.DeviceKey, spoolDir string, current func() *transport.Endpoint, credentials string, attach []s3.AutoAttach, life *seatLife) (*s3.Service, error) {
	// A seat that ends signs with the certificate it has now, and its
	// interface answers 503 once that one has ended.
	var certNow func() *identity.SignedCertificate
	var ended func() bool
	var ends func() time.Time
	asks := false
	if life != nil {
		certNow, ended = life.Certificate, life.Ended
		ends = func() time.Time { return life.Certificate().Certificate.EndsAt }
		asks = life.from != nil
	}
	eng, err := engine.New(engine.Config{Network: rc.state.Network, Member: rc.state.Member, Device: dev, Cert: &rc.state.Certificate, CertNow: certNow,
		Manifest: rc.current, Client: client, DB: ldb, SpoolDir: spoolDir, Log: rc.log,
		NoPath: func(peer identity.Key) bool {
			e := current()
			return e != nil && e.NoPath(peer)
		},
		Connected: func(peer identity.Key) bool {
			e := current()
			return e != nil && e.Connected(peer)
		}})
	if err != nil {
		return nil, err
	}
	// The devices that stand by for the one that made the seat, as the
	// seat's issuer named them (RFC 0007): a bucket is followed to one
	// of them, and to no other. A list that does not read is none.
	standbys, err := seat.Standbys(rc.dataDir, rc.state)
	if err != nil {
		rc.log.Error("the list of the devices that stand by for the one that keeps this seat's buckets did not read: the device follows a bucket to none of them until its seat is signed again", "err", err)
		standbys = nil
	}
	buckets, err := s3.NewService(s3.ServiceConfig{DataDir: rc.dataDir, Engine: eng, Keeper: rc.keeper, Standbys: standbys, Member: rc.state.Member, Device: rc.device, Log: rc.log,
		Ask: askKeeper(client), Credentials: credentials, AttachAtStart: attach, SeatEnded: ended, SeatEnds: ends, SeatAsks: asks})
	if err != nil {
		// On a seat the interface is the whole agent: one that does not
		// start is said at once, where a container's log shows it.
		return nil, fmt.Errorf("the S3 interface of this seat: %w", err)
	}
	if life != nil {
		// What the issuer says each time it signs the seat again.
		last := fmt.Sprint(standbys)
		life.stood = func(keys []identity.Key) {
			if now := fmt.Sprint(keys); now != last {
				last = now
				if err := seat.SaveStandbys(rc.dataDir, keys); err != nil {
					rc.log.Warn("the devices that stand by for the one that keeps this seat's buckets could not be written down", "err", err)
				}
				rc.log.Info("the issuer of this device's seat names the devices that stand by for the one that keeps its buckets", "standbys", len(keys))
			}
			buckets.SetStandbys(keys)
		}
		// The issuer may have answered already, before the agent
		// connected.
		if n := life.named.Load(); n != nil {
			life.stood(*n)
		}
	}
	return buckets, nil
}

// seatRecheck is how often the connections that are up are held to the
// rule they were made by: a seat that ends (RFC 0007) stays connected at
// most this long after its end. A storage server and a device of its
// member ask the rule at every request besides (admitted in
// internal/shareproto), so this is for the connection, not for what is
// answered on it.
const seatRecheck = 30 * time.Second

// recheckEvery runs f every d until ctx ends.
func recheckEvery(ctx context.Context, d time.Duration, f func()) {
	t := time.NewTicker(d)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			f()
		}
	}
}

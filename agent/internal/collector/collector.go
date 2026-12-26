// Package collector is the hub's status collector for phase 1. It keeps the
// census heartbeats devices send over the hub channel, joins them with the
// manifest and the hub's live channels, and serves the hub's status page
// and status.json.
//
// It publishes only the projection the RFC allows: names, roles, versions,
// liveness, free space, relay traffic. Never an address, a path, or a key
// the manifest does not already carry.
package collector

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/hub"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// Thresholds of the RFC's Health section: a device is down when its
// heartbeat has been missing for ten minutes, dead after the manifest's
// repair_after_hours, three days when the manifest does not say.
const (
	downAfter        = 10 * time.Minute
	defaultDeadAfter = 72 * time.Hour
	saveEvery        = 30 * time.Second
	// forgetAfter is how long a device that is not a listed storage server
	// stays in the census without a heartbeat. It comes back with its next
	// one: the census holds nothing of a client but its last report.
	forgetAfter = 7 * 24 * time.Hour
)

// Config wires a collector.
type Config struct {
	Device   identity.Key                                          // this hub
	Manifest func() *manifest.Manifest                             // the current manifest, may return nil
	Live     func() hub.Status                                     // the hub's channels right now; set with SetLive after the hub starts
	Path     string                                                // the census file kept across restarts; "" keeps it in memory
	Fetch    func(ctx context.Context, url string) ([]byte, error) // defaults to an HTTP GET with a timeout
	// Revocations is every device revocation the hub keeps; nil means none.
	// A revoked device leaves the census.
	Revocations func() []*identity.SignedRevocation
	// Placement is the SQLite file of the placement table; "" keeps it in
	// memory, for tests.
	Placement string
	// Signer is the hub's device key, which signs repair tasks; nil means
	// this hub never schedules repair.
	Signer  *identity.DeviceKey
	Started time.Time
	Now     func() time.Time
	// Version is the version this hub runs, which its page says: a member
	// reads there whether the hub knows what a release brought (a storage
	// node that gives up its key is converted once the hub does, RFC 0006
	// step 4). Empty shows none, as the page of a hub from before does.
	Version string
	// Day is how long a day is taken to be where the hub counts in days
	// what a storage device counts by its own day: how long a server must
	// have been listed before a surplus hint is weighed on its word. Zero
	// is 24 hours; a hub started for a trial is given less.
	Day time.Duration
	Log *slog.Logger
	// Pair, when set, answers /pair/ on the status page: the hub's mailbox
	// that relays a pairing between two devices that cannot reach each other.
	Pair http.Handler
}

// entry is what the collector remembers about one device.
type entry struct {
	Member   identity.Key `json:"member"`
	Carrier  string       `json:"carrier"`
	LastSeen time.Time    `json:"last_seen"`
	Census   wire.Census  `json:"census"`
}

// Collector is a running collector.
type Collector struct {
	cfg  Config
	log  *slog.Logger
	tmpl *template.Template

	// tick is held for a whole scheduling tick, and pass while the table
	// is read for a computation: see placed. Where more than one is
	// held they are taken in this order: tick, pass, mu.
	tick sync.Mutex
	pass sync.Mutex
	// reads, when set, is called while the table is read off the lock,
	// before the first row is: for the tests.
	reads func()

	mu      sync.Mutex
	entries map[identity.Key]*entry
	pl      *placement // the placement table, from the share census
	send    func(device identity.Key, typ byte, v any) error
	rep     repairState
	dirty   bool

	pageMu   sync.Mutex // the served copy; never held with mu
	pageAt   time.Time  // when the served copy was ready
	pageJSON []byte
	pageHTML []byte
	// pageNext is closed when the status being computed is ready or has
	// failed; nil while none is being computed.
	pageNext chan struct{}
}

//go:embed templates/status.html
var templates embed.FS

// New loads the census kept on disk, if any.
func New(cfg Config) (*Collector, error) {
	if cfg.Manifest == nil {
		return nil, errors.New("collector: a manifest source is required")
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Started.IsZero() {
		cfg.Started = cfg.Now()
	}
	if cfg.Fetch == nil {
		cfg.Fetch = httpFetch
	}
	pl, err := openPlacement(cfg.Placement)
	if err != nil {
		return nil, err
	}
	c := &Collector{cfg: cfg, log: cfg.Log.With("component", "collector"), entries: map[identity.Key]*entry{}, pl: pl, rep: repairState{hinted: map[objectKey]time.Time{}}}
	funcs := template.FuncMap{"short": short, "since": c.since, "gb": gb, "size": size, "dur": dur, "pct": pct, "plural": plural, "gaps": gaps}
	tmpl, err := template.New("status.html").Funcs(funcs).ParseFS(templates, "templates/status.html")
	if err != nil {
		_ = pl.close()
		return nil, err
	}
	c.tmpl = tmpl
	if cfg.Path != "" {
		if err := c.load(); err != nil {
			_ = pl.close()
			return nil, err
		}
	}
	return c, nil
}

// Close releases the placement table; Save first.
func (c *Collector) Close() error {
	// A status that is being computed for the page reads the table: it is
	// let finish before the table is closed.
	c.pageMu.Lock()
	next := c.pageNext
	c.pageMu.Unlock()
	if next != nil {
		<-next
	}
	// So is a tick, and a computation that reads the table off the lock.
	c.tick.Lock()
	defer c.tick.Unlock()
	c.pass.Lock()
	defer c.pass.Unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pl.close()
}

// SetLive gives the collector the hub's live view once the hub exists.
func (c *Collector) SetLive(live func() hub.Status) {
	c.mu.Lock()
	c.cfg.Live = live
	c.mu.Unlock()
}

// SetSend gives the collector the hub's channel writer, for repair tasks
// and release hints; the hub's Send fits. The collector calls it with its
// lock held, so send must never wait for the device: the hub's queues the
// frame and returns.
func (c *Collector) SetSend(send func(device identity.Key, typ byte, v any) error) {
	c.mu.Lock()
	c.send = send
	c.mu.Unlock()
}

// Record keeps a device's heartbeat; the hub calls it.
func (c *Collector) Record(peer identity.Peer, carrier string, cs wire.Census) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[peer.Device] = &entry{Member: peer.Member, Carrier: carrier, LastSeen: c.cfg.Now(), Census: cs}
	c.dirty = true
}

// RecordShares applies a chunk of a storage node's share census to the
// placement table. A chunk since generation zero under a new generation
// replaces what the table held for the device.
func (c *Collector) RecordShares(peer identity.Peer, sc *wire.ShareCensus) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.pl.apply(peer.Device, sc, c.cfg.Now()); err != nil {
		c.log.Warn("share census not recorded", "device", peer.Device.Short(), "err", err)
	}
}

// Objects classifies every object the placement table knows, with the
// grid summary: what the repair scheduler and the page work from. The
// objects are the ones kept from the last reading of the table while
// nothing changed, and not the caller's to change; the summary is the
// caller's own.
func (c *Collector) Objects() ([]Object, *Grid, error) {
	comp, err := c.placed(c.cfg.Now(), c.cfg.Manifest())
	if err != nil {
		return nil, nil, err
	}
	return comp.objects, comp.grid.copyOf(), nil
}

// placed answers the computation that stands for now, and makes one when
// none does. The caller holds none of the collector's locks.
//
// Making one reads every share the table holds, which is seconds on a
// large network, and under the collector's lock those were seconds in
// which no heartbeat, no census and no report of a task was taken: up to
// 3.0.73 the lock was held throughout. Now the table is read off the
// lock, by a connection of its own (reading). The lock is held to take
// the counts of what was written and to begin the reading, both of the
// same table, and once more to keep what was computed; in between, the
// table goes on being written and the reading does not see it.
//
// So a computation can be of a table a few seconds older than the one in
// force when it is used. That is what it always was to those who sent
// what arrived meanwhile, since they waited for the lock; what is new is
// that the collector's own records are then ahead of it, and Schedule
// says what it does about that. A computation read while something was
// written is kept under the counts it was read at: whoever asks next
// reads the table again.
//
// One computation is made at a time. Whoever asks meanwhile waits for it,
// and has it if nothing was written since.
//
// A table kept in memory has one connection and is read under the lock.
func (c *Collector) placed(now time.Time, m *manifest.Manifest) (*computed, error) {
	c.pass.Lock()
	defer c.pass.Unlock()
	c.mu.Lock()
	p := c.pl
	alive, servers := c.aliveServers(now, m)
	enc, conv := encodingOfManifest(m)
	want, err := p.wanted(now, alive, servers, enc, conv)
	if err != nil {
		c.mu.Unlock()
		return nil, err
	}
	if kept := p.kept(want, now); kept != nil {
		c.mu.Unlock()
		return kept, nil
	}
	// The one before is let go before the next is made: both at once
	// are twice the memory.
	p.last = nil
	p.passes++
	if p.rd == nil {
		defer c.mu.Unlock()
		reached, err := p.read(p.db, want, now, alive, servers, enc, conv)
		if err != nil {
			return nil, err
		}
		return want, p.keep(want, reached)
	}
	tx, err := p.reading()
	c.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if c.reads != nil {
		c.reads()
	}
	reached, err := p.read(tx, want, now, alive, servers, enc, conv)
	_ = tx.Rollback()
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return want, p.keep(want, reached)
}

// encodingOfManifest is the manifest's encoding and transition, zero
// values without a manifest.
func encodingOfManifest(m *manifest.Manifest) (manifest.Encoding, *manifest.Transition) {
	if m == nil {
		return manifest.Encoding{}, nil
	}
	return m.Network.Encoding, m.Network.EncodingTransition
}

// aliveServers lists the manifest's storage servers whose shares count:
// seen within the dead threshold, or on a channel now. A server the
// manifest retired is forgotten with its shares. Called with the lock.
func (c *Collector) aliveServers(now time.Time, m *manifest.Manifest) (map[identity.Key]bool, int) {
	alive := map[identity.Key]bool{}
	if m == nil {
		return alive, 0
	}
	deadAfter := defaultDeadAfter
	if m.Network.RepairAfterHours > 0 {
		deadAfter = time.Duration(m.Network.RepairAfterHours) * time.Hour
	}
	listed := map[identity.Key]bool{}
	for _, s := range m.Storage {
		listed[s.Device] = true
		if e, ok := c.entries[s.Device]; ok && now.Sub(e.LastSeen) <= deadAfter {
			alive[s.Device] = true
		}
	}
	if c.cfg.Live != nil {
		for _, cl := range c.cfg.Live().Clients {
			if k, err := identity.ParseKey(cl.Device); err == nil && listed[k] {
				alive[k] = true
			}
		}
	}
	for _, dev := range c.pl.devices() {
		if !listed[dev] {
			if err := c.pl.forget(dev); err == nil {
				c.log.Info("storage device retired from the manifest; its shares no longer count", "device", dev.Short())
			}
		}
	}
	return alive, len(alive)
}

// Run schedules repair and saves the census until ctx ends, then saves
// once more.
func (c *Collector) Run(ctx context.Context) {
	save := time.NewTicker(saveEvery)
	schedule := time.NewTicker(scheduleEvery)
	defer save.Stop()
	defer schedule.Stop()
	for {
		select {
		case <-ctx.Done():
			if err := c.Save(); err != nil {
				c.log.Warn("census not saved", "err", err)
			}
			return
		case <-schedule.C:
			c.Schedule(ctx)
		case <-save.C:
			c.Forget()
			if err := c.Save(); err != nil {
				c.log.Warn("census not saved", "err", err)
			}
		}
	}
}

// Forget drops from the census the devices the status page has no reason
// to show any more: a device whose member the manifest no longer lists, a
// device its member revoked, and a device that is not a listed storage
// server and has sent no heartbeat for forgetAfter. A device on a channel
// right now stays whatever else holds (a revocation covers a certificate,
// and the device may carry a later one), and so do a listed storage server,
// which must stay in sight while it is dead until the manifest retires it,
// and a hub. Without a manifest nothing is dropped. It returns how many
// went.
func (c *Collector) Forget() int {
	m := c.cfg.Manifest()
	if m == nil {
		return 0
	}
	// A device is revoked when every certificate of it is, serial 0. A
	// revocation that names a serial ends one certificate of a device
	// that goes on with another (a storage node that gave up its
	// member's key, RFC 0006 step 4): that device stays in the census.
	type pair struct{ member, device identity.Key }
	revoked := map[pair]bool{}
	note := func(r *identity.SignedRevocation) {
		if r.Revocation.Serial == 0 {
			revoked[pair{r.Revocation.Member, r.Revocation.Device}] = true
		}
	}
	if c.cfg.Revocations != nil {
		for _, r := range c.cfg.Revocations() {
			note(r)
		}
	}
	for _, r := range m.SignedRevocations() {
		note(r)
	}
	listed := map[identity.Key]bool{}
	for _, s := range m.Storage {
		listed[s.Device] = true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	live := map[identity.Key]bool{}
	if c.cfg.Live != nil {
		for _, cl := range c.cfg.Live().Clients {
			if k, err := identity.ParseKey(cl.Device); err == nil {
				live[k] = true
			}
		}
	}
	now, gone := c.cfg.Now(), 0
	for dev, e := range c.entries {
		if live[dev] || m.HubByKey(dev) != nil {
			continue
		}
		why := ""
		switch {
		case m.MemberByKey(e.Member) == nil:
			why = "its member is not in the manifest"
		case revoked[pair{e.Member, dev}]:
			why = "its member revoked it"
		case !listed[dev] && now.Sub(e.LastSeen) > forgetAfter:
			why = "no heartbeat for a week and not a listed storage server"
		default:
			continue
		}
		delete(c.entries, dev)
		c.dirty = true
		gone++
		c.log.Info("device dropped from the census", "device", dev.Short(), "why", why)
	}
	return gone
}

// Health is the collector's own state, for the hub's status line.
type Health struct {
	Devices int `json:"devices"`
}

// Health reports the collector's own state.
func (c *Collector) Health() Health {
	c.mu.Lock()
	defer c.mu.Unlock()
	return Health{Devices: len(c.entries)}
}

type file struct {
	Entries map[string]*entry `json:"entries"`
}

func (c *Collector) load() error {
	data, err := os.ReadFile(c.cfg.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var f file
	if err := json.Unmarshal(data, &f); err != nil {
		return fmt.Errorf("collector: %s: %w", c.cfg.Path, err)
	}
	for k, e := range f.Entries {
		key, err := identity.ParseKey(k)
		if err != nil {
			continue
		}
		c.entries[key] = e
	}
	return nil
}

// Save writes the census to disk when it changed since the last save.
func (c *Collector) Save() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cfg.Path == "" || !c.dirty {
		return nil
	}
	f := file{Entries: map[string]*entry{}}
	for k, e := range c.entries {
		f.Entries[k.String()] = e
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	tmp := c.cfg.Path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, c.cfg.Path); err != nil {
		return err
	}
	c.dirty = false
	return nil
}

// ---- the projection ----

// Status is what the page and status.json show.
type Status struct {
	Network          string    `json:"network"`
	Hub              string    `json:"hub"`
	HubVersion       string    `json:"hub_version,omitempty"`
	HubUptime        string    `json:"hub_uptime"`
	ManifestRevision uint64    `json:"manifest_revision"`
	GeneratedAt      time.Time `json:"generated_at"`
	Devices          []Device  `json:"devices"`
	Members          []Member  `json:"members"`
	Grid             *Grid     `json:"grid,omitempty"`
}

// Device is one device of the network as the collector knows it.
type Device struct {
	Device     string     `json:"device"`
	Name       string     `json:"name,omitempty"` // the storage name from the manifest
	Member     string     `json:"member"`
	Roles      []string   `json:"roles"`
	State      string     `json:"state"` // online, recent, down, dead, never
	Carrier    string     `json:"carrier,omitempty"`
	Since      *time.Time `json:"since,omitempty"`
	LastSeen   *time.Time `json:"last_seen,omitempty"`
	Version    string     `json:"version,omitempty"`
	OS         string     `json:"os,omitempty"`
	Uptime     uint64     `json:"uptime,omitempty"`
	Manifest   uint64     `json:"manifest,omitempty"`
	FreeBytes  *uint64    `json:"free_bytes,omitempty"`
	TotalBytes *uint64    `json:"total_bytes,omitempty"`
	Storage    string     `json:"storage,omitempty"`  // the store's state: "ok" or why it is not serving
	Shares     uint64     `json:"shares"`             // complete shares the node holds
	Stored     uint64     `json:"stored_bytes"`       // their bytes as accounted
	Verified   string     `json:"verified,omitempty"` // day the oldest integrity check of a share dates from: every share was read back since
	Direct     int        `json:"peers_direct"`
	Relayed    int        `json:"peers_relayed"`
	// Reach is how reachable the device found itself for a direct
	// connection (wire.Reach*), and IPv6 whether it has a public IPv6
	// address: labels the device worked out, never an address.
	Reach string `json:"reach,omitempty"`
	IPv6  bool   `json:"ipv6,omitempty"`
	// The numbers behind Reach, differences between public ports and
	// never a port: PortAcross from one socket toward the hub's two
	// ports, PortGaps between sockets opened one after the other,
	// PortKept when those had their own port number outside. Router is
	// who holds the public address (wire.Router*).
	PortAcross int32   `json:"port_across,omitempty"`
	PortGaps   []int32 `json:"port_gaps,omitempty"`
	PortKept   bool    `json:"port_kept,omitempty"`
	Router     string  `json:"router,omitempty"`
	// PortBand is how wide the band of public ports the device was seen
	// at is (its ranges together, when they are a few far apart), PortPooled whether it got more than one public address at
	// once, and PCP whether something upstream answers the port control
	// protocol.
	PortBand   int32  `json:"port_band,omitempty"`
	PortPooled bool   `json:"port_pooled,omitempty"`
	PCP        bool   `json:"pcp,omitempty"`
	RelayIn    uint64 `json:"relay_bytes_in"`
	RelayOut   uint64 `json:"relay_bytes_out"`
	Update     string `json:"update,omitempty"`
}

// Member is one member with the count of its devices and the usage the
// storage nodes account to it.
type Member struct {
	Name           string `json:"name"`
	Status         string `json:"status"`
	ContributionGB int    `json:"contribution_gb"`
	AllocationGB   int    `json:"allocation_gb"`
	Devices        int    `json:"devices"`
	Online         int    `json:"online"`
	StoredBytes    int64  `json:"stored_bytes"`                    // bytes of shares servers account to the member
	StoredData     int64  `json:"stored_data_bytes"`               // the data those shares hold: each encoding's bytes times k over n, as an allocation is counted
	Objects        int    `json:"objects"`                         // distinct objects with at least one complete share
	LastBackup     string `json:"last_backup,omitempty"`           // day of the newest backup of any device, "" when none
	LastVerified   string `json:"last_verified_restore,omitempty"` // day of the newest passing restore test
	VerifyStreak   int    `json:"verify_streak"`                   // the longest run of weeks in a row with a passing restore test among the member's devices
	UnderPlaced    int    `json:"under_placed"`                    // the member's objects short of a share or of spread
	Unreadable     int    `json:"unreadable"`                      // the member's objects below k shares
	OldEncoding    int    `json:"old_encoding,omitempty"`          // objects still under the encoding a transition retires
	OldBytes       int64  `json:"old_encoding_bytes,omitempty"`    // their bytes, accounted at zero until the deadline
	// The objects under the old encoding, told apart by what the member's
	// devices say of their conversion. ToConvert: a device still has
	// snapshots to convert. OldCopies: copies awaiting deletion, because
	// the member deleted them or because every device of the member that
	// backs up says it converted everything. OldUndecided: no device says
	// how far it is, so the hub cannot tell which they are.
	ToConvert    int `json:"to_convert,omitempty"`
	OldCopies    int `json:"old_copies,omitempty"`
	OldUndecided int `json:"old_undecided,omitempty"`
}

// Status computes the projection now.
func (c *Collector) Status() Status {
	now := c.cfg.Now()
	m := c.cfg.Manifest()
	// Before the lock: the table is read without it.
	comp, err := c.placed(now, m)
	if err != nil {
		c.log.Warn("placement not computed", "err", err)
		comp = nil
	}
	c.mu.Lock()
	live := c.cfg.Live
	entries := make(map[identity.Key]entry, len(c.entries))
	for k, e := range c.entries {
		entries[k] = *e
	}
	_, conv := encodingOfManifest(m)
	var old *manifest.Encoding
	counting := false
	if conv != nil {
		from := conv.From
		old = &from
		if d, err := conv.DeadlineTime(); err == nil && !now.Before(d) {
			counting = true
		}
	}
	var objects []Object
	var grid *Grid
	servers := 0
	if comp != nil {
		objects, grid, servers = comp.objects, comp.grid.copyOf(), comp.servers
	}
	// The usage is the computation's own: summed in the same reading of
	// the table as its objects.
	usedBytes, oldBytes, usedObjects, oldObjects, usedData, err := c.pl.usageWithData(comp, old, counting)
	if err != nil {
		c.log.Warn("usage not computed", "err", err)
	}
	if grid != nil && m != nil {
		grid.RepairRunning, grid.RepairDone, grid.RepairFailed = c.taskCounts(now)
		out := plan(c.planInput(now, m, objects, servers))
		grid.RepairBlocked, grid.RepairShort = out.blocked, out.short
		grid.Scheduler = c.rep.scheduler
	}
	c.mu.Unlock()

	st := Status{Hub: c.cfg.Device.String(), HubVersion: c.cfg.Version, HubUptime: now.Sub(c.cfg.Started).Round(time.Second).String(), GeneratedAt: now}
	deadAfter := defaultDeadAfter
	type listed struct{ name, member string }
	storage := map[identity.Key]listed{}
	memberName := map[identity.Key]string{}
	if m != nil {
		st.Network = m.Network.Name
		st.ManifestRevision = m.Revision
		if m.Network.RepairAfterHours > 0 {
			deadAfter = time.Duration(m.Network.RepairAfterHours) * time.Hour
		}
		for _, mem := range m.Members {
			memberName[mem.Key] = mem.Name
		}
		for _, s := range m.Storage {
			storage[s.Device] = listed{s.Name, s.Member}
		}
	}
	channels := map[identity.Key]hub.ClientStatus{}
	if live != nil {
		for _, cl := range live().Clients {
			if k, err := identity.ParseKey(cl.Device); err == nil {
				channels[k] = cl
			}
		}
	}

	known := map[identity.Key]bool{}
	for k := range storage {
		known[k] = true
	}
	for k := range entries {
		known[k] = true
	}
	for k := range channels {
		known[k] = true
	}
	perMember := map[string]*Member{}
	lastBackup, lastVerify := map[string]time.Time{}, map[string]time.Time{}
	streaks := map[string]int{}
	// converting is, per member, what its devices say of their conversion
	// to the manifest's encoding: whether one has snapshots left, how many
	// say they have none, and how many back up and say nothing.
	type conversionSaid struct {
		left             bool
		finished, silent int
	}
	converting := map[string]conversionSaid{}
	for k := range known {
		d := Device{Device: k.String(), State: "never"}
		var memberKey identity.Key
		if l, ok := storage[k]; ok {
			d.Name, d.Member, d.Roles = l.name, l.member, []string{identity.RoleStorage}
		}
		if e, ok := entries[k]; ok {
			memberKey = e.Member
			last := e.LastSeen
			d.LastSeen = &last
			d.Version, d.OS, d.Uptime, d.Manifest, d.Update = e.Census.Version, e.Census.OS, e.Census.Uptime, e.Census.Manifest, e.Census.Update
			if len(e.Census.Roles) > 0 {
				d.Roles = e.Census.Roles
			}
			if s := e.Census.Storage; s != nil {
				free, total := s.FreeBytes, s.TotalBytes
				d.FreeBytes, d.TotalBytes = &free, &total
				d.Storage, d.Shares, d.Stored = s.State, s.Shares, s.Bytes
				if !s.Verified.IsZero() {
					d.Verified = s.Verified.UTC().Format("2006-01-02")
				}
			}
			if n := e.Census.NAT; n != nil {
				if r := n.Reach(); r != wire.ReachUnknown {
					d.Reach = r
				}
				d.IPv6 = n.IPv6
				m := n.Measured()
				d.PortAcross, d.PortGaps, d.PortKept, d.Router = m.Across, m.Gaps, m.Kept, m.Router
				d.PortBand, d.PortPooled, d.PCP = m.Band, m.Pooled, m.PCP
			}
			for _, p := range e.Census.Peers {
				if p.Direct {
					d.Direct++
				} else if p.Relay {
					d.Relayed++
				}
			}
			switch age := now.Sub(e.LastSeen); {
			case age > deadAfter:
				d.State = "dead"
			case age > downAfter:
				d.State = "down"
			default:
				d.State = "recent"
			}
		}
		if cl, ok := channels[k]; ok {
			d.State, d.Carrier, d.RelayIn, d.RelayOut = "online", cl.Carrier, cl.BytesIn, cl.BytesOut
			since := cl.Since
			d.Since = &since
			if mk, err := identity.ParseKey(cl.Member); err == nil {
				memberKey = mk
			}
		}
		if d.Member == "" {
			if n, ok := memberName[memberKey]; ok {
				d.Member = n
			} else if !memberKey.IsZero() {
				d.Member = memberKey.Short()
			}
		}
		if d.Roles == nil {
			d.Roles = []string{}
		}
		st.Devices = append(st.Devices, d)
		if e, ok := entries[k]; ok && e.Census.Backup != nil {
			b := e.Census.Backup
			// What the member's devices say of their conversion: one
			// with snapshots left makes it unfinished; a device that
			// backs up and says nothing leaves it undecided.
			cv := converting[d.Member]
			switch {
			case b.ConvertOf > 0 && b.ConvertDone < b.ConvertOf:
				cv.left = true
			case b.ConvertOf > 0:
				cv.finished++
			case !b.LastBackup.IsZero():
				cv.silent++
			}
			converting[d.Member] = cv
			if !b.Partial && b.LastBackup.After(lastBackup[d.Member]) {
				lastBackup[d.Member] = b.LastBackup
			}
			if b.VerifyOK && b.LastVerify.After(lastVerify[d.Member]) {
				lastVerify[d.Member] = b.LastVerify
			}
			if b.VerifyStreak > streaks[d.Member] {
				streaks[d.Member] = b.VerifyStreak
			}
		}
		if pm := perMember[d.Member]; pm != nil {
			pm.Devices++
			if d.State == "online" {
				pm.Online++
			}
		} else {
			perMember[d.Member] = &Member{Name: d.Member, Devices: 1, Online: boolInt(d.State == "online")}
		}
	}
	rank := map[string]int{"online": 0, "recent": 1, "down": 2, "dead": 3, "never": 4}
	sort.Slice(st.Devices, func(i, j int) bool {
		a, b := st.Devices[i], st.Devices[j]
		if rank[a.State] != rank[b.State] {
			return rank[a.State] < rank[b.State]
		}
		if a.Member != b.Member {
			return a.Member < b.Member
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.Device < b.Device
	})
	underPlaced, unreadable := map[identity.Key]int{}, map[identity.Key]int{}
	// A member's objects under the old encoding: the ones the member
	// deleted, which await the purge, and the others.
	oldDeleted, oldKept := map[identity.Key]int{}, map[identity.Key]int{}
	for _, o := range objects {
		if old != nil && o.K == old.K && o.N == old.N {
			if o.Tombstoned {
				oldDeleted[o.Owner]++
			} else {
				oldKept[o.Owner]++
			}
		}
		if o.Tombstoned {
			continue
		}
		if !o.Placed {
			underPlaced[o.Owner]++
		}
		if !o.Readable {
			unreadable[o.Owner]++
		}
	}
	st.Grid = grid
	if m != nil {
		for _, mem := range m.Members {
			mm := Member{Name: mem.Name, Status: mem.Status, ContributionGB: mem.ContributionGB, AllocationGB: m.Allocation(mem.Name),
				StoredBytes: usedBytes[mem.Key], StoredData: usedData[mem.Key], Objects: usedObjects[mem.Key], UnderPlaced: underPlaced[mem.Key], Unreadable: unreadable[mem.Key],
				OldEncoding: oldObjects[mem.Key], OldBytes: oldBytes[mem.Key], OldCopies: oldDeleted[mem.Key]}
			switch cv := converting[mem.Name]; {
			case cv.left:
				mm.ToConvert = oldKept[mem.Key]
			case cv.finished > 0 && cv.silent == 0:
				mm.OldCopies += oldKept[mem.Key]
				// Copies of what exists under the new encoding are not
				// objects waiting to be converted.
				if grid != nil && grid.Conversion != nil {
					grid.Conversion.Objects -= oldKept[mem.Key]
					grid.Conversion.OldCopies += oldKept[mem.Key]
				}
			default:
				mm.OldUndecided = oldKept[mem.Key]
			}
			if t := lastBackup[mem.Name]; !t.IsZero() {
				mm.LastBackup = t.UTC().Format("2006-01-02")
			}
			if t := lastVerify[mem.Name]; !t.IsZero() {
				mm.LastVerified = t.UTC().Format("2006-01-02")
				mm.VerifyStreak = streaks[mem.Name]
			}
			if pm := perMember[mem.Name]; pm != nil {
				mm.Devices, mm.Online = pm.Devices, pm.Online
			}
			st.Members = append(st.Members, mm)
		}
	}
	if st.Devices == nil {
		st.Devices = []Device{}
	}
	if st.Members == nil {
		st.Members = []Member{}
	}
	return st
}

// plural gives a word its plural when the count is not one.
func plural(n int, word string) string {
	if n == 1 {
		return word
	}
	return word + "s"
}

// pct is a percentage for the page's bars.
func pct(part, whole int) int {
	if whole <= 0 {
		return 100
	}
	return part * 100 / whole
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func httpFetch(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 4<<20))
}

// ---- the page ----

// Handler serves the page at / and the JSON at /status.json.
func (c *Collector) Handler() http.Handler {
	mux := http.NewServeMux()
	if c.cfg.Pair != nil {
		// Per method, so the pattern is more specific than the page's `GET /`.
		mux.Handle("GET /pair/", c.cfg.Pair)
		mux.Handle("POST /pair/", c.cfg.Pair)
	}
	mux.HandleFunc("GET /status.json", func(w http.ResponseWriter, r *http.Request) {
		js, _, err := c.served()
		if err != nil {
			http.Error(w, "status could not be rendered", http.StatusInternalServerError)
			return
		}
		c.headers(w)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(js)
	})
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		_, html, err := c.served()
		if err != nil {
			http.Error(w, "page could not be rendered", http.StatusInternalServerError)
			return
		}
		c.headers(w)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(html)
	})
	return mux
}

// pageTTL is how long the listener answers from one computed status
// before it computes the next. The page is public, so what a request costs
// must not be the whole projection: however many ask, it is computed once
// in this long. The projection walks every share the hub knows of, which
// on a grid of some size takes seconds, so the time counts from when a
// status was ready, not from when its computation began: counted from the
// beginning, a status that took longer than this to compute was too old
// to be served the moment it was ready, and every request computed its
// own.
const pageTTL = 30 * time.Second

// pageStale is how old a status may be and still be answered while the
// next is computed. It is well inside the ten minutes after which another
// hub takes this one for gone by its status.json (repair.go), so a copy
// served from here never says that.
const pageStale = 2 * time.Minute

// served is the status as JSON and as the page. A status younger than
// pageStale is answered at once; when it is older than pageTTL the next
// is computed meanwhile, one at a time, and whoever asks after that gets
// the new one. Only a request that finds no status, or one older than
// pageStale, waits for the computation: the first after the hub started,
// and the first after a long quiet.
func (c *Collector) served() (js, html []byte, err error) {
	c.pageMu.Lock()
	now := c.cfg.Now()
	age := now.Sub(c.pageAt)
	have := c.pageJSON != nil && age >= 0
	if (!have || age >= pageTTL) && c.pageNext == nil {
		c.pageNext = make(chan struct{})
		go c.compute(c.pageNext)
	}
	if have && age < pageStale {
		js, html = c.pageJSON, c.pageHTML
		c.pageMu.Unlock()
		return js, html, nil
	}
	next := c.pageNext
	c.pageMu.Unlock()
	<-next
	c.pageMu.Lock()
	defer c.pageMu.Unlock()
	if c.pageJSON == nil || c.cfg.Now().Sub(c.pageAt) >= pageStale {
		return nil, nil, errors.New("collector: the status could not be computed")
	}
	return c.pageJSON, c.pageHTML, nil
}

// compute makes the next status to serve and closes done when it is
// there, or when it could not be made: what was served before stays then.
func (c *Collector) compute(done chan struct{}) {
	st := c.Status()
	js, err := json.Marshal(st)
	var html []byte
	if err == nil {
		js = append(js, '\n')
		html, err = c.render(st)
	}
	c.pageMu.Lock()
	if err != nil {
		c.log.Error("page", "err", err)
	} else {
		c.pageAt, c.pageJSON, c.pageHTML = c.cfg.Now(), js, html
	}
	c.pageNext = nil
	c.pageMu.Unlock()
	close(done)
}

// render is the page for a status.
func (c *Collector) render(st Status) ([]byte, error) {
	var buf bytes.Buffer
	if err := c.tmpl.Execute(&buf, pageData(st)); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (c *Collector) headers(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "public, max-age=30")
}

// Serve listens on addr and serves until ctx ends or stop is called; stop
// returns once the port is released, which a self-update's candidate
// needs before it binds the same address.
func (c *Collector) Serve(ctx context.Context, addr string) (net.Addr, func(), error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, nil, err
	}
	srv := &http.Server{Handler: c.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = srv.Shutdown(sctx)
			_ = ln.Close()
		})
	}
	go func() {
		<-ctx.Done()
		stop()
	}()
	c.log.Info("status page up", "addr", ln.Addr())
	return ln.Addr(), stop, nil
}

type page struct {
	Status
	// Online and Storage count the storage devices, with or without the
	// client role: a laptop that is closed says nothing about the network.
	Online   int
	Storage  int
	Groups   []group
	Active   int
	FreeSum  uint64
	TotalSum uint64
	// Verdict is the page's first line: ok when everything stored is fully
	// placed and no storage device that was seen is away, warn when repair
	// is due or running or a storage device is away (a client that is away
	// is a closed laptop), bad when an object is unreadable,
	// beyond repair or in conflict; "" before the hub tracks placement.
	Verdict string
}

func pageData(st Status) page {
	p := page{Status: st}
	if g := st.Grid; g != nil {
		p.Verdict = "ok"
		if g.UnderPlaced > 0 || g.Repair > 0 || g.RepairRunning > 0 || g.RepairBlocked > 0 {
			p.Verdict = "warn"
		}
		for _, d := range st.Devices {
			if stores(d) && (d.State == "recent" || d.State == "down") {
				p.Verdict = "warn"
			}
		}
		if g.Unreadable > 0 || g.BeyondRepair > 0 || g.Conflicts > 0 {
			p.Verdict = "bad"
		}
	}
	servers, clients := group{Title: "Storage devices", Storage: true}, group{Title: "Client devices"}
	for _, d := range st.Devices {
		g := &clients
		if stores(d) {
			g = &servers
		}
		g.Devices = append(g.Devices, d)
		if d.State == "online" {
			g.Online++
		}
		if d.FreeBytes != nil && d.State != "dead" && d.State != "never" {
			p.FreeSum += *d.FreeBytes
			p.TotalSum += *d.TotalBytes
		}
	}
	p.Online, p.Storage = servers.Online, len(servers.Devices)
	for _, g := range []group{servers, clients} {
		if len(g.Devices) > 0 {
			p.Groups = append(p.Groups, g)
		}
	}
	for _, m := range st.Members {
		if m.Status == "active" || m.Status == "" {
			p.Active++
		}
	}
	return p
}

// group is one table of devices on the page: the storage devices, which
// have the columns about their store, or the devices that are clients only.
type group struct {
	Title   string
	Storage bool
	Online  int
	Devices []Device
}

// stores says whether a device belongs with the storage devices: the
// manifest lists it as a storage server (it has a name), or it reports the
// storage role. A listed server that has not reported the role yet, or
// reports only the client role, is still a server the network counts on.
// RoleNote says, for the page, when a device's storage role and the
// manifest disagree: a device the manifest lists whose certificate has no
// storage role opens no store, and a device with the role that the
// manifest does not list is given no shares. Either stores nothing.
func (d Device) RoleNote() string {
	has := slices.Contains(d.Roles, identity.RoleStorage)
	switch {
	case d.Name != "" && !has:
		return "no storage role"
	case d.Name == "" && has:
		return "not listed"
	}
	return ""
}

func stores(d Device) bool {
	return d.Name != "" || slices.Contains(d.Roles, identity.RoleStorage)
}

func short(s string) string {
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

func (c *Collector) since(v any) string {
	var t time.Time
	switch x := v.(type) {
	case *time.Time:
		if x != nil {
			t = *x
		}
	case time.Time:
		t = x
	}
	if t.IsZero() {
		return "never"
	}
	d := c.cfg.Now().Sub(t).Round(time.Second)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	}
	return t.Format("2006-01-02")
}

func gb(b *uint64) string {
	if b == nil {
		return ""
	}
	return size(*b)
}

func size(v any) string {
	var b uint64
	switch x := v.(type) {
	case uint64:
		b = x
	case int64:
		if x > 0 {
			b = uint64(x)
		}
	case int:
		if x > 0 {
			b = uint64(x)
		}
	}
	v2 := float64(b)
	return sizeOf(b, v2)
}

// sizeOf is a size in decimal units, what the labels say, what a disk is
// sold in and what an allocation is counted in.
func sizeOf(b uint64, v float64) string {
	switch {
	case b >= 1e12:
		return fmt.Sprintf("%.1f TB", v/1e12)
	case b >= 1e9:
		return fmt.Sprintf("%.0f GB", v/1e9)
	case b >= 1e6:
		return fmt.Sprintf("%.0f MB", v/1e6)
	case b >= 1e3:
		return fmt.Sprintf("%.0f kB", v/1e3)
	}
	return fmt.Sprintf("%d B", b)
}

func dur(secs uint64) string {
	d := time.Duration(secs) * time.Second
	switch {
	case d >= 48*time.Hour:
		return fmt.Sprintf("%d d", int(d.Hours()/24))
	case d >= time.Hour:
		return fmt.Sprintf("%d h", int(d.Hours()))
	case d >= time.Minute:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	}
	return strings.TrimSuffix(d.String(), "0s")
}

// gaps writes port differences the way the page shows them: "+1 +1 -3".
func gaps(g []int32) string {
	var b strings.Builder
	for i, d := range g {
		if i > 0 {
			b.WriteByte(' ')
		}
		fmt.Fprintf(&b, "%+d", d)
	}
	return b.String()
}

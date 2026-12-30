package membership

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/semver"
)

// Files kept in the data directory. DescriptorFile is exported so the
// commands can tell whether a device has joined a network by hand.
const (
	DescriptorFile  = "network.yaml"
	fileManifest    = "manifest.yaml"
	fileSignature   = "manifest.sig"
	fileRevocations = "revocations.cbor"
	fileSeatsEnded  = "seats-ended.cbor"
	fileTrust       = "operators.yaml"
	fileAnchor      = "anchor.yaml"
)

// Config wires a Membership.
type Config struct {
	DataDir    string
	Descriptor *Descriptor
	// Anchor says the descriptor given may replace the operator keys this
	// device pinned: the one built into the binary, which the signed
	// release index vouches for, and one a person gave `network join`.
	// Not one that merely came along, such as a pairing offer's. See
	// reanchor.
	Anchor bool
	// Version is the running binary's version, checked against the
	// manifest's min_version.
	Version string
	// Fetch overrides the HTTP fetch, for tests and for the hub mirror.
	Fetch func(ctx context.Context, url string) ([]byte, error)
	// Interval between fetches; default 5 minutes.
	Interval time.Duration
	// Look is how often the agent looks whether a command run beside it
	// has stored a newer revision in the data directory; default 15
	// seconds. See Start.
	Look time.Duration
	// OnApply runs after a new manifest or revocation changed the policy.
	OnApply func(m *manifest.Manifest)
	Log     *slog.Logger
}

// Membership is the live view.
type Membership struct {
	cfg Config
	log *slog.Logger

	mu      sync.RWMutex
	trusted []identity.Key // operator keys pinned at join, updated only by a manifest they signed
	// quorum is how many of trusted must sign the next manifest. It comes
	// from where the keys come from, and changes only with them: the
	// descriptor, then each manifest the keys in force signed.
	quorum int
	// pinned is operators.yaml as it was at Open: its presence says the
	// manifest on disk is one this device applied itself. pinnedQuorum is
	// the quorum kept beside those keys.
	pinned       []identity.Key
	pinnedQuorum int
	// After a descriptor replaced the pinned keys (anchor.go): the keys it
	// dropped, which no manifest may bring back, and whether the device
	// still waits for a manifest signed by one of the new keys.
	dropped  []identity.Key
	awaiting bool

	manifest    *manifest.Manifest
	signature   *manifest.Signature
	policy      *manifest.Policy
	revocations []*identity.SignedRevocation
	held        []*identity.SignedRevocation // of members no manifest lists yet; see hold
	// ended is each member's word that every seat it made before a moment
	// is ended: one record for a member, the latest. See AddSeatsEnded.
	ended     map[identity.Key]*identity.SignedSeatsEnded
	seen      map[identity.Key]bool // devices admitted while the manifest was fresh
	lastFetch time.Time
	lastErr   string
	expired   bool
	nudged    uint64 // the revision on disk that last brought a fetch forward; see newerOnDisk

	// saving orders the writes of the revocation file, which all go
	// through one file name on their way: see storeRevocations. It is
	// taken before mu, never while mu is held.
	saving sync.Mutex

	// source is the hub the last fetch that gave the member list came
	// from, when it was not the address this device was given; "" when
	// it was, and before any.
	source string

	// asked is, for each address, the last time this device asked it for
	// the revisions in between and was left short all the same: see
	// between.
	asked map[string]asking
}

// asking is one such time: from which revision, up to which, and when.
type asking struct {
	from, newest uint64
	at           time.Time
}

// Status is the local page's view of membership.
type Status struct {
	Network     string    `json:"network"`
	Revision    uint64    `json:"revision"`
	SignedAt    time.Time `json:"signed_at"`
	Expired     bool      `json:"expired"`
	Members     int       `json:"members"`
	Hubs        int       `json:"hubs"`
	Revocations int       `json:"revocations"`
	LastFetch   time.Time `json:"last_fetch"`
	LastError   string    `json:"last_error,omitempty"`
	NeedsUpdate string    `json:"needs_update,omitempty"`
	// OperatorQuorum is how many operators must sign the next member list,
	// where the network asks for more than one. SignedBy is who signed the
	// list in force: operators by the name that list gives them, and by
	// the start of their key when it no longer lists them.
	OperatorQuorum int      `json:"operator_quorum,omitempty"`
	SignedBy       []string `json:"signed_by,omitempty"`
	// AwaitingOperators is set after a new descriptor replaced the operator
	// keys, until a member list signed by one of the new keys has arrived;
	// the list in force meanwhile is the last one under the earlier keys.
	AwaitingOperators bool `json:"awaiting_operators,omitempty"`
	// Source is the address of the hub the member list was last fetched
	// from, when the address this device was given did not give it.
	Source string `json:"source,omitempty"`
}

// Open loads the last good state from the data directory. Without one it
// needs a descriptor (cfg.Descriptor) and a first successful fetch, which
// Start performs; until then Allow refuses everyone but the hubs named in
// the descriptor.
func Open(cfg Config) (*Membership, error) {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Interval == 0 {
		cfg.Interval = 5 * time.Minute
	}
	if cfg.Look == 0 {
		cfg.Look = 15 * time.Second
	}
	if cfg.Fetch == nil {
		cfg.Fetch = httpFetch
	}
	m := &Membership{cfg: cfg, log: cfg.Log.With("component", "membership"), seen: map[identity.Key]bool{}, ended: map[identity.Key]*identity.SignedSeatsEnded{}}
	if cfg.Descriptor != nil {
		// Before the descriptor on disk is replaced: whether this one
		// changes whom the device trusts.
		if cfg.Anchor {
			if err := m.reanchor(); err != nil {
				return nil, err
			}
		}
		if err := SaveDescriptor(filepath.Join(cfg.DataDir, DescriptorFile), cfg.Descriptor); err != nil {
			return nil, err
		}
	} else {
		d, err := LoadDescriptor(filepath.Join(cfg.DataDir, DescriptorFile))
		if err != nil {
			return nil, fmt.Errorf("no network descriptor: join a network first (%w)", err)
		}
		m.cfg.Descriptor = d
	}
	m.trusted, m.quorum = append([]identity.Key(nil), m.cfg.Descriptor.Operators...), m.cfg.Descriptor.Quorum
	pinned, _ := loadTrust(filepath.Join(cfg.DataDir, fileTrust))
	m.pinned, m.pinnedQuorum = pinned.Keys, pinned.Quorum
	if len(m.pinned) > 0 {
		m.trusted, m.quorum = m.pinned, m.pinnedQuorum
	}
	if a, err := loadAnchor(filepath.Join(cfg.DataDir, fileAnchor)); err == nil {
		m.dropped = a.Dropped
		if a.Pending {
			m.trusted, m.quorum, m.awaiting = a.Operators, a.Quorum, true
			m.log.Warn("the operator keys were replaced by a new network descriptor; the member list on disk stays in force until one signed by a new key arrives", "operators", len(a.Operators), "dropped", len(a.Dropped))
		}
	}
	// One record per certificate, whatever an earlier version kept.
	loaded := loadRevocations(filepath.Join(cfg.DataDir, fileRevocations), m.log)
	for _, r := range loaded {
		_, _ = m.keep(r)
	}
	if len(m.revocations) != len(loaded) {
		m.log.Info("revocations on disk reduced to one per certificate", "before", len(loaded), "after", len(m.revocations))
		if err := saveRevocations(filepath.Join(cfg.DataDir, fileRevocations), m.revocations); err != nil {
			m.log.Warn("revocation file not rewritten", "err", err)
		}
	}
	for _, r := range loadSeatsEnded(filepath.Join(cfg.DataDir, fileSeatsEnded), m.log) {
		if r.SeatsEnded.Network != m.cfg.Descriptor.Network {
			continue
		}
		if have := m.ended[r.SeatsEnded.Member]; have == nil || r.SeatsEnded.Before.After(have.SeatsEnded.Before) {
			m.ended[r.SeatsEnded.Member] = r
		}
	}
	if err := m.loadFromDisk(); err != nil {
		m.log.Info("no manifest on disk yet", "reason", err)
	}
	return m, nil
}

// Start fetches now and then every interval until ctx ends.
//
// A command run beside the agent fetches too (setup, join-request,
// `network status --refresh`) and keeps what it got in the same data
// directory. When the signature file there names a higher revision than
// the one in force, the agent does not wait for its turn: it fetches at
// once, and checks what it gets as it always does. So a member who was
// just admitted, and saw it with a command, is not told for five more
// minutes by the running agent that they are not.
func (m *Membership) Start(ctx context.Context) {
	m.Refresh(ctx)
	go func() {
		t := time.NewTicker(m.cfg.Interval)
		defer t.Stop()
		look := time.NewTicker(m.cfg.Look)
		defer look.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				m.Refresh(ctx)
			case <-look.C:
				if m.newerOnDisk() {
					m.Refresh(ctx)
				}
			}
		}
	}()
}

// newerOnDisk says whether the signature file in the data directory names
// a higher revision than the one in force, once for each such revision.
// Nothing is taken from the file but that number, and the number only
// brings the next fetch forward: a file that names a revision the network
// does not serve costs one fetch and no more.
func (m *Membership) newerOnDisk() bool {
	b, err := os.ReadFile(filepath.Join(m.cfg.DataDir, fileSignature))
	if err != nil {
		return false
	}
	s, err := manifest.ParseSignature(b)
	if err != nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.manifest == nil || s.Revision <= m.manifest.Revision || s.Revision == m.nudged {
		return false
	}
	m.nudged = s.Revision
	return true
}

// Descriptor is the network this device joined.
func (m *Membership) Descriptor() *Descriptor { return m.cfg.Descriptor }

// Manifest is the current manifest, nil before the first good one.
func (m *Membership) Manifest() *manifest.Manifest {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.manifest
}

// Allow is the transport's policy. It never changes identity, so it can be
// handed out once; what it decides follows the current manifest.
func (m *Membership) Allow(p identity.Peer) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.policy == nil {
		// No manifest yet: only the hubs the descriptor names, so the first
		// fetch through a hub mirror can happen.
		for _, h := range m.cfg.Descriptor.Hubs {
			if h.Key == p.Device {
				return nil
			}
		}
		return errors.New("no manifest yet")
	}
	if err := m.policy.Allow(p); err != nil {
		return err
	}
	if m.expired && !m.seen[p.Device] && m.manifest.HubByKey(p.Device) == nil {
		return fmt.Errorf("the manifest signature is older than %d days: new devices are refused until it is re-signed", m.manifest.Network.SignatureMaxAgeDays)
	}
	m.seen[p.Device] = true
	return nil
}

// MayWrite is the storage rule from the current policy.
func (m *Membership) MayWrite(p identity.Peer) error {
	m.mu.RLock()
	pol := m.policy
	m.mu.RUnlock()
	if pol == nil {
		return errors.New("no manifest yet")
	}
	return pol.MayWrite(p)
}

// What bounds the revocations a device keeps. A member has a handful of
// devices and each certificate is revoked once, so the first is far above
// any honest use; the second is the records that wait for a manifest that
// lists their member.
const (
	maxRevocationsPerMember = 256
	maxHeldRevocations      = 64
)

// MaxRevocations is how many revocations of one member a device keeps.
// Each device and each seat that is revoked is one of them, for good.
const MaxRevocations = maxRevocationsPerMember

// ErrTooManyRevocations refuses a record of a member that has
// maxRevocationsPerMember already.
var ErrTooManyRevocations = errors.New("the member has too many revocations already")

func sameCertificate(a, b identity.Revocation) bool {
	return a.Member == b.Member && a.Device == b.Device && a.Serial == b.Serial
}

// listed reports whether the manifest lists the member as active or
// leaving, the rule the share server has for a revocation too.
func listed(man *manifest.Manifest, member identity.Key) bool {
	if man == nil {
		return false
	}
	mem := man.MemberByKey(member)
	return mem != nil && (mem.Status == manifest.StatusActive || mem.Status == manifest.StatusLeaving)
}

// keep puts a record in the list: one per certificate, the earliest date
// when two name the same one, since signatures before that date stay good
// and a later record must not widen that. The caller holds m.mu.
func (m *Membership) keep(r *identity.SignedRevocation) (bool, error) {
	ofMember := 0
	for i, have := range m.revocations {
		if sameCertificate(have.Revocation, r.Revocation) {
			if !r.Revocation.RevokedAt.Before(have.Revocation.RevokedAt) {
				return false, nil
			}
			m.revocations[i] = r
			return true, nil
		}
		if have.Revocation.Member == r.Revocation.Member {
			ofMember++
		}
	}
	if ofMember >= maxRevocationsPerMember {
		return false, ErrTooManyRevocations
	}
	m.revocations = append(m.revocations, r)
	return true, nil
}

// hold keeps a record of a member the manifest does not list, in memory
// only, until a manifest that lists the member applies: a manifest that
// lags must not cost a genuine record, and a key nobody listed must not
// reach the disk. The oldest gives way. The caller holds m.mu.
func (m *Membership) hold(r *identity.SignedRevocation) {
	for _, have := range m.held {
		if have.Revocation == r.Revocation {
			return
		}
	}
	if len(m.held) >= maxHeldRevocations {
		m.held = append(m.held[:0], m.held[1:]...)
	}
	m.held = append(m.held, r)
}

// storeRevocations writes the list of revocations as it is when the write
// begins, one write at a time. Records arrive together: a member that
// revokes several seats sends them at once, and each comes from every hub
// and from the member's device. Each used to write its own copy of the
// list through one file name, with nothing to order them: the write that
// lost its file said that the record was not kept, and where an older
// copy was written last the file lacked a record until the next one came.
// The caller does not hold m.mu.
func (m *Membership) storeRevocations() error {
	m.saving.Lock()
	defer m.saving.Unlock()
	m.mu.RLock()
	revs := append([]*identity.SignedRevocation(nil), m.revocations...)
	m.mu.RUnlock()
	return saveRevocations(filepath.Join(m.cfg.DataDir, fileRevocations), revs)
}

// AddRevocation applies and persists a revocation, and reports whether it
// changed the list: false for one already known, and for one whose member
// the manifest does not list, which only waits.
func (m *Membership) AddRevocation(r *identity.SignedRevocation) (bool, error) {
	if err := r.Verify(); err != nil {
		return false, err
	}
	m.mu.Lock()
	if r.Revocation.Network != m.cfg.Descriptor.Network {
		m.mu.Unlock()
		return false, errors.New("revocation for another network")
	}
	if !listed(m.manifest, r.Revocation.Member) {
		m.hold(r)
		m.mu.Unlock()
		return false, nil
	}
	added, err := m.keep(r)
	if err != nil || !added {
		m.mu.Unlock()
		return false, err
	}
	if m.policy != nil {
		m.policy.AddRevocation(r)
	}
	man := m.manifest
	m.mu.Unlock()
	if err := m.storeRevocations(); err != nil {
		return false, err
	}
	m.log.Info("revocation applied", "member", r.Revocation.Member.Short(), "device", r.Revocation.Device.Short())
	if m.cfg.OnApply != nil && man != nil {
		m.cfg.OnApply(man)
	}
	return true, nil
}

// AddSeatsEnded applies and persists a member's word that every seat it
// made before a moment is ended (RFC 0007), and reports whether it
// changed anything: false for one that names no later moment than the
// one this device has, and for one whose member the manifest does not
// list. A device keeps one record for a member, so this list is bounded
// by the members and not by what a member sends: it is not one of the
// revocations, and counts for none of them.
func (m *Membership) AddSeatsEnded(r *identity.SignedSeatsEnded) (bool, error) {
	if err := r.Verify(); err != nil {
		return false, err
	}
	m.mu.Lock()
	if r.SeatsEnded.Network != m.cfg.Descriptor.Network {
		m.mu.Unlock()
		return false, errors.New("a record that ends seats, for another network")
	}
	if !listed(m.manifest, r.SeatsEnded.Member) {
		m.mu.Unlock()
		return false, nil
	}
	if have := m.ended[r.SeatsEnded.Member]; have != nil && !r.SeatsEnded.Before.After(have.SeatsEnded.Before) {
		m.mu.Unlock()
		return false, nil
	}
	m.ended[r.SeatsEnded.Member] = r
	if m.policy != nil {
		m.policy.EndSeats(r)
	}
	man := m.manifest
	m.mu.Unlock()
	if err := m.storeSeatsEnded(); err != nil {
		return false, err
	}
	m.log.Info("seats ended", "member", r.SeatsEnded.Member.Short(), "made_before", r.SeatsEnded.Before.UTC().Format(time.RFC3339))
	if m.cfg.OnApply != nil && man != nil {
		m.cfg.OnApply(man)
	}
	return true, nil
}

// SeatsEnded is the records this device holds, one for a member, in the
// order of the members' keys.
func (m *Membership) SeatsEnded() []*identity.SignedSeatsEnded {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.endedList()
}

// endedList is SeatsEnded for a caller that holds m.mu.
func (m *Membership) endedList() []*identity.SignedSeatsEnded {
	out := make([]*identity.SignedSeatsEnded, 0, len(m.ended))
	for _, r := range m.ended {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SeatsEnded.Member.Less(out[j].SeatsEnded.Member) })
	return out
}

// storeSeatsEnded writes the records as they are when the write begins,
// one write at a time, as storeRevocations does. The caller does not hold
// m.mu.
func (m *Membership) storeSeatsEnded() error {
	m.saving.Lock()
	defer m.saving.Unlock()
	m.mu.RLock()
	recs := m.endedList()
	m.mu.RUnlock()
	return saveSeatsEnded(filepath.Join(m.cfg.DataDir, fileSeatsEnded), recs)
}

// Revocations is the current list: what arrived directly, plus what the
// applied manifest carries.
func (m *Membership) Revocations() []*identity.SignedRevocation {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := append([]*identity.SignedRevocation(nil), m.revocations...)
	if m.manifest != nil {
		out = append(out, m.manifest.SignedRevocations()...)
	}
	return out
}

// Status snapshots the membership.
func (m *Membership) Status() Status {
	m.mu.RLock()
	defer m.mu.RUnlock()
	st := Status{Network: m.cfg.Descriptor.Network, Expired: m.expired, Revocations: len(m.revocations), LastFetch: m.lastFetch, LastError: m.lastErr, Source: m.source}
	if m.manifest != nil {
		st.Revision = m.manifest.Revision
		st.SignedAt = m.signature.IssuedAt
		st.Members = len(m.manifest.Members)
		st.Hubs = len(m.manifest.Hubs)
		st.Revocations += len(m.manifest.Revocations)
		st.AwaitingOperators = m.awaiting
		if q := (manifest.Trust{Quorum: m.quorum}).Need(); q > 1 {
			st.OperatorQuorum = q
		}
		if signers, err := m.signature.Signers(); err == nil {
			for _, k := range signers {
				name := k.Short()
				for _, o := range m.manifest.Operators {
					if o.Key == k {
						name = o.Name
					}
				}
				st.SignedBy = append(st.SignedBy, name)
			}
		}
		if v := m.manifest.Network.MinVersion; v != "" && m.cfg.Version != "" && m.cfg.Version != "dev" && semver.Less(m.cfg.Version, v) {
			st.NeedsUpdate = v
		}
	}
	return st
}

// Refresh fetches the member list once.
//
// It asks the address this device was given when it joined. When that
// address does not answer, or what it gives is older than the list in
// force, it asks the hubs that list names, in its order, each at the
// address the list gives for its status: every hub of a network that has
// more than one serves the list there. A list is taken on its operators'
// signature and its revision, as always, wherever it came from: a hub can
// give an old one, which changes nothing, and cannot make one.
//
// So a network whose first hub is lost still reaches its devices with the
// next revision, through any hub that is left.
func (m *Membership) Refresh(ctx context.Context) {
	repo := strings.TrimRight(m.cfg.Descriptor.Repository, "/")
	if repo == "" {
		return
	}
	err := m.fetch(ctx, repo)
	source := ""
	if err != nil {
		for _, hub := range m.hubAddresses(repo) {
			if m.fetch(ctx, hub) == nil {
				source = hub
				break
			}
		}
	}
	m.mu.Lock()
	m.lastFetch = time.Now()
	before := m.source
	m.source = source
	switch {
	case source != "":
		// The list is in force and current: what the device's own address
		// said is in the log, once.
		m.lastErr = ""
	case err != nil:
		m.lastErr = err.Error()
	default:
		m.lastErr = ""
	}
	m.mu.Unlock()
	switch {
	case source != "" && source != before:
		m.log.Warn("the member list came from a hub it names: the address this device was given did not give it", "hub", source, "err", err)
	case source == "" && err != nil:
		m.log.Warn("manifest refresh failed", "err", err)
	case source == "" && before != "":
		m.log.Info("the member list comes from the address this device was given again")
	}
	m.recheckExpiry()
}

// fetch asks one address for the list and its signature file and applies
// what it gives.
func (m *Membership) fetch(ctx context.Context, base string) error {
	data, err := m.cfg.Fetch(ctx, base+"/manifests/"+fileManifest)
	if err != nil {
		return err
	}
	sig, err := m.cfg.Fetch(ctx, base+"/manifests/"+fileSignature)
	if err != nil {
		return err
	}
	err = m.apply(data, sig, true)
	if !shortOfOperators(err) {
		return err
	}
	// The list is the one that was signed, and too few of the operators
	// this device knows signed it. That is what a forged list looks like,
	// and also what the newest list looks like to a device that missed a
	// change of operators: the revisions in between say which.
	s, perr := manifest.ParseSignature(sig)
	if perr != nil {
		return err
	}
	took, note := m.between(ctx, base, s.Revision)
	if took > 0 {
		// Counted again, against the operators of the last one taken.
		if err = m.apply(data, sig, true); !shortOfOperators(err) {
			return err
		}
	}
	if note == "" {
		return err
	}
	return fmt.Errorf("%w (%s)", err, note)
}

// shortOfOperators says whether a list was refused for its signatures
// alone: it is the file that was signed, and none or too few of the
// operators this device knows signed it.
func shortOfOperators(err error) bool {
	var few *manifest.QuorumError
	var none *manifest.UntrustedError
	return errors.As(err, &few) || errors.As(err, &none)
}

// What bounds the asking for revisions by number: how many one fetch asks
// for, how many numbers in a row an address may lack before it is taken
// not to keep them, and how long before an address that left the device
// short is asked the same again.
const (
	betweenMost    = 64
	betweenMissing = 8
	betweenAgain   = time.Hour
)

// between asks an address for the revisions after the one in force and
// before the newest, by number, and applies each as if it had been
// fetched when it was the newest: in order, on the signatures of the
// operators in force at that moment, a higher revision only. It says how
// many it took, and a note for the error when the device is still short.
//
// A device fetches only the newest list. One that was off, or that fetched
// between two revisions, while the operators changed knows the earlier
// operators, and the newest list may be signed by too few of those. Every
// revision on the way was signed for a device that had the one before, so
// the device that walks them arrives where it would have been. Nothing is
// taken on other terms than a fetched list is: an address that makes
// revisions up gets as far as one that makes the newest up, which is
// nowhere.
//
// The numbers are asked under the address the list itself came from, as
// manifests/revisions/NUMBER/manifest.yaml and manifest.sig. A device
// that has no list yet does not ask: it has a descriptor and no revision
// to count from.
func (m *Membership) between(ctx context.Context, base string, newest uint64) (took int, note string) {
	m.mu.Lock()
	if m.manifest == nil || m.awaiting {
		m.mu.Unlock()
		return 0, ""
	}
	from := m.manifest.Revision
	if newest <= from+1 {
		m.mu.Unlock()
		return 0, ""
	}
	if a, was := m.asked[base]; was && a.from == from && a.newest == newest && time.Since(a.at) < betweenAgain {
		m.mu.Unlock()
		return 0, fmt.Sprintf("the revisions between %d and %d were asked for %s ago and did not bring this device there", from, newest, time.Since(a.at).Round(time.Minute))
	}
	if m.asked == nil {
		m.asked = map[string]asking{}
	}
	m.asked[base] = asking{from: from, newest: newest, at: time.Now()}
	m.mu.Unlock()

	m.log.Info("the newest member list is signed by too few of the operators this device knows: asking for the revisions in between", "have", from, "newest", newest, "at", base)
	missing, asked := 0, 0
	for n := from + 1; n < newest && asked < betweenMost && ctx.Err() == nil; n++ {
		asked++
		at := base + "/manifests/revisions/" + strconv.FormatUint(n, 10) + "/"
		data, err := m.cfg.Fetch(ctx, at+fileManifest)
		var sig []byte
		if err == nil {
			sig, err = m.cfg.Fetch(ctx, at+fileSignature)
		}
		if err != nil {
			// Not kept there, or a number no revision has.
			if missing++; missing >= betweenMissing {
				break
			}
			continue
		}
		missing = 0
		// The file under a number is that revision and no other.
		if s, perr := manifest.ParseSignature(sig); perr != nil || s.Revision != n {
			continue
		}
		if err := m.apply(data, sig, true); err != nil {
			m.log.Info("a revision in between was not taken", "revision", n, "err", err)
			continue
		}
		took++
	}
	if took == 0 {
		return 0, fmt.Sprintf("the revisions between %d and %d were asked for by number, and none could be taken", from, newest)
	}
	return took, fmt.Sprintf("the revisions between %d and %d were asked for by number, and %d taken", from, newest, took)
}

// hubAddresses is where the hubs of the list in force serve it, in the
// list's order: the address each has for its status, without the one
// this device asks first, and each once. None before a list is in force.
func (m *Membership) hubAddresses(repo string) []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.manifest == nil {
		return nil
	}
	var out []string
	seen := map[string]bool{repo: true}
	for _, h := range m.manifest.Hubs {
		at := strings.TrimRight(h.Status, "/")
		if at == "" || seen[at] {
			continue
		}
		seen[at] = true
		out = append(out, at)
	}
	return out
}

// apply verifies a manifest and makes it current when it is newer. With
// persist set the pair is written to disk.
func (m *Membership) apply(data, sig []byte, persist bool) error {
	s, err := manifest.ParseSignature(sig)
	if err != nil {
		return err
	}
	m.mu.RLock()
	// The keys and the quorum this device has in force: what the file
	// given must satisfy, whatever it says of itself.
	trust := manifest.Trust{Keys: append([]identity.Key(nil), m.trusted...), Quorum: m.quorum}
	awaiting := m.awaiting
	dropped := append([]identity.Key(nil), m.dropped...)
	last := uint64(0)
	if m.manifest != nil {
		last = m.manifest.Revision
		// The very manifest in force, fetched again: nothing to do, also
		// when its signer has left the operators since.
		if persist && !awaiting && s.Revision == last && s.SHA256 == m.signature.SHA256 && s.Signature == m.signature.Signature {
			m.mu.RUnlock()
			return nil
		}
	}
	// The manifest on disk beside pinned keys is one this device applied
	// itself, under the keys it trusted then. Those may be gone since: the
	// manifest's own signers when it named other operators and they left,
	// or every earlier key after a new descriptor. So it is checked for
	// being the file that was signed, by every key that signed it, and it
	// stays the policy. It names the operators and the quorum of the next
	// one only when enough of its signers are still among the pinned keys
	// to make the pinned quorum, and no descriptor has replaced them.
	own := !persist && len(m.pinned) > 0
	adopt := true
	if own {
		signers, perr := s.Signers()
		if perr != nil {
			m.mu.RUnlock()
			return perr
		}
		still := 0
		for _, k := range signers {
			if hasKey(m.pinned, k) {
				still++
			}
		}
		adopt = !awaiting && still >= (manifest.Trust{Quorum: m.pinnedQuorum}).Need()
		trust = manifest.Trust{Keys: signers, Quorum: 1}
	}
	m.mu.RUnlock()
	man, err := s.Verify(data, trust)
	if err != nil {
		return err
	}
	if man.Network.Name != m.cfg.Descriptor.Network {
		return fmt.Errorf("manifest is for network %q", man.Network.Name)
	}
	if errs := man.Validate().Errors(); len(errs) > 0 {
		return fmt.Errorf("manifest has blocking problems: %s", errs[0].Msg)
	}
	if man.Revision < last {
		return fmt.Errorf("manifest revision %d is older than the applied %d", man.Revision, last)
	}
	if man.Revision == last && persist {
		if awaiting {
			return fmt.Errorf("manifest revision %d is the one applied under the earlier operator keys: the new keys must sign a higher revision", last)
		}
		return nil // unchanged
	}
	if !own {
		// A key a descriptor dropped does not come back through a manifest,
		// whoever signed it: neither an older one replayed nor a new one.
		for _, o := range man.Operators {
			for _, d := range dropped {
				if o.Key == d {
					return fmt.Errorf("manifest revision %d lists operator key %s, which a newer network descriptor dropped", man.Revision, d.Short())
				}
			}
		}
	}
	// The operators list and the quorum may change only through a manifest
	// that enough of the current keys signed, which Verify just
	// established; from here on the new list and the new quorum are what
	// the next manifest must satisfy.
	next := man.Trust()
	ops := next.Keys
	m.mu.Lock()
	m.manifest, m.signature = man, s
	// The records that waited for this manifest to list their member.
	var promoted []*identity.SignedRevocation
	stillHeld := m.held[:0]
	for _, r := range m.held {
		if !listed(man, r.Revocation.Member) {
			stillHeld = append(stillHeld, r)
			continue
		}
		if added, _ := m.keep(r); added {
			promoted = append(promoted, r)
		}
	}
	m.held = stillHeld
	m.policy = manifest.NewPolicy(man, m.revocations)
	m.policy.SignedAt(s.IssuedAt)
	// A record of a member this manifest no longer lists is dropped: the
	// list is bounded by the members.
	forgot := false
	for k, r := range m.ended {
		if !listed(man, k) {
			delete(m.ended, k)
			forgot = true
			continue
		}
		m.policy.EndSeats(r)
	}
	if adopt {
		m.trusted, m.quorum = ops, next.Quorum
	}
	if persist {
		m.awaiting = false
	}
	m.seen = map[identity.Key]bool{}
	m.mu.Unlock()
	if forgot {
		if err := m.storeSeatsEnded(); err != nil {
			return err
		}
	}
	if len(promoted) > 0 {
		if err := m.storeRevocations(); err != nil {
			return err
		}
		for _, r := range promoted {
			m.log.Info("revocation applied", "member", r.Revocation.Member.Short(), "device", r.Revocation.Device.Short())
		}
	}
	if persist {
		dir := m.cfg.DataDir
		if err := writeFile(filepath.Join(dir, fileManifest), data, 0o644); err != nil {
			return err
		}
		if err := writeFile(filepath.Join(dir, fileSignature), sig, 0o644); err != nil {
			return err
		}
		if err := saveTrust(filepath.Join(dir, fileTrust), next); err != nil {
			return err
		}
		if awaiting {
			// The wait is over: the pinned keys are the manifest's again.
			if err := saveAnchor(filepath.Join(dir, fileAnchor), anchor{Dropped: dropped}); err != nil {
				return err
			}
			m.log.Info("a member list signed by a new operator key arrived; the earlier keys are gone", "revision", man.Revision)
		}
		m.log.Info("manifest applied", "revision", man.Revision, "members", len(man.Members), "signed", s.IssuedAt.Format(time.RFC3339))
	}
	m.recheckExpiry()
	if m.cfg.OnApply != nil {
		m.cfg.OnApply(man)
	}
	return nil
}

func (m *Membership) loadFromDisk() error {
	dir := m.cfg.DataDir
	data, err := os.ReadFile(filepath.Join(dir, fileManifest))
	if err != nil {
		return err
	}
	sig, err := os.ReadFile(filepath.Join(dir, fileSignature))
	if err != nil {
		return err
	}
	return m.apply(data, sig, false)
}

func (m *Membership) recheckExpiry() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.manifest == nil {
		return
	}
	fr := m.signature.Freshness(m.manifest, 0, time.Now())
	if fr.Expired && !m.expired {
		m.log.Warn("manifest signature expired: existing devices keep working, new ones are refused until an operator re-signs", "age", fr.Age.Round(time.Hour))
	}
	m.expired = fr.Expired
}

func httpFetch(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "redundanet/3")
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: HTTP %d", url, resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 4<<20))
}

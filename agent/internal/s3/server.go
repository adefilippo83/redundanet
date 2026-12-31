package s3

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/head"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// DefaultAddr is where the interface listens unless another address was
// given: the loopback address, on the port after the local API's.
const DefaultAddr = "127.0.0.1:4471"

// Keys is the key pair the interface takes. It guards the port and
// encrypts nothing: the member's keys do that, as for a backup.
type Keys struct {
	Access string `json:"access_key"`
	Secret string `json:"secret_key"`
}

// Settings is what a device keeps of the interface: whether it is on and
// where, its key pair, and the history days of the buckets that have
// their own. It is a setting of the agent and not a flag of the service.
type Settings struct {
	On      bool           `json:"on"`
	Addr    string         `json:"addr,omitempty"`
	Access  string         `json:"access_key,omitempty"`
	Secret  string         `json:"secret_key,omitempty"`
	History map[string]int `json:"history_days,omitempty"`
}

// SettingsFile is where the settings are kept, for the owner alone, as
// api.token is.
func SettingsFile(dir string) string { return filepath.Join(dir, "s3.json") }

func loadSettings(dir string) (Settings, error) {
	var set Settings
	b, err := os.ReadFile(SettingsFile(dir))
	if errors.Is(err, os.ErrNotExist) {
		return set, nil
	}
	if err != nil {
		return set, err
	}
	if err := json.Unmarshal(b, &set); err != nil {
		return set, fmt.Errorf("s3: %s does not read: %w", SettingsFile(dir), err)
	}
	return set, nil
}

func (set Settings) save(dir string) error {
	b, err := json.MarshalIndent(set, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp := SettingsFile(dir) + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, SettingsFile(dir))
}

// newKeys makes a key pair. The secret key is letters, digits, hyphens and
// underscores and never begins with a hyphen: a tool that takes it as an
// argument of its own would read one that does as a flag.
func newKeys() (Keys, error) {
	var a [10]byte
	if _, err := rand.Read(a[:]); err != nil {
		return Keys{}, err
	}
	for {
		var s [30]byte
		if _, err := rand.Read(s[:]); err != nil {
			return Keys{}, err
		}
		if secret := base64.RawURLEncoding.EncodeToString(s[:]); secret[0] != '-' {
			return Keys{Access: "RN" + strings.ToUpper(hex.EncodeToString(a[:])), Secret: secret}, nil
		}
	}
}

// ServiceConfig wires the interface into an agent.
type ServiceConfig struct {
	DataDir string
	Engine  engine.Engine
	// Head is the device's head, the one its backup runs publish through.
	Head   *head.Head
	Member identity.Key
	Device identity.Key
	// Budget, when set, refuses a write for a used-up allocation.
	Budget func(ctx context.Context) error
	// Guard, when set, says why the interface may not be turned on on
	// this device.
	Guard func() error
	// Pages, when set, says whether this device stores a folder of many
	// names in pages (Config.Pages). It is asked each time the interface
	// starts.
	Pages func() bool
	// CleanupWaits, when set, says whether the device's last cleanup
	// refused to delete without --force.
	CleanupWaits func() bool
	// Ask, when set, asks another device of the member a question about
	// a bucket it keeps (RFC 0004) and returns its answer. An error that
	// is ErrNotOffered says that device runs a version from before.
	Ask func(ctx context.Context, device identity.Key, ask []byte) ([]byte, error)
	// NoRemote says the agent answers none of the member's other
	// devices (--no-remote): it then shares no bucket with them.
	NoRemote bool
	// Revoked, when set, says the member revoked a device, every
	// certificate of it. The root of such a device says nothing of who
	// keeps a bucket, and the device is none a bucket is attached to by
	// itself.
	Revoked func(device identity.Key) bool
	// Seats, when set, is the book of the seats this device lends (RFC
	// 0005). Without it no seat is answered for a bucket.
	Seats Seats
	// Keeper, when set, says this device runs on a seat, and is the
	// device that made the seat (RFC 0005). The interface then keeps no
	// bucket and has no head: every bucket it answers is one that device
	// keeps and lent the seat with, and it attaches to no other device.
	Keeper identity.Key
	// Credentials, when set, is a file the device's key pair is also
	// written to, in the form of an AWS credentials file and for the
	// owner alone (--s3-credentials): for a program of this machine that
	// is not given the data directory, such as the other container of a
	// pod. It is written when the agent starts, when the pair is made
	// and when it is renewed.
	Credentials string
	// AttachAtStart is the buckets other devices of the member keep that
	// the agent attaches to by itself (--s3-attach, RFC 0005).
	AttachAtStart []AutoAttach
	// SeatEnded, when set, says the seat this device runs on has ended
	// and it has no other yet (RFC 0007): every request is answered 503.
	// SeatEnds is when the seat it has now ends, for the status, and
	// SeatAsks that the agent was told the issuer it asks for another.
	SeatEnded func() bool
	SeatEnds  func() time.Time
	SeatAsks  bool
	// Standbys, on a seat, is the other devices that may keep its
	// buckets, as its issuer named them (RFC 0007): the device follows a
	// bucket to one of them, and to no other. SetStandbys names others
	// while the agent runs.
	Standbys []identity.Key
	// GuardSwitch, when set, says why no bucket of this device is given
	// a number and why it stands by for none: a tail with the records of
	// a switch is not kept through a fold by an agent from before.
	GuardSwitch func() error
	// Switch is the waits of a device that stands by for a bucket and of
	// one that follows a bucket to the device that took it.
	Switch SwitchTimes
	Log    *slog.Logger
	Now    func() time.Time
	// times shortens the waits of the attaching; a test's.
	times autoTimes
	// Tune changes the gateway's own settings before it is made; a test's.
	Tune func(*Config)
}

// Service is the interface as the agent runs it: turned on and off while
// the agent runs, by its settings.
type Service struct {
	cfg  ServiceConfig
	log  *slog.Logger
	base context.Context

	mu  sync.Mutex // one change at a time, and the fields below
	set Settings
	run *running
	why string // why it is on and does not listen
	// hist is set.History for a fold, which must not wait for the lock: a
	// stop holds it while it waits for the fold.
	hist atomic.Pointer[map[string]int]
	// inFlight counts the requests of programs that are being answered.
	inFlight atomic.Int64
	// live is the gateway while the interface listens, for what must not
	// wait for the lock: the answers to the member's other devices.
	live atomic.Pointer[Gateway]

	// afterKept is for a test: it runs once a question was answered
	// and before the answer is given.
	afterKept func()

	// rm is held while a bucket of this device is removed, from before
	// its sharing and lending are forgotten until it is gone, and by
	// whoever asks whether the device keeps a bucket in order to lend
	// with it (Keeps): so nobody is told of a bucket that is half
	// removed. It is taken before every other lock here.
	rm sync.RWMutex

	// What this device shares and is attached to (shared.go). mu is
	// never taken while smu is held.
	smu    sync.Mutex
	shr    sharing
	shrErr string // why the list did not read, when it did not
	// The devices a bucket was taken back from and that are counted
	// still (counted.go), under smu: uns as the file has them and
	// unsErr why the file did not read. unsSeq counts the changes of a
	// bucket's, and unsSure is one more than the count at which a root
	// that says whom the bucket is shared with was confirmed: neither
	// outlives the agent, so the root is written once after a start.
	uns     map[string]*unsharedFrom
	unsErr  string
	unsSeq  map[string]uint64
	unsSure map[string]uint64
	// arr is the devices a bucket is being shared with, which wait
	// until it is (arrive), under smu; shmu is held by the one that
	// shares a bucket just now, and is taken before smu.
	arr    map[string]*unsharedFrom
	shmu   sync.Mutex
	att    atomic.Pointer[map[string]*attachment]
	asking map[uint64]*asking
	askSeq uint64
	counts map[string]map[identity.Key]*asked

	// What a device that stands by, or follows a bucket, knows between
	// two looks (standby.go).
	swt     SwitchTimes
	others  atomic.Pointer[[]identity.Key]
	fmu     sync.Mutex
	follows map[string]*following
	// kick wakes the device's looking before its time (went), and kicked
	// is when it last did.
	kick   chan struct{}
	kicked time.Time
	// waiting is what programs wait for from the device a bucket is
	// attached to, by bucket: each is ended when the bucket is attached
	// to another device (during, moved).
	waiting map[string]map[uint64]context.CancelFunc
	waitSeq uint64

	// The names given at start (auto.go). The map is not changed after
	// NewService.
	auto  map[string]*autoAttach
	times autoTimes
	autoFlags
}

type running struct {
	g       *Gateway
	addr    string
	srv     *http.Server
	cancel  context.CancelFunc
	done    chan struct{} // the committer ended
	watched chan struct{} // and the looking of a switch
}

// NewService reads the device's settings. Nothing listens until Start.
func NewService(cfg ServiceConfig) (*Service, error) {
	seat := !cfg.Keeper.IsZero()
	if cfg.Engine == nil || (cfg.Head == nil) != seat || cfg.DataDir == "" {
		return nil, errors.New("s3: an engine, the device's head (and none on a seat) and a data directory are required")
	}
	if seat {
		if cfg.Keeper == cfg.Device {
			return nil, errors.New("s3: a seat is not kept by its own device")
		}
		// A seat lends no seat and answers no device.
		cfg.Seats, cfg.NoRemote = nil, true
		// Its buckets are on the device that made it: a name given at
		// start is that device's, and no root is read to find another.
		at := make([]AutoAttach, len(cfg.AttachAtStart))
		for i, a := range cfg.AttachAtStart {
			if !a.Device.IsZero() && a.Device != cfg.Keeper {
				return nil, errors.New("s3: a seat attaches to the device that made it and to no other: --s3-attach names the bucket alone")
			}
			at[i] = AutoAttach{Bucket: a.Bucket, Device: cfg.Keeper}
		}
		cfg.AttachAtStart = at
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	set, err := loadSettings(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	s := &Service{cfg: cfg, log: cfg.Log.With("component", "s3"), base: context.Background(), set: set, swt: cfg.Switch.orDefault(), kick: make(chan struct{}, 1)}
	s.hist.Store(&set.History)
	if seat {
		s.SetStandbys(cfg.Standbys)
	}
	shr, err := loadSharing(cfg.DataDir)
	if err != nil {
		// The device's own buckets are answered all the same. Of a list
		// it does not read it shares nothing and is attached to nothing,
		// and it does not write over it.
		s.shrErr = err.Error() + ": this device shares no bucket and is attached to none until the file is mended or removed"
		s.log.Error("the list of the buckets this device shares did not read; it shares none and is attached to none", "err", err)
	}
	s.place(shr.clone())
	s.unsSeq, s.unsSure, s.arr = map[string]uint64{}, map[string]uint64{}, map[string]*unsharedFrom{}
	if s.uns, err = loadUnsharing(cfg.DataDir); err != nil {
		// It goes by every device of the member, as an agent from
		// before the file does, and does not write over it.
		s.unsErr = err.Error() + ": this device goes by what the root of every device of yours says of its buckets, and takes a bucket that has a number back from no device, until the file is mended or removed"
		s.uns = map[string]*unsharedFrom{}
		s.log.Error("the list of the devices a bucket was taken back from did not read; every device of the member is counted", "err", err)
	}
	if err := s.setAuto(cfg.AttachAtStart, cfg.times); err != nil {
		return nil, err
	}
	return s, nil
}

// Start brings the interface up if the settings say it is on. ctx is the
// agent's: when it ends the committer ends, and nothing is folded. An
// interface that is on and cannot listen leaves the agent running, and
// Status says why.
func (s *Service) Start(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.base = ctx
	s.export()
	s.startAuto(ctx)
	if !s.set.On {
		return
	}
	if err := s.start(s.addr()); err != nil {
		s.why = err.Error()
		s.log.Error("the S3 interface is on and did not start", "err", err)
	}
}

// seat says this device runs on a seat.
func (s *Service) seat() bool { return !s.cfg.Keeper.IsZero() }

func (s *Service) addr() string {
	if s.set.Addr != "" {
		return s.set.Addr
	}
	return DefaultAddr
}

func (s *Service) days(bucket string) int {
	return (*s.hist.Load())[bucket]
}

func (s *Service) gateway() (*Gateway, error) {
	cfg := Config{Engine: s.cfg.Engine, Head: s.cfg.Head, Seat: s.seat(), Member: s.cfg.Member, Device: s.cfg.Device, Access: s.set.Access, Secret: s.set.Secret,
		DataDir: s.cfg.DataDir, History: s.days, Budget: s.cfg.Budget, Log: s.cfg.Log, Now: s.cfg.Now,
		Pages:    s.cfg.Pages != nil && s.cfg.Pages(),
		Attached: s.keeperOf, AttachedList: s.attachedList, Removing: s.removing, Awaited: s.awaits,
		Carried: s.carried, Adopt: s.adopt, Took: s.took, Left: s.left, Stand: s.stand, Dropped: s.dropped, Revoked: s.cfg.Revoked,
		Counts: s.goesBy, AttachedTo: s.attachedKey,
		SeatEnded: s.cfg.SeatEnded, InFlight: &s.inFlight}
	if s.cfg.Tune != nil {
		s.cfg.Tune(&cfg)
	}
	return New(cfg)
}

// ErrNotLoopback says an address is not of this machine alone. Access
// from the LAN is not built.
var ErrNotLoopback = errors.New("s3: the interface listens on a loopback address only, such as 127.0.0.1")

// start listens and runs a gateway. The caller holds the lock.
func (s *Service) start(addr string) error {
	ln, err := s.listen(addr)
	if err != nil {
		return err
	}
	return s.serve(ln)
}

// listen opens the port, and is the one place a listener is made: an
// address that is not of this machine alone is refused here.
func (s *Service) listen(addr string) (net.Listener, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("s3: %q is not an address with a port: %w", addr, err)
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return nil, fmt.Errorf("%w: %s is not one", ErrNotLoopback, addr)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("s3: %s is not free to listen on (%w); another address is given with --addr, as in redundanet s3 on --addr 127.0.0.1:4472", addr, err)
	}
	return ln, nil
}

// serve runs a gateway on a port that is open, and closes the port when
// it cannot. The caller holds the lock.
func (s *Service) serve(ln net.Listener) error {
	if s.set.Access == "" || s.set.Secret == "" {
		_ = ln.Close()
		return errors.New("s3: the device has no key pair for the interface")
	}
	g, err := s.gateway()
	if err != nil {
		_ = ln.Close()
		return err
	}
	ctx, cancel := context.WithCancel(s.base)
	r := &running{g: g, addr: ln.Addr().String(), cancel: cancel, done: make(chan struct{}), watched: make(chan struct{}),
		srv: &http.Server{Handler: g, ReadHeaderTimeout: 30 * time.Second}}
	go func() {
		g.Run(ctx)
		close(r.done)
	}()
	go func() {
		s.watch(ctx, g)
		close(r.watched)
	}()
	go func() {
		if err := r.srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.log.Error("the S3 interface stopped listening", "err", err)
		}
	}()
	s.run, s.why = r, ""
	s.live.Store(g)
	s.wakeAuto()
	s.log.Info("the S3 interface is on", "addr", r.addr)
	return nil
}

// stop closes the port and lets go of the device's root. Asked to fold,
// it first folds what waits, which is what turning the interface off
// does: it may stay off, and then the snapshots hold everything. The
// agent's own stop folds nothing: the root carries the changes that wait
// and the next start reads them. The caller holds the lock.
func (s *Service) stop(fold bool) {
	r := s.run
	if r == nil {
		return
	}
	s.run = nil
	// No question of another device is taken from here on, and one that
	// is being answered ends, as a request of this device's own programs
	// does when its port closes: the committer is about to end, and a
	// change that waited for it would wait for nothing.
	s.live.Store(nil)
	s.endQuestions()
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := r.srv.Shutdown(sctx); err != nil {
		_ = r.srv.Close()
	}
	cancel()
	if fold {
		fctx, cancel := context.WithTimeout(s.base, offFold)
		err := r.g.ready(fctx)
		if err == nil {
			err = r.g.Fold(fctx)
		}
		cancel()
		if err != nil {
			s.log.Warn("the interface was turned off with changes that could not be folded; the root carries them, and they are folded when it is on again", "err", err)
		}
	}
	r.cancel()
	<-r.done
	<-r.watched
	r.g.waitFold()
	r.g.Close()
	s.log.Info("the S3 interface is off", "addr", r.addr)
}

// offFold is how long turning the interface off waits for its fold.
const offFold = time.Minute

// Stop is for the agent's stop: the settings stay as they are.
func (s *Service) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stop(false)
}

// On turns the interface on at addr, or where it was last when addr is
// empty, and returns the address it listens on and its key pair, which
// is made the first time.
func (s *Service) On(addr string) (string, Keys, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if addr == "" {
		addr = s.addr()
	}
	if s.run != nil && (s.run.addr == addr || s.set.Addr == addr) {
		return s.run.addr, Keys{Access: s.set.Access, Secret: s.set.Secret}, nil
	}
	if s.cfg.Guard != nil {
		if err := s.cfg.Guard(); err != nil {
			return "", Keys{}, err
		}
	}
	was := s.set
	if s.set.Access == "" || s.set.Secret == "" {
		k, err := newKeys()
		if err != nil {
			return "", Keys{}, err
		}
		s.set.Access, s.set.Secret = k.Access, k.Secret
	}
	// The new port is opened before the one in use is closed: a move
	// that cannot be made leaves the interface listening where it is.
	// Closing first and opening the old port again left a moment in
	// which another program could take it.
	ln, err := s.listen(addr)
	if err != nil {
		s.set = was
		return "", Keys{}, err
	}
	old := s.run
	s.stop(false)
	if err := s.serve(ln); err != nil {
		if old != nil {
			// It was on at another address, and stays there.
			if back := s.start(old.addr); back != nil {
				s.why = back.Error()
			}
		}
		s.set = was
		return "", Keys{}, err
	}
	s.set.On, s.set.Addr = true, addr
	if err := s.set.save(s.cfg.DataDir); err != nil {
		s.stop(false)
		s.set = was
		return "", Keys{}, err
	}
	if s.set.Access != was.Access || s.set.Secret != was.Secret {
		s.export()
	}
	return s.run.addr, Keys{Access: s.set.Access, Secret: s.set.Secret}, nil
}

// Off turns the interface off: the port is closed, and what waits is
// folded, so that every bucket's newest snapshot is the bucket as it was
// left. When the fold cannot be made, the root goes on carrying what
// waits. The buckets stay on the network.
func (s *Service) Off() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stop(true)
	s.why = ""
	if !s.set.On {
		return nil
	}
	s.set.On = false
	return s.set.save(s.cfg.DataDir)
}

// Keys is the device's key pair, made when there is none. renew replaces
// it: a client that has the old one is refused from then on.
func (s *Service) Keys(renew bool) (Keys, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if renew || s.set.Access == "" || s.set.Secret == "" {
		k, err := newKeys()
		if err != nil {
			return Keys{}, err
		}
		was := s.set
		s.set.Access, s.set.Secret = k.Access, k.Secret
		if err := s.set.save(s.cfg.DataDir); err != nil {
			s.set = was
			return Keys{}, err
		}
		if s.run != nil {
			s.run.g.SetKeys(k)
		}
		s.export()
	}
	return Keys{Access: s.set.Access, Secret: s.set.Secret}, nil
}

// export writes the device's key pair to the file --s3-credentials
// names, when there is one and the device has a pair. A program reads it
// by its path (AWS_SHARED_CREDENTIALS_FILE), as it would read the file an
// AWS command line keeps. A file that cannot be written is logged and
// stops nothing: the interface answers whoever has the pair. The caller
// holds the lock.
func (s *Service) export() {
	path := s.cfg.Credentials
	if path == "" || s.set.Access == "" || s.set.Secret == "" {
		return
	}
	text := "[default]\naws_access_key_id = " + s.set.Access + "\naws_secret_access_key = " + s.set.Secret + "\n"
	tmp := path + ".tmp"
	err := os.WriteFile(tmp, []byte(text), 0o600)
	if err == nil {
		if err = os.Rename(tmp, path); err != nil {
			_ = os.Remove(tmp)
		}
	}
	if err != nil {
		s.log.Error("the key pair could not be written to the file --s3-credentials names; a program that reads it has none, or the one before", "err", err)
	}
}

// BucketStatus is one bucket as Status gives it.
type BucketStatus struct {
	Name        string    `json:"name"`
	Keys        int64     `json:"keys"`
	Bytes       int64     `json:"bytes"`
	Changed     time.Time `json:"changed"`
	HistoryDays int       `json:"history_days"`
}

// Status is the interface as `redundanet s3 status` shows it.
type Status struct {
	// Seat is the device that made the seat this device runs on, and ""
	// on a device that is no seat: a seat keeps no bucket.
	Seat string `json:"seat,omitempty"`
	// SeatEnds is when the seat the device runs on ends, for a seat an
	// issuer signed (RFC 0007); empty for a seat that does not end.
	// SeatAsks says that the agent asks its issuer for another.
	SeatEnds  string `json:"seat_ends,omitempty"`
	SeatAsks  bool   `json:"seat_asks,omitempty"`
	On        bool   `json:"on"`
	Listening bool   `json:"listening"`
	Addr      string `json:"addr"`
	// Error is why the interface is on and does not listen, or why its
	// buckets could not be read.
	Error   string         `json:"error,omitempty"`
	Buckets []BucketStatus `json:"buckets"`
	// Waiting is how many changes wait for a fold, WaitingBytes how much
	// of the root's note they take, of WaitingLimit at most.
	Waiting      int       `json:"waiting"`
	WaitingBytes int       `json:"waiting_bytes"`
	WaitingLimit int       `json:"waiting_limit"`
	Uploads      int       `json:"uploads"`
	LastFold     time.Time `json:"last_fold,omitzero"`
	// CleanupWaits says the device's last cleanup refused to delete
	// without --force, as it does after a very large bucket was deleted.
	CleanupWaits bool `json:"cleanup_waits_for_force"`
	// Shared is the buckets this device keeps for the member's other
	// devices, Attached the buckets other devices keep that this one's
	// interface answers too (RFC 0004).
	Shared   []SharedStatus   `json:"shared,omitempty"`
	Attached []AttachedStatus `json:"attached,omitempty"`
	// Lent is the buckets seats are lent with, by the name each lending
	// was noted under (RFC 0005).
	Lent []LentStatus `json:"lent,omitempty"`
	// Awaited is the buckets named at the agent's start (--s3-attach)
	// that are not attached yet (RFC 0005).
	Awaited []AwaitedStatus `json:"awaited,omitempty"`
	// Switch is the buckets that have a number, with what this device
	// is to each: it keeps it, gave it up, claims it or stands by for
	// it (RFC 0007). Standbys, on a seat, is the other devices its
	// buckets may be kept by.
	Switch   []SwitchStatus `json:"switch,omitempty"`
	Standbys []string       `json:"standbys,omitempty"`
	// SharingError is why the list of the two did not read.
	SharingError string `json:"sharing_error,omitempty"`
}

// ErrOff says the interface is off, for what needs it on.
var ErrOff = errors.New("the S3 interface is off; redundanet s3 on turns it on")

func (s *Service) running() (*Gateway, Status) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := Status{On: s.set.On, Addr: s.addr(), Error: s.why, Buckets: []BucketStatus{}}
	if s.seat() {
		st.Seat = s.cfg.Keeper.String()
		for _, k := range s.mayKeepers()[1:] {
			st.Standbys = append(st.Standbys, k.String())
		}
		if s.cfg.SeatEnds != nil {
			if t := s.cfg.SeatEnds(); !t.IsZero() {
				st.SeatEnds, st.SeatAsks = t.UTC().Format(time.RFC3339), s.cfg.SeatAsks
			}
		}
	}
	if s.run == nil {
		return nil, st
	}
	st.Listening, st.Addr = true, s.run.addr
	return s.run.g, st
}

// Status reads the buckets if they were not read yet.
func (s *Service) Status(ctx context.Context) *Status {
	g, st := s.running()
	if s.cfg.CleanupWaits != nil {
		st.CleanupWaits = s.cfg.CleanupWaits()
	}
	st.Shared, st.Attached = s.sharingStatus(ctx)
	st.Lent = s.lentStatus()
	st.Awaited = s.awaitedStatus()
	st.SharingError = s.shrErr
	if g == nil {
		return &st
	}
	if err := g.ready(ctx); err != nil {
		st.Error = "the buckets could not be read: " + err.Error()
		return &st
	}
	x, err := g.index()
	if err == nil {
		for i := range x.Snapshots {
			if sn := &x.Snapshots[i]; snapshot.IsBucketSet(sn.Set) && sn.Finished.After(st.LastFold) {
				st.LastFold = sn.Finished
			}
		}
	}
	g.mu.Lock()
	for _, b := range g.buckets {
		st.Buckets = append(st.Buckets, BucketStatus{Name: b.name, Keys: b.root.e.Entries, Bytes: b.root.e.Bytes, Changed: b.last, HistoryDays: g.historyDays(b.name)})
	}
	st.Waiting, st.WaitingBytes, st.WaitingLimit, st.Uploads = len(g.journal)-g.cut, g.noteLen, g.cfg.HardTail, len(g.uploads)
	g.mu.Unlock()
	st.Switch = g.switchStatus()
	for i := range st.Switch {
		st.Switch[i].Counted, st.Switch[i].CountedEvery = s.countedStill(st.Switch[i].Bucket)
	}
	s.fmu.Lock()
	for i := range st.Switch {
		if f := s.follows[st.Switch[i].Bucket]; f != nil && st.Switch[i].StandsBy {
			st.Switch[i].Unheard = f.unheard
		}
	}
	s.fmu.Unlock()
	sort.Slice(st.Buckets, func(i, j int) bool { return st.Buckets[i].Name < st.Buckets[j].Name })
	return &st
}

// State is one earlier state of a bucket: a snapshot of it.
type State struct {
	ID    string    `json:"id"`
	At    time.Time `json:"at"`
	Keys  int64     `json:"keys"`
	Bytes int64     `json:"bytes"`
	// Kind is "" for a state the bucket was folded into, "replaced" for
	// what the bucket was when it was set back, "before" for what it held
	// before a key was deleted or given other content, and "deleted" for
	// the mark that the bucket was deleted then.
	Kind string `json:"kind,omitempty"`
}

// History is the earlier states a bucket keeps, the oldest first.
type History struct {
	Bucket string  `json:"bucket"`
	Days   int     `json:"days"`
	States []State `json:"states"`
}

// MaxHistoryDays is the most days a bucket's history may be set to.
const MaxHistoryDays = 3650

// History sets for how many days a bucket keeps its earlier states, when
// days is not zero, and lists the states it has. It reads the device's
// index, with the interface on or off.
func (s *Service) History(ctx context.Context, bucket string, days int) (*History, error) {
	if s.seat() {
		return nil, ErrSeatKeeps
	}
	if !bucketName.MatchString(bucket) {
		return nil, errors.New("a bucket's name is 3 to 63 lower-case letters, digits, dots and hyphens")
	}
	if days < 0 || days > MaxHistoryDays {
		return nil, fmt.Errorf("the history days are 1 to %d", MaxHistoryDays)
	}
	g, _ := s.running()
	var x *snapshot.Index
	var err error
	if g != nil && g.ready(ctx) == nil {
		x, err = g.index()
	} else {
		x, _, err = s.cfg.Head.Read(ctx)
	}
	if err != nil {
		return nil, err
	}
	h := &History{Bucket: bucket, States: []State{}}
	for i := range x.Snapshots {
		sn := &x.Snapshots[i]
		st := State{ID: sn.ID, At: sn.Started, Keys: sn.Files, Bytes: sn.Bytes}
		switch {
		case sn.Set == setOf(bucket) && len(sn.Folders) == 0:
			st.Kind = "deleted"
		case sn.Set == setOf(bucket):
		case sn.Set == keptSetOf(bucket):
			st.Kind = "replaced"
		case sn.Set == beforeSetOf(bucket):
			st.Kind = "before"
		default:
			continue
		}
		h.States = append(h.States, st)
	}
	sort.SliceStable(h.States, func(i, j int) bool { return h.States[i].At.Before(h.States[j].At) })
	if days > 0 {
		if len(h.States) == 0 && (g == nil || g.bucket(bucket) == nil) {
			return nil, errors.New("the device has no bucket of that name")
		}
		s.mu.Lock()
		was := s.set.History
		s.set.History = map[string]int{}
		for k, v := range was {
			s.set.History[k] = v
		}
		s.set.History[bucket] = days
		err := s.set.save(s.cfg.DataDir)
		if err != nil {
			s.set.History = was
		} else {
			now := s.set.History
			s.hist.Store(&now)
		}
		s.mu.Unlock()
		if err != nil {
			return nil, err
		}
	}
	h.Days = s.days(bucket)
	if h.Days <= 0 {
		h.Days = DefaultHistoryDays
	}
	return h, nil
}

func asError(e *apiError) error {
	if e == nil {
		return nil
	}
	return errors.New(e.Message)
}

// Make makes an empty bucket, for a tool that stores to a bucket and
// does not make one. A bucket of that name that is there already is left
// as it is, and made says which it was. A name this device is attached
// to is there, as a request to the interface is told.
func (s *Service) Make(ctx context.Context, name string) (made bool, err error) {
	if s.seat() {
		return false, ErrSeatKeeps
	}
	g, _ := s.running()
	if g == nil {
		return false, ErrOff
	}
	if !IsBucketName(name) {
		return false, errors.New("a bucket's name is 3 to 63 lower-case letters, digits, dots and hyphens, beginning and ending with a letter or a digit")
	}
	if s.keeperOf(name) != nil {
		return false, nil
	}
	if s.awaits(name) {
		return false, errors.New(whyAtStart)
	}
	e := g.MakeBucket(ctx, name)
	if e != nil && e.Code == "BucketAlreadyOwnedByYou" {
		return false, nil
	}
	return e == nil, asError(e)
}

// Copy makes a new bucket that is another bucket as it is now, or as it
// was at an earlier state, or a bucket of another device of the member
// (taking it over). No bytes move.
func (s *Service) Copy(ctx context.Context, bucket, name, at string, device identity.Key) error {
	if s.seat() {
		return ErrSeatKeeps
	}
	g, _ := s.running()
	if g == nil {
		return ErrOff
	}
	if s.keeperOf(name) != nil {
		return errors.New("this device is attached to a bucket of that name, which another device keeps: give the copy another name, or detach first")
	}
	if s.awaits(name) {
		return errors.New(whyAtStart)
	}
	return asError(g.Point(ctx, name, PointFrom{Device: device, Bucket: bucket, At: at}))
}

// SetBack makes a bucket what it was at an earlier state. What it was
// just before is kept for its history days.
func (s *Service) SetBack(ctx context.Context, bucket, at string) error {
	if s.seat() {
		return ErrSeatKeeps
	}
	g, _ := s.running()
	if g == nil {
		return ErrOff
	}
	if at == "" {
		return errors.New("a bucket is set back to an earlier state, named with --at; redundanet s3 history lists them")
	}
	return asError(g.Point(ctx, bucket, PointFrom{Bucket: bucket, At: at, Replace: true}))
}

// ReadBack is the restore test's pass through the buckets, for the time
// given: with the interface on or off, since the buckets are the
// member's data either way.
func (s *Service) ReadBack(ctx context.Context, lasting time.Duration) (*ReadBackReport, error) {
	if s.seat() {
		return &ReadBackReport{}, ErrSeatKeeps
	}
	g, _ := s.running()
	if g == nil {
		s.mu.Lock()
		cfg := Config{Engine: s.cfg.Engine, Head: s.cfg.Head, Member: s.cfg.Member, Device: s.cfg.Device, Access: "none", Secret: "none",
			DataDir: s.cfg.DataDir, Log: s.cfg.Log, Now: s.cfg.Now}
		s.mu.Unlock()
		var err error
		if g, err = New(cfg); err != nil {
			return &ReadBackReport{}, err
		}
	}
	return g.ReadBack(ctx, lasting, 3)
}

// Quiet reports whether no request of a program is being answered now.
func (s *Service) Quiet() bool { return s.inFlight.Load() == 0 }

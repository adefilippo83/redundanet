// Package s3 is the agent's S3 interface (RFC 0003): a server on a
// loopback address that S3 clients such as restic and rclone write to,
// which keeps what they write on the network as the agent's own backups
// are kept.
//
// A bucket is a pointer to a tree of folder listings that never change
// once written, as a backup's snapshot is, plus a short tail of changes
// that are not in the tree yet. An object's bytes are stored first; its
// name then goes into the tail, which travels in the note of the device's
// root record, and the client is told OK when a majority of the storage
// servers hold that root. Nothing is answered OK before that, and nothing
// is kept on the device's disk for later.
//
// The tail is kept short: when it fills, or when the buckets have been
// quiet for a while, a fold writes the listings that changed and lists a
// new snapshot of each changed bucket in the device's index, in the
// background, while changes go on. Nothing is done at a stop: the root
// carries the tail, and the next start reads it.
//
// The root has one writer on the device, the head, which backup runs and
// conversions publish through as well. The interface holds it while it
// is on.
package s3

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/head"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
	"github.com/adefilippo83/redundanet/agent/internal/tail"
)

// Config wires a gateway.
type Config struct {
	Engine engine.Engine
	// Head is the device's root: the one the backup runs and the
	// conversions of this process publish through.
	Head *head.Head
	// Seat says the device runs on a seat (RFC 0005): it keeps no bucket
	// and has no root, so there is no head, and every bucket it answers
	// is one the device that made the seat keeps.
	Seat   bool
	Member identity.Key
	Device identity.Key
	// Access and Secret are the one key pair the gateway takes, until
	// SetKeys names another.
	Access, Secret string
	// DataDir keeps the listings read from the network and where the
	// read-back test stopped.
	DataDir string
	// History is for how many days a bucket keeps its earlier states: the
	// newest, the first and the last of each minute for an hour, the last
	// of each hour for a day, and the last of each day for that many. Nil,
	// or a number that is not positive, is DefaultHistoryDays.
	History func(bucket string) int
	// SoftTail is how long the note in the root gets before a fold begins
	// in the background, and HardTail what it never passes: a write that
	// would pass it waits for the fold. Zero is the limits of RFC 0003;
	// a test sets smaller ones.
	SoftTail, HardTail int
	// Quiet is how long the buckets go without a change before what waits
	// in the tail is folded, and MaxAge how old a change in it gets at most.
	Quiet  time.Duration
	MaxAge time.Duration
	// ChunkSize is how much of a body is stored as one object: the body is
	// read at the pace the network takes it, one chunk at a time.
	ChunkSize int64
	// MemEntries is how many names the buckets hold in memory before the
	// folders used longest ago are dropped from it, and CacheBytes how
	// much of the disk their listings may take.
	MemEntries int
	CacheBytes int64
	// Pages says a folder with many names is written in pages
	// (snapshot.WritePaged): a fold then stores again the pages a change
	// is in, and not the folder's whole listing. Off, a folder is one
	// listing, as every release before the pages reads it. Pages are read
	// either way.
	Pages bool
	// Budget, when set, refuses a write for a used-up allocation.
	Budget func(ctx context.Context) error
	// Attached, when set, is the Keeper of a bucket another device of
	// the member keeps and this one is attached to (RFC 0004), and nil
	// for any other name. AttachedList lists those buckets.
	Attached     func(bucket string) Keeper
	AttachedList func() []AttachedBucket
	// Awaited, when set, says a name is one the agent was started to
	// attach to and has not attached to yet (RFC 0005): the device makes
	// no bucket of that name, and a request for it is told to ask again.
	Awaited func(bucket string) bool
	// SeatEnded, when set, says this device runs on a seat that has
	// ended and has no other yet (RFC 0007): every request is then
	// answered 503, and asks again.
	SeatEnded func() bool
	// InFlight, when set, counts the requests that are being answered.
	InFlight *atomic.Int64
	// Removing, when set, removes a bucket of this device: it forgets
	// who the bucket was shared with and lent to, in memory and on the
	// disk, and then calls remove, which takes the bucket away. When it
	// cannot forget it answers why, has not called remove, and the
	// bucket stays. So no sharing and no lending of a name outlives the
	// bucket that had it, whatever becomes of the root that carries the
	// removal: a bucket made again under the name is another bucket.
	Removing func(bucket string, remove func()) error
	// What a switch asks of whoever keeps the device's lists (RFC 0007,
	// "The switch"). Carried is what a bucket of this device that has a
	// number is shared with and lent to, as the records that stand in
	// the root for the device that takes it. Adopt is told of a bucket
	// this device is taking from another, with the records that
	// device's root carried, before the bucket is this device's: an
	// error ends the taking. Took is told once the bucket is. Left is
	// told of a bucket of this device that another took, before it
	// leaves: it forgets who the bucket was shared with and lent to,
	// and attaches to that device; an error keeps the bucket here,
	// answered nothing, until it can. Stand is asked after it, once:
	// whether this device stands by for the bucket from then on, and
	// with how many seconds, where waited is the seconds the device
	// that took the bucket stood by with and 0 when it says none.
	Carried func(bucket string) []record
	// Counts and AttachedTo say whose word about a bucket this device goes
	// by (RFC 0007, "Whose word about a bucket counts"). Counts is the
	// devices a bucket of this device is shared with by its own list,
	// with those it was shared with and that are counted still; a nil
	// answer is every device. AttachedTo is the device this one is
	// attached to for a bucket another keeps. A gateway that is given
	// neither has no lists, and goes by every device of the member.
	Counts     func(bucket string) func(identity.Key) bool
	AttachedTo func(bucket string) (identity.Key, bool)
	// Revoked says the member revoked a device: every certificate of
	// it, which is a revocation with serial 0. The root of such a device
	// is no part of a reading of the roots (see). Nil is no device.
	Revoked func(device identity.Key) bool
	Adopt   func(bucket string, from identity.Key, carried []record) error
	Took    func(bucket string, from identity.Key)
	Left    func(bucket string, to identity.Key) error
	Stand   func(bucket string, to identity.Key, waited int) (after int, ok bool)
	// Dropped is asked for a bucket whose taking ended after Adopt and
	// before the bucket was this device's: what came with it is
	// forgotten again, before what was made of the bucket here is
	// removed.
	Dropped func(bucket string) error
	Log     *slog.Logger
	Now     func() time.Time
}

// DefaultHistoryDays is for how many days a bucket keeps its earlier
// states unless another number was set for it.
const DefaultHistoryDays = 7

var (
	errQuota = errors.New("the member's allocation is used up")
	// errStale ends a fold whose buckets were read again meanwhile.
	errStale = errors.New("s3: the buckets were read again while the fold wrote; it is made again")
)

type bucket struct {
	name    string
	root    *node
	created time.Time
	changed bool   // differs from its newest snapshot
	sent    int64  // bytes of objects stored since then
	top     string // the top listing of its newest snapshot, "" before the first
	// What the bucket held before a removal is an entry (beforeSetOf),
	// and entered is when its newest was made. fresh is the keys stored
	// since, whose content no entry holds yet; every says they are not
	// known by name, and any key may be one. before says the next fold
	// makes an entry. guardFull is when the bucket may again make
	// guardBurst at once of the entries it could go without.
	entered   time.Time
	fresh     map[string]struct{}
	every     bool
	before    bool
	guardFull time.Time
	last      time.Time
	// keep says the bucket was set back since its newest snapshot was
	// written: the next fold keeps that snapshot for the history days.
	keep bool
	// keeper, when set, is the device that keeps this bucket: this
	// device is attached to it and holds none of the fields above.
	keeper Keeper
}

// state is the buckets and the uploads in progress as the index and the
// tail make them. It is built aside and put in place whole, so a request
// that reads never sees one half made.
type state struct {
	buckets map[string]*bucket
	gone    map[string]bool // buckets deleted since the last fold
	uploads map[string]*multipart
	upVer   uint64 // counts the changes to the uploads
	upSaved uint64 // upVer of the uploads the index holds
	upTop   string // the top listing of the uploads' snapshot
}

func newState() *state {
	return &state{buckets: map[string]*bucket{}, gone: map[string]bool{}, uploads: map[string]*multipart{}}
}

// Gateway is the buckets of one device.
type Gateway struct {
	cfg   Config
	log   *slog.Logger
	cache *diskCache
	keys  atomic.Pointer[Keys]
	// pins counts, by snapshot id, the pointers being made to a state
	// (see pin). Under mu.
	pins map[string]int

	load sync.Mutex // one reading of the state at a time
	mu   sync.Mutex // everything below
	*state
	// held is the device's root while the buckets are in memory. loaded
	// says the state was read. stale says another part of the agent
	// rewrote a bucket's snapshot: the committer reads the state again
	// before it changes anything.
	held   *head.Held
	loaded bool
	stale  bool
	closed bool
	epoch  uint64 // counts the readings
	// journal is the tail: the changes no snapshot holds yet, and sizes
	// what each takes of it before it is compressed. While a fold writes
	// its root, cut is how many of them the new index holds.
	journal []record
	sizes   []int
	cut     int
	noteLen int       // the length of the note last made
	changed time.Time // when the newest change was made
	failed  time.Time // when a fold last failed
	folded  time.Time // when a fold last completed
	// folding says a fold is at work; done is closed when it ends.
	folding bool
	done    chan struct{}
	entries int // names in memory, about
	clock   uint64
	// lastRefused is when a refused request was last noted in the log.
	lastRefused time.Time
	// long is the listings made for entries too long for a message to
	// another device of the member (keeper.go), by the entry's hash.
	long map[string]*longEntry

	// What this device keeps with a number, claims and stands by for
	// (switch.go), under mu. standGen counts the changes to what stands
	// in the tail, tailGen is the count the note last made was made at
	// and sureGen the count of the last root that reached a majority.
	numbers map[string]*keeping
	claims  map[string]int
	standby map[string]int
	// waited is the seconds this device stood by with for a bucket it
	// took and keeps: the device it took the bucket from stands by with
	// them (opWaited).
	waited   map[string]int
	standGen uint64
	tailGen  uint64
	sureGen  uint64
	// tailSum is what stood in the note last made, and sureSum what
	// stands in the last root that reached a majority: who a bucket is
	// shared with and lent to changes outside the gateway, and the root
	// is written again when it no longer says what is so (tick).
	tailSum string
	sureSum string
	// sureAt is when the last reading of the member's roots began that
	// was sure, and saw is that reading. resumed says what the device's
	// own root said at the start was confirmed again and finished.
	sureAt  time.Time
	saw     *seen
	resumed bool
	// strangersSaid is when the log last said that a device outside a
	// bucket's circle claims it (checked): once an hour.
	strangersSaid time.Time
	// looking is held by a reading for the rule, and taking by a device
	// that takes a bucket: one of each at a time.
	looking sync.Mutex
	taking  sync.Mutex

	queue chan *pending
	sem   chan struct{}
	stats stats
}

type pending struct {
	rec  record
	size int
	// bucket is the bucket the change is of, when it is known.
	bucket string
	done   chan *apiError
	// ctx is the request the change came with, and with is the changes
	// that came with it. A change whose request ended before any of
	// them was begun is not made: whoever asked has been told to ask
	// again, or was a seat that was ended meanwhile.
	ctx  context.Context
	with *together
	// taking says the change is one of a bucket this device is taking
	// from the device that kept it (decide in switch.go): it is made
	// for a bucket this device gave up earlier, and it is answered by
	// what became of the root alone, since nothing is answered to
	// anybody else for the bucket until all of it is here.
	taking bool
}

// together is the changes of one request. Only the committer reads and
// writes it.
type together struct{ begun bool }

// New makes a gateway; nothing is read until the first request, or until
// Run has gone a second.
func New(cfg Config) (*Gateway, error) {
	if cfg.Engine == nil || (cfg.Head == nil) != cfg.Seat || cfg.Access == "" || cfg.Secret == "" {
		return nil, errors.New("s3: an engine, the device's head (and none on a seat) and a key pair are required")
	}
	if cfg.HardTail <= 0 || cfg.HardTail > hardTail {
		cfg.HardTail = hardTail
	}
	if cfg.SoftTail <= 0 || cfg.SoftTail > cfg.HardTail {
		cfg.SoftTail = min(softTail, cfg.HardTail/2)
	}
	if cfg.Quiet <= 0 {
		cfg.Quiet = 2 * time.Minute
	}
	if cfg.MaxAge <= 0 {
		cfg.MaxAge = time.Hour
	}
	if cfg.ChunkSize <= 0 {
		cfg.ChunkSize = 4 << 20
	}
	if cfg.MemEntries <= 0 {
		cfg.MemEntries = 200000
	}
	if cfg.CacheBytes == 0 {
		cfg.CacheBytes = 256 << 20
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	g := &Gateway{cfg: cfg, log: cfg.Log.With("component", "s3"), cache: newDiskCache(cfg.DataDir, cfg.CacheBytes),
		state: newState(), queue: make(chan *pending, 1024), sem: make(chan struct{}, 8)}
	g.SetKeys(Keys{Access: cfg.Access, Secret: cfg.Secret})
	return g, nil
}

// SetKeys names the key pair the gateway takes from now on.
func (g *Gateway) SetKeys(k Keys) { g.keys.Store(&k) }

const snapshotID = "2006-01-02T15:04:05.000Z"

// keptPrefix begins the name, after "s3:", of the set that keeps what a
// bucket was when it was set back. It is a hidden set: a bucket's name
// cannot begin with a dot.
const keptPrefix = ".kept."

func setOf(bucket string) string { return snapshot.BucketSetPrefix + bucket }

func keptSetOf(bucket string) string { return snapshot.BucketSetPrefix + keptPrefix + bucket }

// beforePrefix begins the name, after "s3:", of the set of what a bucket
// held before a key of it was taken away or given other content. An
// entry of it is a snapshot as any state of the bucket is, of the same
// tree as the state the bucket had then. An agent that does not know the
// set leaves it as it is, as it does any set under the buckets' prefix:
// it reads no state of it, and drops none.
const beforePrefix = ".before."

func beforeSetOf(bucket string) string { return snapshot.BucketSetPrefix + beforePrefix + bucket }

// historyDays is for how many days a bucket keeps its earlier states.
func (g *Gateway) historyDays(bucket string) int {
	if g.cfg.History != nil {
		if d := g.cfg.History(bucket); d > 0 {
			return d
		}
	}
	return DefaultHistoryDays
}

// errTailFull stops a root whose note would pass the hard limit. The
// committer keeps the tail under it, so this is never the answer to a
// client: it is what makes "never longer" hold whatever else is wrong.
var errTailFull = errors.New("s3: the changes that wait are at their limit")

// tail is the note of the root as it is to be written now. The head
// calls it with the writer's lock held.
func (g *Gateway) tail() (string, error) {
	// What stands first, and before the lock: who a bucket is shared
	// with and lent to is asked of the lists' keeper.
	stand, gen := g.standing()
	g.mu.Lock()
	defer g.mu.Unlock()
	recs := g.journal[g.cut:]
	if len(stand) > 0 {
		recs = append(stand, recs...)
	}
	note, err := tail.Encode(recs)
	if err != nil {
		return "", err
	}
	if len(note) > g.cfg.HardTail {
		return "", fmt.Errorf("%w: %d bytes of %d", errTailFull, len(note), g.cfg.HardTail)
	}
	g.noteLen, g.tailGen, g.tailSum = len(note), gen, sumOf(stand)
	return note, nil
}

// wrote is told by the head, with the writer's lock still held, how the
// root went whose note was the last one made.
func (g *Gateway) wrote(ok bool) {
	if !ok {
		return
	}
	g.mu.Lock()
	g.sureGen, g.sureSum = g.tailGen, g.tailSum
	g.mu.Unlock()
}

// build makes a state: from the index the head holds, the newest
// snapshot of each bucket, and then the changes given, in their order.
func (g *Gateway) build(ctx context.Context, x *snapshot.Index, recs []record) (*state, error) {
	// The newest snapshot of each bucket's set is the bucket.
	newest := map[string]*snapshot.Snapshot{}
	first := map[string]time.Time{}
	// entry is each bucket's newest entry of what it held before a
	// removal. A bucket whose newest snapshot is of that tree has had
	// nothing stored since, but for what the changes say; of one whose
	// newest snapshot is another, the keys stored since are not known.
	entry := map[string]*snapshot.Snapshot{}
	for i := range x.Snapshots {
		s := &x.Snapshots[i]
		name, ok := strings.CutPrefix(s.Set, snapshot.BucketSetPrefix)
		if !ok || strings.HasPrefix(name, keptPrefix) {
			continue
		}
		if of, ok := strings.CutPrefix(name, beforePrefix); ok {
			entry[of] = s
			continue
		}
		newest[name] = s
		if len(s.Folders) == 0 {
			delete(first, name) // deleted then; made again later, it is another bucket
		} else if first[name].IsZero() {
			first[name] = s.Started
		}
	}
	st := newState()
	for name, s := range newest {
		if len(s.Folders) == 0 {
			continue
		}
		if name != uploadsName && !bucketName.MatchString(name) {
			// A set under the buckets' prefix that this version does not
			// know: it is left as it is, and it is no bucket.
			continue
		}
		top, _, err := g.fetchDir(ctx, s.Top)
		if err != nil {
			return nil, fmt.Errorf("s3: a bucket's top listing: %w", err)
		}
		root := top[name]
		if root == nil || !root.isDir() {
			return nil, errors.New("s3: a bucket's snapshot does not list it")
		}
		if name == uploadsName {
			if st.uploads, err = g.readUploads(ctx, root); err != nil {
				return nil, fmt.Errorf("s3: the uploads in progress: %w", err)
			}
			st.upTop = s.Top
			continue
		}
		b := &bucket{name: name, root: root, created: first[name], top: s.Top, last: s.Finished}
		if en := entry[name]; en != nil {
			b.entered, b.every = en.Started, en.Top != s.Top
		}
		st.buckets[name] = b
	}
	for i := range recs {
		if e := g.apply(ctx, st, &recs[i]); e != nil {
			if e.Status >= 500 {
				return nil, e
			}
			g.log.Warn("a change that waited no longer applies", "op", recs[i].Op, "err", e.Code)
		}
	}
	return st, nil
}

// errClosed says the interface was turned off.
var errClosed = errors.New("s3: the interface is off")

// ready reads the buckets into memory the first time: it takes hold of
// the device's root, and builds them from the index and the changes the
// root's note carries. From then on the note of every root the device
// writes is the gateway's tail.
func (g *Gateway) ready(ctx context.Context) error {
	g.mu.Lock()
	ok, closed := g.loaded, g.closed
	g.mu.Unlock()
	if closed {
		return errClosed
	}
	if ok {
		return nil
	}
	g.load.Lock()
	defer g.load.Unlock()
	g.mu.Lock()
	ok, closed = g.loaded, g.closed
	g.mu.Unlock()
	if closed {
		return errClosed
	}
	if ok {
		return nil
	}
	if g.cfg.Seat {
		// A seat keeps no bucket: there is no root to take hold of and
		// nothing to read. No change is ever made here, so nothing waits
		// and nothing is folded.
		st := newState()
		g.mu.Lock()
		g.state, g.entries, g.loaded = st, st.held(), true
		g.epoch++
		g.mu.Unlock()
		g.log.Info("this device runs on a seat: it keeps no bucket, and answers the ones its seat was lent with")
		return nil
	}
	k, err := g.cfg.Head.Hold(ctx)
	if err != nil {
		return err
	}
	// Until the buckets are built the head carries the note it found. A
	// note this version does not read, or a listing out of reach, lets go
	// of the root with nothing changed.
	note := k.Found()
	all, err := tail.Decode(note)
	// What stands in the tail is whose the buckets are, and no change.
	stand, recs := split(all)
	var st *state
	if err == nil {
		st, err = g.build(ctx, k.Index(), recs)
	}
	if err != nil {
		k.Release()
		return err
	}
	sizes := make([]int, len(recs))
	for i := range recs {
		sizes[i] = recordSize(&recs[i])
	}
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		k.Release()
		return errClosed
	}
	g.state, g.journal, g.sizes, g.noteLen, g.held = st, recs, sizes, len(note), k
	g.entries = st.held()
	g.loaded = true
	g.epoch++
	if len(recs) > 0 {
		g.changed = g.cfg.Now()
	}
	g.place(stand, recs)
	// Counted here: the committer changes the state from the moment it
	// is loaded, as when a bucket that another device took is let go.
	buckets, uploads := len(st.buckets), len(st.uploads)
	g.mu.Unlock()
	k.Keep(g.tail, g.indexChanged)
	k.Wrote(g.wrote)
	g.log.Info("buckets read", "buckets", buckets, "uploads", uploads, "waiting", len(recs), "note_bytes", len(note))
	return nil
}

// Close lets go of the device's root. The committer has ended by then:
// the root carries the changes that wait, and the head carries the note
// unread from here on.
func (g *Gateway) Close() {
	g.load.Lock()
	defer g.load.Unlock()
	g.mu.Lock()
	k := g.held
	g.closed, g.loaded, g.held = true, false, nil
	g.mu.Unlock()
	if k != nil {
		k.Release()
	}
}

// index is the device's index as the head holds it.
// settled is the index once no change to it is under way.
func (g *Gateway) settled() (*snapshot.Index, error) {
	g.mu.Lock()
	k := g.held
	g.mu.Unlock()
	if k == nil {
		return nil, errClosed
	}
	return k.Settled(), nil
}

// pin keeps a snapshot in the index whatever its bucket's history says,
// until unpin: a pointer is being made to its tree, and the change that
// names the tree is not in a root yet. A fold that thinned the snapshot
// out meanwhile would leave the tree named by nothing for a moment, and
// a cleanup of another device could take it.
func (g *Gateway) pin(id string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.pins == nil {
		g.pins = map[string]int{}
	}
	g.pins[id]++
}

func (g *Gateway) unpin(id string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.pins[id]--; g.pins[id] <= 0 {
		delete(g.pins, id)
	}
}

func (g *Gateway) pinned(id string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.pins[id] > 0
}

func (g *Gateway) index() (*snapshot.Index, error) {
	g.mu.Lock()
	k := g.held
	g.mu.Unlock()
	if k == nil {
		return nil, errClosed
	}
	return k.Index(), nil
}

// again reads the state anew, from the index as it is now and the
// gateway's own tail. Only the committer calls it, between two changes;
// requests read the state there was until the new one is whole.
func (g *Gateway) again(ctx context.Context) error {
	g.load.Lock()
	defer g.load.Unlock()
	g.mu.Lock()
	recs := append([]record(nil), g.journal...)
	k := g.held
	g.stale = false
	g.mu.Unlock()
	if k == nil {
		return errClosed
	}
	st, err := g.build(ctx, k.Index(), recs)
	if err != nil {
		g.mu.Lock()
		g.stale = true
		g.mu.Unlock()
		return err
	}
	g.mu.Lock()
	g.state = st
	g.entries = st.held()
	g.epoch++
	g.mu.Unlock()
	g.log.Info("buckets read again", "buckets", len(st.buckets), "waiting", len(recs))
	return nil
}

func (st *state) held() int {
	n := 0
	for _, b := range st.buckets {
		n += held(b.root)
	}
	return n
}

// indexChanged is told when another part of the agent published an
// index. A backup run adds a snapshot of its own set and nothing here
// changes. A conversion rewrites snapshots: when a bucket's newest
// snapshot is another tree than the one in memory, the buckets are read
// again, from that tree and the changes that wait.
func (g *Gateway) indexChanged() {
	x, err := g.index()
	if err != nil {
		return
	}
	newest := map[string]string{}
	for i := range x.Snapshots {
		if s := &x.Snapshots[i]; strings.HasPrefix(s.Set, snapshot.BucketSetPrefix) {
			newest[s.Set] = s.Top
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.loaded || g.stale {
		return
	}
	again := g.upTop != "" && newest[setOf(uploadsName)] != g.upTop
	for name, b := range g.buckets {
		again = again || (b.top != "" && newest[setOf(name)] != b.top)
	}
	if again {
		g.stale = true
		g.log.Info("a bucket's snapshot was rewritten by another part of the agent; the buckets are read again")
	}
}

func (g *Gateway) bucket(name string) *bucket {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.buckets[name]
}

// apply makes a record's change to a state: the one in place, for the
// committer, or one being built.
func (g *Gateway) apply(ctx context.Context, st *state, rec *record) *apiError {
	get := func(name string) *bucket {
		g.mu.Lock()
		defer g.mu.Unlock()
		return st.buckets[name]
	}
	// A wrapped entry is read from its listing before any lock is taken.
	entry, err := g.unwrapped(ctx, rec)
	if err != nil {
		return asAPI(err)
	}
	switch rec.Op {
	case opMake:
		g.mu.Lock()
		defer g.mu.Unlock()
		if st.buckets[rec.Bucket] != nil {
			return &apiError{409, "BucketAlreadyOwnedByYou", "the bucket exists"}
		}
		st.buckets[rec.Bucket] = &bucket{name: rec.Bucket, root: newDir(rec.Bucket), created: time.Unix(0, rec.At), changed: true, last: time.Unix(0, rec.At)}
		delete(st.gone, rec.Bucket)
		return nil
	case opPoint:
		if entry == nil || entry.Kind != snapshot.KindDir || entry.Cap == "" {
			return errInvalid("a pointer without a folder")
		}
		g.mu.Lock()
		defer g.mu.Unlock()
		created, keep := time.Unix(0, rec.At), false
		var full time.Time
		if old := st.buckets[rec.Bucket]; old != nil {
			if rec.Flags&flagReplace == 0 {
				return &apiError{409, "BucketAlreadyOwnedByYou", "the bucket exists"}
			}
			// What the bucket was is its newest snapshot: the committer
			// folds a bucket before it sets it back.
			created, keep, full = old.created, old.keep || old.top != "", old.guardFull
		}
		e := *entry
		e.Name, e.UTF8 = snapshot.MakeName(rec.Bucket)
		// The tree it names has no entry of its own yet: entered is zero.
		st.buckets[rec.Bucket] = &bucket{name: rec.Bucket, root: &node{e: e}, created: created, changed: true, keep: keep, guardFull: full, last: time.Unix(0, rec.At)}
		delete(st.gone, rec.Bucket)
		return nil
	case opRemove:
		b := get(rec.Bucket)
		if b == nil {
			return errNoSuchBucket
		}
		if err := g.ensure(ctx, b.root); err != nil {
			return asAPI(err)
		}
		g.mu.Lock()
		empty, live := len(b.root.kids) == 0, st == g.state
		g.mu.Unlock()
		if !empty {
			return &apiError{409, "BucketNotEmpty", "the bucket has keys in it"}
		}
		remove := func() {
			g.mu.Lock()
			delete(st.buckets, rec.Bucket)
			st.gone[rec.Bucket] = true
			// Its number goes with it: a bucket made again under the
			// name is another bucket.
			if live && g.numbers[rec.Bucket] != nil {
				delete(g.numbers, rec.Bucket)
				delete(g.waited, rec.Bucket)
				g.standGen++
			}
			g.mu.Unlock()
		}
		// Only the committer changes the buckets, so the bucket is as
		// it was found when remove runs. A removal read again from the
		// tail, at a start, forgot what it had to when it was made.
		if live && g.cfg.Removing != nil {
			if err := g.cfg.Removing(rec.Bucket, remove); err != nil {
				g.log.Warn("a bucket was not deleted: who it was shared with or lent to could not be forgotten first", "err", err)
				return &apiError{503, "ServiceUnavailable", "the bucket was not deleted: " + err.Error()}
			}
			return nil
		}
		remove()
		return nil
	case opGiven:
		// The bucket is another device's now (switch.go): it leaves this
		// one whatever it holds, with its uploads in parts, which are not
		// taken. Who it was shared with and lent to was forgotten before
		// the change was made (Config.Left).
		g.mu.Lock()
		defer g.mu.Unlock()
		b := st.buckets[rec.Bucket]
		if b == nil {
			return errNoSuchBucket
		}
		if st == g.state {
			g.entries -= held(b.root)
		}
		delete(st.buckets, rec.Bucket)
		st.gone[rec.Bucket] = true
		for id, u := range st.uploads {
			if u.Bucket == rec.Bucket {
				delete(st.uploads, id)
				st.upVer++
			}
		}
		if g.numbers[rec.Bucket] != nil {
			delete(g.numbers, rec.Bucket)
			delete(g.waited, rec.Bucket)
			g.standGen++
		}
		return nil
	case opUpload, opPart, opAbort:
		g.mu.Lock()
		defer g.mu.Unlock()
		return st.applyUpload(rec, entry)
	case opPut, opDelete:
		b := get(rec.Bucket)
		if b == nil {
			return errNoSuchBucket
		}
		elems, folder, e := splitKey(rec.Key)
		if e != nil {
			return e
		}
		if err := g.preload(ctx, b, elems); err != nil {
			return asAPI(err)
		}
		g.mu.Lock()
		defer g.mu.Unlock()
		b.last = time.Unix(0, rec.At)
		if rec.Op == opDelete {
			b.remove(elems, folder)
			b.changed = true
			return nil
		}
		if entry == nil {
			return errInvalid("a record without an object")
		}
		added, e := b.put(elems, folder, entry)
		if e != nil {
			return e
		}
		g.entries += added
		b.changed = true
		b.stored(rec.Key)
		for _, c := range capsOf(entry) {
			if rc, err := object.ParseReadCap(c); err == nil {
				b.sent += int64(rc.Size)
			}
		}
		if rec.Upload != "" && st.uploads[rec.Upload] != nil {
			// The object an upload in parts made: the upload is over.
			delete(st.uploads, rec.Upload)
			st.upVer++
		}
		return nil
	}
	return errInvalid("an unknown change %q", rec.Op)
}

var errUnknown = &apiError{503, "ServiceUnavailable", "the request ended before the change was confirmed; ask again"}

// commit puts a change on the network and says how it went: nil once a
// majority of the storage servers hold a root that carries it.
func (g *Gateway) commit(ctx context.Context, rec record) *apiError {
	return g.commitAll(ctx, []record{rec})
}

// commitAll is commit for changes that belong together: they go in
// their order, and in as few roots as the committer takes them in.
func (g *Gateway) commitAll(ctx context.Context, recs []record) *apiError {
	return g.commitAs(ctx, recs, false)
}

// commitTaking is commitAll for the changes that make, here, a bucket
// this device is taking from the device that kept it.
func (g *Gateway) commitTaking(ctx context.Context, recs []record) *apiError {
	return g.commitAs(ctx, recs, true)
}

func (g *Gateway) commitAs(ctx context.Context, recs []record, taking bool) *apiError {
	ps := make([]*pending, len(recs))
	with := &together{}
	for i := range recs {
		recs[i].At = g.cfg.Now().UnixNano()
		if err := g.shorten(ctx, &recs[i]); err != nil {
			return asAPI(err)
		}
		ps[i] = &pending{rec: recs[i], size: recordSize(&recs[i]), done: make(chan *apiError, 1), ctx: ctx, with: with, taking: taking}
	}
	for _, p := range ps {
		select {
		case g.queue <- p:
		case <-ctx.Done():
			return errUnknown
		}
	}
	var first *apiError
	for _, p := range ps {
		select {
		case e := <-p.done:
			if e != nil && first == nil {
				first = e
			}
		case <-ctx.Done():
			return errUnknown
		}
	}
	return first
}

// Run is the committer: the one place the buckets change. It ends with
// ctx and does nothing more then: the root carries what waits.
func (g *Gateway) Run(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	var retry time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case p := <-g.queue:
			batch := []*pending{p}
		drain:
			for len(batch) < 512 {
				select {
				case q := <-g.queue:
					batch = append(batch, q)
				default:
					break drain
				}
			}
			g.commitBatch(ctx, batch)
			g.evict()
		case <-t.C:
			// The buckets are read without waiting for a request: what a
			// stop left in the tail is folded, and a tree a conversion
			// rewrote is the one in memory.
			g.mu.Lock()
			loaded, stale := g.loaded, g.stale
			g.mu.Unlock()
			if !loaded || stale {
				if now := time.Now(); now.After(retry) {
					err := g.ready(ctx)
					if err == nil && stale {
						err = g.again(ctx)
					}
					if err != nil && ctx.Err() == nil {
						retry = now.Add(30 * time.Second)
						g.log.Info("the buckets were not read; tried again in a while", "err", err)
					}
				}
				continue
			}
			if g.foldDue() {
				g.startFold(ctx)
			}
			g.evict()
		}
	}
}

// room says whether the tail takes one more change of this size and
// stays under its hard limit.
func (g *Gateway) room(rec *record, size int) bool {
	stand, _ := g.standing()
	g.mu.Lock()
	raw := size
	for i := range stand {
		raw += recordSize(&stand[i])
	}
	for _, n := range g.sizes[g.cut:] {
		raw += n
	}
	recs := append(append(stand, g.journal[g.cut:]...), *rec)
	g.mu.Unlock()
	if noteBound(raw) <= g.cfg.HardTail {
		return true
	}
	note, err := tail.Encode(recs)
	return err == nil && len(note) <= g.cfg.HardTail
}

// commitBatch makes the changes that came together, in their order, and
// writes as few roots for them as the tail's limit lets it.
func (g *Gateway) commitBatch(ctx context.Context, batch []*pending) {
	start := time.Now()
	if err := g.ready(ctx); err != nil {
		for _, p := range batch {
			p.done <- asAPI(err)
		}
		return
	}
	// group is the changes made and not yet in a root.
	var group []*pending
	flush := func() {
		if len(group) == 0 {
			return
		}
		g.mu.Lock()
		k, folding := g.held, g.folding
		g.changed = g.cfg.Now()
		g.mu.Unlock()
		// A change that was made and whose root did not reach a majority
		// stays in the tail: the client hears 503 and asks again, and the
		// next root carries it either way.
		err := errClosed
		noteLen := 0
		if k != nil {
			_, noteLen, err = k.Commit(ctx)
		}
		g.stats.commit(len(group), noteLen, time.Since(start), folding)
		// A bucket that has a number is answered OK only after a reading
		// of the member's roots that began once its root was confirmed
		// showed nobody who claims it or keeps it at a later number
		// (switch.go). A reading that is not sure is no reading.
		var passed map[string]bool
		var unsure error
		if err == nil && g.numbered() {
			passed, unsure = g.checked(ctx, 0)
			if unsure != nil && ctx.Err() == nil {
				g.log.Warn("the roots of the member's devices could not be read surely after a change to a bucket that has a device standing by; the change is not answered OK", "err", unsure)
			}
		}
		for _, p := range group {
			switch k := g.keepingOf(p.bucket); {
			case err != nil:
				p.done <- asAPI(err)
			case k == nil || p.taking:
				p.done <- nil
			case unsure != nil:
				p.done <- errUnsure
			case passed[p.bucket] || (k != nil && k.given):
				p.done <- errTaken
			default:
				p.done <- nil
			}
		}
		group = nil
	}
	for _, p := range batch {
		// A request that ended while its changes waited is told
		// nothing more, and none of them is made. One of whose changes
		// the first was begun has the rest made too: they belong
		// together.
		if p.ctx != nil && p.ctx.Err() != nil && !p.with.begun {
			p.done <- errUnknown
			continue
		}
		if p.with != nil {
			p.with.begun = true
		}
		// A bucket that was given up takes no change more: it is another
		// device's, or will be.
		p.bucket = g.bucketOf(&p.rec)
		if k := g.keepingOf(p.bucket); k != nil && k.given && p.rec.Op != opGiven && !p.taking {
			p.done <- errTaken
			continue
		}
		g.mu.Lock()
		stale := g.stale
		g.mu.Unlock()
		if stale {
			flush()
			if err := g.again(ctx); err != nil {
				p.done <- asAPI(err)
				continue
			}
		}
		// A bucket is folded before it is set back, so that what it was
		// is a snapshot, which the next fold keeps.
		before := false
		if p.rec.Op == opPoint && p.rec.Flags&flagReplace != 0 {
			if b := g.bucket(p.rec.Bucket); b != nil {
				g.mu.Lock()
				before = b.changed
				g.mu.Unlock()
			}
		}
		// And before a key is taken away or given other content, so that
		// what the bucket held until then is a state of its own.
		var guarded *bucket
		spent := false
		if !before {
			guarded, spent = g.guard(ctx, &p.rec)
		}
		if before || guarded != nil || !g.room(&p.rec, p.size) {
			// A tail at its limit: the write waits for the fold that
			// shortens it.
			flush()
			waited := time.Now()
			if err := g.Fold(ctx); err != nil {
				g.log.Warn("a change waited for a fold that did not complete; it is refused", "err", err)
				if guarded != nil {
					g.unguard(guarded, spent)
					p.done <- errNoState
					continue
				}
				p.done <- &apiError{503, "SlowDown", "the changes that wait are at their limit; ask again"}
				continue
			}
			g.stats.wait(time.Since(waited))
			if guarded != nil && !g.entered(guarded) {
				g.unguard(guarded, spent)
				p.done <- errNoState
				continue
			}
			if !g.room(&p.rec, p.size) {
				p.done <- &apiError{503, "SlowDown", "the changes that wait are at their limit; ask again"}
				continue
			}
		}
		g.mu.Lock()
		st := g.state
		g.mu.Unlock()
		if e := g.apply(ctx, st, &p.rec); e != nil {
			p.done <- e
			continue
		}
		g.mu.Lock()
		g.journal, g.sizes = append(g.journal, p.rec), append(g.sizes, p.size)
		g.mu.Unlock()
		group = append(group, p)
	}
	flush()
	g.mu.Lock()
	soft := g.noteLen >= g.cfg.SoftTail
	g.mu.Unlock()
	if soft {
		g.startFold(ctx)
	}
}

// guardBurst is how many entries a bucket may make at once of those it
// could go without, and guardEvery how long it takes to be allowed one
// more: writing over many keys costs a fold every ten seconds, and not
// one for every key.
const (
	guardBurst = 5
	guardEvery = 10 * time.Second
)

// freshMost is how many keys stored since a bucket's last entry are known
// by name. Past it any key may be one of them.
const freshMost = 4096

// stored notes that a key was given content no entry holds.
func (b *bucket) stored(key string) {
	switch {
	case b.every:
	case len(b.fresh) >= freshMost:
		b.every, b.fresh = true, nil
	default:
		if b.fresh == nil {
			b.fresh = map[string]struct{}{}
		}
		b.fresh[key] = struct{}{}
	}
}

// guard says whether a change waits for a fold, which makes an entry of
// what its bucket holds (beforeSetOf): the bucket as it is, with the
// changes that waited in it and without this one. The change takes a key
// away or gives it other content. It names the bucket, and says whether
// one of the bucket's guardBurst was spent on it.
//
// What the key holds is in no entry: it was stored since the last one,
// or the last one is older than beforeFresh and would be gone before
// the day after this removal is over. Then the fold is made, whatever
// it costs: nothing that was stored is taken away before a state holds
// it. Without it the content would be in one state with its removal,
// which is in none.
//
// The last entry holds what the key holds, and other keys were stored
// since. The fold is made while the bucket's guardBurst last, so that
// the entry is the bucket as it was the moment before, and is left out
// past them: what was stored since is in an entry before it is taken
// away, by the rule above, and the newest entry is guardEvery old at
// most.
//
// Nothing was stored since the last entry: it is the bucket as it was
// before the first of these removals, and nothing is folded. So emptying
// a bucket costs one fold, whatever the number of its keys.
//
// A key that is not there is not taken away, a folder made again loses
// nothing, and a bucket another device keeps has its entries there.
func (g *Gateway) guard(ctx context.Context, rec *record) (*bucket, bool) {
	if rec.Op != opPut && rec.Op != opDelete {
		return nil, false
	}
	b := g.bucket(rec.Bucket)
	if b == nil || b.keeper != nil {
		return nil, false
	}
	// An entry of a time further from now than beforeFresh, on either
	// side, holds nothing: one of a later time is of a clock that was
	// set back since.
	holds := func() bool {
		age := g.cfg.Now().Sub(b.entered)
		return !b.entered.IsZero() && age <= beforeFresh && age >= -beforeFresh && !b.every
	}
	g.mu.Lock()
	still := holds() && len(b.fresh) == 0
	g.mu.Unlock()
	if still {
		return nil, false
	}
	elems, folder, e := splitKey(rec.Key)
	if e != nil || (folder && rec.Op == opPut) {
		return nil, false
	}
	// A path that does not load is the change's own trouble: apply says
	// so, and nothing is folded for it.
	if err := g.preload(ctx, b, elems); err != nil {
		return nil, false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !b.has(elems, folder) {
		return nil, false
	}
	spent := false
	if _, fresh := b.fresh[rec.Key]; holds() && !fresh {
		// A time further on than the bucket's folds can put it is of a
		// clock that was set back since: the count begins again.
		now := g.cfg.Now()
		if b.guardFull.Before(now) || b.guardFull.Sub(now) > guardBurst*guardEvery {
			b.guardFull = now
		}
		if b.guardFull.Sub(now) > (guardBurst-1)*guardEvery {
			return nil, false
		}
		b.guardFull, spent = b.guardFull.Add(guardEvery), true
	}
	b.before = true
	return b, spent
}

// errNoState refuses a removal whose entry could not be made: the key is
// not taken away without it.
var errNoState = &apiError{503, "SlowDown", "what the bucket held before this change could not be made a state of its own; ask again"}

// entered says the fold a removal waited for made the entry: the bucket
// is the one the removal was held for, and the fold took its word. The
// buckets may have been read again meanwhile, and then it did not.
func (g *Gateway) entered(b *bucket) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return !g.stale && g.buckets[b.name] == b && !b.before
}

// unguard takes back what guard set for a removal that was refused: the
// fold it was allowed is the bucket's again.
func (g *Gateway) unguard(b *bucket, spent bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	b.before = false
	if spent {
		b.guardFull = b.guardFull.Add(-guardEvery)
	}
}

// store puts a body of a known size on the network, a chunk at a time,
// and returns what names it: the bytes themselves when they fit in an
// entry, capabilities otherwise.
func (g *Gateway) store(ctx context.Context, r io.Reader, size int64, inline bool) (caps []string, small []byte, err error) {
	if inline && size <= snapshot.InlineMax {
		small = make([]byte, size)
		if _, err := io.ReadFull(r, small); err != nil {
			return nil, nil, engine.ErrSize
		}
		return nil, small, nil
	}
	for off := int64(0); off < size; {
		n := min(g.cfg.ChunkSize, size-off)
		rc, err := g.cfg.Engine.Put(ctx, io.LimitReader(r, n), n)
		if err != nil {
			return nil, nil, err
		}
		caps = append(caps, rc.String())
		off += n
	}
	return caps, nil, nil
}

// entryOf is the entry of an object stored as caps or small.
func entryOf(caps []string, small []byte, size int64, m *meta, mtime int64) *snapshot.Entry {
	e := &snapshot.Entry{Kind: snapshot.KindFile, Size: size, Mtime: mtime, Object: m}
	switch {
	case len(caps) == 0:
		e.Inline = small
	case len(caps) == 1:
		e.Cap = caps[0]
	default:
		e.Chunks = caps
	}
	return e
}

// read writes length bytes of an object from offset off.
func (g *Gateway) read(ctx context.Context, w io.Writer, e *snapshot.Entry, off, length int64) error {
	if length == 0 {
		return nil
	}
	caps := e.Chunks
	if e.Cap != "" {
		caps = []string{e.Cap}
	}
	if len(caps) == 0 {
		_, err := w.Write(e.Inline[off : off+length])
		return err
	}
	var at int64
	for _, c := range caps {
		rc, err := object.ParseReadCap(c)
		if err != nil {
			return err
		}
		size := int64(rc.Size)
		from, to := max(off, at), min(off+length, at+size)
		if from < to {
			var rng *engine.Range
			if from != at || to != at+size {
				rng = &engine.Range{Offset: from - at, Length: to - from}
			}
			if err := g.cfg.Engine.Get(ctx, rc, w, rng); err != nil {
				return err
			}
		}
		at += size
		if at >= off+length {
			break
		}
	}
	return nil
}

// Package repair is the node side of repair without the owner, RFC 0001's
// "Health" section: a storage node that volunteers as a worker takes a
// task the scheduling hub signed, fetches the descriptor and k shares from
// the holders, regenerates the missing share numbers without the key,
// checks them against the signed share roots and stores them where the
// task says, then reports. It also answers a hub's surplus hint, giving a
// share up only after confirming with the other holders itself that every
// share number is held elsewhere.
package repair

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/shareproto"
	"github.com/adefilippo83/redundanet/agent/internal/store"
	"github.com/adefilippo83/redundanet/agent/internal/surplus"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// Config wires a worker.
type Config struct {
	Device   identity.Key
	Manifest func() *manifest.Manifest
	Client   *shareproto.Client
	// Store is this node's own store: shares it holds are read from it,
	// and a share the task places on this node is written to it, since a
	// node cannot open a stream to itself.
	Store   *store.Store
	Timeout time.Duration // per server operation; default 30 s
	Now     func() time.Time
	Log     *slog.Logger
}

// queueSize bounds the tasks waiting; a hub never issues more than a few.
const queueSize = 32

// releaseWaiting bounds the surplus hints that wait their turn. A hub
// sends a holder a few in a pass and looks at an object again an hour
// later, so a hint that is not taken is not lost.
const releaseWaiting = 64

type job struct {
	task   *wire.RepairTask
	report func(*wire.TaskReport) error
}

// Worker runs one task at a time.
type Worker struct {
	cfg   Config
	log   *slog.Logger
	queue chan job

	mu sync.Mutex
	st Status

	// releasing is held for the whole of a release: one at a time on a
	// node (see release). waiting counts the hints that wait for it.
	releasing sync.Mutex
	waiting   atomic.Int32
	// at is called, in tests, at three moments of a release: "marked",
	// after the share was marked as going and before the others are
	// asked, "asked", when they have answered, and "decided", before the
	// share is removed.
	at func(moment string)
}

// Status is what the local page shows about repair.
type Status struct {
	Queued   int       `json:"queued"`
	Running  string    `json:"running,omitempty"` // the object under repair
	Done     int       `json:"done"`              // tasks completed since start
	Failed   int       `json:"failed"`            // tasks that failed since start
	Released int       `json:"released"`          // surplus shares given up since start
	Last     string    `json:"last,omitempty"`    // the last outcome, in words
	LastAt   time.Time `json:"last_at,omitempty"`
}

// New wires a worker.
func New(cfg Config) (*Worker, error) {
	if cfg.Manifest == nil || cfg.Client == nil || cfg.Store == nil || cfg.Device.IsZero() {
		return nil, errors.New("repair: device, manifest, client and store are required")
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = 30 * time.Second
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &Worker{cfg: cfg, log: cfg.Log.With("component", "repair"), queue: make(chan job, queueSize)}, nil
}

// Status snapshots the worker.
func (w *Worker) Status() Status {
	w.mu.Lock()
	defer w.mu.Unlock()
	st := w.st
	st.Queued = len(w.queue)
	return st
}

// Handle queues a task; the transport calls it for every task a hub sends.
// A full queue answers the hub at once, so it reassigns.
func (w *Worker) Handle(t *wire.RepairTask, report func(*wire.TaskReport) error) {
	select {
	case w.queue <- job{task: t, report: report}:
	default:
		_ = report(&wire.TaskReport{ID: t.ID, Failed: "the worker's queue is full"})
	}
}

// Run takes tasks from the queue until ctx ends.
func (w *Worker) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case j := <-w.queue:
			w.mu.Lock()
			w.st.Running = objectID(j.task.StorageIndex)
			w.mu.Unlock()
			done, err := w.run(ctx, j.task)
			r := &wire.TaskReport{ID: j.task.ID, Done: done}
			w.mu.Lock()
			w.st.Running = ""
			w.st.LastAt = w.cfg.Now()
			if err != nil {
				r.Failed = err.Error()
				w.st.Failed++
				w.st.Last = fmt.Sprintf("task %d for %s: %v", j.task.ID, objectID(j.task.StorageIndex), err)
				w.log.Warn("repair task failed", "task", j.task.ID, "si", objectID(j.task.StorageIndex), "done", done, "err", err)
			} else {
				w.st.Done++
				w.st.Last = fmt.Sprintf("task %d for %s: stored %d shares", j.task.ID, objectID(j.task.StorageIndex), len(done))
				w.log.Info("repair task done", "task", j.task.ID, "si", objectID(j.task.StorageIndex), "shares", done)
			}
			w.mu.Unlock()
			if err := j.report(r); err != nil {
				w.log.Info("repair report not sent", "task", j.task.ID, "err", err)
			}
		}
	}
}

func objectID(si [16]byte) string { return object.StorageIndex(si).String()[:8] }

// putStream is a share being stored, on a server or on this node.
type putStream interface {
	Write(segment int, b []byte) error
	Finish() error
	Abandon()
}

// localPut stores a share in this node's own store.
type localPut struct {
	p      *store.Put
	resume int
}

func (l *localPut) Write(segment int, b []byte) error {
	if segment < l.resume {
		return nil
	}
	return l.p.WriteBlock(segment, b)
}
func (l *localPut) Finish() error { return l.p.Complete() }
func (l *localPut) Abandon()      { l.p.Abort() }

// run does one task.
func (w *Worker) run(ctx context.Context, t *wire.RepairTask) (done []uint8, err error) {
	m := w.cfg.Manifest()
	if m == nil {
		return nil, errors.New("no manifest")
	}
	if err := t.Verify(m.Network.Name, w.cfg.Now()); err != nil {
		return nil, err
	}
	if m.HubByKey(t.Hub) == nil {
		return nil, errors.New("the task is not signed by a hub of this network")
	}
	if t.Worker != w.cfg.Device {
		return nil, errors.New("the task names another worker")
	}
	si := object.StorageIndex(t.StorageIndex)
	dhash := object.Hash(t.DescriptorHash)

	// The holders: the task's hint first, then every other storage server,
	// until k distinct share numbers under the task's descriptor are in hand.
	var candidates []identity.Key
	seenDev := map[identity.Key]bool{}
	for _, dev := range t.Holders {
		if !seenDev[dev] {
			candidates, seenDev[dev] = append(candidates, dev), true
		}
	}
	for _, s := range m.Storage {
		if !seenDev[s.Device] {
			candidates, seenDev[s.Device] = append(candidates, s.Device), true
		}
	}
	var sd *object.SignedDescriptor
	var sources []object.Source
	var closers []func()
	defer func() {
		for _, c := range closers {
			c()
		}
	}()
	have := map[uint8]bool{}
	var lastErr error
	for _, dev := range candidates {
		if sd != nil && len(have) >= int(sd.Descriptor.K) {
			break
		}
		pres, err := w.has(ctx, dev, t.Owner, si)
		if err != nil {
			lastErr = err
			continue
		}
		if pres == nil || pres.DescriptorHash != dhash || pres.Tombstoned {
			continue
		}
		for _, n := range pres.Complete {
			if have[n] {
				continue
			}
			src, info, closer, err := w.source(ctx, dev, t.Owner, si, n)
			if err != nil {
				lastErr = err
				continue
			}
			if sd == nil {
				if err := w.checkDescriptor(info, m, si, dhash, t.Owner); err != nil {
					closer()
					lastErr = err
					continue
				}
				sd = info
			}
			sources = append(sources, src)
			closers = append(closers, closer)
			have[n] = true
			if len(have) >= int(sd.Descriptor.K) {
				break
			}
		}
	}
	if sd == nil {
		if lastErr != nil {
			return nil, fmt.Errorf("no holder could give the descriptor: %w", lastErr)
		}
		return nil, errors.New("no holder could give the descriptor")
	}
	if len(have) < int(sd.Descriptor.K) {
		return nil, fmt.Errorf("%d of the %d shares needed are reachable", len(have), sd.Descriptor.K)
	}

	// The targets: a put per share the task places; a server that already
	// holds the share is done at once.
	streams := map[uint8]putStream{}
	failed := map[uint8]string{}
	most := m.PerServer(int(sd.Descriptor.K), int(sd.Descriptor.N))
	for _, s := range t.Shares {
		ps, complete, err := w.beginPut(ctx, s.Server, sd, s.Number, t, most)
		switch {
		case err != nil:
			failed[s.Number] = s.Server.Short() + ": " + err.Error()
		case complete:
			done = append(done, s.Number)
		default:
			streams[s.Number] = ps
		}
	}
	var wanted []uint8
	for n := range streams {
		wanted = append(wanted, n)
	}
	sort.Slice(wanted, func(i, j int) bool { return wanted[i] < wanted[j] })
	if len(wanted) > 0 {
		rctx, cancel := context.WithTimeout(ctx, time.Until(t.Expires))
		defer cancel()
		_, err := object.Reconstruct(rctx, &sd.Descriptor, sources, wanted, func(n uint8, segment int, block []byte) error {
			if failed[n] != "" {
				return nil
			}
			if err := streams[n].Write(segment, block); err != nil {
				failed[n] = err.Error()
			}
			return rctx.Err()
		})
		if err != nil {
			for _, ps := range streams {
				ps.Abandon()
			}
			return done, err
		}
		for _, n := range wanted {
			ps := streams[n]
			if failed[n] != "" {
				ps.Abandon()
				continue
			}
			if err := ps.Finish(); err != nil {
				failed[n] = err.Error()
				continue
			}
			done = append(done, n)
		}
	}
	sort.Slice(done, func(i, j int) bool { return done[i] < done[j] })
	if len(failed) > 0 {
		var parts []string
		for _, s := range t.Shares {
			if msg, ok := failed[s.Number]; ok {
				parts = append(parts, fmt.Sprintf("share %d: %s", s.Number, msg))
			}
		}
		return done, errors.New(strings.Join(parts, "; "))
	}
	return done, nil
}

// checkDescriptor holds a holder's descriptor to the task and to the
// network. A task names an object and says nothing of its encoding, so
// the worker asks the manifest before it rebuilds anything: repair is
// for an object under an encoding the network repairs (Repairs), with
// segments no larger than every writer makes them. What a worker holds
// in memory for a segment follows from those three numbers.
func (w *Worker) checkDescriptor(sd *object.SignedDescriptor, m *manifest.Manifest, si object.StorageIndex, dhash object.Hash, owner identity.Key) error {
	if sd == nil {
		return errors.New("a holder served a share without a descriptor")
	}
	if err := sd.Verify(m.Network.Name); err != nil {
		return err
	}
	h, err := sd.Descriptor.Hash()
	if err != nil {
		return err
	}
	if h != dhash || sd.Descriptor.StorageIndex != si || sd.Descriptor.Owner != owner {
		return errors.New("a holder's descriptor is not the task's")
	}
	if k, n := int(sd.Descriptor.K), int(sd.Descriptor.N); !m.Repairs(k, n) {
		return fmt.Errorf("the object is encoded %d-of-%d, which this network does not repair", k, n)
	}
	if sd.Descriptor.SegmentSize > object.DefaultSegmentSize {
		return fmt.Errorf("the object has segments of %d bytes, and this network stores none above %d", sd.Descriptor.SegmentSize, object.DefaultSegmentSize)
	}
	return nil
}

// has asks a server, or this node's own store, what it holds of an
// owner's object.
func (w *Worker) has(ctx context.Context, dev identity.Key, owner identity.Key, si object.StorageIndex) (*shareproto.Presence, error) {
	if dev == w.cfg.Device {
		p, err := w.cfg.Store.Has(owner, si)
		if err != nil || p == nil {
			return nil, err
		}
		return &shareproto.Presence{DescriptorHash: p.DescriptorHash, Owner: p.Owner, Complete: p.Complete, Partial: p.Partial, Tombstoned: p.Tombstoned}, nil
	}
	cctx, cancel := context.WithTimeout(ctx, w.cfg.Timeout)
	defer cancel()
	return w.cfg.Client.Has(cctx, dev, owner, si)
}

// source is one share as a decode source, with its signed descriptor and
// a closer for the local file.
func (w *Worker) source(ctx context.Context, dev identity.Key, owner identity.Key, si object.StorageIndex, n uint8) (object.Source, *object.SignedDescriptor, func(), error) {
	if dev == w.cfg.Device {
		sh, err := w.cfg.Store.OpenShare(owner, si, n)
		if err != nil {
			return object.Source{}, nil, nil, err
		}
		return object.Source{Share: int(n), Hashes: sh.Hashes, Read: func(_ context.Context, segment int) ([]byte, error) { return sh.Block(segment) }},
			sh.Header.Descriptor, func() { sh.Close() }, nil
	}
	cctx, cancel := context.WithTimeout(ctx, w.cfg.Timeout)
	defer cancel()
	sd, hashes, err := w.cfg.Client.GetInfo(cctx, dev, owner, si, n)
	if err != nil {
		return object.Source{}, nil, nil, err
	}
	if sd == nil {
		return object.Source{}, nil, nil, errors.New("a holder served a share without a descriptor")
	}
	geom := sd.Descriptor.Geometry()
	read := func(ctx context.Context, segment int) ([]byte, error) {
		rctx, cancel := context.WithTimeout(ctx, w.cfg.Timeout)
		defer cancel()
		var block []byte
		_, err := w.cfg.Client.GetShare(rctx, dev, owner, si, n, segment, segment+1, geom, func(_ int, b []byte) error { block = b; return nil })
		return block, err
	}
	return object.Source{Share: int(n), Hashes: hashes, Read: read}, sd, func() {}, nil
}

// beginPut opens the put of a share on its target, or on this node. On
// this node the worker is the one that holds the share to what
// placement gives a server (most), as another server does for itself.
func (w *Worker) beginPut(ctx context.Context, dev identity.Key, sd *object.SignedDescriptor, n uint8, t *wire.RepairTask, most int) (putStream, bool, error) {
	if dev == w.cfg.Device {
		p, err := w.cfg.Store.BeginRepair(sd, n, most)
		if errors.Is(err, store.ErrAlreadyComplete) {
			return nil, true, nil
		}
		if err != nil {
			return nil, false, err
		}
		return &localPut{p: p, resume: p.Resume()}, false, nil
	}
	cctx, cancel := context.WithTimeout(ctx, w.cfg.Timeout)
	defer cancel()
	ps, err := w.cfg.Client.BeginRepairPut(cctx, dev, sd, n, t)
	if err != nil {
		return nil, false, err
	}
	if ps.Complete() {
		ps.Abandon()
		return nil, true, nil
	}
	return ps, false, nil
}

// Release answers a hub's surplus hint in the background. The hints are
// answered one at a time, and one that finds too many waiting is not
// taken: the copy is kept, and the hub hints again.
func (w *Worker) Release(h *wire.ReleaseHint) {
	if w.waiting.Add(1) > releaseWaiting {
		w.waiting.Add(-1)
		w.log.Info("surplus share kept", "si", objectID(h.StorageIndex), "n", h.Number, "reason", "too many hints wait their turn")
		return
	}
	go func() {
		defer w.waiting.Add(-1)
		if err := w.release(context.Background(), h); err != nil {
			w.log.Info("surplus share kept", "si", objectID(h.StorageIndex), "n", h.Number, "reason", err)
			return
		}
		w.mu.Lock()
		w.st.Released++
		w.mu.Unlock()
	}()
}

// release removes this node's copy of a share once the object would still
// have every share number complete without it. The other holders are
// asked directly, and their answers carry no proof, so each is believed
// for no more share numbers than placement gives one server (see
// surplus.Releasable): a hub and a storage server that lie together cannot talk
// the honest holders out of their shares. That bound is counted in
// servers of the list, so a server counts only once this node has seen it
// on the list for surplus.Settled: a list with new servers on it, however
// many, talks nobody out of anything for that long. Such a server is not
// asked. Under a retention lock the store asks for the lock's days in
// place of the week (store.ListedFor).
//
// The rule is to write and then to read. Before the node asks anybody it
// marks the share as going (store.Going), and from then on it tells every
// other device what it holds without that share. So of two nodes that
// give up the same share number at the same moment, at least one is
// asked after it marked: the other is told that the number is not there,
// and keeps its copy. Without the mark each would hear that the other
// has it, and both copies would go. The mark is taken away when the
// share was removed and when it was kept.
//
// A node gives up one share at a time. What it keeps of an object is
// read only once the release before this one is over, so two shares of
// one object are never each given up on the count of the other, which
// would leave another holder accounted for more share numbers than
// placement gives one server.
func (w *Worker) release(ctx context.Context, h *wire.ReleaseHint) error {
	w.releasing.Lock()
	defer w.releasing.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 5*w.cfg.Timeout)
	defer cancel()
	m := w.cfg.Manifest()
	if m == nil {
		return errors.New("no manifest")
	}
	si := object.StorageIndex(h.StorageIndex)
	owner, err := w.hinted(h)
	if err != nil {
		return err
	}
	sh, err := w.cfg.Store.OpenShare(owner, si, h.Number)
	if err != nil {
		return err
	}
	sd := sh.Header.Descriptor
	sh.Close()
	dhash, err := sd.Descriptor.Hash()
	if err != nil {
		return err
	}
	if dhash != object.Hash(h.DescriptorHash) {
		return errors.New("the hint names another descriptor")
	}
	// Written before anything is read: see above.
	done := w.cfg.Store.Going(owner, si, h.Number)
	defer done()
	if w.at != nil {
		w.at("marked")
	}
	listed := map[identity.Key]bool{}
	for _, s := range m.Storage {
		listed[s.Device] = true
	}
	others := map[identity.Key][]uint8{}
	unsettled := 0
	for _, dev := range h.Holders {
		if dev == w.cfg.Device || !listed[dev] {
			continue
		}
		settled, err := w.cfg.Store.ListedFor(dev, surplus.Settled)
		if err != nil {
			return err
		}
		if !settled {
			unsettled++
			continue
		}
		pres, err := w.has(ctx, dev, owner, si)
		if err != nil || pres == nil || pres.DescriptorHash != dhash || pres.Tombstoned {
			continue
		}
		others[dev] = pres.Complete
	}
	if w.at != nil {
		w.at("asked")
	}
	var mine []uint8
	if p, err := w.cfg.Store.Has(owner, si); err == nil && p != nil && p.DescriptorHash == dhash {
		mine = p.Complete
	}
	if err := surplus.Releasable(h.Number, int(sd.Descriptor.N), len(m.Storage), mine, others); err != nil {
		if unsettled > 0 {
			days, lock := surplus.SettledDays, ""
			if l, lerr := w.cfg.Store.Lock(); lerr == nil && l.Days > days {
				days, lock = l.Days, ", the days of the retention lock"
			}
			return fmt.Errorf("%w (%d of the other holders not asked: on the list of storage servers for less than %d days%s)", err, unsettled, days, lock)
		}
		return err
	}
	if w.at != nil {
		w.at("decided")
	}
	return w.cfg.Store.Remove(owner, si, h.Number, "surplus: every share number stays complete without it")
}

// hinted is the owner whose object a hint is about. A hub from before
// objects were keyed by owner does not say: it is then the owner here
// whose object under that storage index has the hint's descriptor.
func (w *Worker) hinted(h *wire.ReleaseHint) (identity.Key, error) {
	if !h.Owner.IsZero() {
		return h.Owner, nil
	}
	si := object.StorageIndex(h.StorageIndex)
	owners, err := w.cfg.Store.Owners(si)
	if err != nil {
		return identity.Key{}, err
	}
	for _, o := range owners {
		if p, err := w.cfg.Store.Has(o, si); err == nil && p != nil && p.DescriptorHash == object.Hash(h.DescriptorHash) {
			return o, nil
		}
	}
	return identity.Key{}, store.ErrNotFound
}

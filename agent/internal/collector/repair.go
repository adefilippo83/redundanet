package collector

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/surplus"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// The repair scheduler of RFC 0001's "Health" section. Every tick it
// classifies the placement table, turns each object due for repair into a
// signed task for a storage node that volunteers as a worker, hands it
// over the hub channel, and closes the task when the share census shows
// the object placed, when the worker reports, or when the task expires.
// Only one hub schedules at a time: the first in manifest order whose
// status page is fresh. Tasks live in the placement table's SQLite file,
// so a hub restart neither loses nor doubles them.

const (
	scheduleEvery     = time.Minute
	taskBaseExpiry    = time.Hour
	taskBytesPerSec   = 1 << 20 // the uplink a task's expiry allows for
	tasksPerTick      = 20
	tasksPerWorker    = 2
	retryAfterFailure = 10 * time.Minute
	// An object whose tasks keep failing waits twice as long after each
	// failure of the last failuresCounted, up to retryAtMost, and is
	// planned after every object none of whose tasks failed in that
	// time (plan): what cannot be repaired does not take the workers
	// from what can.
	failuresCounted = 6 * time.Hour
	retryAtMost     = 3 * time.Hour
	hintEvery       = time.Hour
	// hintsPerHolder is how many surplus hints one holder is sent in a
	// tick; the rest wait for the next. The hub keeps a short queue of
	// control frames for each device and closes the channel of one whose
	// queue is full, so a holder with many surplus copies must not be
	// told about all of them at once.
	hintsPerHolder = 16
	defaultFloor   = 10 << 30 // an older node's floor, when its heartbeat does not say
)

// repairState is what the scheduler keeps between ticks.
type repairState struct {
	scheduler string // the hub scheduling repair as this hub sees it; "" before the first election
	apart     int    // objects due under an encoding the network does not repair, as the last plan found them
	hinted    map[objectKey]time.Time
}

// RecordTaskReport closes a running task on its worker's word; the hub
// calls it. A report from a device the task does not name is ignored.
func (c *Collector) RecordTaskReport(peer identity.Peer, r *wire.TaskReport) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var worker []byte
	var blob []byte
	err := c.pl.db.QueryRow(`SELECT worker, task FROM tasks WHERE id = ? AND state = 'running'`, r.ID).Scan(&worker, &blob)
	if err != nil {
		return
	}
	var w identity.Key
	copy(w[:], worker)
	if w != peer.Device {
		return
	}
	var t wire.RepairTask
	if err := identity.UnmarshalLenient(blob, &t); err != nil {
		return
	}
	done := map[uint8]bool{}
	for _, n := range r.Done {
		done[n] = true
	}
	all := true
	for _, s := range t.Shares {
		all = all && done[s.Number]
	}
	state, outcome := "done", fmt.Sprintf("the worker stored %d shares", len(r.Done))
	if !all || r.Failed != "" {
		state, outcome = "failed", r.Failed
		if outcome == "" {
			outcome = fmt.Sprintf("the worker stored %d of %d shares", len(r.Done), len(t.Shares))
		}
	}
	_, _ = c.pl.db.Exec(`UPDATE tasks SET state = ?, outcome = ?, ended = ? WHERE id = ?`, state, outcome, c.cfg.Now().Unix(), r.ID)
	c.log.Info("repair task reported", "task", r.ID, "worker", peer.Device.Short(), "state", state, "outcome", outcome)
}

// Schedule runs one tick: election, bookkeeping, new tasks, surplus hints.
//
// The table is read in the middle of it without the collector's lock
// (placed), so what the tick decides on is the table as it was when the
// reading began, while the tasks are as they are when it decides. One
// thing follows from the two not being of one moment: a task that was
// running when the reading began and is reported done before the tick
// decides has an object that still looks short of shares, since the
// census that shows them, if it is in, came after the reading began. The
// tick does not offer that object again: a task that ended while the
// table was read counts as running until the tick is over, and the next
// tick sees the object as the census has it by then. One tick runs at a
// time.
func (c *Collector) Schedule(ctx context.Context) {
	now := c.cfg.Now()
	m := c.cfg.Manifest()
	scheduler := c.electScheduler(ctx, m, now)
	c.tick.Lock()
	defer c.tick.Unlock()
	settled, ranBefore, ok := c.beforeTheReading(now, m, scheduler)
	if !ok {
		return
	}
	comp, err := c.placed(now, m)
	if err != nil {
		c.log.Warn("placement not computed", "err", err)
		return
	}
	objects, servers := comp.objects, comp.servers
	c.mu.Lock()
	defer c.mu.Unlock()
	running, err := c.runningTasks()
	if err != nil {
		c.log.Warn("tasks not read", "err", err)
		return
	}
	if len(running) > 0 {
		// The objects of the running tasks, found in one pass over the
		// list: a table of every object, made for the few that have a
		// task, cost every tick more than all the rest of it.
		of := make(map[objectKey]*Object, len(running))
		for _, t := range running {
			of[t.key()] = nil
		}
		for i := range objects {
			if _, has := of[objects[i].key()]; has {
				of[objects[i].key()] = &objects[i]
			}
		}
		for _, t := range running {
			if o := of[t.key()]; o == nil || o.Placed || o.Tombstoned {
				_, _ = c.pl.db.Exec(`UPDATE tasks SET state = 'done', outcome = 'the census shows the object placed', ended = ? WHERE id = ? AND state = 'running'`, now.Unix(), t.ID)
			}
		}
	}
	if scheduler != c.hubName(m) {
		return
	}
	in := c.planInput(now, m, objects, servers)
	in.settled = settled
	still := make(map[uint64]bool, len(running))
	for _, t := range running {
		still[t.ID] = true
	}
	for _, t := range ranBefore {
		if !still[t.ID] {
			in.running[t.key()] = true
		}
	}
	out := plan(in)
	if out.apart != c.rep.apart {
		// Said when it changes, and not at every tick.
		c.log.Info("objects are due for repair under an encoding this network does not repair: they are read as before and repaired by nobody", "objects", out.apart, "before", c.rep.apart)
		c.rep.apart = out.apart
	}
	c.issue(now, m, out)
	c.hintSurplus(now, objects, in)
}

// beforeTheReading is the part of a tick that comes before the table is
// read: who schedules, the storage servers' days on the list, and the
// tasks that have run out of time or lost their worker. It answers the
// servers that are settled and the tasks running now, and false when
// there is no manifest and so nothing to schedule.
func (c *Collector) beforeTheReading(now time.Time, m *manifest.Manifest, scheduler string) (settled map[identity.Key]bool, running []runningTask, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rep.scheduler = scheduler
	if m == nil {
		return nil, nil, false
	}
	// Noted on every tick, by a hub that is not scheduling too: the hub
	// that takes over then knows the days as well.
	storage := make([]identity.Key, 0, len(m.Storage))
	for _, s := range m.Storage {
		storage = append(storage, s.Device)
	}
	settled, err := c.pl.settledStorage(now, storage, surplus.SettledFor(m.LockDays(), c.cfg.Day))
	if err != nil {
		c.log.Warn("the list of storage servers not noted", "err", err)
	}
	if _, err := c.pl.db.Exec(`UPDATE tasks SET state = 'expired', outcome = 'the worker did not finish in time', ended = ? WHERE state = 'running' AND expires <= ?`, now.Unix(), now.Unix()); err != nil {
		c.log.Warn("tasks not expired", "err", err)
	}
	c.closeLostTasks(now)
	// The tasks running now: the ones among them that end before the
	// tick decides are the ones it leaves alone.
	running, err = c.runningTasks()
	if err != nil {
		c.log.Warn("tasks not read", "err", err)
		return nil, nil, false
	}
	return settled, running, true
}

// issue hands out the tasks of a plan, as many as a tick may. The caller
// holds c.mu.
func (c *Collector) issue(now time.Time, m *manifest.Manifest, out planOutput) {
	issued := 0
	for _, p := range out.tasks {
		if issued == tasksPerTick {
			break
		}
		t := &wire.RepairTask{Network: m.Network.Name, StorageIndex: p.obj.StorageIndex, Owner: p.obj.Owner, DescriptorHash: p.obj.Hash,
			Worker: p.worker, Shares: p.shares, Issued: now, Expires: now.Add(taskBaseExpiry + time.Duration(p.bytes/taskBytesPerSec)*time.Second)}
		for dev := range p.obj.Holders {
			t.Holders = append(t.Holders, dev)
		}
		sort.Slice(t.Holders, func(i, j int) bool { return t.Holders[i].Less(t.Holders[j]) })
		res, err := c.pl.db.Exec(`INSERT INTO tasks (si, worker, issued, expires, bytes, task, state) VALUES (?, ?, ?, ?, ?, ?, 'running')`,
			t.StorageIndex[:], t.Worker[:], t.Issued.Unix(), t.Expires.Unix(), p.bytes, []byte{})
		if err != nil {
			c.log.Warn("task not recorded", "err", err)
			continue
		}
		id, _ := res.LastInsertId()
		t.ID = uint64(id)
		if err := t.Sign(c.cfg.Signer); err != nil {
			c.log.Warn("task not signed", "err", err)
			_, _ = c.pl.db.Exec(`DELETE FROM tasks WHERE id = ?`, id)
			continue
		}
		blob, _ := identity.Marshal(t)
		if _, err := c.pl.db.Exec(`UPDATE tasks SET task = ? WHERE id = ?`, blob, id); err != nil {
			c.log.Warn("task not recorded", "err", err)
			continue
		}
		if c.send == nil {
			_, _ = c.pl.db.Exec(`UPDATE tasks SET state = 'failed', outcome = 'no channel to the worker', ended = ? WHERE id = ?`, now.Unix(), id)
			continue
		}
		if err := c.send(t.Worker, wire.FrameTask, t); err != nil {
			_, _ = c.pl.db.Exec(`UPDATE tasks SET state = 'failed', outcome = ?, ended = ? WHERE id = ?`, "not sent: "+err.Error(), now.Unix(), id)
			c.log.Info("repair task not sent", "task", id, "worker", t.Worker.Short(), "err", err)
			continue
		}
		issued++
		c.log.Info("repair task issued", "task", id, "si", short(objectID(t.StorageIndex)), "worker", t.Worker.Short(), "shares", len(t.Shares), "expires", t.Expires.UTC().Format(time.RFC3339))
	}
}

func objectID(si [16]byte) string {
	var b strings.Builder
	for _, x := range si[:4] {
		fmt.Fprintf(&b, "%02x", x)
	}
	return b.String()
}

// lostTaskOutcome is recorded for a task closed by closeLostTasks.
const lostTaskOutcome = "the worker's connection dropped before it reported"

// closeLostTasks closes the running tasks whose worker cannot have them
// any more as far as this hub can tell: a task is handed over on the
// worker's channel, so a worker with no channel, or with one that began
// after the task was issued, most likely never got it. Waiting for the
// expiry would leave the object alone for an hour; closed, it is offered
// again after retryAfterFailure. A worker that did get the task and
// finishes it across a reconnect stores a share another worker may store
// too, which the surplus release takes care of; its report then finds no
// running task and is ignored. The caller holds c.mu.
func (c *Collector) closeLostTasks(now time.Time) {
	live := c.cfg.Live
	if live == nil {
		return
	}
	running, err := c.runningTasks()
	if err != nil || len(running) == 0 {
		return
	}
	since := map[string]time.Time{}
	for _, cl := range live().Clients {
		since[cl.Device] = cl.Since
	}
	for _, t := range running {
		began, connected := since[t.Worker.String()]
		// Whole seconds, as the table keeps them: a channel that began in
		// the second the task was issued may well have carried it.
		if connected && began.Unix() <= t.Issued.Unix() {
			continue
		}
		if _, err := c.pl.db.Exec(`UPDATE tasks SET state = 'expired', outcome = ?, ended = ? WHERE id = ? AND state = 'running'`, lostTaskOutcome, now.Unix(), t.ID); err != nil {
			c.log.Warn("lost task not closed", "task", t.ID, "err", err)
			continue
		}
		c.log.Info("repair task closed: "+lostTaskOutcome, "task", t.ID, "worker", t.Worker.Short(), "connected", connected)
	}
}

// electScheduler is the one-scheduler rule: the first hub in manifest
// order whose status page was generated within the down threshold
// schedules; this hub does when every hub before it is gone, or when it
// is first. Without a signing key this hub never schedules.
func (c *Collector) electScheduler(ctx context.Context, m *manifest.Manifest, now time.Time) string {
	if m == nil || c.cfg.Signer == nil {
		return ""
	}
	me := -1
	for i, h := range m.Hubs {
		if h.Key == c.cfg.Device {
			me = i
		}
	}
	if me < 0 {
		return ""
	}
	for _, h := range m.Hubs[:me] {
		if h.Status == "" {
			continue
		}
		url := strings.TrimSuffix(h.Status, "/") + "/status.json"
		fctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		data, err := c.cfg.Fetch(fctx, url)
		cancel()
		if err != nil {
			continue
		}
		var st struct {
			GeneratedAt time.Time `json:"generated_at"`
		}
		if json.Unmarshal(data, &st) != nil || st.GeneratedAt.IsZero() {
			continue
		}
		if age := now.Sub(st.GeneratedAt); age >= -downAfter && age <= downAfter {
			return h.Name
		}
	}
	return m.Hubs[me].Name
}

func (c *Collector) hubName(m *manifest.Manifest) string {
	if h := m.HubByKey(c.cfg.Device); h != nil {
		return h.Name
	}
	return ""
}

// runningTask is a task in flight as the table records it. The owner is
// read from the signed task the row keeps.
type runningTask struct {
	ID           uint64
	StorageIndex [16]byte
	Owner        identity.Key
	Worker       identity.Key
	Issued       time.Time
	Shares       []wire.RepairShare
	Bytes        int64
}

func (c *Collector) runningTasks() ([]runningTask, error) {
	rows, err := c.pl.db.Query(`SELECT id, si, worker, issued, bytes, task FROM tasks WHERE state = 'running'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []runningTask
	for rows.Next() {
		var t runningTask
		var si, worker, blob []byte
		var issued int64
		if err := rows.Scan(&t.ID, &si, &worker, &issued, &t.Bytes, &blob); err != nil {
			return nil, err
		}
		t.Issued = time.Unix(issued, 0)
		copy(t.StorageIndex[:], si)
		copy(t.Worker[:], worker)
		var task wire.RepairTask
		if len(blob) > 0 && identity.UnmarshalLenient(blob, &task) == nil {
			t.Shares, t.Owner = task.Shares, task.Owner
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (t runningTask) key() objectKey {
	return objectKey{Owner: t.Owner, StorageIndex: t.StorageIndex}
}

// taskCounts is the page's view of the tasks table.
func (c *Collector) taskCounts(now time.Time) (running, done, failed int) {
	since := now.Add(-24 * time.Hour).Unix()
	_ = c.pl.db.QueryRow(`SELECT COUNT(*) FROM tasks WHERE state = 'running'`).Scan(&running)
	_ = c.pl.db.QueryRow(`SELECT COUNT(*) FROM tasks WHERE state = 'done' AND ended >= ?`, since).Scan(&done)
	_ = c.pl.db.QueryRow(`SELECT COUNT(*) FROM tasks WHERE state IN ('failed', 'expired') AND ended >= ?`, since).Scan(&failed)
	return
}

// ---- the planner, pure ----

// target is a live storage server with room above its floor.
type target struct {
	dev  identity.Key
	room int64
}

type planInput struct {
	now     time.Time
	objects []Object
	servers int // storage servers not dead, the doubling rule's denominator
	listed  int // storage servers the manifest lists: a holder's own denominator when it weighs a surplus hint
	// repairs says the network repairs an object under k-of-n
	// (manifest.Repairs); nil is every encoding. perServer is the most
	// share numbers of such an object that the server that stores takes
	// from a repair (manifest.PerServer); nil is no bound but the
	// doubling rule's.
	repairs   func(k, n int) bool
	perServer func(k, n int) int
	// settled is the storage servers this hub has seen on the list for
	// surplus.Settled: the ones a holder takes the word of. Nil is none.
	settled   map[identity.Key]bool
	targets   map[identity.Key]*target
	workers   []identity.Key // live, volunteering, in key order
	running   map[objectKey]bool
	perWorker map[identity.Key]int
	notBefore map[objectKey]time.Time // objects whose last task failed recently
	failed    map[objectKey]int       // the tasks of an object that failed in the last failuresCounted
}

type plannedTask struct {
	obj    Object
	shares []wire.RepairShare
	worker identity.Key
	bytes  int64
}

type planOutput struct {
	tasks   []plannedTask
	blocked int   // objects due with no server to place on
	short   int64 // bytes the servers lack above their floors for them
	apart   int   // objects due under an encoding the network does not repair
}

// planInput gathers what the planner needs from the collector's state;
// called with the lock.
func (c *Collector) planInput(now time.Time, m *manifest.Manifest, objects []Object, servers int) planInput {
	in := planInput{now: now, objects: objects, servers: servers, listed: len(m.Storage), repairs: m.Repairs, perServer: m.PerServer, failed: map[objectKey]int{}, targets: map[identity.Key]*target{}, running: map[objectKey]bool{}, perWorker: map[identity.Key]int{}, notBefore: map[objectKey]time.Time{}}
	live := map[identity.Key]bool{}
	if c.cfg.Live != nil {
		for _, cl := range c.cfg.Live().Clients {
			if k, err := identity.ParseKey(cl.Device); err == nil {
				live[k] = true
			}
		}
	}
	for _, s := range m.Storage {
		e, ok := c.entries[s.Device]
		if !ok || !live[s.Device] || e.Census.Storage == nil || e.Census.Storage.State != "ok" {
			continue
		}
		floor := int64(e.Census.Storage.Floor)
		if floor == 0 {
			floor = defaultFloor
		}
		in.targets[s.Device] = &target{dev: s.Device, room: int64(e.Census.Storage.FreeBytes) - floor}
		if e.Census.Worker {
			in.workers = append(in.workers, s.Device)
		}
	}
	sort.Slice(in.workers, func(i, j int) bool { return in.workers[i].Less(in.workers[j]) })
	running, _ := c.runningTasks()
	for _, t := range running {
		in.running[t.key()] = true
		in.perWorker[t.Worker]++
		for _, s := range t.Shares {
			if tg := in.targets[s.Server]; tg != nil {
				tg.room -= t.Bytes / int64(max(len(t.Shares), 1))
			}
		}
	}
	// The tasks that ended badly in the last hours; whose object each
	// was for is in the signed task the row keeps. An object waits
	// after the last of them, twice as long for each one before it.
	rows, err := c.pl.db.Query(`SELECT si, task, ended FROM tasks WHERE state IN ('failed', 'expired') AND ended >= ?`, now.Add(-failuresCounted).Unix())
	if err == nil {
		last := map[objectKey]time.Time{}
		for rows.Next() {
			var si, blob []byte
			var ended int64
			if rows.Scan(&si, &blob, &ended) != nil {
				continue
			}
			var key objectKey
			copy(key.StorageIndex[:], si)
			var task wire.RepairTask
			if len(blob) > 0 && identity.UnmarshalLenient(blob, &task) == nil {
				key.Owner = task.Owner
			}
			in.failed[key]++
			if at := time.Unix(ended, 0); at.After(last[key]) {
				last[key] = at
			}
		}
		rows.Close()
		for key, at := range last {
			in.notBefore[key] = at.Add(retryWait(in.failed[key]))
		}
	}
	return in
}

// retryWait is how long an object waits after the last of so many tasks
// of its own that failed.
func retryWait(failed int) time.Duration {
	wait := retryAfterFailure
	for i := 1; i < failed && wait < retryAtMost; i++ {
		wait *= 2
	}
	return min(wait, retryAtMost)
}

// plan decides, for every object due, which share numbers go where and
// who does the work. Rules: a missing number lands on a live server with
// room that does not hold it, servers holding nothing of the object
// first, at most ceil(n / servers not dead) per server and never more
// than the server that stores takes from a repair (manifest.PerServer),
// which is what that comes to when as many servers are dead as the
// encoding survives; then the spread is raised to the target by copying
// a number from the fullest holder to an empty server, and the surplus
// rule retires the copy later; never a plan that leaves the object on
// fewer than k servers. The worker is a volunteering live node, one not
// among the targets when there is one, with fewer than tasksPerWorker
// tasks running.
//
// An object under an encoding the network does not repair is planned
// nothing. The objects none of whose tasks failed lately are planned
// first, and the others after them, so that a worker is free for what
// can be repaired.
func plan(in planInput) planOutput {
	var out planOutput
	for _, again := range []bool{false, true} {
		out = planSome(in, out, again)
	}
	return out
}

// planSome plans the objects whose tasks failed lately (again) or the
// ones whose tasks did not.
func planSome(in planInput, out planOutput, again bool) planOutput {
	for _, o := range in.objects {
		if o.Need != "repair" || o.Tombstoned || !o.Readable {
			continue
		}
		if (in.failed[o.key()] > 0) != again || in.running[o.key()] {
			continue
		}
		if in.repairs != nil && !in.repairs(o.K, o.N) {
			out.apart++
			continue
		}
		if nb, ok := in.notBefore[o.key()]; ok && in.now.Before(nb) {
			continue
		}
		room := map[identity.Key]int64{}
		count := map[identity.Key]int{}
		holds := map[identity.Key]map[uint8]bool{}
		for dev, t := range in.targets {
			room[dev] = t.room
		}
		for dev, shares := range o.Holders {
			count[dev] = len(shares)
			holds[dev] = map[uint8]bool{}
			for _, n := range shares {
				holds[dev][n] = true
			}
		}
		maxPer := (o.N + max(in.servers, 1) - 1) / max(in.servers, 1)
		if in.perServer != nil {
			maxPer = min(maxPer, in.perServer(o.K, o.N))
		}
		var shares []wire.RepairShare
		blocked, short := false, int64(0)
		// pick chooses the server for a number; lackRoom says a server
		// would have done but for its floor.
		pick := func(n uint8, emptyOnly bool) (best identity.Key, found, lackRoom bool) {
			for dev := range in.targets {
				if holds[dev][n] || count[dev] >= maxPer || (emptyOnly && count[dev] > 0) {
					continue
				}
				if room[dev] < o.Size {
					lackRoom = true
					continue
				}
				if !found || better(dev, count, room, best) {
					best, found = dev, true
				}
			}
			return best, found, lackRoom
		}
		take := func(n uint8, dev identity.Key) {
			shares = append(shares, wire.RepairShare{Number: n, Server: dev})
			room[dev] -= o.Size
			count[dev]++
			if holds[dev] == nil {
				holds[dev] = map[uint8]bool{}
			}
			holds[dev][n] = true
		}
		for _, n := range o.Missing {
			dev, ok, lack := pick(n, true)
			if !ok {
				var lack2 bool
				dev, ok, lack2 = pick(n, false)
				lack = lack || lack2
			}
			if !ok {
				blocked = true
				if lack {
					short += o.Size
				}
				continue
			}
			take(n, dev)
		}
		// Spread: copy from the fullest holder to an empty server, once
		// every number has a home.
		for !blocked && len(holds) < o.Target {
			var from identity.Key
			for dev := range holds {
				if count[dev] > count[from] || (count[dev] == count[from] && from.Less(dev)) {
					from = dev
				}
			}
			var n uint8
			ok := false
			for x := 0; x < o.N; x++ {
				if holds[from][uint8(x)] && !duplicated(uint8(x), holds) {
					n, ok = uint8(x), true
					break
				}
			}
			if !ok {
				break
			}
			dev, found, lack := pick(n, true)
			if !found {
				blocked = true
				if lack {
					short += o.Size
				}
				break
			}
			take(n, dev)
		}
		if len(holds) < o.K {
			blocked = true // never on fewer than k servers
			shares = nil
		}
		if len(shares) == 0 {
			if blocked {
				out.blocked++
				out.short += short
			}
			continue
		}
		worker, ok := chooseWorker(in, shares)
		if !ok {
			continue // every worker is busy; next tick
		}
		in.perWorker[worker]++
		for _, s := range shares {
			if t := in.targets[s.Server]; t != nil {
				t.room -= o.Size
			}
		}
		out.tasks = append(out.tasks, plannedTask{obj: o, shares: shares, worker: worker, bytes: o.Size * int64(len(shares))})
	}
	return out
}

func better(dev identity.Key, count map[identity.Key]int, room map[identity.Key]int64, best identity.Key) bool {
	switch {
	case count[dev] != count[best]:
		return count[dev] < count[best]
	case room[dev] != room[best]:
		return room[dev] > room[best]
	}
	return dev.Less(best)
}

func duplicated(n uint8, holds map[identity.Key]map[uint8]bool) bool {
	k := 0
	for _, h := range holds {
		if h[n] {
			k++
		}
	}
	return k > 1
}

func chooseWorker(in planInput, shares []wire.RepairShare) (identity.Key, bool) {
	isTarget := map[identity.Key]bool{}
	for _, s := range shares {
		isTarget[s.Server] = true
	}
	var best identity.Key
	found := false
	for _, w := range in.workers {
		if in.perWorker[w] >= tasksPerWorker {
			continue
		}
		if !found || (isTarget[best] && !isTarget[w]) || (isTarget[best] == isTarget[w] && in.perWorker[w] < in.perWorker[best]) {
			best, found = w, true
		}
	}
	return best, found
}

// hintSurplus tells one holder per object with surplus which copy to give
// up: the holder with the most shares of the object, as long as the spread
// stays at the target, and only a copy the holder's own rule lets it give
// up (surplus.Releasable, weighed on the table as the holder weighs the
// other holders' answers: those of the servers that have been on the list
// for surplus.Settled, and of no other). The holder confirms with the
// others before it removes anything. An object no holder would give a
// copy up of is not hinted, and looked at again an hour later. Called
// with the lock.
func (c *Collector) hintSurplus(now time.Time, objects []Object, in planInput) {
	if c.send == nil {
		return
	}
	told := map[identity.Key]int{}
	for i := range objects {
		o := &objects[i] // read only: a copy of each object costs every tick more than all the rest
		// A deleted object's copies go with the purge: no holder gives
		// one up before, since the others answer that it is deleted.
		if o.Surplus == 0 || !o.Placed || o.Tombstoned || in.running[o.key()] {
			continue
		}
		if t, ok := c.rep.hinted[o.key()]; ok && now.Sub(t) < hintEvery {
			continue
		}
		holders := map[uint8][]identity.Key{}
		for dev, shares := range o.Holders {
			for _, n := range shares {
				holders[n] = append(holders[n], dev)
			}
		}
		var hint *wire.ReleaseHint
		var to identity.Key
		for n := 0; n < o.N && hint == nil; n++ {
			devs := holders[uint8(n)]
			if len(devs) < 2 {
				continue
			}
			// The holders that could give it up, the one with the most
			// shares of the object first, and among equals the later key.
			var can []identity.Key
			for _, dev := range devs {
				if _, live := in.targets[dev]; !live {
					continue
				}
				if len(o.Holders[dev]) == 1 && o.Spread-1 < o.Target {
					continue
				}
				can = append(can, dev)
			}
			sort.Slice(can, func(i, j int) bool {
				if a, b := len(o.Holders[can[i]]), len(o.Holders[can[j]]); a != b {
					return a > b
				}
				return can[j].Less(can[i])
			})
			for _, dev := range can {
				others := make(map[identity.Key][]uint8, len(o.Holders)-1)
				for other, shares := range o.Holders {
					if other != dev && in.settled[other] {
						others[other] = shares
					}
				}
				if surplus.Releasable(uint8(n), o.N, in.listed, o.Holders[dev], others) != nil {
					continue
				}
				h := &wire.ReleaseHint{StorageIndex: o.StorageIndex, Owner: o.Owner, Number: uint8(n), DescriptorHash: o.Hash}
				for other := range others {
					h.Holders = append(h.Holders, other)
				}
				sort.Slice(h.Holders, func(i, j int) bool { return h.Holders[i].Less(h.Holders[j]) })
				hint, to = h, dev
				break
			}
		}
		if hint == nil {
			c.rep.hinted[o.key()] = now // nothing to hint: looked at again in an hour
			continue
		}
		if told[to] >= hintsPerHolder {
			continue
		}
		told[to]++
		c.rep.hinted[o.key()] = now
		if err := c.send(to, wire.FrameRelease, hint); err == nil {
			c.log.Info("surplus release hinted", "si", objectID(o.StorageIndex), "n", hint.Number, "holder", to.Short())
		}
	}
}

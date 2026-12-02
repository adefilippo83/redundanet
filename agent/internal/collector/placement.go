package collector

import (
	"database/sql"
	"fmt"
	"sort"
	"time"

	_ "modernc.org/sqlite" // the placement table, pure Go

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// The placement table is the grid-wide view of RFC 0001's "Health"
// section: every complete share the storage nodes report in their share
// census, every tombstone, and per object the history the repair rules
// need. It lives in SQLite so a node that is down keeps counting across a
// hub restart, as the RFC asks, and so the page's numbers survive one.

// Thresholds of the "Health" section.
const (
	// quiescence is how long an object that never reached its target is
	// left alone before it becomes a repair task: a slow first backup is
	// still sending its shares.
	quiescence = 24 * time.Hour
)

type placement struct {
	db *sql.DB
}

// objectKey names an object: one owner's under a storage index. Members
// derive the index from a secret of their own, so two owners under one
// index is a member storing under an index it saw another announce; the
// two are apart here as they are on the servers.
type objectKey struct {
	Owner        identity.Key
	StorageIndex [16]byte
}

func openPlacement(path string) (*placement, error) {
	dsn := ":memory:"
	if path != "" {
		dsn = path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	// stale marks the shares a node's full census has not named yet while
	// that census is arriving; see apply.
	for _, q := range []string{
		`CREATE TABLE IF NOT EXISTS shares (device BLOB NOT NULL, si BLOB NOT NULL, n INTEGER NOT NULL, owner BLOB NOT NULL,
			size INTEGER NOT NULL, k INTEGER NOT NULL, nn INTEGER NOT NULL, dhash BLOB NOT NULL, stale INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (device, owner, si, n))`,
		`CREATE TABLE IF NOT EXISTS tombstones (device BLOB NOT NULL, si BLOB NOT NULL, owner BLOB NOT NULL, dhash BLOB NOT NULL,
			purged INTEGER NOT NULL, PRIMARY KEY (device, owner, si))`,
		`CREATE TABLE IF NOT EXISTS devices (device BLOB PRIMARY KEY, generation INTEGER NOT NULL, updated INTEGER NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS objects_owned (owner BLOB NOT NULL, si BLOB NOT NULL, first_seen INTEGER NOT NULL, last_change INTEGER NOT NULL,
			reached INTEGER NOT NULL, PRIMARY KEY (owner, si))`,
		`CREATE TABLE IF NOT EXISTS tasks (id INTEGER PRIMARY KEY AUTOINCREMENT, si BLOB NOT NULL, worker BLOB NOT NULL, issued INTEGER NOT NULL,
			expires INTEGER NOT NULL, bytes INTEGER NOT NULL, task BLOB NOT NULL, state TEXT NOT NULL, outcome TEXT NOT NULL DEFAULT '', ended INTEGER NOT NULL DEFAULT 0)`,
		`CREATE INDEX IF NOT EXISTS tasks_state ON tasks(state)`,
	} {
		if _, err := db.Exec(q); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("collector: placement table: %w", err)
		}
	}
	if err := widenPlacement(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("collector: placement table: the wider key: %w", err)
	}
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS shares_si ON shares(si)`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("collector: placement table: %w", err)
	}
	return &placement{db: db}, nil
}

// widenPlacement brings a table file from before objects were keyed by
// owner to the wider key, in one transaction: shares from (device,
// storage index, share number) to (device, owner, storage index, share
// number), tombstones from (device, storage index) to (device, owner,
// storage index). Every row carries its owner already.
//
// The history per object moves to a table of its own, objects_owned, and
// the table it was in, objects, is left as it is: the version before
// keeps its history there by a statement that needs the storage index to
// be that table's whole key, and that version is what a hub goes back to
// when this one fails its probation. While objects is still in the file
// its rows are merged in at every start, which costs nothing when there
// is nothing new and catches up on what that version wrote in between.
func widenPlacement(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	keyed := func(table string) (bool, error) {
		var pk int
		err := tx.QueryRow(`SELECT pk FROM pragma_table_info(?) WHERE name = 'owner'`, table).Scan(&pk)
		return pk > 0, err
	}
	if ok, err := keyed("shares"); err != nil {
		return err
	} else if !ok {
		// A file older still has no stale column.
		var hasStale int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('shares') WHERE name = 'stale'`).Scan(&hasStale); err != nil {
			return err
		}
		stale := "stale"
		if hasStale == 0 {
			stale = "0"
		}
		for _, q := range []string{
			`CREATE TABLE shares_wide (device BLOB NOT NULL, si BLOB NOT NULL, n INTEGER NOT NULL, owner BLOB NOT NULL,
				size INTEGER NOT NULL, k INTEGER NOT NULL, nn INTEGER NOT NULL, dhash BLOB NOT NULL, stale INTEGER NOT NULL DEFAULT 0,
				PRIMARY KEY (device, owner, si, n))`,
			`INSERT INTO shares_wide (device, si, n, owner, size, k, nn, dhash, stale) SELECT device, si, n, owner, size, k, nn, dhash, ` + stale + ` FROM shares`,
			`DROP TABLE shares`,
			`ALTER TABLE shares_wide RENAME TO shares`,
		} {
			if _, err := tx.Exec(q); err != nil {
				return err
			}
		}
	}
	if ok, err := keyed("tombstones"); err != nil {
		return err
	} else if !ok {
		for _, q := range []string{
			`CREATE TABLE tombstones_wide (device BLOB NOT NULL, si BLOB NOT NULL, owner BLOB NOT NULL, dhash BLOB NOT NULL,
				purged INTEGER NOT NULL, PRIMARY KEY (device, owner, si))`,
			`INSERT INTO tombstones_wide (device, si, owner, dhash, purged) SELECT device, si, owner, dhash, purged FROM tombstones`,
			`DROP TABLE tombstones`,
			`ALTER TABLE tombstones_wide RENAME TO tombstones`,
		} {
			if _, err := tx.Exec(q); err != nil {
				return err
			}
		}
	}
	var old int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'objects'`).Scan(&old); err != nil {
		return err
	}
	if old > 0 {
		// An object's history goes to each owner the rows name under its
		// storage index; in a file from before the wider key that is one.
		if _, err := tx.Exec(`INSERT INTO objects_owned (owner, si, first_seen, last_change, reached)
			SELECT p.owner, o.si, o.first_seen, o.last_change, o.reached FROM objects o
			JOIN (SELECT owner, si FROM shares UNION SELECT owner, si FROM tombstones) p ON p.si = o.si
			WHERE true
			ON CONFLICT (owner, si) DO UPDATE SET first_seen = MIN(first_seen, excluded.first_seen),
				last_change = MAX(last_change, excluded.last_change), reached = MAX(reached, excluded.reached)`); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (p *placement) close() error { return p.db.Close() }

// apply records a chunk of a storage node's share census. A chunk since
// generation zero under a new generation replaces what the table held for
// the device: the node was rebuilt, or its store was.
func (p *placement) apply(device identity.Key, sc *wire.ShareCensus, now time.Time) error {
	tx, err := p.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	var gen sql.NullInt64
	if err := tx.QueryRow(`SELECT generation FROM devices WHERE device = ?`, device[:]).Scan(&gen); err != nil && err != sql.ErrNoRows {
		return err
	}
	if sc.Since == 0 && gen.Valid && gen.Int64 != 0 && uint64(gen.Int64) != sc.Generation {
		// The node's whole list, and it differs from what the table holds:
		// a node sends it on every new channel. The list is compared with
		// the table, not put in its place: what it names again stays as it
		// is, and only a share that appeared or went away is a change to
		// its object. Replacing everything made every object the node
		// holds look changed at each reconnect, which started the
		// quiescence window of the under-placed ones again each time.
		for _, q := range []string{`UPDATE shares SET stale = 1 WHERE device = ?`, `DELETE FROM tombstones WHERE device = ?`} {
			if _, err := tx.Exec(q, device[:]); err != nil {
				return err
			}
		}
		gen.Int64 = 0
	}
	ts := now.Unix()
	touch := func(owner identity.Key, si [16]byte) error {
		_, err := tx.Exec(`INSERT INTO objects_owned (owner, si, first_seen, last_change, reached) VALUES (?, ?, ?, ?, 0)
			ON CONFLICT (owner, si) DO UPDATE SET last_change = excluded.last_change`, owner[:], si[:], ts, ts)
		return err
	}
	// owned runs a query that selects owner and si.
	owned := func(query string, args ...any) ([]objectKey, error) {
		rows, err := tx.Query(query, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []objectKey
		for rows.Next() {
			var owner, si []byte
			if err := rows.Scan(&owner, &si); err != nil {
				return nil, err
			}
			var k objectKey
			copy(k.Owner[:], owner)
			copy(k.StorageIndex[:], si)
			out = append(out, k)
		}
		return out, rows.Err()
	}
	for _, e := range sc.Added {
		res, err := tx.Exec(`UPDATE shares SET stale = 0 WHERE device = ? AND owner = ? AND si = ? AND n = ? AND dhash = ?`, device[:], e.Owner[:], e.StorageIndex[:], e.Number, e.DescriptorHash[:])
		if err != nil {
			return err
		}
		if have, _ := res.RowsAffected(); have > 0 {
			continue // the node named again what the table holds
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO shares (device, si, n, owner, size, k, nn, dhash) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			device[:], e.StorageIndex[:], e.Number, e.Owner[:], e.Size, e.K, e.N, e.DescriptorHash[:]); err != nil {
			return err
		}
		if err := touch(e.Owner, e.StorageIndex); err != nil {
			return err
		}
	}
	for _, k := range sc.Removed {
		// A removal names its owner. One that does not comes from a node
		// before the wider key, which holds one owner per storage index:
		// it is then the share the node reported under that index and
		// number, whoever its owner.
		gone := []objectKey{{Owner: k.Owner, StorageIndex: k.StorageIndex}}
		if k.Owner.IsZero() {
			var err error
			if gone, err = owned(`SELECT owner, si FROM shares WHERE device = ? AND si = ? AND n = ?`, device[:], k.StorageIndex[:], k.Number); err != nil {
				return err
			}
		}
		for _, o := range gone {
			res, err := tx.Exec(`DELETE FROM shares WHERE device = ? AND owner = ? AND si = ? AND n = ?`, device[:], o.Owner[:], o.StorageIndex[:], k.Number)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n > 0 {
				if err := touch(o.Owner, o.StorageIndex); err != nil {
					return err
				}
			}
		}
	}
	// The end of a whole list: what the table held and the list did not
	// name is gone from the node.
	if sc.Since == 0 && !sc.More {
		gone, err := owned(`SELECT DISTINCT owner, si FROM shares WHERE device = ? AND stale = 1`, device[:])
		if err != nil {
			return err
		}
		for _, o := range gone {
			if err := touch(o.Owner, o.StorageIndex); err != nil {
				return err
			}
		}
		if len(gone) > 0 {
			if _, err := tx.Exec(`DELETE FROM shares WHERE device = ? AND stale = 1`, device[:]); err != nil {
				return err
			}
		}
	}
	// Tombstones are listed whole: a full census replaces them even when
	// it lists none, a delta replaces them when it carries any.
	if (sc.Since == 0 && !sc.More) || len(sc.Tombstones) > 0 {
		if _, err := tx.Exec(`DELETE FROM tombstones WHERE device = ?`, device[:]); err != nil {
			return err
		}
		for _, t := range sc.Tombstones {
			if _, err := tx.Exec(`INSERT OR REPLACE INTO tombstones (device, si, owner, dhash, purged) VALUES (?, ?, ?, ?, ?)`,
				device[:], t.StorageIndex[:], t.Owner[:], t.DescriptorHash[:], boolInt(t.Purged)); err != nil {
				return err
			}
		}
	}
	g := gen.Int64
	if !sc.More {
		g = int64(sc.Generation)
	}
	if _, err := tx.Exec(`INSERT INTO devices (device, generation, updated) VALUES (?, ?, ?)
		ON CONFLICT (device) DO UPDATE SET generation = excluded.generation, updated = excluded.updated`, device[:], g, ts); err != nil {
		return err
	}
	return tx.Commit()
}

// forget drops everything a device reported: it was retired from the
// manifest, so its shares count no more.
func (p *placement) forget(device identity.Key) error {
	for _, q := range []string{`DELETE FROM shares WHERE device = ?`, `DELETE FROM tombstones WHERE device = ?`, `DELETE FROM devices WHERE device = ?`} {
		if _, err := p.db.Exec(q, device[:]); err != nil {
			return err
		}
	}
	return nil
}

// devices lists the storage devices the table holds a census of.
func (p *placement) devices() []identity.Key {
	rows, err := p.db.Query(`SELECT device FROM devices`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []identity.Key
	for rows.Next() {
		var b []byte
		if err := rows.Scan(&b); err != nil {
			return out
		}
		var k identity.Key
		copy(k[:], b)
		out = append(out, k)
	}
	return out
}

// Object is one object's health as the placement table sees it: an
// owner's object under a storage index, what the
// scheduler of M5's repair tasks works from. Shares on dead servers are
// left out, as the RFC says; shares on servers that are merely down
// count, because home servers reboot.
type Object struct {
	StorageIndex [16]byte
	Owner        identity.Key
	Hash         [32]byte // the descriptor hash the holders agree on
	K, N         int
	Size         int64                    // bytes of one share as accounted
	Holders      map[identity.Key][]uint8 // complete share numbers per server not dead
	Shares       []uint8                  // distinct complete share numbers
	Missing      []uint8                  // share numbers no server not dead holds
	Spread       int                      // distinct servers holding at least one
	Target       int                      // servers the object should spread over: min(n, servers not dead)
	Placed       bool                     // every share number held and the spread reached
	Readable     bool                     // at least k distinct shares
	Surplus      int                      // complete shares beyond n
	Conflict     bool                     // servers disagree on the descriptor
	Tombstoned   bool                     // most of the servers concerned hold a tombstone for it
	Reached      bool                     // it was fully placed at some point: a loss since is a server's death or a failed check
	LastChange   time.Time                // when a holder last gained or lost one of its shares
	Need         string                   // "" (nothing to do), "quiescing" or "repair"
}

func (o Object) key() objectKey {
	return objectKey{Owner: o.Owner, StorageIndex: o.StorageIndex}
}

// Grid is the public projection of the placement table: counts, never a
// storage index or an owner.
type Grid struct {
	Servers     int            `json:"servers"`      // storage servers not dead
	Objects     int            `json:"objects"`      // with at least one complete share on a server not dead
	Copies      map[string]int `json:"copies"`       // objects per number of distinct shares held
	Placed      int            `json:"placed"`       // fully placed
	UnderPlaced int            `json:"under_placed"` // short of a share number or of spread
	Unreadable  int            `json:"unreadable"`   // fewer than k shares: lost unless a dead server returns
	Surplus     int            `json:"surplus"`      // objects with more complete shares than n
	Conflicts   int            `json:"conflicts"`    // objects whose servers disagree on the descriptor
	Tombstoned  int            `json:"tombstoned"`   // deleted by their owner, in the 30-day window or purged
	Quiescing   int            `json:"quiescing"`    // under-placed but younger than the quiescence window
	Repair      int            `json:"repair"`       // objects a repair task is due for
	// BeyondRepair counts objects due for repair that no task can rebuild:
	// fewer than k shares remain. They stay until a dead server returns or
	// the owner's cleanup tombstones them.
	BeyondRepair int   `json:"beyond_repair"`
	Bytes        int64 `json:"bytes"` // bytes of complete shares on servers not dead
	// The repair scheduler's view, filled by the collector.
	RepairRunning int    `json:"repair_running"`      // tasks handed to workers and not yet closed
	RepairDone    int    `json:"repair_done_24h"`     // tasks closed as done in the last day
	RepairFailed  int    `json:"repair_failed_24h"`   // tasks that failed or expired in the last day
	RepairBlocked int    `json:"repair_blocked"`      // objects due with no server to place on
	RepairShort   int64  `json:"repair_short_bytes"`  // bytes the live servers lack above their floors for them
	Scheduler     string `json:"scheduler,omitempty"` // the hub scheduling repair, as this hub sees it
	// Conversion is the k-of-n change in progress, when the manifest
	// declares one.
	Conversion *Conversion `json:"conversion,omitempty"`
}

// Conversion is the progress of a k-of-n change across the grid: the
// objects under the manifest's encoding against all, and what the old
// encoding still holds, accounted at zero until the deadline.
type Conversion struct {
	From      string `json:"from"`     // "2-of-4"
	To        string `json:"to"`       //
	Deadline  string `json:"deadline"` // YYYY-MM-DD
	Counting  bool   `json:"counting"` // the deadline has passed: old-encoding shares count again
	Objects   int    `json:"objects"`  // objects not deleted, less the old copies
	Converted int    `json:"converted"`
	OldBytes  int64  `json:"old_bytes"` // bytes of shares under the old encoding
	// OldCopies is the objects under the old encoding whose owner's
	// devices all say they converted everything: copies of objects that
	// exist under the new encoding, awaiting deletion. They are not in
	// Objects.
	OldCopies int `json:"old_copies,omitempty"`
}

// encodingOf is "k-of-n".
func encodingOf(k, n int) string { return fmt.Sprintf("%d-of-%d", k, n) }

// compute walks the table once and classifies every object. alive lists
// the storage servers whose shares count, servers is how many there are;
// a dead, retired or never-seen server's rows are skipped. enc is the
// manifest's encoding and conv its transition, nil without one.
func (p *placement) compute(now time.Time, alive map[identity.Key]bool, servers int, enc manifest.Encoding, conv *manifest.Transition) ([]Object, *Grid, error) {
	rows, err := p.db.Query(`SELECT device, si, n, owner, size, k, nn, dhash FROM shares ORDER BY si, owner, n, device`)
	if err != nil {
		return nil, nil, err
	}
	type row struct {
		device identity.Key
		n      uint8
		size   int64
		k, nn  int
		dhash  [32]byte
		owner  identity.Key
	}
	bySI := map[objectKey][]row{}
	var order []objectKey
	for rows.Next() {
		var dev, si, owner, dhash []byte
		var r row
		var n int
		if err := rows.Scan(&dev, &si, &n, &owner, &r.size, &r.k, &r.nn, &dhash); err != nil {
			rows.Close()
			return nil, nil, err
		}
		copy(r.device[:], dev)
		copy(r.owner[:], owner)
		copy(r.dhash[:], dhash)
		r.n = uint8(n)
		if !alive[r.device] {
			continue
		}
		key := objectKey{Owner: r.owner}
		copy(key.StorageIndex[:], si)
		if _, ok := bySI[key]; !ok {
			order = append(order, key)
		}
		bySI[key] = append(bySI[key], r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	// A tombstone is one server's word, like every census row. Which
	// servers report one, for which owner and descriptor, is kept apart
	// until the object is known: see tombstoned.
	type tombRow struct {
		device identity.Key
		owner  identity.Key
		dhash  [32]byte
	}
	tomb := map[objectKey][]tombRow{}
	rows, err = p.db.Query(`SELECT device, si, owner, dhash FROM tombstones`)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var dev, si, owner, dhash []byte
		if err := rows.Scan(&dev, &si, &owner, &dhash); err != nil {
			rows.Close()
			return nil, nil, err
		}
		var t tombRow
		copy(t.device[:], dev)
		copy(t.owner[:], owner)
		copy(t.dhash[:], dhash)
		if !alive[t.device] {
			continue
		}
		key := objectKey{Owner: t.owner}
		copy(key.StorageIndex[:], si)
		tomb[key] = append(tomb[key], t)
	}
	rows.Close()
	history := map[objectKey]struct {
		lastChange int64
		reached    bool
	}{}
	rows, err = p.db.Query(`SELECT owner, si, last_change, reached FROM objects_owned`)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var owner, si []byte
		var h struct {
			lastChange int64
			reached    bool
		}
		if err := rows.Scan(&owner, &si, &h.lastChange, &h.reached); err != nil {
			rows.Close()
			return nil, nil, err
		}
		var key objectKey
		copy(key.Owner[:], owner)
		copy(key.StorageIndex[:], si)
		history[key] = h
	}
	rows.Close()

	g := &Grid{Servers: servers, Copies: map[string]int{}}
	if conv != nil {
		g.Conversion = &Conversion{From: encodingOf(conv.From.K, conv.From.N), To: encodingOf(conv.To.K, conv.To.N), Deadline: conv.Deadline}
		if d, err := conv.DeadlineTime(); err == nil && !now.Before(d) {
			g.Conversion.Counting = true
		}
	}
	var objects []Object
	var reachedNow []objectKey
	for _, key := range order {
		rs := bySI[key]
		si := key.StorageIndex
		// The descriptor the holders agree on: the one most servers
		// report. A server has one vote however many rows it sends, so one
		// server cannot outvote the others by reporting more shares.
		votes := map[[32]byte]map[identity.Key]bool{}
		for _, r := range rs {
			if votes[r.dhash] == nil {
				votes[r.dhash] = map[identity.Key]bool{}
			}
			votes[r.dhash][r.device] = true
		}
		var best [32]byte
		bestN := -1
		for h, devs := range votes {
			if n := len(devs); n > bestN || (n == bestN && string(h[:]) < string(best[:])) {
				best, bestN = h, n
			}
		}
		o := Object{StorageIndex: si, Hash: best, Holders: map[identity.Key][]uint8{}, Conflict: len(votes) > 1}
		distinct := map[uint8]bool{}
		total := 0
		for _, r := range rs {
			if r.dhash != best {
				continue
			}
			o.Owner, o.K, o.N = r.owner, r.k, r.nn
			if r.size > o.Size {
				o.Size = r.size
			}
			o.Holders[r.device] = append(o.Holders[r.device], r.n)
			distinct[r.n] = true
			total++
			g.Bytes += r.size
		}
		for n := range distinct {
			o.Shares = append(o.Shares, n)
		}
		sort.Slice(o.Shares, func(i, j int) bool { return o.Shares[i] < o.Shares[j] })
		for n := 0; n < o.N; n++ {
			if !distinct[uint8(n)] {
				o.Missing = append(o.Missing, uint8(n))
			}
		}
		// Deleted, for the hub, is what most of the servers concerned say:
		// those that hold a share of the object and those that report a
		// tombstone for this owner and this descriptor. One server's
		// tombstone does not take an object out of repair; a real deletion
		// that has reached only a minority shows as under-placed until the
		// owner's next cleanup has sent the token to the rest, and a repair
		// scheduled meanwhile is refused by the servers that have it.
		concerned := map[identity.Key]bool{}
		for dev := range o.Holders {
			concerned[dev] = true
		}
		reporting := map[identity.Key]bool{}
		for _, t := range tomb[key] {
			if t.owner == o.Owner && t.dhash == best {
				concerned[t.device] = true
				reporting[t.device] = true
			}
		}
		o.Tombstoned = 2*len(reporting) > len(concerned)
		o.Spread = len(o.Holders)
		o.Target = min(o.N, servers)
		o.Placed = len(o.Shares) == o.N && o.Spread >= o.Target
		o.Readable = len(o.Shares) >= o.K
		if total > o.N {
			o.Surplus = total - o.N
		}
		h := history[key]
		o.Reached = h.reached
		o.LastChange = time.Unix(h.lastChange, 0)
		if o.Placed && !h.reached {
			o.Reached = true
			reachedNow = append(reachedNow, key)
		}
		switch {
		case o.Tombstoned, o.Placed:
		case o.Reached:
			o.Need = "repair" // it had every share: a server died or a share failed its check
		case now.Sub(o.LastChange) >= quiescence:
			o.Need = "repair"
		default:
			o.Need = "quiescing"
		}
		objects = append(objects, o)
		g.Objects++
		// A deleted object is neither placed nor under-placed: it counts
		// as tombstoned while a server still reports a share of it, and a
		// record kept after the purge is bookkeeping.
		if o.Tombstoned {
			g.Tombstoned++
			continue
		}
		if c := g.Conversion; c != nil {
			c.Objects++
			if o.K == enc.K && o.N == enc.N {
				c.Converted++
			} else {
				c.OldBytes += o.Size * int64(len(o.Shares))
			}
		}
		g.Copies[fmt.Sprint(len(o.Shares))]++
		if o.Placed {
			g.Placed++
		} else {
			g.UnderPlaced++
		}
		if !o.Readable {
			g.Unreadable++
		}
		if o.Surplus > 0 {
			g.Surplus++
		}
		if o.Conflict {
			g.Conflicts++
		}
		switch o.Need {
		case "quiescing":
			g.Quiescing++
		case "repair":
			if o.Readable {
				g.Repair++
			} else {
				g.BeyondRepair++
			}
		}
	}
	if len(reachedNow) > 0 {
		tx, err := p.db.Begin()
		if err != nil {
			return nil, nil, err
		}
		for _, key := range reachedNow {
			if _, err := tx.Exec(`UPDATE objects_owned SET reached = 1 WHERE owner = ? AND si = ?`, key.Owner[:], key.StorageIndex[:]); err != nil {
				_ = tx.Rollback()
				return nil, nil, err
			}
		}
		if err := tx.Commit(); err != nil {
			return nil, nil, err
		}
	}
	return objects, g, nil
}

// usage sums what every storage node accounts to each owner, and the
// distinct objects per owner: the public "usage as servers see it". Every
// server counts here, dead or not, because the bytes are on its disk.
// With an encoding being retired before its deadline, its shares are
// accounted at zero, as the servers do, and reported apart; the objects
// still under it are counted per owner.
func (p *placement) usage(old *manifest.Encoding, counting bool) (bytes, oldBytes map[identity.Key]int64, objects, oldObjects map[identity.Key]int, err error) {
	bytes, oldBytes, objects, oldObjects = map[identity.Key]int64{}, map[identity.Key]int64{}, map[identity.Key]int{}, map[identity.Key]int{}
	rows, err := p.db.Query(`SELECT owner, k, nn, SUM(size), COUNT(DISTINCT si) FROM shares GROUP BY owner, k, nn`)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var owner []byte
		var k, nn int
		var b int64
		var n int
		if err := rows.Scan(&owner, &k, &nn, &b, &n); err != nil {
			return nil, nil, nil, nil, err
		}
		var key identity.Key
		copy(key[:], owner)
		objects[key] += n
		if old != nil && k == old.K && nn == old.N {
			oldBytes[key] += b
			oldObjects[key] += n
			if !counting {
				continue
			}
		}
		bytes[key] += b
	}
	return bytes, oldBytes, objects, oldObjects, rows.Err()
}

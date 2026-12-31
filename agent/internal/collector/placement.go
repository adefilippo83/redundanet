package collector

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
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
	// arriving is how long after the last change to an object that never
	// reached its target the object counts as arriving and as nothing
	// else. A storage server tells a new share within seconds, each on
	// its own beat, so while a backup runs the table holds objects of
	// which one share is told, then two: they are neither short of a
	// share nor unreadable, and the page that counted them so marked a
	// day for every backup. One that stays short for longer than this is
	// counted short, as before.
	arriving = 15 * time.Minute
)

type placement struct {
	db *sql.DB
	// rd is a second connection to the same file, which only reads: a
	// computation reads the table through it without the collector's
	// lock, see reading. Nil for a table kept in memory, which has one
	// connection.
	rd *sql.DB
	// writes counts what this program wrote into the tables a computation
	// reads, and last is the last computation with what it was made for:
	// see computed. Both are the collector's, under its lock.
	writes uint64
	last   *computed
	// passes counts the times the table was read through, for the tests.
	passes int
	// arriving is, per storage node, the tombstones of the census whose
	// frames are coming in: see apply. Under the collector's lock.
	arriving map[identity.Key]*arrivingTombstones
	// listed is since when each storage server of the list has been on
	// it, as this hub saw the list: see settledStorage. Nil until the
	// table was read. Under the collector's lock.
	listed map[identity.Key]time.Time
}

// arrivingTombstones is a node's tombstone list as the frames of one
// census bring it. A node lists all of its tombstones in every census,
// over as many frames as they take, and the table takes the list when
// the last frame is in: until then it keeps the one before, whole.
type arrivingTombstones struct {
	since, generation uint64 // the census the frames belong to
	open              bool   // its last frame is not in yet
	carried           bool   // a frame of it carried tombstones
	said              map[objectKey]tombstoneSaid
	// last is how long the node's previous list was: the next one is
	// about as long, and its map is made that size at once.
	last int
}

// tombstoneSaid is what a node says of one of its tombstones.
type tombstoneSaid struct {
	dhash  [32]byte
	purged bool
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
		`CREATE TABLE IF NOT EXISTS listed (device BLOB PRIMARY KEY, since INTEGER NOT NULL)`,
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
	p := &placement{db: db, arriving: map[identity.Key]*arrivingTombstones{}}
	if path != "" {
		// The file is in WAL mode by now, which is what lets this
		// connection read the table as it was while the other writes.
		rd, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=query_only(1)")
		if err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("collector: placement table: the reading connection: %w", err)
		}
		rd.SetMaxOpenConns(1)
		if err := rd.Ping(); err != nil {
			_ = rd.Close()
			_ = db.Close()
			return nil, fmt.Errorf("collector: placement table: the reading connection: %w", err)
		}
		p.rd = rd
	}
	return p, nil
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

func (p *placement) close() error {
	if p.rd != nil {
		_ = p.rd.Close()
	}
	return p.db.Close()
}

// reading begins a reading of the table as it is at this moment, on the
// connection that only reads: what is written to the table from here on
// is not in it, however long the reading takes. It is called with the
// collector's lock, right after the counts of what was written were
// taken (wanted), so that the reading is of the table those counts are
// of; what reads through it needs no lock. The caller ends it.
func (p *placement) reading() (*sql.Tx, error) {
	tx, err := p.rd.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	// The database fixes what a reading sees at its first statement
	// that reads, not where it begins: one is made here, of the smallest
	// table.
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM listed`).Scan(&n); err != nil {
		_ = tx.Rollback()
		return nil, err
	}
	return tx, nil
}

// apply records a chunk of a storage node's share census. A chunk since
// generation zero under a new generation replaces what the table held for
// the device: the node was rebuilt, or its store was.
//
// The shares a chunk names are recorded as it comes. Its tombstones are
// not: a node lists all of its tombstones in every census, and a list
// longer than a frame comes over several, so they are gathered until the
// census's last frame and the table's list for the node is then made to
// match, writing only what differs. A frame before the last that carries
// nothing but tombstones writes nothing.
func (p *placement) apply(device identity.Key, sc *wire.ShareCensus, now time.Time) error {
	list := p.arriving[device]
	if list == nil {
		list = &arrivingTombstones{}
		p.arriving[device] = list
	}
	if !list.open || list.since != sc.Since || list.generation != sc.Generation {
		// Another census: what came of one cut short is dropped.
		list.since, list.generation, list.open, list.carried = sc.Since, sc.Generation, true, false
		list.said = make(map[objectKey]tombstoneSaid, list.last)
	}
	for _, t := range sc.Tombstones {
		list.said[objectKey{Owner: t.Owner, StorageIndex: t.StorageIndex}] = tombstoneSaid{t.DescriptorHash, t.Purged}
	}
	list.carried = list.carried || len(sc.Tombstones) > 0
	if sc.More && len(sc.Added) == 0 && len(sc.Removed) == 0 {
		return nil
	}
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
		// quiescence window of the under-placed ones again each time. Its
		// tombstones replace the table's at its last frame.
		if _, err := tx.Exec(`UPDATE shares SET stale = 1 WHERE device = ?`, device[:]); err != nil {
			return err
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
	// Tombstones are listed whole, over every frame of the census: a full
	// census replaces them even when it lists none, a delta replaces them
	// when it carries any.
	if !sc.More && (sc.Since == 0 || list.carried) {
		list.last = len(list.said)
		if err := matchTombstones(tx, device, list.said); err != nil {
			return err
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
	if err := tx.Commit(); err != nil {
		return err
	}
	p.writes++
	if !sc.More {
		list.open, list.said = false, nil
	}
	return nil
}

// matchTombstones makes the table's tombstones of a device the list the
// device sent, writing only what differs: a node's list is mostly the
// one it sent the time before, and it sends it after every share it
// gains or loses. It takes out of want what the table has already.
func matchTombstones(tx *sql.Tx, device identity.Key, want map[objectKey]tombstoneSaid) error {
	rows, err := tx.Query(`SELECT owner, si, dhash, purged FROM tombstones WHERE device = ?`, device[:])
	if err != nil {
		return err
	}
	var gone []objectKey
	for rows.Next() {
		var owner, si, dhash sql.RawBytes
		var purged int64
		if err := rows.Scan(&owner, &si, &dhash, &purged); err != nil {
			rows.Close()
			return err
		}
		var key objectKey
		var held tombstoneSaid
		copy(key.Owner[:], owner)
		copy(key.StorageIndex[:], si)
		copy(held.dhash[:], dhash)
		held.purged = purged != 0
		switch w, ok := want[key]; {
		case !ok:
			gone = append(gone, key)
		case w == held:
			delete(want, key) // as the table has it
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(gone) > 0 {
		del, err := tx.Prepare(`DELETE FROM tombstones WHERE device = ? AND owner = ? AND si = ?`)
		if err != nil {
			return err
		}
		defer del.Close()
		for _, k := range gone {
			if _, err := del.Exec(device[:], k.Owner[:], k.StorageIndex[:]); err != nil {
				return err
			}
		}
	}
	if len(want) > 0 {
		ins, err := tx.Prepare(`INSERT OR REPLACE INTO tombstones (device, si, owner, dhash, purged) VALUES (?, ?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		defer ins.Close()
		for k, t := range want {
			if _, err := ins.Exec(device[:], k.StorageIndex[:], k.Owner[:], t.dhash[:], boolInt(t.purged)); err != nil {
				return err
			}
		}
	}
	return nil
}

// forget drops everything a device reported: it was retired from the
// manifest, so its shares count no more.
func (p *placement) forget(device identity.Key) error {
	delete(p.arriving, device)
	p.writes++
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
	// Arriving says that its shares are still coming in: it never had
	// them all, and one was told less than arriving ago. Such an object
	// is quiescing, and is in none of the grid's counts of placement.
	Arriving bool
}

func (o Object) key() objectKey {
	return objectKey{Owner: o.Owner, StorageIndex: o.StorageIndex}
}

// encoded is a k and an n as a census row says them.
type encoded struct{ k, n int }

// Grid is the public projection of the placement table: counts, never a
// storage index or an owner.
//
// An object is one of deleted, arriving, placed and under-placed. One
// whose shares are still coming in (see arriving) is in Arriving and in
// none of Copies, Placed, UnderPlaced, Unreadable, Surplus, Quiescing and
// Spare: it is not short of what no server has told yet.
type Grid struct {
	Servers     int            `json:"servers"`      // storage servers not dead
	Objects     int            `json:"objects"`      // with at least one complete share on a server not dead
	Copies      map[string]int `json:"copies"`       // objects per number of distinct shares held
	Placed      int            `json:"placed"`       // fully placed
	UnderPlaced int            `json:"under_placed"` // short of a share number or of spread
	Unreadable  int            `json:"unreadable"`   // fewer than k shares: lost unless a dead server returns
	Arriving    int            `json:"arriving"`     // shares still coming in: see below
	Surplus     int            `json:"surplus"`      // objects with more complete shares than n
	Conflicts   int            `json:"conflicts"`    // objects whose servers disagree on the descriptor
	Tombstoned  int            `json:"tombstoned"`   // deleted by their owner, in the 30-day window or purged
	Quiescing   int            `json:"quiescing"`    // under-placed, no longer arriving, and younger than the quiescence window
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
	// Spare is the objects not deleted by how many storage devices each
	// can lose, whichever they are, and still be read: "2" counts the
	// ones that are read whichever two devices go. An object that cannot
	// be read now is in Unreadable and in none of these. Without is what
	// the loss of every storage device of one member would leave, for
	// each member that has one. Both are filled by the collector
	// (spare.go).
	Spare   map[string]int `json:"spare,omitempty"`
	Without []Without      `json:"without,omitempty"`
	// TombstonedBytes is the bytes of shares the servers still hold of
	// deleted objects: what their purge gives back.
	TombstonedBytes int64 `json:"tombstoned_bytes,omitempty"`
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

// A computation reads every share the table holds, which on a grid of a
// hundred and fifty thousand objects is seconds of a small server's time.
// The page asks for one, and the repair scheduler for one every minute,
// and most of the time nothing has changed between two of them. So the
// last one is kept with what it was made for, and stands while all of
// that holds:
//
//   - nothing was written to the table. Three counts say so: the writes
//     this program made; the rows the database says its connection
//     changed, which also sees a write made past this program's own
//     functions; and the database's own version of the file, which moves
//     when anything else wrote to it, a person mending it by hand
//     included;
//   - the same servers count, and as many;
//   - the manifest's encoding and its transition are the same, and the
//     transition's deadline has not passed since;
//   - no object has grown out of its quiescence window or stopped
//     arriving, which are the two things the clock alone changes.
//
// What is handed out of a kept computation is the same list of objects,
// which nobody changes, and a copy of the summary, which the collector
// adds to.
type computed struct {
	written
	alive   string // the servers that count, their keys in order
	servers int
	enc     manifest.Encoding
	conv    manifest.Transition
	hasConv bool
	// counting says the transition's deadline had passed.
	counting bool
	at       time.Time // when it was made
	until    time.Time // the moment the first quiescing object is due or stops arriving; zero when none is

	objects []Object
	grid    Grid
	// usage is what every server accounts to each owner under each
	// encoding, dead or not: bytes, and the objects it holds a share of.
	usage map[usageKey]usageSum
	// safety is counted from objects when a status first asks, under the
	// collector's lock: see Collector.safety.
	safety *safetyCounts
}

type usageKey struct {
	owner identity.Key
	k, nn int
}

type usageSum struct {
	bytes   int64
	objects int
}

// written is the three counts of what was written to the table.
type written struct {
	writes  uint64 // by this program's own functions
	changes int64  // rows this connection changed
	version int64  // the file's version, which another writer moves
}

func (p *placement) stamp() (written, error) {
	w := written{writes: p.writes}
	if err := p.db.QueryRow(`SELECT total_changes()`).Scan(&w.changes); err != nil {
		return w, err
	}
	err := p.db.QueryRow(`PRAGMA data_version`).Scan(&w.version)
	return w, err
}

// counts says the servers that count as one text: their keys in order.
func counts(alive map[identity.Key]bool) string {
	keys := make([]string, 0, len(alive))
	for k, is := range alive {
		if is {
			keys = append(keys, string(k[:]))
		}
	}
	sort.Strings(keys)
	return strings.Join(keys, "")
}

// copyOf is a summary the caller may add to without changing the kept
// one.
func (g *Grid) copyOf() *Grid {
	out := *g
	out.Copies = make(map[string]int, len(g.Copies))
	for k, v := range g.Copies {
		out.Copies[k] = v
	}
	if g.Conversion != nil {
		c := *g.Conversion
		out.Conversion = &c
	}
	return &out
}

// compute classifies every object of the table. alive lists the storage
// servers whose shares count, servers is how many there are; a dead,
// retired or never-seen server's rows are skipped. enc is the manifest's
// encoding and conv its transition, nil without one.
//
// It reads the table once, and not at all when the last computation still
// stands: see computed. The objects it answers are not the caller's to
// change.
func (p *placement) compute(now time.Time, alive map[identity.Key]bool, servers int, enc manifest.Encoding, conv *manifest.Transition) ([]Object, *Grid, error) {
	want, err := p.wanted(now, alive, servers, enc, conv)
	if err != nil {
		return nil, nil, err
	}
	if c := p.kept(want, now); c != nil {
		return c.objects, c.grid.copyOf(), nil
	}
	p.last = nil
	p.passes++
	reached, err := p.read(p.db, want, now, alive, servers, enc, conv)
	if err != nil {
		return nil, nil, err
	}
	if err := p.keep(want, reached); err != nil {
		return nil, nil, err
	}
	return want.objects, want.grid.copyOf(), nil
}

// wanted is what a computation would be made for now: the servers that
// count, the encoding, and the three counts of what was written to the
// table. Called with the collector's lock.
func (p *placement) wanted(now time.Time, alive map[identity.Key]bool, servers int, enc manifest.Encoding, conv *manifest.Transition) (*computed, error) {
	want := &computed{alive: counts(alive), servers: servers, enc: enc}
	if conv != nil {
		want.conv, want.hasConv = *conv, true
		if d, err := conv.DeadlineTime(); err == nil && !now.Before(d) {
			want.counting = true
		}
	}
	var err error
	if want.written, err = p.stamp(); err != nil {
		return nil, err
	}
	return want, nil
}

// kept is the last computation when it stands for what is wanted now,
// nil otherwise: see computed. Called with the collector's lock.
func (p *placement) kept(want *computed, now time.Time) *computed {
	if c := p.last; c != nil && c.written == want.written && c.alive == want.alive && c.servers == want.servers &&
		c.enc == want.enc && c.hasConv == want.hasConv && c.conv == want.conv && c.counting == want.counting &&
		!now.Before(c.at) && (c.until.IsZero() || now.Before(c.until)) {
		return c
	}
	return nil
}

// querier is what a computation reads the tables through: the table's own
// connection, or a reading of its own that began when want was made.
type querier interface {
	Query(query string, args ...any) (*sql.Rows, error)
}

// read reads the tables through q and classifies every object into want.
// It writes nothing and touches nothing of the placement but the tables,
// so it needs the collector's lock only where q is the table's own
// connection. It answers the objects that reached their placement and are
// not noted as having: keep notes them.
func (p *placement) read(q querier, want *computed, now time.Time, alive map[identity.Key]bool, servers int, enc manifest.Encoding, conv *manifest.Transition) ([]objectKey, error) {

	// Every share, in the order the table has them, which costs the
	// database no sorting: the objects are put in order here. A row of a
	// server that does not count is kept for the usage and marked.
	rows, err := q.Query(`SELECT device, si, n, owner, size, k, nn, dhash FROM shares`)
	if err != nil {
		return nil, err
	}
	type row struct {
		device identity.Key
		n      uint8
		size   int64
		k, nn  int
		dhash  [32]byte
		owner  identity.Key
		counts bool
	}
	bySI := map[objectKey][]row{}
	usage := map[usageKey]usageSum{}
	for rows.Next() {
		var dev, si, owner, dhash sql.RawBytes
		var r row
		var n int
		if err := rows.Scan(&dev, &si, &n, &owner, &r.size, &r.k, &r.nn, &dhash); err != nil {
			rows.Close()
			return nil, err
		}
		copy(r.device[:], dev)
		copy(r.owner[:], owner)
		copy(r.dhash[:], dhash)
		r.n = uint8(n)
		r.counts = alive[r.device]
		key := objectKey{Owner: r.owner}
		copy(key.StorageIndex[:], si)
		bySI[key] = append(bySI[key], r)
		u := usage[usageKey{r.owner, r.k, r.nn}]
		u.bytes += r.size
		usage[usageKey{r.owner, r.k, r.nn}] = u
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// The objects by storage index and owner, and each one's shares by
	// number and server: the order the database gave them in when it was
	// asked to sort.
	order := make([]objectKey, 0, len(bySI))
	for key, rs := range bySI {
		sort.Slice(rs, func(i, j int) bool {
			if rs[i].n != rs[j].n {
				return rs[i].n < rs[j].n
			}
			return bytes.Compare(rs[i].device[:], rs[j].device[:]) < 0
		})
		// An owner's objects under an encoding: one for each storage
		// index a server, dead or not, holds a share of under it.
		for i, r := range rs {
			first := true
			for _, before := range rs[:i] {
				if before.k == r.k && before.nn == r.nn {
					first = false
					break
				}
			}
			if first {
				u := usage[usageKey{key.Owner, r.k, r.nn}]
				u.objects++
				usage[usageKey{key.Owner, r.k, r.nn}] = u
			}
		}
		for _, r := range rs {
			if r.counts {
				order = append(order, key)
				break
			}
		}
	}
	sort.Slice(order, func(i, j int) bool {
		if c := bytes.Compare(order[i].StorageIndex[:], order[j].StorageIndex[:]); c != 0 {
			return c < 0
		}
		return bytes.Compare(order[i].Owner[:], order[j].Owner[:]) < 0
	})
	// A tombstone is one server's word, like every census row. Which
	// servers report one, for which owner and descriptor, is kept apart
	// until the object is known: see tombstoned.
	type tombRow struct {
		device identity.Key
		owner  identity.Key
		dhash  [32]byte
	}
	tomb := map[objectKey][]tombRow{}
	rows, err = q.Query(`SELECT device, si, owner, dhash FROM tombstones`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var dev, si, owner, dhash sql.RawBytes
		if err := rows.Scan(&dev, &si, &owner, &dhash); err != nil {
			rows.Close()
			return nil, err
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
		if _, held := bySI[key]; !held {
			// Every share of it is gone: a server keeps the record of a
			// purge for months, and it changes nothing here.
			continue
		}
		tomb[key] = append(tomb[key], t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	history := map[objectKey]struct {
		lastChange int64
		reached    bool
	}{}
	rows, err = q.Query(`SELECT owner, si, last_change, reached FROM objects_owned`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var owner, si sql.RawBytes
		var h struct {
			lastChange int64
			reached    bool
		}
		if err := rows.Scan(&owner, &si, &h.lastChange, &h.reached); err != nil {
			rows.Close()
			return nil, err
		}
		var key objectKey
		copy(key.Owner[:], owner)
		copy(key.StorageIndex[:], si)
		history[key] = h
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	g := &Grid{Servers: servers, Copies: map[string]int{}}
	if conv != nil {
		g.Conversion = &Conversion{From: encodingOf(conv.From.K, conv.From.N), To: encodingOf(conv.To.K, conv.To.N), Deadline: conv.Deadline, Counting: want.counting}
	}
	var objects []Object
	if len(order) > 0 {
		objects = make([]Object, 0, len(order))
	}
	var reachedNow []objectKey
	var until time.Time
	// first puts one encoding before another where as many servers say
	// each: the network's own, then the one a transition retires, then
	// any that is an encoding at all, the one with more shares and then
	// the one that reads from fewer, so that what is still to repair is
	// not left out.
	rank := func(p encoded) int {
		switch {
		case p.k == enc.K && p.n == enc.N:
			return 0
		case conv != nil && p.k == conv.From.K && p.n == conv.From.N:
			return 1
		case p.k >= 1 && p.n > p.k && p.n <= 255: // share numbers fit a byte
			return 2
		}
		return 3
	}
	first := func(p, q encoded) bool {
		if a, b := rank(p), rank(q); a != b {
			return a < b
		}
		if p.n != q.n {
			return p.n > q.n
		}
		return p.k < q.k
	}
	// agree is the k and the n of an object whose rows under its
	// descriptor do not all say the same, and whether most of the
	// servers that hold it say that pair. A server has one vote, as it
	// has for the descriptor, and one whose own rows say two pairs has
	// none.
	agree := func(rs []row, best [32]byte) (encoded, bool) {
		said := map[identity.Key]encoded{}
		mixed := map[identity.Key]bool{}
		count := map[encoded]int{}
		for _, r := range rs {
			if !r.counts || r.dhash != best {
				continue
			}
			p := encoded{r.k, r.nn}
			count[p] += 0
			if q, ok := said[r.device]; ok && q != p {
				mixed[r.device] = true
				continue
			}
			said[r.device] = p
		}
		for dev, p := range said {
			if !mixed[dev] {
				count[p]++
			}
		}
		var kn encoded
		top := -1
		for p, c := range count {
			if c > top || (c == top && first(p, kn)) {
				kn, top = p, c
			}
		}
		return kn, 2*top > len(said)
	}
	for _, key := range order {
		rs := bySI[key]
		si := key.StorageIndex
		// The descriptor the holders agree on: the one most servers
		// report. A server has one vote however many rows it sends, so one
		// server cannot outvote the others by reporting more shares.
		votes := map[[32]byte]map[identity.Key]bool{}
		for _, r := range rs {
			if !r.counts {
				continue
			}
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
		o := Object{StorageIndex: si, Owner: key.Owner, Hash: best, Holders: map[identity.Key][]uint8{}, Conflict: len(votes) > 1}
		// A descriptor's hash covers its k and its n, so the rows of one
		// descriptor that are true say one pair. Which pair it is, the
		// hub takes from the servers as it takes the descriptor, and
		// never from one row: a row that says another, or a share number
		// the pair has no room for, is one server's word against the
		// rest. It is left out and the object is counted with the
		// conflicts. Where the servers that hold the object do not say
		// one pair by a majority, the object is not counted as placed,
		// whatever its rows add up to: it stays under-placed, where a
		// person sees it, and is repaired by the pair as well as that
		// can be.
		var kn encoded
		same, any := true, false
		for _, r := range rs {
			if !r.counts || r.dhash != best {
				continue
			}
			if p := (encoded{r.k, r.nn}); !any {
				kn, any = p, true
			} else if p != kn {
				same = false
				break
			}
		}
		sure := true
		if !same {
			kn, sure = agree(rs, best)
		}
		o.K, o.N = kn.k, kn.n
		distinct := map[uint8]bool{}
		total := 0
		// The size of one share is what the servers that hold the object
		// say, and where they say different sizes it is the middle one
		// of each server's largest, the lower of two: one server does
		// not make an object too large to place.
		least, most := int64(-1), int64(0)
		for _, r := range rs {
			if !r.counts || r.dhash != best {
				continue
			}
			if r.k != o.K || r.nn != o.N || int(r.n) >= o.N {
				o.Conflict = true
				continue
			}
			if least < 0 || r.size < least {
				least = r.size
			}
			most = max(most, r.size)
			o.Holders[r.device] = append(o.Holders[r.device], r.n)
			distinct[r.n] = true
			total++
			g.Bytes += r.size
		}
		if o.Size = most; least >= 0 && least != most {
			largest := map[identity.Key]int64{}
			for _, r := range rs {
				if r.counts && r.dhash == best && r.k == o.K && r.nn == o.N && int(r.n) < o.N {
					largest[r.device] = max(largest[r.device], r.size)
				}
			}
			sizes := make([]int64, 0, len(largest))
			for _, s := range largest {
				sizes = append(sizes, s)
			}
			sort.Slice(sizes, func(i, j int) bool { return sizes[i] < sizes[j] })
			o.Size = sizes[(len(sizes)-1)/2]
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
		o.Placed = sure && len(o.Shares) == o.N && o.Spread >= o.Target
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
			// The clock alone makes it due, and before that makes it
			// arrive no longer: what is kept of this computation stands
			// until the first of them does either.
			due := o.LastChange.Add(quiescence)
			if o.Arriving = now.Sub(o.LastChange) < arriving; o.Arriving {
				due = o.LastChange.Add(arriving)
			}
			if until.IsZero() || due.Before(until) {
				until = due
			}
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
		if o.Conflict {
			g.Conflicts++
		}
		// An object whose shares are still coming in is counted as that
		// and as nothing else: it is not short of what was never told.
		if o.Arriving {
			g.Arriving++
			continue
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
	want.at, want.until, want.objects, want.grid, want.usage = now, until, objects, *g, usage
	return reachedNow, nil
}

// keep notes the objects a computation found placed for the first time,
// and keeps the computation as the last one. Called with the collector's
// lock.
//
// A computation made through a reading of its own was read while the
// table went on being written: it is kept under the counts it was read
// at, so it stands only if nothing was written since, and the next
// asking reads the table again otherwise.
func (p *placement) keep(c *computed, reachedNow []objectKey) error {
	current, err := p.stamp()
	if err != nil {
		return err
	}
	if len(reachedNow) > 0 {
		tx, err := p.db.Begin()
		if err != nil {
			return err
		}
		for _, key := range reachedNow {
			if _, err := tx.Exec(`UPDATE objects_owned SET reached = 1 WHERE owner = ? AND si = ?`, key.Owner[:], key.StorageIndex[:]); err != nil {
				_ = tx.Rollback()
				return err
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		// What was just written is in the objects already: the count is
		// taken after it, so that this computation stands. Not so when
		// something else was written while it was read: the count it
		// was read at is the one it is kept under.
		if current == c.written {
			if c.written, err = p.stamp(); err != nil {
				return err
			}
		}
	}
	p.last = c
	return nil
}

// usage sums what every storage node accounts to each owner, and the
// distinct objects per owner: the public "usage as servers see it". Every
// server counts here, dead or not, because the bytes are on its disk.
// With an encoding being retired before its deadline, its shares are
// accounted at zero, as the servers do, and reported apart; the objects
// still under it are counted per owner.
//
// The sums are the last computation's while the table is as it was then,
// and asked of the database otherwise.
func (p *placement) usage(old *manifest.Encoding, counting bool) (bytes, oldBytes map[identity.Key]int64, objects, oldObjects map[identity.Key]int, err error) {
	bytes, oldBytes, objects, oldObjects, _, err = p.usageWithData(nil, old, counting)
	return bytes, oldBytes, objects, oldObjects, err
}

// usageWithData is usage, in the same reading, and the data those bytes
// hold per owner: each encoding's share bytes times its k over its n, the
// measure an allocation is in. With a computation, of, the sums are that
// computation's: of the reading of the table its objects are of.
func (p *placement) usageWithData(of *computed, old *manifest.Encoding, counting bool) (bytes, oldBytes map[identity.Key]int64, objects, oldObjects map[identity.Key]int, data map[identity.Key]int64, err error) {
	bytes, oldBytes, objects, oldObjects, data = map[identity.Key]int64{}, map[identity.Key]int64{}, map[identity.Key]int{}, map[identity.Key]int{}, map[identity.Key]int64{}
	add := func(key identity.Key, k, nn int, b int64, n int) {
		objects[key] += n
		if old != nil && k == old.K && nn == old.N {
			oldBytes[key] += b
			oldObjects[key] += n
			if !counting {
				return
			}
		}
		bytes[key] += b
		if nn > 0 {
			data[key] += b * int64(k) / int64(nn)
		}
	}
	if of != nil {
		for u, sum := range of.usage {
			add(u.owner, u.k, u.nn, sum.bytes, sum.objects)
		}
		return bytes, oldBytes, objects, oldObjects, data, nil
	}
	if c := p.last; c != nil {
		if now, err := p.stamp(); err == nil && c.written == now {
			for u, sum := range c.usage {
				add(u.owner, u.k, u.nn, sum.bytes, sum.objects)
			}
			return bytes, oldBytes, objects, oldObjects, data, nil
		}
	}
	rows, err := p.db.Query(`SELECT owner, k, nn, SUM(size), COUNT(DISTINCT si) FROM shares GROUP BY owner, k, nn`)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var owner []byte
		var k, nn int
		var b int64
		var n int
		if err := rows.Scan(&owner, &k, &nn, &b, &n); err != nil {
			return nil, nil, nil, nil, nil, err
		}
		var key identity.Key
		copy(key[:], owner)
		add(key, k, nn, b, n)
	}
	return bytes, oldBytes, objects, oldObjects, data, rows.Err()
}

// settledStorage keeps since when each storage server of the list has
// been on it without a break, as this hub saw the list, and says which
// have been for age (surplus.SettledFor: the week, or the days of the
// manifest's retention lock): the ones whose word a holder takes when
// it weighs a release, so the ones a hint is weighed on. A server new to
// the list is noted with the time; one no longer on it is forgotten, and
// starts again if it comes back. The table is read once and written only
// when the list changes, so a tick with the same list costs a pass over
// the servers and no query. What it writes is no table a computation
// reads, so a computation that was current stays so. Called with the
// collector's lock.
func (p *placement) settledStorage(now time.Time, listed []identity.Key, age time.Duration) (map[identity.Key]bool, error) {
	if p.listed == nil {
		rows, err := p.db.Query(`SELECT device, since FROM listed`)
		if err != nil {
			return nil, err
		}
		have := map[identity.Key]time.Time{}
		for rows.Next() {
			var b []byte
			var since int64
			if err := rows.Scan(&b, &since); err != nil {
				rows.Close()
				return nil, err
			}
			var k identity.Key
			copy(k[:], b)
			have[k] = time.Unix(since, 0)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
		p.listed = have
	}
	on := make(map[identity.Key]bool, len(listed))
	settled := make(map[identity.Key]bool, len(listed))
	var added, gone []identity.Key
	for _, k := range listed {
		on[k] = true
		since, ok := p.listed[k]
		switch {
		case !ok:
			added = append(added, k)
		case now.Sub(since) >= age:
			settled[k] = true
		}
	}
	for k := range p.listed {
		if !on[k] {
			gone = append(gone, k)
		}
	}
	if len(added) == 0 && len(gone) == 0 {
		return settled, nil
	}
	before, err := p.stamp()
	if err != nil {
		return nil, err
	}
	for _, k := range added {
		if _, err := p.db.Exec(`INSERT OR REPLACE INTO listed (device, since) VALUES (?, ?)`, k[:], now.Unix()); err != nil {
			return nil, err
		}
		p.listed[k] = time.Unix(now.Unix(), 0)
	}
	for _, k := range gone {
		if _, err := p.db.Exec(`DELETE FROM listed WHERE device = ?`, k[:]); err != nil {
			return nil, err
		}
		delete(p.listed, k)
	}
	if p.last != nil && p.last.written == before {
		if after, err := p.stamp(); err == nil {
			p.last.written = after
		}
	}
	return settled, nil
}

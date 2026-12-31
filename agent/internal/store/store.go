// Package store is a storage node's share store: share files in the format
// of package object, an SQLite index that makes the census and the usage
// per owner queries rather than directory walks, the partial and complete
// states with resume, the free-space floor, tombstones, root records, and
// the marker that ties the store to its disk. It applies no membership
// policy: that is the protocol layer's job. It is the node half of RFC
// 0001's "Ownership, accounting and quotas" and "Share on disk".
package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"modernc.org/sqlite" // the index, pure Go

	"github.com/adefilippo83/redundanet/agent/internal/diskfree"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/object"
)

// Errors a caller tells apart.
var (
	ErrUnavailable     = errors.New("store: storage unavailable: the disk or its marker is missing")
	ErrNoSpace         = errors.New("store: free space is below the floor")
	ErrTombstoned      = errors.New("store: the object is tombstoned on this server")
	ErrDescriptor      = errors.New("store: a share of this object with another descriptor is already held")
	ErrAlreadyComplete = errors.New("store: this share is already complete")
	ErrNotFound        = errors.New("store: no such share")
	ErrPartial         = errors.New("store: the share is not complete")
	ErrOutOfOrder      = errors.New("store: blocks must arrive in segment order")
	ErrRoot            = errors.New("store: the blocks do not match the signed share root")
	ErrLowerVersion    = errors.New("store: a root with this version or a higher one is already held")
	ErrRecent          = errors.New("store: the object was touched by its owner in the last 7 days")
	ErrStale           = errors.New("store: the delete token was issued before the object was last touched")
	ErrDay             = errors.New("store: a store does not open with a shorter day than it has counted by")
	ErrPerServer       = errors.New("store: this server holds as many share numbers of the object as placement gives one server")
)

// Windows of RFC 0001's "Deletion": an object touched by its owner within
// the immunity refuses a delete token; a tombstone keeps the shares for
// the window and the record for a while after the purge, so a late repair
// write is still refused. A retention lock with more days than the window
// takes its place (lock.go).
const (
	Immunity        = 7 * 24 * time.Hour
	TombstoneWindow = 30 * 24 * time.Hour
	tombstoneKeep   = 90 * 24 * time.Hour
)

// Usage rounds a share's bytes on disk up to 4 KiB, so an object costs at
// least that much per share and its inode and index row are paid for.
const usageUnit = 4096

// Marker files: one on the disk, one record beside the node's identity.
const (
	markerName = ".redundanet3-id"
	dbName     = "index.sqlite"
)

// Config opens a store.
type Config struct {
	Root       string // the share store, for example /mnt/storage/redundanet3
	RecordPath string // where the node keeps the marker's value, outside the disk
	Floor      int64  // bytes of free space below which writes are refused
	Now        func() time.Time
	// Day is how long the store takes a day to be, for every time it
	// counts in days: the immunity, the tombstone window, a grace, the week
	// a storage device must have been listed, and the retention lock. The
	// agent that serves the store gives it: 24 hours, or less on a store
	// made for a trial that cannot wait a month. The store keeps the day in
	// its index and never opens with a shorter one, so no flag shortens
	// what a store already keeps. Zero is the day the index holds, 24 hours
	// when it holds none: what a command beside the agent opens it with.
	Day time.Duration
	Log *slog.Logger
}

// Store is an open share store.
type Store struct {
	cfg Config
	log *slog.Logger
	db  *sql.DB
	now func() time.Time
	day time.Duration // see Config.Day
	// begin serializes the start of a put: the choice of where a share's
	// file goes, the index row and the file itself are one step.
	begin sync.Mutex
	// secondOwners is the index's own word on whether a second member may
	// store under a storage index another member uses here: see
	// AcceptSecondOwners.
	secondOwners bool
	// checked is the last count of Checked and checkedAt when it was made.
	checkedMu sync.Mutex
	checked   int64
	checkedAt time.Time
	// going is the shares this server is about to give up: see Going.
	goingMu sync.RWMutex
	going   map[goingKey]int
}

// Open establishes or verifies the marker and opens the index.
func Open(cfg Config) (*Store, error) {
	if cfg.Root == "" || cfg.RecordPath == "" {
		return nil, errors.New("store: root and record path are required")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Floor <= 0 {
		cfg.Floor = 10 << 30
	}
	s := &Store{cfg: cfg, log: cfg.Log.With("component", "store"), now: cfg.Now, day: 24 * time.Hour}
	if err := s.establish(); err != nil {
		return nil, err
	}
	// Two programs that make a new index in the same moment are not kept
	// apart by SQLite's own wait: one of them is told at once that the
	// index is locked. Its opening is tried again, for as long as an
	// opening waits for another's.
	for began := time.Now(); ; time.Sleep(establishPoll) {
		err := s.openIndex(cfg.Day)
		if err == nil {
			return s, nil
		}
		if !busy(err) || time.Since(began) > establishWait {
			return nil, err
		}
	}
}

// openIndex opens the index, brings it to the form this program reads and
// takes the day the store counts by. What it does can be done again.
func (s *Store) openIndex(day time.Duration) error {
	db, err := sql.Open("sqlite", filepath.Join(s.cfg.Root, dbName)+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)")
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(1)
	s.db = db
	if err = s.migrate(); err == nil {
		err = s.establishDay(day)
	}
	if err != nil {
		_ = db.Close()
		s.db = nil
	}
	return err
}

// busy says whether an error is SQLite's word that another program holds
// the index: SQLITE_BUSY, with whatever it adds to that code.
func busy(err error) bool {
	const sqliteBusy = 5
	var se *sqlite.Error
	return errors.As(err, &se) && se.Code()&0xff == sqliteBusy
}

// Close closes the index.
func (s *Store) Close() error { return s.db.Close() }

// Root is the store's directory.
func (s *Store) Root() string { return s.cfg.Root }

// establishWait is how long an opening waits for another program's first
// opening of the same store, and establishPoll how often it looks: see
// establish.
var (
	establishWait = 5 * time.Second
	establishPoll = 20 * time.Millisecond
)

// establish writes the marker and the record the first time; after that
// both must exist and agree. The store never creates its root: a missing
// mount point must not be filled on the boot disk.
//
// The first time is one program's. The agent and a command beside it may
// open a new store in the same moment, and the marker is the one's that
// creates it: the other writes none of its own over it, and does not take
// the moment between the two files for a disk this node has no record of.
// It waits for the record, for as long as the marker is younger than
// establishWait. An older marker with no record is another node's disk,
// or what an opening left that was cut between the two, and is said at
// once, as before.
func (s *Store) establish() error {
	if st, err := os.Stat(s.cfg.Root); err != nil || !st.IsDir() {
		return fmt.Errorf("%w: %s is not a directory", ErrUnavailable, s.cfg.Root)
	}
	marker := filepath.Join(s.cfg.Root, markerName)
	// No opening waits longer than this, whatever the files do meanwhile.
	until := time.Now().Add(2 * establishWait)
	for {
		rec, recErr := os.ReadFile(s.cfg.RecordPath)
		mk, mkErr := os.ReadFile(marker)
		switch {
		case recErr == nil && mkErr == nil:
			if strings.TrimSpace(string(rec)) != strings.TrimSpace(string(mk)) {
				return fmt.Errorf("%w: the marker on %s belongs to another node", ErrUnavailable, s.cfg.Root)
			}
			return nil
		case recErr != nil && mkErr != nil && errors.Is(recErr, os.ErrNotExist) && errors.Is(mkErr, os.ErrNotExist):
			made, err := s.found(marker)
			if err != nil {
				return err
			}
			if made {
				return nil
			}
			// Another program made the marker in this moment: its record
			// is waited for.
		case recErr == nil:
			return fmt.Errorf("%w: the marker is missing from %s", ErrUnavailable, s.cfg.Root)
		case mkErr == nil && beingMade(marker) && time.Now().Before(until):
			// A marker made a moment ago, and no record yet: or a record
			// that could not be read in the moment it was put in place,
			// which Windows refuses while the rename has the file.
		default:
			return fmt.Errorf("%w: this node has no record of %s", ErrUnavailable, s.cfg.Root)
		}
		time.Sleep(establishPoll)
	}
}

// found makes the marker and then the record of a store that has neither.
// It reports false, and writes nothing, when another program made the
// marker first.
func (s *Store) found(marker string) (bool, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return false, err
	}
	v := hex.EncodeToString(id[:]) + "\n"
	f, err := os.OpenFile(marker, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, os.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_, err = f.WriteString(v)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = s.record(v)
	}
	if err != nil {
		// The marker is this call's own and nothing holds to it yet: with
		// it gone the next opening begins again, where a marker left with
		// no record would be refused for good.
		_ = os.Remove(marker)
		return false, err
	}
	return true, nil
}

// record writes the node's record of the marker. It is there whole or not
// at all: an opening beside this one never reads half of it.
func (s *Store) record(v string) error {
	if err := os.MkdirAll(filepath.Dir(s.cfg.RecordPath), 0o700); err != nil {
		return err
	}
	tmp := s.cfg.RecordPath + ".new"
	if err := os.WriteFile(tmp, []byte(v), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.cfg.RecordPath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// beingMade says whether a marker is young enough to be one that another
// program is making now. A marker that went away meanwhile is looked at
// again.
func beingMade(marker string) bool {
	fi, err := os.Stat(marker)
	if err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	age := time.Since(fi.ModTime())
	return age < establishWait && age > -establishWait
}

// Available re-checks the marker, which is the RFC's rule before each batch
// of storage operations and at every census tick.
func (s *Store) Available() error {
	rec, err := os.ReadFile(s.cfg.RecordPath)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	mk, err := os.ReadFile(filepath.Join(s.cfg.Root, markerName))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	if strings.TrimSpace(string(rec)) != strings.TrimSpace(string(mk)) {
		return fmt.Errorf("%w: the marker on %s belongs to another node", ErrUnavailable, s.cfg.Root)
	}
	return nil
}

// Free is the disk's free and total bytes.
func (s *Store) Free() (free, total uint64, err error) { return diskfree.Free(s.cfg.Root) }

// Floor is the free-space floor.
func (s *Store) Floor() int64 { return s.cfg.Floor }

// The index. An object is the pair (owner, storage index): shares and
// tombstones are keyed by it, and a removal is recorded with its owner.
// place says where a share's file is: 0 under the storage index's
// directory, 1 under owner/<owner key> inside it, which a second owner
// under the same index uses (see sharePath). A store made before the
// wider key is rebuilt by widen, once.
func (s *Store) migrate() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS shares (
			si BLOB NOT NULL, n INTEGER NOT NULL, owner BLOB NOT NULL, dhash BLOB NOT NULL,
			k INTEGER NOT NULL, nn INTEGER NOT NULL, size INTEGER NOT NULL, state TEXT NOT NULL,
			segments INTEGER NOT NULL, received INTEGER NOT NULL,
			created INTEGER NOT NULL, last_touched INTEGER NOT NULL, verified INTEGER, gen INTEGER NOT NULL,
			place INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (owner, si, n))`,
		`CREATE TABLE IF NOT EXISTS removed (si BLOB NOT NULL, n INTEGER NOT NULL, gen INTEGER NOT NULL, owner BLOB)`,
		`CREATE INDEX IF NOT EXISTS removed_gen ON removed(gen)`,
		`CREATE TABLE IF NOT EXISTS tombstones (si BLOB NOT NULL, owner BLOB NOT NULL, dhash BLOB NOT NULL,
			issued INTEGER NOT NULL, created INTEGER NOT NULL, purged INTEGER, PRIMARY KEY (owner, si))`,
		`CREATE TABLE IF NOT EXISTS roots (member BLOB NOT NULL, device BLOB NOT NULL, version INTEGER NOT NULL,
			envelope BLOB NOT NULL, received INTEGER NOT NULL, PRIMARY KEY (member, device, version))`,
		`CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value INTEGER NOT NULL)`,
		`INSERT OR IGNORE INTO meta (key, value) VALUES ('gen', 0)`,
		`CREATE TABLE IF NOT EXISTS missing (member BLOB PRIMARY KEY, since INTEGER NOT NULL, grace INTEGER)`,
		// The grace this store has in force, and a shorter one that waits:
		// see grace.go. One row.
		`CREATE TABLE IF NOT EXISTS grace (id INTEGER PRIMARY KEY CHECK (id = 1), span INTEGER NOT NULL, next INTEGER, next_at INTEGER)`,
		// Since when each storage device of the list has been on it, as
		// this node saw the list: see NoteStorage.
		`CREATE TABLE IF NOT EXISTS listed (device BLOB PRIMARY KEY, since INTEGER NOT NULL)`,
		// The retention lock this store enforces, and a weaker one that
		// waits: see lock.go. One row.
		`CREATE TABLE IF NOT EXISTS retention (id INTEGER PRIMARY KEY CHECK (id = 1), days INTEGER NOT NULL, since INTEGER,
			next_days INTEGER, next_at INTEGER, day_ms INTEGER NOT NULL)`,
		// What the scrub did on each day, UTC, and what the store held when
		// the day was closed: see scrubday.go.
		`CREATE TABLE IF NOT EXISTS scrub_days (day TEXT PRIMARY KEY, checked INTEGER NOT NULL DEFAULT 0, failed INTEGER NOT NULL DEFAULT 0,
			unreadable INTEGER NOT NULL DEFAULT 0, shares INTEGER NOT NULL DEFAULT 0, bytes INTEGER NOT NULL DEFAULT 0, all_since INTEGER,
			closed INTEGER NOT NULL DEFAULT 0)`,
	}
	for _, q := range stmts {
		if _, err := s.db.Exec(q); err != nil {
			return fmt.Errorf("store: index: %w", err)
		}
	}
	if err := s.widen(); err != nil {
		return fmt.Errorf("store: index: the wider key: %w", err)
	}
	for _, q := range []string{
		`CREATE INDEX IF NOT EXISTS shares_owner ON shares(owner)`,
		`CREATE INDEX IF NOT EXISTS shares_gen ON shares(gen)`,
		`CREATE INDEX IF NOT EXISTS shares_verified ON shares(state, verified)`,
		`CREATE INDEX IF NOT EXISTS shares_si ON shares(si)`,
		`CREATE INDEX IF NOT EXISTS tombstones_si ON tombstones(si)`,
		// One file per share number in the index's own directory, whatever
		// else goes wrong.
		`CREATE UNIQUE INDEX IF NOT EXISTS shares_place0 ON shares(si, n) WHERE place = 0`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			return fmt.Errorf("store: index: %w", err)
		}
	}
	// The grace in force when a member was noted missing (grace.go). A
	// new index has the column from the start. One from before is given
	// it here, once: a row from before has no grace, and an earlier agent
	// put back leaves the column alone. Two programs that open such an
	// index at the same moment both find it missing, and the second is
	// told that it is there: that is no error.
	graced := func() (bool, error) {
		var has int
		err := s.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('missing') WHERE name = 'grace'`).Scan(&has)
		return has > 0, err
	}
	if ok, err := graced(); err != nil {
		return fmt.Errorf("store: index: %w", err)
	} else if !ok {
		if _, err := s.db.Exec(`ALTER TABLE missing ADD COLUMN grace INTEGER`); err != nil {
			if ok, again := graced(); again != nil || !ok {
				return fmt.Errorf("store: index: %w", err)
			}
		}
	}
	if err := s.oldKeys(); err != nil {
		return err
	}
	if err := s.establishHeld(); err != nil {
		return fmt.Errorf("store: index: what each owner holds: %w", err)
	}
	return nil
}

// The names of the unique indexes on the key the tables had before the
// owner joined it.
const (
	oldShareKey     = "shares_old_key"
	oldTombstoneKey = "tombstones_old_key"
)

// widen rebuilds, in one transaction, the tables a version before the
// wider key made: shares from (storage index, share number) to (owner,
// storage index, share number), tombstones from the storage index to
// (owner, storage index), and removed gains the owner. Every row already
// carries its owner, so nothing is read from a share file and no file
// moves. The statements of the version before name their columns, so they
// still fit the rebuilt tables.
func (s *Store) widen() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	keyed := func(table string) (bool, error) {
		var pk int
		err := tx.QueryRow(`SELECT pk FROM pragma_table_info(?) WHERE name = 'owner'`, table).Scan(&pk)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return pk > 0, err
	}
	rebuilt := false
	if ok, err := keyed("shares"); err != nil {
		return err
	} else if !ok {
		for _, q := range []string{
			`CREATE TABLE shares_wide (
				si BLOB NOT NULL, n INTEGER NOT NULL, owner BLOB NOT NULL, dhash BLOB NOT NULL,
				k INTEGER NOT NULL, nn INTEGER NOT NULL, size INTEGER NOT NULL, state TEXT NOT NULL,
				segments INTEGER NOT NULL, received INTEGER NOT NULL,
				created INTEGER NOT NULL, last_touched INTEGER NOT NULL, verified INTEGER, gen INTEGER NOT NULL,
				place INTEGER NOT NULL DEFAULT 0,
				PRIMARY KEY (owner, si, n))`,
			`INSERT INTO shares_wide (si, n, owner, dhash, k, nn, size, state, segments, received, created, last_touched, verified, gen)
				SELECT si, n, owner, dhash, k, nn, size, state, segments, received, created, last_touched, verified, gen FROM shares`,
			`DROP TABLE shares`,
			`ALTER TABLE shares_wide RENAME TO shares`,
		} {
			if _, err := tx.Exec(q); err != nil {
				return err
			}
		}
		rebuilt = true
	}
	if ok, err := keyed("tombstones"); err != nil {
		return err
	} else if !ok {
		for _, q := range []string{
			`CREATE TABLE tombstones_wide (si BLOB NOT NULL, owner BLOB NOT NULL, dhash BLOB NOT NULL,
				issued INTEGER NOT NULL, created INTEGER NOT NULL, purged INTEGER, PRIMARY KEY (owner, si))`,
			`INSERT INTO tombstones_wide (si, owner, dhash, issued, created, purged) SELECT si, owner, dhash, issued, created, purged FROM tombstones`,
			`DROP TABLE tombstones`,
			`ALTER TABLE tombstones_wide RENAME TO tombstones`,
		} {
			if _, err := tx.Exec(q); err != nil {
				return err
			}
		}
		rebuilt = true
	}
	var has int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('removed') WHERE name = 'owner'`).Scan(&has); err != nil {
		return err
	}
	if has == 0 {
		if _, err := tx.Exec(`ALTER TABLE removed ADD COLUMN owner BLOB`); err != nil {
			return err
		}
		rebuilt = true
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if rebuilt {
		s.log.Info("index rebuilt: shares and tombstones are keyed by owner and storage index")
	}
	return nil
}

// metaSecondOwners is the meta row that says second owners are accepted.
const metaSecondOwners = "second_owners"

// oldKeys keeps the uniqueness of the old key while second owners are
// refused: no two rows then share a storage index and share number, and
// the unique indexes say so, because the version before the wider key,
// back on this store after a rollback, replaces a tombstone by its
// storage index and counts on one row per share. Whether they are
// refused is a row of the index, not a setting of the process: the
// operator's `storage` command opens the same index beside the agent, and
// must find what the agent decided.
func (s *Store) oldKeys() error {
	var on int
	err := s.db.QueryRow(`SELECT value FROM meta WHERE key = ?`, metaSecondOwners).Scan(&on)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("store: index: %w", err)
	}
	if on != 0 {
		s.secondOwners = true
		return nil
	}
	for _, ix := range []struct{ name, table, cols string }{
		{oldShareKey, "shares", "si, n"},
		{oldTombstoneKey, "tombstones", "si"},
	} {
		var twice int
		err := s.db.QueryRow(`SELECT 1 FROM ` + ix.table + ` GROUP BY ` + ix.cols + ` HAVING COUNT(*) > 1 LIMIT 1`).Scan(&twice)
		if err == nil {
			continue // cannot hold: two rows under the old key are there
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("store: index: %w", err)
		}
		if _, err := s.db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS ` + ix.name + ` ON ` + ix.table + `(` + ix.cols + `)`); err != nil {
			return fmt.Errorf("store: index: %w", err)
		}
	}
	return nil
}

// AcceptSecondOwners lets a second member store an object under a storage
// index another member already uses here, from now on and across
// restarts. Until it is called such a put is refused with ErrDescriptor,
// as every version before the wider key refused it. It drops the
// uniqueness of the old key, so the version before the wider key can no
// longer work on this store: call it only once that version is no longer
// what a rollback returns to.
func (s *Store) AcceptSecondOwners() error {
	s.begin.Lock()
	defer s.begin.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	for _, q := range []string{
		`DROP INDEX IF EXISTS ` + oldShareKey,
		`DROP INDEX IF EXISTS ` + oldTombstoneKey,
		`INSERT OR REPLACE INTO meta (key, value) VALUES ('` + metaSecondOwners + `', 1)`,
	} {
		if _, err := tx.Exec(q); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.secondOwners = true
	return nil
}

// SecondOwners reports whether AcceptSecondOwners was called on this
// store.
func (s *Store) SecondOwners() bool { return s.secondOwners }

// bump advances the census generation inside tx and returns the new value.
func bump(tx *sql.Tx) (uint64, error) {
	if _, err := tx.Exec(`UPDATE meta SET value = value + 1 WHERE key = 'gen'`); err != nil {
		return 0, err
	}
	var g uint64
	err := tx.QueryRow(`SELECT value FROM meta WHERE key = 'gen'`).Scan(&g)
	return g, err
}

// Generation is the census generation: it advances whenever a share
// becomes complete or goes away.
func (s *Store) Generation() (uint64, error) {
	var g uint64
	err := s.db.QueryRow(`SELECT value FROM meta WHERE key = 'gen'`).Scan(&g)
	return g, err
}

// Where a share's file is. The first owner under a storage index has
// shares/<si prefix>/<si>/<share number>, which is where every share was
// before the owner joined the key; a later owner under the same index has
// shares/<si prefix>/<si>/owner/<owner key>/<share number>.
const (
	placeIndex = 0
	placeOwner = 1
)

func (s *Store) sharePath(owner identity.Key, si object.StorageIndex, n uint8, place int) string {
	name := si.String()
	dir := filepath.Join(s.cfg.Root, "shares", name[:2], name)
	if place == placeOwner {
		dir = filepath.Join(dir, "owner", owner.String())
	}
	return filepath.Join(dir, fmt.Sprintf("%d", n))
}

func roundUsage(n int64) int64 { return (n + usageUnit - 1) / usageUnit * usageUnit }

// Presence is what a server knows about an object: one owner's shares
// under a storage index, and that owner's tombstone.
type Presence struct {
	DescriptorHash object.Hash
	Owner          identity.Key
	Complete       []uint8
	Partial        map[uint8]uint32 // share number -> segments received
	LastTouched    time.Time        // the newest touch of any share, on this server's clock
	Tombstoned     bool
	Purged         bool // the tombstone's window has run and the shares are gone
	place          int  // where the share files are; -1 when no share is held
}

// Has reports what is held of an owner's object; nil when no share is
// held and no tombstone exists for that owner under the storage index.
func (s *Store) Has(owner identity.Key, si object.StorageIndex) (*Presence, error) {
	rows, err := s.db.Query(`SELECT n, dhash, state, received, last_touched, place FROM shares WHERE owner = ? AND si = ? ORDER BY n`, owner[:], si[:])
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var p *Presence
	for rows.Next() {
		var n, place int
		var dhash []byte
		var state string
		var received, touched int64
		if err := rows.Scan(&n, &dhash, &state, &received, &touched, &place); err != nil {
			return nil, err
		}
		if p == nil {
			p = &Presence{Owner: owner, Partial: map[uint8]uint32{}, place: place}
			copy(p.DescriptorHash[:], dhash)
		}
		if t := time.Unix(touched, 0); t.After(p.LastTouched) {
			p.LastTouched = t
		}
		if state == "complete" {
			p.Complete = append(p.Complete, uint8(n))
		} else {
			p.Partial[uint8(n)] = uint32(received)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var purged sql.NullInt64
	var dhash []byte
	err = s.db.QueryRow(`SELECT dhash, purged FROM tombstones WHERE owner = ? AND si = ?`, owner[:], si[:]).Scan(&dhash, &purged)
	switch {
	case err == nil:
		if p == nil {
			p = &Presence{Owner: owner, Partial: map[uint8]uint32{}, place: -1}
			copy(p.DescriptorHash[:], dhash)
		}
		p.Tombstoned = true
		p.Purged = purged.Valid
	case errors.Is(err, sql.ErrNoRows):
	default:
		return nil, err
	}
	return p, nil
}

// Owners lists the members that have a share or a tombstone under a
// storage index here, in key order. Members derive the index from a
// secret of their own, so more than one is a member storing under an
// index it saw another announce.
func (s *Store) Owners(si object.StorageIndex) ([]identity.Key, error) {
	rows, err := s.db.Query(`SELECT owner FROM shares WHERE si = ? UNION SELECT owner FROM tombstones WHERE si = ? ORDER BY 1`, si[:], si[:])
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []identity.Key
	for rows.Next() {
		var b []byte
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}
		var k identity.Key
		copy(k[:], b)
		out = append(out, k)
	}
	return out, rows.Err()
}

// Touch records that a device of the owner referred to the object now; the
// 7-day immunity from deletion runs from this clock.
func (s *Store) Touch(owner identity.Key, si object.StorageIndex) error {
	_, err := s.db.Exec(`UPDATE shares SET last_touched = ? WHERE owner = ? AND si = ?`, s.now().Unix(), owner[:], si[:])
	return err
}

// Remove deletes a share and records the removal for the census.
func (s *Store) Remove(owner identity.Key, si object.StorageIndex, n uint8, reason string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	var place int
	err = tx.QueryRow(`SELECT place FROM shares WHERE owner = ? AND si = ? AND n = ?`, owner[:], si[:], n).Scan(&place)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM shares WHERE owner = ? AND si = ? AND n = ?`, owner[:], si[:], n); err != nil {
		return err
	}
	g, err := bump(tx)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO removed (si, n, gen, owner) VALUES (?, ?, ?, ?)`, si[:], n, g, owner[:]); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	_ = os.Remove(s.sharePath(owner, si, n, place))
	s.log.Info("share removed", "si", si.String()[:8], "n", n, "owner", owner.Short(), "reason", reason)
	return nil
}

// shareKey names one share row.
type shareKey struct {
	owner identity.Key
	si    object.StorageIndex
	n     uint8
}

// shareKeys runs a query that selects owner, si and n.
func (s *Store) shareKeys(query string, args ...any) ([]shareKey, error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shareKey
	for rows.Next() {
		var owner, si []byte
		var n int
		if err := rows.Scan(&owner, &si, &n); err != nil {
			return nil, err
		}
		var k shareKey
		copy(k.owner[:], owner)
		copy(k.si[:], si)
		k.n = uint8(n)
		out = append(out, k)
	}
	return out, rows.Err()
}

// ExpirePartials deletes partial shares with no block for the given age.
func (s *Store) ExpirePartials(age time.Duration) (int, error) {
	cutoff := s.now().Add(-age).Unix()
	stale, err := s.shareKeys(`SELECT owner, si, n FROM shares WHERE state = 'partial' AND last_touched < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	for _, k := range stale {
		if err := s.Remove(k.owner, k.si, k.n, "partial for too long"); err != nil && !errors.Is(err, ErrNotFound) {
			return 0, err
		}
	}
	return len(stale), nil
}

// Tombstone marks an object deleted by its owner: served to nobody but the
// owner's devices, purged after the window, refused to repair.
func (s *Store) Tombstone(si object.StorageIndex, owner identity.Key, dhash object.Hash, issued time.Time) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO tombstones (si, owner, dhash, issued, created, purged) VALUES (?, ?, ?, ?, ?, NULL)`,
		si[:], owner[:], dhash[:], issued.Unix(), s.now().Unix())
	return err
}

// ClearTombstone is an upload from a device of the owner, or the owner's
// change of mind within the window.
func (s *Store) ClearTombstone(owner identity.Key, si object.StorageIndex) error {
	_, err := s.db.Exec(`DELETE FROM tombstones WHERE owner = ? AND si = ?`, owner[:], si[:])
	return err
}

// ApplyDelete is a delete token's effect, the first phase of deletion:
// the object becomes tombstoned, served to the owner's devices only. The
// token acts on its member's object and on nothing else: what another
// member holds under the same storage index is not this object. It is
// refused when the object sits under another descriptor, when the owner
// touched it within the immunity, and when it was issued before the last
// touch, so a captured token cannot delete a copy uploaded again later.
// Nothing held for the member is nothing to do.
func (s *Store) ApplyDelete(si object.StorageIndex, owner identity.Key, dhash object.Hash, issued time.Time) (*Presence, error) {
	p, err := s.Has(owner, si)
	if err != nil || p == nil {
		return nil, err
	}
	if p.DescriptorHash != dhash {
		return p, ErrDescriptor
	}
	if p.Tombstoned {
		return p, nil
	}
	now := s.now()
	if now.Sub(p.LastTouched) < s.span(Immunity) {
		return p, ErrRecent
	}
	if issued.Before(p.LastTouched) {
		return p, ErrStale
	}
	if err := s.Tombstone(si, owner, dhash, issued); err != nil {
		return p, err
	}
	s.log.Info("object tombstoned", "si", si.String()[:8], "owner", owner.Short())
	p.Tombstoned = true
	return p, nil
}

// Undelete is the owner's change of mind within the window: the tombstone
// goes and the shares serve again. After the purge there is nothing to
// bring back; a new upload does that.
func (s *Store) Undelete(si object.StorageIndex, owner identity.Key) error {
	p, err := s.Has(owner, si)
	if err != nil {
		return err
	}
	if p == nil || !p.Tombstoned {
		return ErrNotFound
	}
	if p.Purged {
		return fmt.Errorf("%w: the tombstone window has run and the shares are gone", ErrNotFound)
	}
	return s.ClearTombstone(owner, si)
}

// PurgeTombstones is the second phase: once a tombstone is older than the
// window, the shares go and the record stays, so a repair write for the
// object is still refused. Records purged long ago are dropped, which
// bounds the table. The removals reach the census like any other. Under a
// retention lock the window is the lock's days, counted like the window
// from when this store placed the tombstone: a lock set or raised today
// keeps what was deleted before it, too.
func (s *Store) PurgeTombstones() (purged int, err error) {
	now := s.now()
	lock, err := s.enforced(s.db)
	if err != nil {
		return 0, err
	}
	rows, err := s.db.Query(`SELECT owner, si FROM tombstones WHERE purged IS NULL AND created <= ?`, now.Add(-lock.DeletedKept()).Unix())
	if err != nil {
		return 0, err
	}
	type tombstoned struct {
		owner identity.Key
		si    object.StorageIndex
	}
	var due []tombstoned
	for rows.Next() {
		var owner, si []byte
		if err := rows.Scan(&owner, &si); err != nil {
			rows.Close()
			return 0, err
		}
		var o tombstoned
		copy(o.owner[:], owner)
		copy(o.si[:], si)
		due = append(due, o)
	}
	rows.Close()
	for _, o := range due {
		held, err := s.shareKeys(`SELECT owner, si, n FROM shares WHERE owner = ? AND si = ?`, o.owner[:], o.si[:])
		if err != nil {
			return purged, err
		}
		for _, k := range held {
			if err := s.Remove(k.owner, k.si, k.n, "tombstone window elapsed"); err != nil && !errors.Is(err, ErrNotFound) {
				return purged, err
			}
		}
		if _, err := s.db.Exec(`UPDATE tombstones SET purged = ? WHERE owner = ? AND si = ?`, now.Unix(), o.owner[:], o.si[:]); err != nil {
			return purged, err
		}
		purged++
	}
	_, err = s.db.Exec(`DELETE FROM tombstones WHERE purged IS NOT NULL AND purged <= ?`, now.Add(-s.span(tombstoneKeep)).Unix())
	return purged, err
}

// Listed is one object of an owner as the owner's cleanup job lists it.
type Listed struct {
	StorageIndex   object.StorageIndex
	DescriptorHash object.Hash
	LastTouched    time.Time
	Tombstoned     bool
}

// ListOwner pages through the objects an owner has shares of here, in
// storage index order: the server's half of the reachable-set
// computation, which runs against the grid and never against a local
// cache. limit bounds a page; more says another follows.
func (s *Store) ListOwner(owner identity.Key, after object.StorageIndex, limit int) (list []Listed, more bool, err error) {
	if limit <= 0 {
		limit = 1000
	}
	rows, err := s.db.Query(`SELECT s.si, s.dhash, MAX(s.last_touched), t.si IS NOT NULL FROM shares s LEFT JOIN tombstones t ON t.owner = s.owner AND t.si = s.si
		WHERE s.owner = ? AND s.si > ? GROUP BY s.si ORDER BY s.si LIMIT ?`, owner[:], after[:], limit+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	for rows.Next() {
		var l Listed
		var si, dhash []byte
		var touched int64
		if err := rows.Scan(&si, &dhash, &touched, &l.Tombstoned); err != nil {
			return nil, false, err
		}
		copy(l.StorageIndex[:], si)
		copy(l.DescriptorHash[:], dhash)
		l.LastTouched = time.Unix(touched, 0)
		list = append(list, l)
	}
	if len(list) > limit {
		return list[:limit], true, rows.Err()
	}
	return list, false, rows.Err()
}

// ApplyMembership is membership-driven deletion, which never acts on
// absence alone: a member found leaving or unlisted is noted with the
// time, and their shares, roots and tombstones go only once the grace has
// run on this server's clock and the manifest still says so. A member who
// reappears clears the note. active says whether a member is listed and
// active in the current manifest. Under a retention lock with more days
// than the grace, the lock's days are the grace.
//
// grace is what the manifest in force names, and 0 with no manifest in
// hand. The store goes by the grace it has in force (ApplyGrace), which a
// manifest lengthens at once and shortens only after the days of the one
// in force; and a member is kept for the grace that was in force when
// they were noted, when that is the longer.
func (s *Store) ApplyMembership(active func(member identity.Key) bool, grace time.Duration) (purged []identity.Key, err error) {
	now := s.now()
	lock, err := s.enforced(s.db)
	if err != nil {
		return nil, err
	}
	force, err := s.ApplyGrace(grace)
	if err != nil {
		return nil, err
	}
	grace = max(s.span(force.Span), lock.Span())
	members := map[identity.Key]bool{}
	for _, q := range []string{`SELECT DISTINCT owner FROM shares`, `SELECT DISTINCT member FROM roots`, `SELECT DISTINCT owner FROM tombstones`} {
		rows, err := s.db.Query(q)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var b []byte
			if err := rows.Scan(&b); err != nil {
				rows.Close()
				return nil, err
			}
			var k identity.Key
			copy(k[:], b)
			members[k] = true
		}
		rows.Close()
	}
	for m := range members {
		if active(m) {
			if _, err := s.db.Exec(`DELETE FROM missing WHERE member = ?`, m[:]); err != nil {
				return purged, err
			}
			continue
		}
		var since, noted sql.NullInt64
		if err := s.db.QueryRow(`SELECT since, grace FROM missing WHERE member = ?`, m[:]).Scan(&since, &noted); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return purged, err
		}
		if !since.Valid {
			if _, err := s.db.Exec(`INSERT INTO missing (member, since, grace) VALUES (?, ?, ?)`, m[:], now.Unix(), int64(force.Span/time.Second)); err != nil {
				return purged, err
			}
			s.log.Info("member leaving or unlisted; their data goes after the grace", "member", m.Short(), "grace", grace)
			continue
		}
		// The grace in force when the member was noted, when it is longer
		// than today's.
		if now.Sub(time.Unix(since.Int64, 0)) < max(grace, s.span(time.Duration(noted.Int64)*time.Second)) {
			continue
		}
		if err := s.purgeMember(m); err != nil {
			return purged, err
		}
		purged = append(purged, m)
	}
	return purged, nil
}

// purgeMember removes everything a member has here.
func (s *Store) purgeMember(m identity.Key) error {
	all, err := s.shareKeys(`SELECT owner, si, n FROM shares WHERE owner = ?`, m[:])
	if err != nil {
		return err
	}
	for _, k := range all {
		if err := s.Remove(k.owner, k.si, k.n, "member gone after the grace period"); err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
	}
	for _, q := range []string{`DELETE FROM roots WHERE member = ?`, `DELETE FROM tombstones WHERE owner = ?`, `DELETE FROM missing WHERE member = ?`} {
		if _, err := s.db.Exec(q, m[:]); err != nil {
			return err
		}
	}
	s.log.Info("member's data purged after the grace period", "member", m.Short(), "shares", len(all))
	return nil
}

// NoteStorage keeps, for each storage device of the list in force, since
// when this node has seen it there without a break. A device new to the
// list is noted with the time; one that is no longer on it is forgotten,
// so that one that comes back starts again. It writes only what changed,
// and is called with every list this node follows, not with no list.
func (s *Store) NoteStorage(listed []identity.Key) error {
	want := make(map[identity.Key]bool, len(listed))
	for _, k := range listed {
		want[k] = true
	}
	rows, err := s.db.Query(`SELECT device FROM listed`)
	if err != nil {
		return err
	}
	var gone []identity.Key
	for rows.Next() {
		var b []byte
		if err := rows.Scan(&b); err != nil {
			rows.Close()
			return err
		}
		var k identity.Key
		copy(k[:], b)
		if want[k] {
			delete(want, k)
		} else {
			gone = append(gone, k)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if len(want) == 0 && len(gone) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	now := s.now().Unix()
	for k := range want {
		if _, err := tx.Exec(`INSERT INTO listed (device, since) VALUES (?, ?)`, k[:], now); err != nil {
			return err
		}
	}
	for _, k := range gone {
		if _, err := tx.Exec(`DELETE FROM listed WHERE device = ?`, k[:]); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ListedFor says whether a storage device has been on the list, as this
// node saw it, for at least age without a break. A device never noted has
// not: what is not known to be settled is not. Under a retention lock
// with more days than age, the lock's days are the age: a surplus share
// is given up on the word of no device that has been listed for less.
func (s *Store) ListedFor(dev identity.Key, age time.Duration) (bool, error) {
	lock, err := s.enforced(s.db)
	if err != nil {
		return false, err
	}
	age = max(s.span(age), lock.Span())
	var since int64
	err = s.db.QueryRow(`SELECT since FROM listed WHERE device = ?`, dev[:]).Scan(&since)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return s.now().Sub(time.Unix(since, 0)) >= age, nil
}

// ---- roots ----

// RootRecord is a stored root envelope; the store does not parse it.
type RootRecord struct {
	Member   identity.Key
	Device   identity.Key
	Version  uint64
	Envelope []byte
}

// keepRoots is how many versions below the highest a server keeps.
const keepRoots = 10

// PutRoot stores a device's root, refusing a version at or below the
// highest held, and prunes versions beyond the kept window. Under a
// retention lock it keeps more than that window: the newest root this
// store received on each of its days, for the lock's days. A device, or
// whoever holds it, can write ten roots in a minute; the roots of the
// days before stay, and with them the way to what those days backed up.
func (s *Store) PutRoot(r RootRecord) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	var highest sql.NullInt64
	if err := tx.QueryRow(`SELECT MAX(version) FROM roots WHERE member = ? AND device = ?`, r.Member[:], r.Device[:]).Scan(&highest); err != nil {
		return err
	}
	if highest.Valid && uint64(highest.Int64) >= r.Version {
		return ErrLowerVersion
	}
	if _, err := tx.Exec(`INSERT INTO roots (member, device, version, envelope, received) VALUES (?, ?, ?, ?, ?)`,
		r.Member[:], r.Device[:], r.Version, r.Envelope, s.now().Unix()); err != nil {
		return err
	}
	if r.Version > keepRoots {
		lock, err := s.enforced(tx)
		if err != nil {
			return err
		}
		if lock.Days == 0 {
			if _, err := tx.Exec(`DELETE FROM roots WHERE member = ? AND device = ? AND version < ?`, r.Member[:], r.Device[:], r.Version-keepRoots); err != nil {
				return err
			}
		} else if err := s.pruneRoots(tx, r, lock); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// pruneRoots is the pruning under a retention lock: of the versions below
// the kept window, the newest received on each day stays while that day is
// within the lock's days. The newest of a day is counted over every root
// of the device, so a day whose newest root is in the window keeps no
// second one.
func (s *Store) pruneRoots(tx *sql.Tx, r RootRecord, lock Lock) error {
	rows, err := tx.Query(`SELECT version, received FROM roots WHERE member = ? AND device = ? ORDER BY version DESC`, r.Member[:], r.Device[:])
	if err != nil {
		return err
	}
	now := s.now()
	day := int64(s.day / time.Second)
	if day < 1 {
		day = 1
	}
	seen := map[int64]bool{}
	var drop []uint64
	for rows.Next() {
		var version uint64
		var received int64
		if err := rows.Scan(&version, &received); err != nil {
			rows.Close()
			return err
		}
		d := received / day
		first := !seen[d]
		seen[d] = true
		if version >= r.Version-keepRoots {
			continue
		}
		if first && now.Sub(time.Unix(received, 0)) < lock.Span() {
			continue
		}
		drop = append(drop, version)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, v := range drop {
		if _, err := tx.Exec(`DELETE FROM roots WHERE member = ? AND device = ? AND version = ?`, r.Member[:], r.Device[:], v); err != nil {
			return err
		}
	}
	return nil
}

// Roots returns the highest root of every device of a member.
func (s *Store) Roots(member identity.Key) ([]RootRecord, error) {
	rows, err := s.db.Query(`SELECT r.device, r.version, r.envelope FROM roots r
		JOIN (SELECT device, MAX(version) AS v FROM roots WHERE member = ? GROUP BY device) m
		ON r.device = m.device AND r.version = m.v WHERE r.member = ? ORDER BY r.device`, member[:], member[:])
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RootRecord
	for rows.Next() {
		r := RootRecord{Member: member}
		var dev []byte
		if err := rows.Scan(&dev, &r.Version, &r.Envelope); err != nil {
			return nil, err
		}
		copy(r.Device[:], dev)
		out = append(out, r)
	}
	return out, rows.Err()
}

// RootsPage returns the highest root of the member's devices that come
// after a device, in the order of their keys, and whether more follow. A
// page holds roots until the next one would take it past budget bytes of
// envelopes, and always one. The zero key is before every device.
func (s *Store) RootsPage(member, after identity.Key, budget int) ([]RootRecord, bool, error) {
	rows, err := s.db.Query(`SELECT r.device, r.version, r.envelope FROM roots r
		JOIN (SELECT device, MAX(version) AS v FROM roots WHERE member = ? AND device > ? GROUP BY device) m
		ON r.device = m.device AND r.version = m.v WHERE r.member = ? ORDER BY r.device`, member[:], after[:], member[:])
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var out []RootRecord
	size := 0
	for rows.Next() {
		r := RootRecord{Member: member}
		var dev []byte
		if err := rows.Scan(&dev, &r.Version, &r.Envelope); err != nil {
			return nil, false, err
		}
		if len(out) > 0 && size+len(r.Envelope) > budget {
			return out, true, nil
		}
		copy(r.Device[:], dev)
		out = append(out, r)
		size += len(r.Envelope)
	}
	return out, false, rows.Err()
}

// ---- census ----

// CensusEntry is one complete share as the hub's collector records it.
type CensusEntry struct {
	StorageIndex   object.StorageIndex `cbor:"si" json:"si"`
	Number         uint8               `cbor:"n" json:"n"`
	Owner          identity.Key        `cbor:"owner" json:"owner"`
	Size           int64               `cbor:"size" json:"size"`
	K              uint8               `cbor:"k" json:"k"`
	N              uint8               `cbor:"nn" json:"nn"`
	DescriptorHash object.Hash         `cbor:"dhash" json:"dhash"`
}

// CensusKey names a share that went away. The owner is zero for a removal
// that a version before the wider key recorded.
type CensusKey struct {
	StorageIndex object.StorageIndex `cbor:"si" json:"si"`
	Number       uint8               `cbor:"n" json:"n"`
	Owner        identity.Key        `cbor:"owner" json:"owner"`
}

// TombstoneEntry is a tombstone the census reports.
type TombstoneEntry struct {
	StorageIndex   object.StorageIndex `cbor:"si" json:"si"`
	Owner          identity.Key        `cbor:"owner" json:"owner"`
	DescriptorHash object.Hash         `cbor:"dhash" json:"dhash"`
	Purged         bool                `cbor:"purged" json:"purged"`
}

// CensusDelta is what changed since a generation.
type CensusDelta struct {
	Since      uint64           `cbor:"since" json:"since"`
	Generation uint64           `cbor:"generation" json:"generation"`
	Added      []CensusEntry    `cbor:"added" json:"added"`
	Removed    []CensusKey      `cbor:"removed" json:"removed"`
	Tombstones []TombstoneEntry `cbor:"tombstones" json:"tombstones"`
}

// Census lists the complete shares that appeared and the shares that went
// away since a generation; since 0 is the whole store. Tombstones are
// always listed whole. It holds all of it at once: a caller that sends it
// on uses CensusPages.
func (s *Store) Census(since uint64) (*CensusDelta, error) {
	d := &CensusDelta{Since: since, Added: []CensusEntry{}, Removed: []CensusKey{}, Tombstones: []TombstoneEntry{}}
	g, err := s.CensusPages(since, 0, func(p *CensusDelta) error {
		d.Added = append(d.Added, p.Added...)
		d.Removed = append(d.Removed, p.Removed...)
		d.Tombstones = append(d.Tombstones, p.Tombstones...)
		return nil
	})
	d.Generation = g
	return d, err
}

// censusPage is how many entries CensusPages reads at a time when it is
// not told.
const censusPage = 400

// The census's two readings by generation, each from where the page
// before ended: a generation, and the row within it. For the shares the
// index on the generation is named: left to itself the planner takes the
// one on the state, reads every complete share and sorts them.
const (
	censusAdded = `SELECT si, n, owner, size, k, nn, dhash, gen, rowid FROM shares INDEXED BY shares_gen
		WHERE (gen, rowid) > (?, ?) AND state = 'complete' ORDER BY gen, rowid LIMIT ?`
	censusRemoved = `SELECT si, n, owner, gen, rowid FROM removed
		WHERE (gen, rowid) > (?, ?) ORDER BY gen, rowid LIMIT ?`
)

// CensusPages is the census since a generation, a page at a time: page is
// called with at most limit entries, in the order shares added, shares
// removed, tombstones, and at least once, with an empty page when nothing
// is to say. It returns the generation the census is of, which every page
// carries.
//
// Nothing is held between pages but where the last one ended, so a store
// of any size is told in the memory of one page, and the index is free
// between two pages for whoever stores or reads a share meanwhile. The
// generation is read first: what changes while the pages are read has a
// higher one and is in the census after this one, which starts from the
// generation returned here. A page may name such a change already, and
// the next census then names it again; a share listed here and removed
// meanwhile is named as removed there.
func (s *Store) CensusPages(since uint64, limit int, page func(*CensusDelta) error) (uint64, error) {
	if limit <= 0 {
		limit = censusPage
	}
	g, err := s.Generation()
	if err != nil {
		return 0, err
	}
	fresh := func() *CensusDelta {
		return &CensusDelta{Since: since, Generation: g, Added: []CensusEntry{}, Removed: []CensusKey{}, Tombstones: []TombstoneEntry{}}
	}
	cur, sent := fresh(), 0
	room := func() int { return limit - len(cur.Added) - len(cur.Removed) - len(cur.Tombstones) }
	// full hands the page on once it has no room left.
	full := func() error {
		if room() > 0 {
			return nil
		}
		err := page(cur)
		cur, sent = fresh(), sent+1
		return err
	}

	// Shares that became complete, in the order of their generation.
	gen, row := since, int64(math.MaxInt64)
	for {
		rows, err := s.db.Query(censusAdded, gen, row, room())
		if err != nil {
			return g, err
		}
		n := 0
		for rows.Next() {
			var e CensusEntry
			var si, owner, dhash []byte
			var num, k, nn int
			if err := rows.Scan(&si, &num, &owner, &e.Size, &k, &nn, &dhash, &gen, &row); err != nil {
				rows.Close()
				return g, err
			}
			copy(e.StorageIndex[:], si)
			copy(e.Owner[:], owner)
			copy(e.DescriptorHash[:], dhash)
			e.Number, e.K, e.N = uint8(num), uint8(k), uint8(nn)
			cur.Added = append(cur.Added, e)
			n++
		}
		if err := rows.Close(); err != nil {
			return g, err
		}
		if room() > 0 || n == 0 {
			break
		}
		if err := full(); err != nil {
			return g, err
		}
	}

	// Shares that went away. A whole census lists none: it says what is
	// held, and what it does not name is gone.
	gen, row = since, math.MaxInt64
	for since > 0 {
		if err := full(); err != nil {
			return g, err
		}
		rows, err := s.db.Query(censusRemoved, gen, row, room())
		if err != nil {
			return g, err
		}
		n := 0
		for rows.Next() {
			var k CensusKey
			var si, owner []byte
			var num int
			if err := rows.Scan(&si, &num, &owner, &gen, &row); err != nil {
				rows.Close()
				return g, err
			}
			copy(k.StorageIndex[:], si)
			copy(k.Owner[:], owner)
			k.Number = uint8(num)
			cur.Removed = append(cur.Removed, k)
			n++
		}
		if err := rows.Close(); err != nil {
			return g, err
		}
		if room() > 0 || n == 0 {
			break
		}
	}

	// Tombstones, all of them, in the order of their key.
	var owner, si []byte
	for first := true; ; first = false {
		if err := full(); err != nil {
			return g, err
		}
		q, args := `SELECT si, owner, dhash, purged IS NOT NULL FROM tombstones ORDER BY owner, si LIMIT ?`, []any{room()}
		if !first {
			q, args = `SELECT si, owner, dhash, purged IS NOT NULL FROM tombstones WHERE (owner, si) > (?, ?) ORDER BY owner, si LIMIT ?`, []any{owner, si, room()}
		}
		rows, err := s.db.Query(q, args...)
		if err != nil {
			return g, err
		}
		n := 0
		for rows.Next() {
			var t TombstoneEntry
			var dhash []byte
			if err := rows.Scan(&si, &owner, &dhash, &t.Purged); err != nil {
				rows.Close()
				return g, err
			}
			copy(t.StorageIndex[:], si)
			copy(t.Owner[:], owner)
			copy(t.DescriptorHash[:], dhash)
			cur.Tombstones = append(cur.Tombstones, t)
			n++
		}
		if err := rows.Close(); err != nil {
			return g, err
		}
		if room() > 0 || n == 0 {
			break
		}
	}
	if sent == 0 || room() < limit {
		return g, page(cur)
	}
	return g, nil
}

// ErrManyMissing is why DropMissing dropped nothing: so much of the index
// has no file that the disk is more likely the wrong one, or damaged, than
// the index wrong. Someone has to look.
var ErrManyMissing = errors.New("store: too many shares have no file; nothing dropped")

// missingMost is the part of the index DropMissing drops by itself: one
// row in four, and any number up to missingFew.
const (
	missingMost = 4
	missingFew  = 16
)

// DropMissing removes the index rows whose share file is not on the disk,
// complete or partial, and records each removal for the census: a row
// without a file is a share this server says it holds and cannot serve,
// which the hub counts and repair then never replaces. Only a file the
// disk says does not exist counts; a file that cannot be looked at for any
// other reason is left to the scrub. The marker is checked before and
// after the look, and nothing is dropped when more than a quarter of the
// index is missing: see ErrManyMissing.
//
// The index is read a page at a time, so the look takes the memory of one
// page whatever the store holds, and the index is free between two pages.
// The first pass only counts. A second one, which only a store with a
// file missing pays for, drops the rows, and no more of them than the
// first counted: what it was decided on.
func (s *Store) DropMissing(ctx context.Context) (checked, dropped int, err error) {
	if err := s.Available(); err != nil {
		return 0, 0, err
	}
	gone := 0
	if err := s.placedKeys(ctx, func(k placedKey) (bool, error) {
		checked++
		if s.absent(k) {
			gone++
		}
		return true, nil
	}); err != nil {
		return checked, 0, err
	}
	if gone == 0 {
		return checked, 0, nil
	}
	if gone > missingFew && gone*missingMost > checked {
		return checked, 0, fmt.Errorf("%w: %d of %d", ErrManyMissing, gone, checked)
	}
	if err := s.Available(); err != nil {
		return checked, 0, err
	}
	dropped, err = s.dropAbsent(ctx, gone)
	return checked, dropped, err
}

// absent says that the disk has no file for a share row.
func (s *Store) absent(k placedKey) bool {
	_, err := os.Lstat(s.sharePath(k.owner, k.si, k.n, k.place))
	return errors.Is(err, os.ErrNotExist)
}

// dropAbsent removes the rows whose file is not on the disk, at most as
// many as it is told: files that went missing after the count are the
// next look's, which measures them against the quarter first.
func (s *Store) dropAbsent(ctx context.Context, most int) (dropped int, err error) {
	err = s.placedKeys(ctx, func(k placedKey) (bool, error) {
		if !s.absent(k) {
			return true, nil
		}
		// A put writes its row and then its file under begin: with begin
		// held, a row without a file is not a put that has just started.
		s.begin.Lock()
		var err error
		if s.absent(k) {
			err = s.Remove(k.owner, k.si, k.n, "its file is not on the disk")
		} else {
			err = ErrNotFound
		}
		s.begin.Unlock()
		switch {
		case err == nil:
			dropped++
		case !errors.Is(err, ErrNotFound):
			return false, err
		}
		return dropped < most, nil
	})
	return dropped, err
}

// placedKey names one share row and where its file is.
type placedKey struct {
	shareKey
	place int
}

// placedPage is how many rows placedKeys reads at a time.
const placedPage = 1000

// placedKeys calls each with every share row, in the order of the key, a
// page at a time, until each says to stop. A row that comes or goes
// meanwhile is seen or not: the index is not held between two pages.
func (s *Store) placedKeys(ctx context.Context, each func(placedKey) (more bool, err error)) error {
	var after *placedKey
	page := make([]placedKey, 0, placedPage)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		q, args := `SELECT owner, si, n, place FROM shares ORDER BY owner, si, n LIMIT ?`, []any{placedPage}
		if after != nil {
			q = `SELECT owner, si, n, place FROM shares WHERE (owner, si, n) > (?, ?, ?) ORDER BY owner, si, n LIMIT ?`
			args = []any{after.owner[:], after.si[:], after.n, placedPage}
		}
		rows, err := s.db.Query(q, args...)
		if err != nil {
			return err
		}
		page = page[:0]
		for rows.Next() {
			var o, si []byte
			var k placedKey
			if err := rows.Scan(&o, &si, &k.n, &k.place); err != nil {
				rows.Close()
				return err
			}
			copy(k.owner[:], o)
			copy(k.si[:], si)
			page = append(page, k)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for _, k := range page {
			if err := ctx.Err(); err != nil {
				return err
			}
			more, err := each(k)
			if err != nil || !more {
				return err
			}
		}
		if len(page) < placedPage {
			return nil
		}
		last := page[len(page)-1]
		after = &last
	}
}

// Scrub re-reads up to limit complete shares, oldest verification first,
// checks every block against the signed hashes, removes a share that
// fails and reports it. The caller paces it: a full pass per month under
// 1% CPU is the RFC's budget.
func (s *Store) Scrub(ctx context.Context, limit int) (checked, failed int, err error) {
	todo, err := s.shareKeys(`SELECT owner, si, n FROM shares WHERE state = 'complete' ORDER BY verified ASC NULLS FIRST, created ASC LIMIT ?`, limit)
	if err != nil {
		return 0, 0, err
	}
	for _, k := range todo {
		if err := ctx.Err(); err != nil {
			return checked, failed, err
		}
		sh, err := s.OpenShare(k.owner, k.si, k.n)
		if err != nil {
			failed++
			s.scrubbed(0, 0, 1)
			_ = s.Remove(k.owner, k.si, k.n, "unreadable: "+err.Error())
			continue
		}
		verr := sh.Verify()
		sh.Close()
		checked++
		if verr != nil {
			failed++
			s.scrubbed(1, 1, 0)
			_ = s.Remove(k.owner, k.si, k.n, "integrity: "+verr.Error())
			continue
		}
		s.scrubbed(1, 0, 0)
		if _, err := s.db.Exec(`UPDATE shares SET verified = ? WHERE owner = ? AND si = ? AND n = ?`, s.now().Unix(), k.owner[:], k.si[:], k.n); err != nil {
			return checked, failed, err
		}
	}
	return checked, failed, nil
}

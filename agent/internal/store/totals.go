package store

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// What an owner holds, kept beside the shares instead of summed from them.
//
// A server is asked what an owner holds before every share it accepts, and
// what it holds in all at every heartbeat. Summed from the shares, each
// answer reads every row of the owner, or of the store: a put took longer
// the more the owner already had. The table held keeps the sums, one row
// per owner, encoding and state, and three triggers on shares keep it
// right: a row that comes, goes or changes its size, state, owner or
// encoding moves its count and its bytes in the same transaction.
//
// Triggers, and not statements beside each write, for two reasons. Every
// way a share row changes is covered, the ones written later too. And the
// triggers are part of the index, so a version of the agent from before
// them, back on this store after a rollback, keeps the sums right without
// knowing of them.
//
// One kind of statement they do not see: SQLite fires no delete trigger
// for a row that an INSERT OR REPLACE puts another in the place of. No
// statement here replaces a share row, and none may. Should the sums be
// wrong all the same, CheckHeld finds it within a day and counts again.

// metaHeld is the meta row that says held was built from the shares.
const metaHeld = "held"

// heldTriggers are the triggers that keep held, by name. A new row of held
// is made by a statement without a conflict clause: inside a trigger such a
// clause gives way to the one of the statement that fired it.
var heldTriggers = []struct{ name, body string }{
	{"shares_held_insert", `AFTER INSERT ON shares BEGIN
		INSERT INTO held (owner, k, nn, complete, shares, bytes)
			SELECT NEW.owner, NEW.k, NEW.nn, NEW.state = 'complete', 0, 0
			WHERE NOT EXISTS (SELECT 1 FROM held WHERE owner = NEW.owner AND k = NEW.k AND nn = NEW.nn AND complete = (NEW.state = 'complete'));
		UPDATE held SET shares = shares + 1, bytes = bytes + NEW.size
			WHERE owner = NEW.owner AND k = NEW.k AND nn = NEW.nn AND complete = (NEW.state = 'complete');
	END`},
	{"shares_held_delete", `AFTER DELETE ON shares BEGIN
		UPDATE held SET shares = shares - 1, bytes = bytes - OLD.size
			WHERE owner = OLD.owner AND k = OLD.k AND nn = OLD.nn AND complete = (OLD.state = 'complete');
		DELETE FROM held
			WHERE owner = OLD.owner AND k = OLD.k AND nn = OLD.nn AND complete = (OLD.state = 'complete') AND shares <= 0;
	END`},
	{"shares_held_update", `AFTER UPDATE OF owner, k, nn, size, state ON shares BEGIN
		UPDATE held SET shares = shares - 1, bytes = bytes - OLD.size
			WHERE owner = OLD.owner AND k = OLD.k AND nn = OLD.nn AND complete = (OLD.state = 'complete');
		DELETE FROM held
			WHERE owner = OLD.owner AND k = OLD.k AND nn = OLD.nn AND complete = (OLD.state = 'complete') AND shares <= 0;
		INSERT INTO held (owner, k, nn, complete, shares, bytes)
			SELECT NEW.owner, NEW.k, NEW.nn, NEW.state = 'complete', 0, 0
			WHERE NOT EXISTS (SELECT 1 FROM held WHERE owner = NEW.owner AND k = NEW.k AND nn = NEW.nn AND complete = (NEW.state = 'complete'));
		UPDATE held SET shares = shares + 1, bytes = bytes + NEW.size
			WHERE owner = NEW.owner AND k = NEW.k AND nn = NEW.nn AND complete = (NEW.state = 'complete');
	END`},
}

// recount is held as the shares say it.
const recount = `SELECT owner, k, nn, state = 'complete', COUNT(*), SUM(size) FROM shares GROUP BY 1, 2, 3, 4`

// establishHeld makes held and its triggers. It counts the shares once,
// the first time, and again whenever a trigger or the mark is missing:
// then something changed the shares that held did not see.
func (s *Store) establishHeld() error {
	if _, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS held (owner BLOB NOT NULL, k INTEGER NOT NULL, nn INTEGER NOT NULL,
		complete INTEGER NOT NULL, shares INTEGER NOT NULL, bytes INTEGER NOT NULL, PRIMARY KEY (owner, k, nn, complete)) WITHOUT ROWID`); err != nil {
		return err
	}
	var built, triggers int
	if err := s.db.QueryRow(`SELECT value FROM meta WHERE key = ?`, metaHeld).Scan(&built); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'trigger' AND tbl_name = 'shares'
		AND name IN ('shares_held_insert', 'shares_held_delete', 'shares_held_update')`).Scan(&triggers); err != nil {
		return err
	}
	if built != 0 && triggers == len(heldTriggers) {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	// The mark is taken down first. That is a write, so from here to the
	// commit no other process changes a share: the `storage` command
	// opens this index beside the agent.
	if _, err := tx.Exec(`INSERT OR REPLACE INTO meta (key, value) VALUES (?, 0)`, metaHeld); err != nil {
		return err
	}
	for _, t := range heldTriggers {
		if _, err := tx.Exec(`CREATE TRIGGER IF NOT EXISTS ` + t.name + ` ` + t.body); err != nil {
			return err
		}
	}
	if err := refill(tx); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE meta SET value = 1 WHERE key = ?`, metaHeld); err != nil {
		return err
	}
	return tx.Commit()
}

// refill makes held what the shares say.
func refill(tx *sql.Tx) error {
	if _, err := tx.Exec(`DELETE FROM held`); err != nil {
		return err
	}
	_, err := tx.Exec(`INSERT INTO held (owner, k, nn, complete, shares, bytes) ` + recount)
	return err
}

// CheckHeld counts the shares and compares the result with what held
// keeps, in one transaction, and makes held right where it differs. A
// difference is a fault of this package: it is reported, so that the
// caller can say so. It reads every row of the index, which is why it is
// not what a put calls: the agent runs it once a day.
func (s *Store) CheckHeld() (differed bool, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback() //nolint:errcheck
	// A write that changes nothing, first: the count and what it puts
	// right are then one step that no other process's write comes between.
	if _, err := tx.Exec(`UPDATE meta SET value = value WHERE key = ?`, metaHeld); err != nil {
		return false, err
	}
	var n int
	// Rows of one that the other has not, or has with other numbers.
	if err := tx.QueryRow(`SELECT COUNT(*) FROM (
		SELECT * FROM (` + recount + `) EXCEPT SELECT owner, k, nn, complete, shares, bytes FROM held
		UNION ALL
		SELECT * FROM (SELECT owner, k, nn, complete, shares, bytes FROM held EXCEPT ` + recount + `))`).Scan(&n); err != nil {
		return false, fmt.Errorf("store: index: %w", err)
	}
	if n == 0 {
		return false, nil
	}
	if err := refill(tx); err != nil {
		return true, err
	}
	return true, tx.Commit()
}

// Usage is the bytes accounted to an owner on this server, partial shares
// included so they cannot slip past a quota.
func (s *Store) Usage(owner identity.Key) (int64, error) {
	var total sql.NullInt64
	if err := s.db.QueryRow(`SELECT SUM(bytes) FROM held WHERE owner = ?`, owner[:]).Scan(&total); err != nil {
		return 0, err
	}
	return total.Int64, nil
}

// UsageExcluding is Usage without the shares under one encoding: during
// a transition servers account the old encoding at zero until the
// deadline, so a member near budget can convert first.
func (s *Store) UsageExcluding(owner identity.Key, k, n int) (int64, error) {
	var total sql.NullInt64
	if err := s.db.QueryRow(`SELECT SUM(bytes) FROM held WHERE owner = ? AND NOT (k = ? AND nn = ?)`, owner[:], k, n).Scan(&total); err != nil {
		return 0, err
	}
	return total.Int64, nil
}

// Totals is what the store holds: complete shares and their bytes.
func (s *Store) Totals() (shares int64, bytes int64, err error) {
	var n, b sql.NullInt64
	err = s.db.QueryRow(`SELECT SUM(shares), SUM(bytes) FROM held WHERE complete = 1`).Scan(&n, &b)
	return n.Int64, b.Int64, err
}

// CheckedDays is the days Checked counts over. The node reads every share
// back once in just under thirty days (storeTick paces it), and a share
// that is new is read before one that waits its turn: a count over thirty
// days would fall short on a node that keeps up, by what it restarted and
// by what it was given lately. Over forty, a node that keeps up has read
// all of it, and one that shows less is behind.
const CheckedDays = 40

// checkedEvery is how often Checked counts again. The count is in every
// heartbeat, and a heartbeat that changed is sent again to every hub: a
// figure that moved with each share read back would send one every ten
// minutes.
const checkedEvery = time.Hour

// checkedWithin counts the complete shares checked since a time: a range
// of the index on the state and the time of the check, and no row of the
// table.
const checkedWithin = `SELECT COUNT(*) FROM shares INDEXED BY shares_verified WHERE state = 'complete' AND verified >= ?`

// Checked is how many of the complete shares had their last integrity
// check within the last CheckedDays days, counted at most once in
// checkedEvery. The days are days of the clock, whatever day the store
// counts its waits by.
func (s *Store) Checked() (int64, error) {
	s.checkedMu.Lock()
	defer s.checkedMu.Unlock()
	now := s.now()
	if !s.checkedAt.IsZero() && now.Sub(s.checkedAt) >= 0 && now.Sub(s.checkedAt) < checkedEvery {
		return s.checked, nil
	}
	var n int64
	if err := s.db.QueryRow(checkedWithin, now.Add(-CheckedDays*24*time.Hour).Unix()).Scan(&n); err != nil {
		return 0, err
	}
	s.checked, s.checkedAt = n, now
	return n, nil
}

// verifiedSince reads the complete share checked longest ago.
const verifiedSince = `SELECT verified FROM shares INDEXED BY shares_verified WHERE state = 'complete' ORDER BY verified LIMIT 1`

// VerifiedSince is the oldest integrity check among the complete shares,
// so every share was read back since then; zero while any share has not
// been checked yet, and when the store is empty. It reads one entry of the
// index on the state and the time of the check, where a share never
// checked comes first.
func (s *Store) VerifiedSince() (time.Time, error) {
	var oldest sql.NullInt64
	err := s.db.QueryRow(verifiedSince).Scan(&oldest)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !oldest.Valid) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	return time.Unix(oldest.Int64, 0), nil
}

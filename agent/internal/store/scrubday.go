package store

import (
	"crypto/sha256"
	"database/sql"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// What the scrub did day by day, and what the store holds for each member:
// the two things a storage device can state of itself to a hub that asks.
// Both are counts, sizes and hashes; a storage index is in a hash and
// nowhere else.

// dayOf is the day, UTC, a moment belongs to, as the table names it.
func dayOf(t time.Time) string { return t.UTC().Format("2006-01-02") }

// scrubDaysKept is how long a day's counts are kept.
const scrubDaysKept = 100 * 24 * time.Hour

// scrubbed adds to today's counts: shares read again, of them the ones
// that did not match the hashes their owner signed, and shares that could
// not be read at all. A count that cannot be written is one the day's
// statement is short of; the scrub itself goes on.
func (s *Store) scrubbed(checked, failed, unreadable int) {
	_, err := s.db.Exec(`INSERT INTO scrub_days (day, checked, failed, unreadable) VALUES (?, ?, ?, ?)
		ON CONFLICT (day) DO UPDATE SET checked = checked + excluded.checked, failed = failed + excluded.failed, unreadable = unreadable + excluded.unreadable`,
		dayOf(s.now()), checked, failed, unreadable)
	if err != nil {
		s.log.Warn("the scrub's count of the day was not written", "err", err)
	}
}

// ScrubDay is one day, UTC, of a store: what the scrub did on it, and
// what the store held when the day was closed, which is the first time
// the store was looked at after the day ended.
type ScrubDay struct {
	Day        string
	Shares     int64 // complete shares held
	Bytes      int64
	Checked    int64 // shares read again, every block against the hashes the owner signed
	Failed     int64 // of those, the ones that did not match, and were removed
	Unreadable int64 // shares that could not be read, and were removed
	// AllSince is since when every share held was checked at least once;
	// zero while one never was, and for an empty store.
	AllSince time.Time
}

// CloseDays closes the days that have ended: each gets what the store
// holds now, and is answered once, oldest first. A day is one the scrub
// ran on, which is every day a device that holds shares was running: a
// day it was not running on has no counts, and is not made up.
func (s *Store) CloseDays() ([]ScrubDay, error) {
	now := s.now()
	today := dayOf(now)
	shares, bytes, err := s.Totals()
	if err != nil {
		return nil, err
	}
	since, err := s.VerifiedSince()
	if err != nil {
		return nil, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck
	var all sql.NullInt64
	if !since.IsZero() {
		all = sql.NullInt64{Int64: since.Unix(), Valid: true}
	}
	rows, err := tx.Query(`SELECT day, checked, failed, unreadable FROM scrub_days WHERE closed = 0 AND day < ? ORDER BY day`, today)
	if err != nil {
		return nil, err
	}
	var out []ScrubDay
	for rows.Next() {
		d := ScrubDay{Shares: shares, Bytes: bytes, AllSince: since}
		if err := rows.Scan(&d.Day, &d.Checked, &d.Failed, &d.Unreadable); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`UPDATE scrub_days SET closed = 1, shares = ?, bytes = ?, all_since = ? WHERE closed = 0 AND day < ?`, shares, bytes, all, today); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`DELETE FROM scrub_days WHERE day < ?`, dayOf(now.Add(-scrubDaysKept))); err != nil {
		return nil, err
	}
	return out, tx.Commit()
}

// OwnerInventory is what a store holds for one member: how many complete
// shares, their bytes, and a hash over the list of them.
type OwnerInventory struct {
	Owner  identity.Key
	Shares int64
	Bytes  int64
	// List is the SHA-256 over the member's shares in the order of
	// storage index and share number, each as the 16 bytes of the index,
	// one byte of the number and the 32 bytes of the descriptor hash.
	// Whoever holds the same list makes the same hash; nobody learns an
	// index from it.
	List [32]byte
}

// Inventory is what the store holds, member by member in the order of
// their keys, with the generation of its list of shares, the one its
// share census counts.
func (s *Store) Inventory() (generation uint64, owners []OwnerInventory, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, nil, err
	}
	defer tx.Rollback() //nolint:errcheck
	if err := tx.QueryRow(`SELECT value FROM meta WHERE key = 'gen'`).Scan(&generation); err != nil {
		return 0, nil, err
	}
	rows, err := tx.Query(`SELECT owner, si, n, dhash, size FROM shares WHERE state = 'complete' ORDER BY owner, si, n`)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	var cur *OwnerInventory
	h := sha256.New()
	end := func() {
		if cur != nil {
			copy(cur.List[:], h.Sum(nil))
			owners = append(owners, *cur)
		}
	}
	for rows.Next() {
		var owner, si, dhash []byte
		var n int
		var size int64
		if err := rows.Scan(&owner, &si, &n, &dhash, &size); err != nil {
			return 0, nil, err
		}
		var key identity.Key
		copy(key[:], owner)
		if cur == nil || cur.Owner != key {
			end()
			cur = &OwnerInventory{Owner: key}
			h.Reset()
		}
		cur.Shares++
		cur.Bytes += size
		h.Write(si)
		h.Write([]byte{byte(n)})
		h.Write(dhash)
	}
	end()
	return generation, owners, rows.Err()
}

package store

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// The retention lock: while the manifest sets `network.retention_lock`, a
// store drops nothing in less than its days, whoever asks. It is the four
// rules a store already has, each with the lock's days in the place of a
// shorter time:
//
//   - an object its owner deleted goes after the lock's days, not after
//     TombstoneWindow (PurgeTombstones), and the owner can take the
//     deletion back all that time;
//   - the data of a member who left or was removed goes after the lock's
//     days, whatever shorter grace the manifest names (ApplyMembership);
//   - a surplus share is given up only on the word of storage devices this
//     store has seen on the list for the lock's days (ListedFor);
//   - beside the newest roots of a device, the newest root of each day is
//     kept for the lock's days (PutRoot).
//
// A lock that is set, or raised, is enforced at once, also for what was
// already waiting to be dropped. A weaker one, or none, is enforced only
// once the days of the lock in force have run on this store's clock from
// when the store first saw it asked: whoever signs the manifest can ask
// for less, and then waits as long as the data was promised. What the
// store enforces and what it waits for are in its index, beside the
// shares, so a restart or an update of the agent changes nothing.
//
// What a store does of its own accord is outside the lock: a share that
// fails its check, an upload never finished.

// Lock is the retention lock a store enforces.
type Lock struct {
	Days  int       // what is enforced; 0 is no lock
	Since time.Time // since when, on this store's clock; zero when no lock was ever set
	// A weaker lock, or none, that was asked for and waits.
	Waiting  bool
	NextDays int       // what is enforced from NextAt; 0 is no lock
	NextAt   time.Time // when, on this store's clock
	// Day is how long the store takes a day to be: 24 hours, except on a
	// device started for a trial (Config.Day).
	Day time.Duration
}

// Span is the lock's days as a time on the store's clock; zero without a
// lock.
func (l Lock) Span() time.Duration { return time.Duration(l.Days) * l.Day }

func (l Lock) withDay(day time.Duration) Lock { l.Day = day; return l }

// DeletedKept is how long a store keeps an object after its owner deleted
// it: the tombstone window, or the lock's days when they are more.
func (l Lock) DeletedKept() time.Duration {
	return max(scale(TombstoneWindow, l.Day), l.Span())
}

// scale is a time counted in days of 24 hours, as a store whose day is
// day long counts it.
func scale(d, day time.Duration) time.Duration {
	if day == 24*time.Hour || day <= 0 {
		return d
	}
	return time.Duration(float64(d) / float64(24*time.Hour) * float64(day))
}

// establishDay settles the day this store counts by (Config.Day). Given
// none, it is the day the index holds. Given one, it is kept in the index
// from then on, and a day shorter than the one held is refused: a store
// that has counted in days of 24 hours cannot be made to count in minutes
// by starting its agent with another flag, which would drop early what it
// keeps. A longer day only makes every wait longer, and is taken.
func (s *Store) establishDay(day time.Duration) error {
	held, found, err := readLock(s.db)
	if err != nil {
		return err
	}
	switch {
	case day <= 0:
		if found {
			s.day = held.Day
		}
		return nil
	case found && day < held.Day:
		return fmt.Errorf("%w: this one counts a day as %s and was asked for %s", ErrDay, held.Day, day)
	}
	s.day = day
	if found && held.Day == day {
		return nil
	}
	_, err = s.db.Exec(`INSERT INTO retention (id, days, day_ms) VALUES (1, 0, ?) ON CONFLICT (id) DO UPDATE SET day_ms = excluded.day_ms`, day.Milliseconds())
	return err
}

// span is a time counted in days of 24 hours, on this store's clock.
func (s *Store) span(d time.Duration) time.Duration { return scale(d, s.day) }

// queryer is the index, or a transaction on it.
type queryer interface {
	QueryRow(query string, args ...any) *sql.Row
}

// readLock is the lock as the index holds it. found is false for an index
// that never noted one.
func readLock(q queryer) (l Lock, found bool, err error) {
	var since, nextDays, nextAt sql.NullInt64
	var dayMS int64
	err = q.QueryRow(`SELECT days, since, next_days, next_at, day_ms FROM retention WHERE id = 1`).Scan(&l.Days, &since, &nextDays, &nextAt, &dayMS)
	if errors.Is(err, sql.ErrNoRows) {
		return Lock{}, false, nil
	}
	if err != nil {
		return Lock{}, false, err
	}
	if since.Valid {
		l.Since = time.Unix(since.Int64, 0)
	}
	if nextDays.Valid && nextAt.Valid {
		l.Waiting, l.NextDays, l.NextAt = true, int(nextDays.Int64), time.Unix(nextAt.Int64, 0)
	}
	l.Day = time.Duration(dayMS) * time.Millisecond
	return l, true, nil
}

// Lock is the retention lock as the index holds it: what the agent that
// serves this store last noted, with the day the store counts by.
func (s *Store) Lock() (Lock, error) {
	l, _, err := readLock(s.db)
	return l.withDay(s.day), err
}

// enforced is the lock the rules of this store go by: what the index
// holds, counted in this store's own days.
func (s *Store) enforced(q queryer) (Lock, error) {
	l, _, err := readLock(q)
	return l.withDay(s.day), err
}

// ApplyLock tells the store what the manifest in force asks: the retention
// lock's days, or 0 for none. It is called with every manifest this node
// follows, and at every tick of the maintenance; not with no manifest in
// hand, which asks for nothing. More days than the store enforces are
// enforced from now. Fewer start a wait of the days in force, kept in the
// index, and are enforced once it has run and the manifest still asks for
// them; a manifest that asks again for what is enforced ends the wait,
// and one that asks for yet another weaker value starts it again. It
// returns the lock after that.
func (s *Store) ApplyLock(want int) (Lock, error) {
	if want < 0 {
		want = 0
	}
	tx, err := s.db.Begin()
	if err != nil {
		return Lock{}, err
	}
	defer tx.Rollback() //nolint:errcheck
	cur, found, err := readLock(tx)
	if err != nil {
		return Lock{}, err
	}
	now := time.Unix(s.now().Unix(), 0) // the index keeps whole seconds
	next := cur
	next.Day = s.day
	event := ""
	switch {
	case want > cur.Days:
		next.Days, next.Since = want, now
		next.Waiting, next.NextDays, next.NextAt = false, 0, time.Time{}
		event = "retention lock set: nothing is dropped in less than its days"
		if cur.Days > 0 {
			event = "retention lock raised"
		}
	case want == cur.Days:
		if cur.Waiting {
			event = "the manifest asks again for the retention lock in force: the weaker one no longer waits"
		}
		next.Waiting, next.NextDays, next.NextAt = false, 0, time.Time{}
	case !cur.Waiting || cur.NextDays != want:
		// Weaker than what is enforced, and not what was waiting: the wait
		// is the days in force, from now.
		next.Waiting, next.NextDays, next.NextAt = true, want, now.Add(cur.withDay(s.day).Span())
		event = "the manifest asks for a weaker retention lock: it waits for the days of the one in force"
	case !now.Before(cur.NextAt):
		next.Days, next.Since = want, now
		next.Waiting, next.NextDays, next.NextAt = false, 0, time.Time{}
		event = "the weaker retention lock has waited its time and is in force"
	}
	if found && next == cur {
		return cur, nil
	}
	var since, nextDays, nextAt any
	if !next.Since.IsZero() {
		since = next.Since.Unix()
	}
	if next.Waiting {
		nextDays, nextAt = next.NextDays, next.NextAt.Unix()
	}
	if _, err := tx.Exec(`INSERT INTO retention (id, days, since, next_days, next_at, day_ms) VALUES (1, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET days = excluded.days, since = excluded.since, next_days = excluded.next_days, next_at = excluded.next_at, day_ms = excluded.day_ms`,
		next.Days, since, nextDays, nextAt, s.day.Milliseconds()); err != nil {
		return Lock{}, err
	}
	if err := tx.Commit(); err != nil {
		return Lock{}, err
	}
	if event != "" {
		args := []any{"days", next.Days, "was", cur.Days}
		if next.Waiting {
			args = append(args, "waiting", next.NextDays, "from", next.NextAt.UTC().Format(time.RFC3339))
		}
		s.log.Info(event, args...)
	}
	return next, nil
}

// Held is what a store still holds only because the time to drop it has
// not come.
type Held struct {
	Deleted      int       // objects their owners deleted, not dropped yet
	DeletedFirst time.Time // when the oldest of those deletions was ordered
	Gone         int       // members leaving or no longer listed whose data is still here
	GoneFirst    time.Time // when the first of them was noted
	Roots        int       // roots held, of every device
}

// Held counts what waits to be dropped.
func (s *Store) Held() (Held, error) {
	var h Held
	var first sql.NullInt64
	if err := s.db.QueryRow(`SELECT COUNT(*), MIN(created) FROM tombstones WHERE purged IS NULL`).Scan(&h.Deleted, &first); err != nil {
		return h, err
	}
	if first.Valid {
		h.DeletedFirst = time.Unix(first.Int64, 0)
	}
	first = sql.NullInt64{}
	if err := s.db.QueryRow(`SELECT COUNT(*), MIN(since) FROM missing`).Scan(&h.Gone, &first); err != nil {
		return h, err
	}
	if first.Valid {
		h.GoneFirst = time.Unix(first.Int64, 0)
	}
	err := s.db.QueryRow(`SELECT COUNT(*) FROM roots`).Scan(&h.Roots)
	return h, err
}

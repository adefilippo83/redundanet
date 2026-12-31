package store

import (
	"database/sql"
	"errors"
	"time"
)

// The grace period: how long a store keeps the data of a member who left
// or was removed. The manifest names it (network.grace_days), and whoever
// signs the manifest can name another. So a store goes by the grace it
// has in force, which it keeps in its index, and that only lengthens at
// once:
//
//   - a longer grace is in force from the moment the store sees it;
//   - a shorter one is in force only once the days of the grace in force
//     have run on this store's clock from when the store first saw it
//     asked, and the manifest still asks for it;
//   - a member is kept for the grace that was in force when the store
//     noted them missing, or for the grace in force now when that is
//     longer.
//
// A member is therefore never dropped sooner than the grace their data
// was stored under, whatever a later manifest says. It is the rule of the
// retention lock (lock.go), which still stands above it: under a lock
// with more days than the grace, the lock's days are the grace.

// DefaultGrace is the grace of a store that was never told one: the
// manifest's own default.
const DefaultGrace = 30 * 24 * time.Hour

// Grace is the grace period a store goes by.
type Grace struct {
	Span time.Duration // what is in force, in days of 24 hours
	// A shorter grace that was asked for and waits.
	Waiting bool
	Next    time.Duration // what is in force from NextAt
	NextAt  time.Time     // when, on this store's clock
}

// readGrace is the grace as the index holds it. found is false for an
// index that never noted one.
func readGrace(q queryer) (g Grace, found bool, err error) {
	var span int64
	var next, nextAt sql.NullInt64
	err = q.QueryRow(`SELECT span, next, next_at FROM grace WHERE id = 1`).Scan(&span, &next, &nextAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Grace{Span: DefaultGrace}, false, nil
	}
	if err != nil {
		return Grace{}, false, err
	}
	g.Span = time.Duration(span) * time.Second
	if next.Valid && nextAt.Valid {
		g.Waiting, g.Next, g.NextAt = true, time.Duration(next.Int64)*time.Second, time.Unix(nextAt.Int64, 0)
	}
	return g, true, nil
}

// Grace is the grace period as the index holds it: what the agent that
// serves this store last noted.
func (s *Store) Grace() (Grace, error) {
	g, _, err := readGrace(s.db)
	return g, err
}

// ApplyGrace tells the store the grace the manifest in force names, in
// days of 24 hours. It is called with every manifest this node follows,
// at every tick of the maintenance; not with no manifest in hand, which
// asks for nothing. The first grace a store is told is in force, and so
// is a longer one, from now. A shorter one starts a wait of the grace in
// force, kept in the index, and is in force once that has run and the
// manifest still asks for it; a manifest that asks again for what is in
// force ends the wait, and one that asks for yet another shorter value
// starts it again. It returns the grace after that.
func (s *Store) ApplyGrace(want time.Duration) (Grace, error) {
	want = want.Truncate(time.Second) // the index keeps whole seconds
	if want <= 0 {
		return s.Grace()
	}
	tx, err := s.db.Begin()
	if err != nil {
		return Grace{}, err
	}
	defer tx.Rollback() //nolint:errcheck
	cur, found, err := readGrace(tx)
	if err != nil {
		return Grace{}, err
	}
	now := time.Unix(s.now().Unix(), 0)
	next := cur
	event := ""
	switch {
	case !found:
		next = Grace{Span: want}
	case want > cur.Span:
		next = Grace{Span: want}
		event = "the manifest names a longer grace: it is in force"
	case want == cur.Span:
		if cur.Waiting {
			event = "the manifest names again the grace in force: the shorter one no longer waits"
		}
		next = Grace{Span: cur.Span}
	case !cur.Waiting || cur.Next != want:
		// Shorter than what is in force, and not what was waiting: the
		// wait is the grace in force, from now.
		next.Waiting, next.Next, next.NextAt = true, want, now.Add(s.span(cur.Span))
		event = "the manifest names a shorter grace: it waits for the days of the one in force"
	case !now.Before(cur.NextAt):
		next = Grace{Span: want}
		event = "the shorter grace has waited its time and is in force"
	}
	if found && next == cur {
		return cur, nil
	}
	var after, at any
	if next.Waiting {
		after, at = int64(next.Next/time.Second), next.NextAt.Unix()
	}
	if _, err := tx.Exec(`INSERT INTO grace (id, span, next, next_at) VALUES (1, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET span = excluded.span, next = excluded.next, next_at = excluded.next_at`,
		int64(next.Span/time.Second), after, at); err != nil {
		return Grace{}, err
	}
	if err := tx.Commit(); err != nil {
		return Grace{}, err
	}
	if event != "" {
		args := []any{"grace", next.Span, "was", cur.Span}
		if next.Waiting {
			args = append(args, "waiting", next.Next, "from", next.NextAt.UTC().Format(time.RFC3339))
		}
		s.log.Info(event, args...)
	}
	return next, nil
}

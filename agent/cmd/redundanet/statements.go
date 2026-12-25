package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/jobs"
	"github.com/adefilippo83/redundanet/agent/internal/statement"
	"github.com/adefilippo83/redundanet/agent/internal/store"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// statementHooks is what the transport asks and tells about statements.
// When the channel to a hub that takes statements comes up, the hub's
// welcome says which kinds it takes and how far this device's went: that
// is noted, so that a number is not signed twice, and what the hub has
// not acknowledged is what it is sent. What a hub says it has kept is
// dropped from what waits.
func statementHooks(out *statement.Outbox, log *slog.Logger) (send func(held map[string]uint64) [][]byte, acked func(wire.StatementAck)) {
	send = func(held map[string]uint64) [][]byte {
		if err := out.Held(held); err != nil {
			log.Warn("statements: what the hub holds was not noted", "err", err)
		}
		return out.Pending(held, time.Now())
	}
	acked = func(a wire.StatementAck) {
		if err := out.Ack(a.Kind, a.Seq); err != nil {
			log.Warn("statements: an acknowledgement was not noted", "err", err)
		}
	}
	return send, acked
}

// restoreTestStatement signs what a restore test found, for a hub that
// asked for such statements, and keeps it until a hub says it has it. It
// answers the statement as it is sent, or nothing when no hub asked. What
// goes in is counts, sizes and times: the paths of files that failed stay
// with the test's record on the device. A test that walks says how far
// the walk is; one that took a sample of a snapshot leaves that out.
func restoreTestStatement(out *statement.Outbox, dev *identity.DeviceKey, cert *identity.SignedCertificate, t jobs.Tested) ([]byte, error) {
	if !out.Wanted(statement.KindRestoreTest) {
		return nil, nil
	}
	v := t.V
	return out.Add(statement.KindRestoreTest, v.At, func(seq uint64) ([]byte, error) {
		st := statement.RestoreTest{
			Head: statement.Head{Seq: seq, At: v.At}, SnapshotAt: v.SnapshotAt, Sets: t.Sets, SetsTested: t.SetsTested, Files: t.Files, Bytes: t.Bytes,
			Sampled: v.Sampled, Read: v.Verified, ReadBytes: v.Bytes, Compared: v.Compared, Failed: len(v.Failed)}
		if w := t.Walk; w != nil {
			st.CycleSince, st.CycleFiles, st.CycleBytes, st.CycleDays = w.Since, w.DoneFiles, w.DoneBytes, w.Days
		}
		s, err := statement.SignRestoreTest(dev, cert, st)
		if err != nil {
			return nil, err
		}
		return s.Encode()
	})
}

// backupStatement signs what a run of a backup set did, for a hub that
// asked for such statements, and keeps it until a hub says it has it. It
// answers the statement as it is sent, or nothing when no hub asked. What
// goes in is times, counts and sizes: not the set's name, not a folder,
// not why a file was skipped. A run that failed is signed too: that a
// backup was tried and did not end well is as much to know as that one
// did.
func backupStatement(out *statement.Outbox, dev *identity.DeviceKey, cert *identity.SignedCertificate, ran jobs.Ran) ([]byte, error) {
	if !out.Wanted(statement.KindBackup) {
		return nil, nil
	}
	return out.Add(statement.KindBackup, ran.At, func(seq uint64) ([]byte, error) {
		st := statement.Backup{Head: statement.Head{Seq: seq, At: ran.At}, Started: ran.Started, Sets: ran.Sets, Oldest: ran.Oldest, Partial: ran.Partial, Failed: ran.Failed}
		if r := ran.Result; r != nil {
			st.Files, st.Bytes, st.Uploaded, st.Skipped = r.Snapshot.Files, r.Snapshot.Bytes, r.Snapshot.Uploaded, r.Snapshot.Skipped
		}
		s, err := statement.SignBackup(dev, cert, st)
		if err != nil {
			return nil, err
		}
		return s.Encode()
	})
}

// signedStatement is a statement as it is sent, with its kind.
type signedStatement struct {
	kind   string
	signed []byte
}

// holds is what a storage device's store says it holds.
type holds interface {
	Inventory() (generation uint64, owners []store.OwnerInventory, err error)
}

// A statement travels in one frame of the hub's channel. An inventory
// grows with the members a device holds shares of, about ninety bytes
// each: one too long to travel is not signed.
const statementMost = wire.MaxFrame - 1024

// storageStatements signs what a storage device says of the days its
// scrub closed, for a hub that asked: the scrub of each day, oldest
// first, and what the store holds, once, for the last of them. Each is
// kept until a hub says it has it. A kind no hub asked for is not signed.
func storageStatements(out *statement.Outbox, dev *identity.DeviceKey, cert *identity.SignedCertificate, st holds, days []store.ScrubDay, now time.Time) ([]signedStatement, error) {
	var signed []signedStatement
	var failed error
	if out.Wanted(statement.KindScrub) {
		for _, d := range days {
			b, err := out.Add(statement.KindScrub, now, func(seq uint64) ([]byte, error) {
				s, err := statement.SignScrub(dev, cert, statement.Scrub{Head: statement.Head{Seq: seq, At: now}, Day: d.Day,
					Shares: d.Shares, Bytes: d.Bytes, Checked: d.Checked, Failed: d.Failed, Unreadable: d.Unreadable, AllSince: d.AllSince})
				if err != nil {
					return nil, err
				}
				return s.Encode()
			})
			if err != nil {
				failed = errors.Join(failed, fmt.Errorf("the scrub of %s: %w", d.Day, err))
				continue
			}
			signed = append(signed, signedStatement{statement.KindScrub, b})
		}
	}
	if len(days) > 0 && out.Wanted(statement.KindInventory) {
		generation, owners, err := st.Inventory()
		if err != nil {
			return signed, errors.Join(failed, fmt.Errorf("the inventory: %w", err))
		}
		inv := statement.Inventory{Head: statement.Head{At: now}, Day: days[len(days)-1].Day, Generation: generation}
		for _, o := range owners {
			inv.Owners = append(inv.Owners, statement.InventoryOwner{Member: o.Owner, Shares: o.Shares, Bytes: o.Bytes, List: o.List[:]})
		}
		b, err := out.Add(statement.KindInventory, now, func(seq uint64) ([]byte, error) {
			inv.Seq = seq
			s, err := statement.SignInventory(dev, cert, inv)
			if err != nil {
				return nil, err
			}
			b, err := s.Encode()
			if err == nil && len(b) > statementMost {
				return nil, fmt.Errorf("it is %d bytes for %d members, and a statement travels in %d", len(b), len(owners), statementMost)
			}
			return b, err
		})
		if err != nil {
			return signed, errors.Join(failed, fmt.Errorf("the inventory: %w", err))
		}
		signed = append(signed, signedStatement{statement.KindInventory, b})
	}
	return signed, failed
}

// retentionStatement signs what retention lock a storage device enforces,
// for a hub that asked for such statements, and keeps it until a hub says
// it has it. It answers the statement as it is sent, or nothing when no
// hub asked. What goes in is the store's own word and nothing the
// manifest says: the days it enforces and since when, a weaker lock that
// waits with the moment it comes into force, and how long the store takes
// a day to be, which on a device started for a trial is not 24 hours.
func retentionStatement(out *statement.Outbox, dev *identity.DeviceKey, cert *identity.SignedCertificate, l store.Lock, now time.Time) ([]byte, error) {
	if !out.Wanted(statement.KindRetention) {
		return nil, nil
	}
	return out.Add(statement.KindRetention, now, func(seq uint64) ([]byte, error) {
		st := statement.Retention{Head: statement.Head{Seq: seq, At: now}, Days: l.Days, Since: l.Since, DaySeconds: int64(l.Day / time.Second)}
		if l.Waiting {
			st.NextDays, st.NextAt = l.NextDays, l.NextAt
		}
		s, err := statement.SignRetention(dev, cert, st)
		if err != nil {
			return nil, err
		}
		return s.Encode()
	})
}

// lockLooks is how often a storage device looks whether it has said its
// retention lock on this day: a look costs nothing, and the first one
// after a start comes once a hub has had the time to ask.
const lockLooks = time.Minute

// onceADay is when a storage device says what retention lock it
// enforces: at its first look of every day, UTC, so also at the first
// look after a start, since what it said before is not kept, and at a
// look that finds another lock than the one it said last, so that a
// change is not a day late. A look at which nothing was said, because
// no hub asked yet or the store did not answer, is made again at the
// next.
type onceADay struct {
	said string     // the day, UTC, of what was said last
	lock store.Lock // and what it was
}

// sameLock says whether two answers of a store are one lock: what is
// enforced and since when, what waits and from when, and the day they
// are counted by.
func sameLock(a, b store.Lock) bool {
	return a.Days == b.Days && a.Since.Equal(b.Since) && a.Waiting == b.Waiting && a.NextDays == b.NextDays && a.NextAt.Equal(b.NextAt) && a.Day == b.Day
}

// look has state say the lock, unless that lock was said on the day of
// now already; state answers whether it was said.
func (o *onceADay) look(now time.Time, l store.Lock, state func(time.Time, store.Lock) bool) {
	day := now.UTC().Format("2006-01-02")
	if day == o.said && sameLock(l, o.lock) {
		return
	}
	if state(now, l) {
		o.said, o.lock = day, l
	}
}

// retentionStatements looks, every so often, whether the statement of
// the retention lock is due. lock answers the store's lock, or that
// there is nothing to say at this look; state signs and sends it.
func retentionStatements(ctx context.Context, every time.Duration, lock func() (store.Lock, bool), state func(time.Time, store.Lock) bool) {
	t := time.NewTicker(every)
	defer t.Stop()
	var once onceADay
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			if l, is := lock(); is {
				once.look(now, l, state)
			}
		}
	}
}

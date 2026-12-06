package main

import (
	"log/slog"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/restore"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
	"github.com/adefilippo83/redundanet/agent/internal/statement"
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
// goes in is counts, sizes and two times: the paths of files that failed
// stay with the test's record on the device.
func restoreTestStatement(out *statement.Outbox, dev *identity.DeviceKey, cert *identity.SignedCertificate,
	v *restore.Verification, snap *snapshot.Snapshot, sets, tested int) ([]byte, error) {
	if !out.Wanted(statement.KindRestoreTest) {
		return nil, nil
	}
	return out.Add(statement.KindRestoreTest, v.At, func(seq uint64) ([]byte, error) {
		s, err := statement.SignRestoreTest(dev, cert, statement.RestoreTest{
			Head: statement.Head{Seq: seq, At: v.At}, SnapshotAt: snap.Started, Sets: sets, SetsTested: tested, Files: snap.Files, Bytes: snap.Bytes,
			Sampled: v.Sampled, Read: v.Verified, ReadBytes: v.Bytes, Compared: v.Compared, Failed: len(v.Failed)})
		if err != nil {
			return nil, err
		}
		return s.Encode()
	})
}

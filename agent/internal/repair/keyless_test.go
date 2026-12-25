package repair

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/shareproto"
	"github.com/adefilippo83/redundanet/agent/internal/transport"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// A grid whose storage nodes hold no key (RFC 0006) does a storage
// node's work: each node has a store, the storage protocol's server and
// a repair worker, and no engine and no secret of its member. An owner's
// computer stores an object on them, one of them its own member's node. A
// node dies, the hub issues a task, and a node that is left regenerates
// the share and places it, with the hub's task and nothing of the owner.
// The computer reads its object back through the repaired share.
func TestAGridOfNodesWithoutTheKeyRepairs(t *testing.T) {
	restore := transport.SetCensusTiming(500*time.Millisecond, 200*time.Millisecond)
	defer restore()
	g, members := newGridOf(t, identity.RoleStorage, identity.RoleKeyless)
	for _, m := range members {
		if !m.cert.Keyless() {
			t.Fatal("a node of this grid is not held to be without the key")
		}
	}
	ctx, cancel := context.WithTimeout(g.ctx, 2*time.Minute)
	defer cancel()

	e := g.laptop(members[0])
	data := pattern(2*object.DefaultSegmentSize+777, 1)
	rc, err := e.Put(ctx, bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	si := rc.Key.StorageIndex()
	eventually(t, 30*time.Second, "the placement table to show the object placed", func() bool {
		o, ok := g.object(si)
		return ok && o.Placed && o.Spread == 3
	})

	var victim *node
	var lost uint8
	o, _ := g.object(si)
	for dev, shares := range o.Holders {
		if dev == members[2].dev.ID() {
			victim, lost = g.nodes[dev], shares[0]
		}
	}
	g.stopNode(victim)
	g.advance(73 * time.Hour)
	eventually(t, 20*time.Second, "the dead node's share to stop counting", func() bool {
		o, ok := g.object(si)
		return ok && o.Spread == 2 && o.Need == "repair" && len(o.Missing) == 1 && o.Missing[0] == lost
	})
	g.col.Schedule(ctx)
	if st := g.col.Status(); st.Grid.RepairRunning != 1 {
		t.Fatalf("no task issued: %+v", st.Grid)
	}
	eventually(t, 30*time.Second, "the object to be fully placed again", func() bool {
		o, ok := g.object(si)
		return ok && o.Placed && len(o.Shares) == 3
	})
	g.col.Schedule(ctx)
	st := g.col.Status()
	if st.Grid.RepairRunning != 0 || st.Grid.RepairDone != 1 || st.Grid.RepairFailed != 0 {
		t.Fatalf("after repair: %+v", st.Grid)
	}
	var out bytes.Buffer
	if err := e.Get(ctx, rc, &out, nil); err != nil || !bytes.Equal(out.Bytes(), data) {
		t.Fatalf("get after repair: %v", err)
	}
	h, err := e.Check(ctx, rc)
	if err != nil || !h.Placed || len(h.Shares) != 3 {
		t.Fatalf("check after repair: %+v %v", h, err)
	}
}

// The node of the owner's own member is a repair worker like another: it
// regenerates a share of its member's object and stores it on another
// member's node, which takes it for the hub's task and not for the
// member the node is of. The same share, from the same node with no
// task, is refused there.
func TestANodeWithoutTheKeyStoresItsMembersObjectWithATask(t *testing.T) {
	restore := transport.SetCensusTiming(500*time.Millisecond, 200*time.Millisecond)
	defer restore()
	g, members := newGridOf(t, identity.RoleStorage, identity.RoleKeyless)
	ctx, cancel := context.WithTimeout(g.ctx, time.Minute)
	defer cancel()
	e := g.laptop(members[0])
	data := pattern(object.DefaultSegmentSize+5, 2)
	rc, err := e.Put(ctx, bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	si := rc.Key.StorageIndex()
	eventually(t, 30*time.Second, "the object placed", func() bool { o, ok := g.object(si); return ok && o.Placed })
	o, _ := g.object(si)
	own, other := g.nodes[members[0].dev.ID()], g.nodes[members[1].dev.ID()]
	var want uint8
	for _, n := range o.Holders[members[2].dev.ID()] {
		want = n
	}
	// With no task: the owner's member's node is no device of the owner.
	sd, _, err := own.worker.cfg.Client.GetInfo(ctx, other.member.dev.ID(), members[0].key, si, o.Holders[other.member.dev.ID()][0])
	if err != nil {
		t.Fatal(err)
	}
	var refused *shareproto.StatusError
	if _, err := own.worker.cfg.Client.BeginPut(ctx, other.member.dev.ID(), sd, want); !errors.As(err, &refused) || refused.Status != shareproto.StatusRefused || !strings.Contains(refused.Message, "only with a repair task") {
		t.Fatalf("a node that holds no key stored a share of its member's object with no task: %v", err)
	}
	// A task for the number the third node holds, to be stored on the
	// second, handed to the first: the owner's own member's.
	task := &wire.RepairTask{Network: "testnet", ID: 42, StorageIndex: si, Owner: members[0].key, DescriptorHash: rc.DescriptorHash, Worker: own.member.dev.ID(),
		Holders: []identity.Key{own.member.dev.ID(), other.member.dev.ID()}, Shares: []wire.RepairShare{{Number: want, Server: other.member.dev.ID()}},
		Issued: time.Now(), Expires: time.Now().Add(time.Hour)}
	if err := task.Sign(g.signer); err != nil {
		t.Fatal(err)
	}
	reports := make(chan *wire.TaskReport, 1)
	own.worker.Handle(task, func(r *wire.TaskReport) error { reports <- r; return nil })
	select {
	case r := <-reports:
		if r.Failed != "" || len(r.Done) != 1 || r.Done[0] != want {
			t.Fatalf("report: %+v", r)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("no report")
	}
	pres, err := other.store.Has(members[0].key, si)
	if err != nil || pres == nil || len(pres.Complete) != 2 {
		t.Fatalf("the other node's store after the task: %+v %v", pres, err)
	}
	sh, err := other.store.OpenShare(members[0].key, si, want)
	if err != nil {
		t.Fatal(err)
	}
	defer sh.Close()
	if err := sh.Verify(); err != nil {
		t.Fatalf("the regenerated share does not verify: %v", err)
	}
}

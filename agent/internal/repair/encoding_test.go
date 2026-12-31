package repair

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// A worker rebuilds nothing of an object under an encoding its network
// does not repair, whatever the task says: it fails the task with a
// report that says why, and its own store is as it was.
func TestAWorkerRebuildsNothingTheNetworkDoesNotRepair(t *testing.T) {
	g, members := newGrid(t)
	ctx, cancel := context.WithTimeout(g.ctx, time.Minute)
	defer cancel()
	// A device that stores 1-of-3 on a network of 2-of-3: three times
	// the object's bytes, where the network's own encoding stores half
	// as much again. The servers of this grid ask no manifest about an
	// encoding, so the object is stored.
	other := *g.m
	other.Network.Encoding = manifest.Encoding{K: 1, N: 3}
	e := g.laptopOn(members[0], &other)
	data := pattern(40_000, 5)
	rc, err := e.Put(ctx, bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	si := rc.Key.StorageIndex()
	self := g.nodes[members[1].dev.ID()]
	var mine, want uint8
	eventually(t, 30*time.Second, "the object on the three nodes", func() bool {
		o, ok := g.object(si)
		if !ok || len(o.Holders) != 3 {
			return false
		}
		mine, want = o.Holders[self.member.dev.ID()][0], o.Holders[members[2].dev.ID()][0]
		return true
	})
	task := &wire.RepairTask{Network: "testnet", ID: 77, StorageIndex: si, Owner: members[0].key, DescriptorHash: rc.DescriptorHash, Worker: self.member.dev.ID(),
		Holders: []identity.Key{self.member.dev.ID(), members[2].dev.ID()}, Shares: []wire.RepairShare{{Number: want, Server: self.member.dev.ID()}},
		Issued: time.Now(), Expires: time.Now().Add(time.Hour)}
	if err := task.Sign(g.signer); err != nil {
		t.Fatal(err)
	}
	reports := make(chan *wire.TaskReport, 1)
	self.worker.Handle(task, func(r *wire.TaskReport) error { reports <- r; return nil })
	select {
	case r := <-reports:
		if len(r.Done) != 0 || !strings.Contains(r.Failed, "1-of-3") || !strings.Contains(r.Failed, "does not repair") {
			t.Fatalf("the report of a task under an encoding the network does not repair: %+v", r)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("no report")
	}
	pres, err := self.store.Has(members[0].key, si)
	if err != nil || pres == nil || len(pres.Complete) != 1 || pres.Complete[0] != mine || len(pres.Partial) != 0 {
		t.Fatalf("the worker's store after the task: %+v %v", pres, err)
	}
}

// A worker holds its own store to what placement gives one server, as
// another server holds itself: with four servers listed for 2-of-3 a
// server has one share number of an object, and the worker that holds
// one stores no second on itself.
func TestAWorkerHoldsItsOwnStoreToWhatPlacementGives(t *testing.T) {
	g, members := newGrid(t)
	ctx, cancel := context.WithTimeout(g.ctx, time.Minute)
	defer cancel()
	e := g.laptop(members[0])
	data := pattern(object.DefaultSegmentSize+9, 6)
	rc, err := e.Put(ctx, bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	si := rc.Key.StorageIndex()
	eventually(t, 30*time.Second, "the object placed", func() bool { o, ok := g.object(si); return ok && o.Placed })
	o, _ := g.object(si)
	// The worker is a node of its own, which goes by a list of four
	// storage devices; the grid's three go on as they are.
	fourth := newMember(t, 4, identity.RoleClient, identity.RoleStorage)
	wider := *g.m
	wider.Storage = append(append([]manifest.StorageDevice(nil), g.m.Storage...), manifest.StorageDevice{Member: "a", Device: fourth.dev.ID(), Name: "fourth"})
	if wider.PerServer(2, 3) != 1 || g.m.PerServer(2, 3) != 2 {
		t.Fatalf("what placement gives a server: %d with four listed, %d with three", wider.PerServer(2, 3), g.m.PerServer(2, 3))
	}
	self := g.nodes[members[1].dev.ID()]
	st := self.store
	mine := o.Holders[self.member.dev.ID()][0]
	want := o.Holders[members[2].dev.ID()][0]
	w, err := New(Config{Device: self.member.dev.ID(), Manifest: func() *manifest.Manifest { return &wider }, Client: self.worker.cfg.Client, Store: st, Timeout: 5 * time.Second, Log: g.log})
	if err != nil {
		t.Fatal(err)
	}
	wctx, stop := context.WithCancel(ctx)
	defer stop()
	go w.Run(wctx)
	task := &wire.RepairTask{Network: "testnet", ID: 78, StorageIndex: si, Owner: members[0].key, DescriptorHash: rc.DescriptorHash, Worker: self.member.dev.ID(),
		Holders: []identity.Key{self.member.dev.ID(), members[0].dev.ID()}, Shares: []wire.RepairShare{{Number: want, Server: self.member.dev.ID()}},
		Issued: time.Now(), Expires: time.Now().Add(time.Hour)}
	if err := task.Sign(g.signer); err != nil {
		t.Fatal(err)
	}
	reports := make(chan *wire.TaskReport, 1)
	w.Handle(task, func(r *wire.TaskReport) error { reports <- r; return nil })
	select {
	case r := <-reports:
		if len(r.Done) != 0 || r.Failed == "" {
			t.Fatalf("the report of a task that gives the worker a second share number: %+v", r)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("no report")
	}
	pres, err := st.Has(members[0].key, si)
	if err != nil || pres == nil || len(pres.Complete) != 1 || pres.Complete[0] != mine || len(pres.Partial) != 0 {
		t.Fatalf("the worker's store after the task: %+v %v", pres, err)
	}
}

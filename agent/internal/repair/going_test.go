package repair

import (
	"bytes"
	"context"
	"sync"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/store"
	"github.com/adefilippo83/redundanet/agent/internal/surplus"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// copyShare puts a second copy of a share on another node, as a repair
// that was not needed leaves one.
func copyShare(t *testing.T, from, to *store.Store, owner identity.Key, si object.StorageIndex, n uint8) {
	t.Helper()
	sh, err := from.OpenShare(owner, si, n)
	if err != nil {
		t.Fatal(err)
	}
	defer sh.Close()
	p, err := to.BeginRepair(sh.Header.Descriptor, n, 0)
	if err != nil {
		t.Fatal(err)
	}
	for s := 0; s < p.Segments(); s++ {
		b, err := sh.Block(s)
		if err != nil {
			p.Abort()
			t.Fatal(err)
		}
		if err := p.WriteBlock(s, b); err != nil {
			p.Abort()
			t.Fatal(err)
		}
	}
	if err := p.Complete(); err != nil {
		t.Fatal(err)
	}
}

// stored is a grid with one object on it, one share number on each node,
// a week and a day after the nodes were listed, so that each is believed.
// own says which number each node holds.
func stored(t *testing.T) (g *grid, ctx context.Context, owner identity.Key, si object.StorageIndex, nodes []*node, own []uint8, read func() error) {
	t.Helper()
	g, members := newGrid(t)
	ctx, cancel := context.WithTimeout(g.ctx, 2*time.Minute)
	t.Cleanup(cancel)
	e := g.laptop(members[0])
	data := pattern(object.DefaultSegmentSize+777, 5)
	rc, err := e.Put(ctx, bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	owner, si = members[0].key, rc.Key.StorageIndex()
	for _, m := range members {
		n := g.nodes[m.dev.ID()]
		p, err := n.store.Has(owner, si)
		if err != nil || p == nil || len(p.Complete) != 1 {
			t.Fatalf("a node's shares after the object was stored: %+v %v", p, err)
		}
		nodes, own = append(nodes, n), append(own, p.Complete[0])
	}
	g.advance(surplus.Settled + 24*time.Hour)
	read = func() error {
		var out bytes.Buffer
		if err := e.Get(ctx, rc, &out, nil); err != nil {
			return err
		}
		if !bytes.Equal(out.Bytes(), data) {
			t.Fatal("the object read back is not what was stored")
		}
		return nil
	}
	return g, ctx, owner, si, nodes, own, read
}

func holds(t *testing.T, n *node, owner identity.Key, si object.StorageIndex, number uint8) bool {
	t.Helper()
	p, err := n.store.Has(owner, si)
	if err != nil {
		t.Fatal(err)
	}
	return p != nil && bytes.IndexByte(p.Complete, number) >= 0
}

func hintFor(o identity.Key, si object.StorageIndex, number uint8, hash object.Hash, others ...*node) *wire.ReleaseHint {
	h := &wire.ReleaseHint{StorageIndex: si, Owner: o, Number: number, DescriptorHash: hash}
	for _, n := range others {
		h.Holders = append(h.Holders, n.member.dev.ID())
	}
	return h
}

// Two nodes hold the same share number, and each could give its copy up
// on the word of the other. Both are hinted at the same moment, and each
// asks the other only after both have begun and before either has ended.
// Neither may be told that the other still has the number: both keep
// their copy. One of them, asked alone afterwards, gives its copy up, and
// then the other keeps the last one.
//
// Without the second wait a node that ended first, and kept its copy,
// would rightly be counted by the other, which then gives its own up:
// one copy stays either way, but which outcome a run saw would be the
// machine's load.
func TestTwoNodesThatGiveUpTheSameShareTogether(t *testing.T) {
	g, ctx, owner, si, nodes, own, read := stored(t)
	_ = g
	a, b, c := nodes[0], nodes[1], nodes[2]
	x, y, z := own[0], own[2], own[1] // a has x, b has z, c has y
	// a: x and y. b: x and z. c: y and z. The number x is there twice,
	// and either copy could go: every number stays on another node.
	copyShare(t, c.store, a.store, owner, si, y)
	copyShare(t, a.store, b.store, owner, si, x)
	copyShare(t, b.store, c.store, owner, si, z)
	p, err := a.store.Has(owner, si)
	if err != nil || p == nil {
		t.Fatal(err)
	}
	hash := p.DescriptorHash

	var began, asked sync.WaitGroup
	began.Add(2)
	asked.Add(2)
	bothBegan, bothAsked := make(chan struct{}), make(chan struct{})
	wait := func(moment string) {
		switch moment {
		case "marked":
			began.Done()
			<-bothBegan
		case "asked":
			asked.Done()
			<-bothAsked
		}
	}
	a.worker.at, b.worker.at = wait, wait
	go func() { began.Wait(); close(bothBegan) }()
	go func() { asked.Wait(); close(bothAsked) }()
	errs := make(chan error, 2)
	go func() { errs <- a.worker.release(ctx, hintFor(owner, si, x, hash, b, c)) }()
	go func() { errs <- b.worker.release(ctx, hintFor(owner, si, x, hash, a, c)) }()
	for i := 0; i < 2; i++ {
		if err := <-errs; err == nil {
			t.Error("a node gave its copy up while the other was giving up the same share number")
		}
	}
	if !holds(t, a, owner, si, x) || !holds(t, b, owner, si, x) {
		t.Fatalf("share %d after both were hinted together: on the first node %v, on the second %v", x, holds(t, a, owner, si, x), holds(t, b, owner, si, x))
	}
	a.worker.at, b.worker.at = nil, nil

	// A mark is gone with the release that set it: each node is told
	// again that the other has the number, and one gives its copy up.
	if err := b.worker.release(ctx, hintFor(owner, si, x, hash, a, c)); err != nil {
		t.Fatalf("a node hinted alone kept its surplus copy: %v", err)
	}
	if holds(t, b, owner, si, x) || !holds(t, a, owner, si, x) {
		t.Fatal("the copy that was given up is still there, or the other went with it")
	}
	// The last copy of a number is given up by nobody.
	if err := a.worker.release(ctx, hintFor(owner, si, x, hash, b, c)); err == nil {
		t.Fatal("the last copy of a share number was given up")
	}
	if !holds(t, a, owner, si, x) {
		t.Fatalf("share %d is on no node", x)
	}
	if err := read(); err != nil {
		t.Fatalf("the object after the releases: %v", err)
	}
}

// A node holds two share numbers of an object, and could give up either
// on the count of the other. Hinted for both at once it gives up one:
// what it keeps is read again for the second, which is refused, because
// the other holder would be accounted for two share numbers, more than
// placement gives one server.
func TestANodeGivesUpOneShareAtATime(t *testing.T) {
	_, ctx, owner, si, nodes, own, read := stored(t)
	a, b, c := nodes[0], nodes[1], nodes[2]
	x, y := own[0], own[1]
	// a: x and y. b: x and y. c: the third.
	copyShare(t, b.store, a.store, owner, si, y)
	copyShare(t, a.store, b.store, owner, si, x)
	p, err := a.store.Has(owner, si)
	if err != nil || p == nil {
		t.Fatal(err)
	}
	hash := p.DescriptorHash

	// The first release stops for a moment once it has decided, before
	// it removes its share, and the second is asked for while it does.
	started := make(chan struct{})
	var once sync.Once
	a.worker.at = func(moment string) {
		if moment != "decided" {
			return
		}
		first := false
		once.Do(func() { first = true; close(started) })
		if first {
			time.Sleep(300 * time.Millisecond)
		}
	}
	errs := make(chan error, 2)
	go func() { errs <- a.worker.release(ctx, hintFor(owner, si, x, hash, b, c)) }()
	<-started
	go func() { errs <- a.worker.release(ctx, hintFor(owner, si, y, hash, b, c)) }()
	given := 0
	for i := 0; i < 2; i++ {
		if err := <-errs; err == nil {
			given++
		}
	}
	if given != 1 {
		t.Fatalf("a node hinted for two shares of one object at once gave up %d", given)
	}
	if holds(t, a, owner, si, x) == holds(t, a, owner, si, y) {
		t.Fatal("the node does not hold exactly one of its two shares")
	}
	if !holds(t, b, owner, si, x) || !holds(t, b, owner, si, y) {
		t.Fatal("the other holder lost a share")
	}
	if err := read(); err != nil {
		t.Fatalf("the object after the release: %v", err)
	}
}

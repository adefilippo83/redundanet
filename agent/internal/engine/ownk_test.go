package engine

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/object"
)

// An object is read from as many shares as its own descriptor says. The
// network's number is another one after a change of encoding, and an
// object stored under the earlier encoding that is short of a share was
// given up by the network's number before its descriptor was asked for.
func TestAnObjectIsReadByItsOwnK(t *testing.T) {
	g, alice, _ := newGrid(t)
	e, _ := g.engineFor(t, alice)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	data := pattern(object.DefaultSegmentSize+4321, 7)
	rc, err := e.Put(ctx, bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	si := rc.Key.StorageIndex()
	// Two of its four share numbers are lost: one server's.
	var kept *serverNode
	for _, node := range g.servers {
		if kept == nil {
			kept = node
			continue
		}
		p, _ := node.store.Has(alice.key, si)
		for _, n := range p.Complete {
			if err := node.store.Remove(alice.key, si, n, "test"); err != nil {
				t.Fatal(err)
			}
		}
	}
	if p, _ := kept.store.Has(alice.key, si); len(p.Complete) != 2 {
		t.Fatalf("the server that was left holds %v, and the test needs two share numbers", p.Complete)
	}
	read := func() error {
		var out bytes.Buffer
		if err := e.Get(ctx, rc, &out, nil); err != nil {
			return err
		}
		if !bytes.Equal(out.Bytes(), data) {
			t.Fatalf("read %d bytes that are not the object's", out.Len())
		}
		return nil
	}
	if err := read(); err != nil {
		t.Fatalf("two shares of a 2-of-4 object under 2-of-4: %v", err)
	}
	// The network goes to 3-of-4. The object is the one it was.
	m := *g.m
	m.Revision++
	m.Network.Encoding = manifest.Encoding{K: 3, N: 4}
	g.m = &m
	if err := read(); err != nil {
		t.Fatalf("two shares of a 2-of-4 object on a network that is 3-of-4 now: %v", err)
	}
	var part bytes.Buffer
	rng := &Range{Offset: 100, Length: 5000}
	if err := e.Get(ctx, rc, &part, rng); err != nil || !bytes.Equal(part.Bytes(), data[rng.Offset:rng.Offset+rng.Length]) {
		t.Fatalf("a range of it: %v (%d bytes)", err, part.Len())
	}
	if d, err := e.Describe(ctx, rc); err != nil || d.K != 2 || d.N != 4 {
		t.Fatalf("its descriptor: %+v %v", d, err)
	}
	// With one share it does not read, and the answer counts by its own k.
	p, _ := kept.store.Has(alice.key, si)
	if err := kept.store.Remove(alice.key, si, p.Complete[0], "test"); err != nil {
		t.Fatal(err)
	}
	err = read()
	if !errors.Is(err, ErrNotReadable) || !strings.Contains(err.Error(), "1 of 2 shares") {
		t.Fatalf("one share of a 2-of-4 object: %v", err)
	}
	// With none there is no descriptor to go by: the network's number.
	p, _ = kept.store.Has(alice.key, si)
	if err := kept.store.Remove(alice.key, si, p.Complete[0], "test"); err != nil {
		t.Fatal(err)
	}
	err = read()
	if !errors.Is(err, ErrNotReadable) || !strings.Contains(err.Error(), "0 of 3 shares") {
		t.Fatalf("no share of the object: %v", err)
	}
}

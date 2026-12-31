package shareproto

import (
	"bytes"
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// networked is the test's policy with a manifest's word on the
// encoding, as the agent's policy has it.
type networked struct {
	*policy
	m atomic.Pointer[manifest.Manifest]
}

func (p *networked) Stores(k, n int) bool   { return p.m.Load().Stores(k, n) }
func (p *networked) Repairs(k, n int) bool  { return p.m.Load().Repairs(k, n) }
func (p *networked) PerServer(k, n int) int { return p.m.Load().PerServer(k, n) }

// network is a manifest of k-of-n with so many storage devices.
func network(k, n, servers int, from *manifest.Encoding) *manifest.Manifest {
	m := &manifest.Manifest{Network: manifest.Network{Name: "testnet", Encoding: manifest.Encoding{K: k, N: n}}, Storage: make([]manifest.StorageDevice, servers)}
	if from != nil {
		m.Network.EncodingTransition = &manifest.Transition{From: *from, To: m.Network.Encoding, Deadline: "2099-01-01"}
	}
	return m
}

// encodeAs is encode under an encoding of the test's choosing.
func encodeAs(t *testing.T, m *member, p object.Params, n int, salt byte) *obj {
	t.Helper()
	data := make([]byte, n)
	for i := range data {
		data[i] = byte(i*13+7) ^ salt
	}
	r := bytes.NewReader(data)
	h, _ := object.HashSpool(r, int64(n))
	e, err := object.Encode(r, int64(n), h, p, m.conv, m.key)
	if err != nil {
		t.Fatal(err)
	}
	blocks := make([][][]byte, p.N)
	for i := range blocks {
		blocks[i] = make([][]byte, e.Geometry().Segments())
	}
	_ = e.Shares(context.Background(), func(share, seg int, b []byte) error { blocks[share][seg] = append([]byte(nil), b...); return nil })
	sd, err := object.Sign(e.Descriptor, m.dev, m.cert)
	if err != nil {
		t.Fatal(err)
	}
	rc, _ := e.ReadCap()
	return &obj{sd: sd, blocks: blocks, data: data, cap: rc}
}

func of(k, n uint8, segment uint32) object.Params {
	return object.Params{K: k, N: n, SegmentSize: segment, Cipher: object.CipherAESGCM}
}

// A server holds what it stores to the network. An owner's device stores
// under the encoding the manifest names, or the one its transition
// retires. Repair is for an object under those or under an encoding that
// asks no more of the network, and leaves the server with no more share
// numbers of an object than placement gives one. No object has segments
// larger than every writer makes them. What the server holds already is
// answered as before.
func TestAServerHoldsWhatItStoresToTheNetwork(t *testing.T) {
	w := newWorld(t)
	pol := &networked{policy: w.pol}
	pol.m.Store(network(2, 4, 7, nil))
	w.srv.pol = pol
	peer := w.server.dev.ID()
	alice := w.server
	bob := newMember(t, 2, identity.RoleClient, identity.RoleStorage)
	hubSigner, _ := identity.NewDeviceKey()
	w.pol.mu.Lock()
	w.pol.active[bob.key] = true
	w.pol.hubs[hubSigner.ID()] = true
	w.pol.mu.Unlock()
	ac, actx, _ := client(t, w, alice)
	bc, bctx, worker := client(t, w, bob)

	put := func(o *obj, number uint8) error {
		return ac.PutShare(actx, peer, o.sd, number, func(s int) ([]byte, error) { return o.blocks[number][s], nil })
	}
	id := uint64(0)
	repair := func(o *obj, number uint8) (complete bool, err error) {
		id++
		dh, _ := o.sd.Descriptor.Hash()
		tk := &wire.RepairTask{Network: "testnet", ID: id, StorageIndex: o.sd.Descriptor.StorageIndex, Owner: alice.key, DescriptorHash: dh, Worker: worker.dev.ID(),
			Shares: []wire.RepairShare{{Number: number, Server: peer}}, Issued: time.Now(), Expires: time.Now().Add(time.Hour)}
		if err := tk.Sign(hubSigner); err != nil {
			t.Fatal(err)
		}
		ps, err := bc.BeginRepairPut(bctx, peer, o.sd, number, tk)
		if err != nil {
			return false, err
		}
		if ps.Complete() {
			ps.Abandon()
			return true, nil
		}
		for s := range o.blocks[number] {
			if err := ps.Write(s, o.blocks[number][s]); err != nil {
				ps.Abandon()
				return false, err
			}
		}
		return false, ps.Finish()
	}
	const small = 8192

	// An owner's device.
	own := encodeAs(t, alice, of(2, 4, small), 3*small+100, 1)
	if err := put(own, 0); err != nil {
		t.Fatalf("a share under the network's encoding: %v", err)
	}
	earlier := encodeAs(t, alice, of(2, 3, small), 3*small+100, 2)
	if err := put(earlier, 0); !isStatus(err, StatusRefused) {
		t.Fatalf("an owner's share under an encoding the manifest does not name: %v", err)
	}
	narrow := encodeAs(t, alice, of(1, 2, small), small+100, 3)
	if err := put(narrow, 0); !isStatus(err, StatusRefused) {
		t.Fatalf("an owner's share under an encoding the network would repair and does not store under: %v", err)
	}
	wide := encodeAs(t, alice, of(1, 12, small), small+100, 4)
	if err := put(wide, 0); !isStatus(err, StatusRefused) {
		t.Fatalf("an owner's share under an encoding with more shares than the network's: %v", err)
	}
	large := encodeAs(t, alice, of(2, 4, object.DefaultSegmentSize*2), small, 5)
	if err := put(large, 0); !isStatus(err, StatusRefused) {
		t.Fatalf("an owner's share of an object with segments above every writer's: %v", err)
	}
	// While the manifest carries a transition, the encoding it retires
	// is stored under too.
	pol.m.Store(network(2, 4, 7, &manifest.Encoding{K: 2, N: 3}))
	retiring := encodeAs(t, alice, of(2, 3, small), 3*small+100, 6)
	if err := put(retiring, 1); err != nil {
		t.Fatalf("an owner's share under the encoding a transition retires: %v", err)
	}
	pol.m.Store(network(2, 4, 7, nil))
	if err := put(retiring, 2); !isStatus(err, StatusRefused) {
		t.Fatalf("an owner's share under an encoding the manifest names no longer: %v", err)
	}
	// What the server holds of it is read as before.
	if p, err := ac.Has(actx, peer, alice.key, retiring.sd.Descriptor.StorageIndex); err != nil || p == nil || len(p.Complete) != 1 {
		t.Fatalf("what is held under an encoding the manifest names no longer: %+v %v", p, err)
	}

	// Repair. An object under an earlier encoding that asks no more of
	// the network than its own is repaired, and one that asks more is
	// not: more shares, or more bytes for each byte.
	if _, err := repair(earlier, 0); err != nil {
		t.Fatalf("a repair under an earlier encoding that asks no more: %v", err)
	}
	if _, err := repair(wide, 0); !isStatus(err, StatusRefused) {
		t.Fatalf("a repair under an encoding with more shares than the network's: %v", err)
	}
	costly := encodeAs(t, alice, of(1, 3, small), small+100, 7)
	if _, err := repair(costly, 0); !isStatus(err, StatusRefused) {
		t.Fatalf("a repair under an encoding that stores more for each byte than the network's: %v", err)
	}
	if _, err := repair(large, 0); !isStatus(err, StatusRefused) {
		t.Fatalf("a repair of an object with segments above every writer's: %v", err)
	}
	// With seven servers listed for 2-of-4, placement gives a server one
	// share number of an object: the server holds number 0 of this one,
	// from its owner, and takes no other from a repair. The one it holds
	// is answered as held.
	if _, err := repair(own, 2); !isStatus(err, StatusRefused) {
		t.Fatalf("a second share number of an object from a repair, where placement gives a server one: %v", err)
	}
	if complete, err := repair(own, 0); err != nil || !complete {
		t.Fatalf("a repair of the share number the server holds: %v %v", complete, err)
	}
	// With four listed, the loss the encoding survives leaves two
	// servers for four shares: a server takes a second, and no third.
	pol.m.Store(network(2, 4, 4, nil))
	if _, err := repair(own, 2); err != nil {
		t.Fatalf("a second share number where placement gives a server two: %v", err)
	}
	if _, err := repair(own, 3); !isStatus(err, StatusRefused) {
		t.Fatalf("a third share number where placement gives a server two: %v", err)
	}
	p, err := ac.Has(actx, peer, alice.key, own.sd.Descriptor.StorageIndex)
	if err != nil || p == nil || len(p.Complete) != 2 {
		t.Fatalf("what the server holds of the object: %+v %v", p, err)
	}
	// The owner's own device is held to no such number: it stores where
	// it reaches, within its cap.
	if err := put(own, 3); err != nil {
		t.Fatalf("an owner's third share number: %v", err)
	}
}

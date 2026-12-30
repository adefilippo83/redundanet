package shareproto

import (
	"context"
	"errors"
	"os"
	"regexp"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/store"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// keylessOf is a storage node of a member that holds no key (RFC 0006): a
// device key and a certificate signed with the member's phrase, with the
// roles given, which are the storage role and the keyless one when none
// is. It holds no secret of the member.
func keylessOf(t *testing.T, m *member, roles ...string) *member {
	t.Helper()
	if len(roles) == 0 {
		roles = []string{identity.RoleStorage, identity.RoleKeyless}
	}
	dev, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	cert, err := identity.Issue(m.seed, identity.Certificate{Network: "testnet", Device: dev.ID(), Roles: roles, IssuedAt: time.Now(), Serial: 11})
	if err != nil {
		t.Fatal(err)
	}
	if !cert.Keyless() {
		t.Fatalf("a certificate with the roles %v is not held to be without the key", roles)
	}
	tlsID, err := identity.NewTLSIdentity(dev, cert)
	if err != nil {
		t.Fatal(err)
	}
	return &member{seed: m.seed, key: m.key, dev: dev, cert: cert, tls: tlsID}
}

// notAKeyless says that a request was refused because a storage node
// that holds no key made it, and for no other reason.
func notAKeyless(err error) bool {
	var se *StatusError
	return errors.As(err, &se) && se.Status == StatusRefused && se.Message == keylessRefused
}

// A storage server holds a storage node that holds no key to its list
// (RFC 0006), over the mesh, by the certificate the node connected with.
// It is given, for every object, what a device of another member is
// given: it is told whether an object is there, it reads a share, and it
// stores one with a task a hub signed. An object's being of its own
// member changes nothing. Everything else a device of the member may ask
// is refused to it, and what it signed is refused whoever brings it. Each
// of the refused requests, made by a device of the same member that has
// the client role, is taken: the refusal is the node's.
func TestAStorageServerHoldsAKeylessDeviceToItsList(t *testing.T) {
	for name, roles := range map[string][]string{
		"with the word":    {identity.RoleStorage, identity.RoleKeyless},
		"the storage role": {identity.RoleStorage},
	} {
		t.Run(name, func(t *testing.T) { keylessAtAStorageServer(t, roles) })
	}
}

func keylessAtAStorageServer(t *testing.T, roles []string) {
	w := newWorld(t)
	server := w.server.dev.ID()
	alice := newMember(t, 2, identity.RoleClient)
	bob := newMember(t, 3, identity.RoleClient)
	hubSigner, _ := identity.NewDeviceKey()
	w.pol.mu.Lock()
	w.pol.active[alice.key], w.pol.active[bob.key] = true, true
	w.pol.hubs[hubSigner.ID()] = true
	w.pol.mu.Unlock()
	laptop, lctx, laptopDev := client(t, w, alice)
	bobs, bctx, _ := client(t, w, bob)
	node := keylessOf(t, alice, roles...)
	nc, nctx := as(t, w, node)

	// What the member holds before the node comes: an object and a root.
	// And an object of another member.
	mine := encode(t, alice, 3*8192+5, 4)
	mineSI := mine.sd.Descriptor.StorageIndex
	mineHash, _ := mine.sd.Descriptor.Hash()
	for n := uint8(0); n < 2; n++ {
		if err := put(t, lctx, laptop, server, mine, n); err != nil {
			t.Fatal(err)
		}
	}
	root, err := SignRoot("testnet", laptopDev.dev, laptopDev.cert, 7, []byte("the laptop's root"))
	if err != nil {
		t.Fatal(err)
	}
	if err := laptop.PutRoot(lctx, server, root); err != nil {
		t.Fatal(err)
	}
	theirs := encode(t, bob, 2*8192, 5)
	theirSI := theirs.sd.Descriptor.StorageIndex
	theirHash, _ := theirs.sd.Descriptor.Hash()
	if err := put(t, bctx, bobs, server, theirs, 0); err != nil {
		t.Fatal(err)
	}
	touched := func() time.Time {
		t.Helper()
		listed, err := laptop.List(lctx, server)
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range listed {
			if l.StorageIndex == mineSI {
				return l.LastTouched
			}
		}
		t.Fatal("the member's object is not listed")
		return time.Time{}
	}

	// What it may ask. Whether an object is there, its own member's and
	// another's, and its asking is not the owner's looking at the object.
	start := time.Now()
	before := touched()
	w.setNow(start.Add(3 * time.Hour))
	if p, err := nc.Has(nctx, server, alice.key, mineSI); err != nil || p == nil || len(p.Complete) != 2 || p.Owner != alice.key {
		t.Fatalf("it asks whether an object of its member is there: %+v %v", p, err)
	}
	if got := touched(); !got.Equal(before) {
		t.Errorf("its question counted as the owner's: the object was last looked at %s, and %s before", got, before)
	}
	if p, err := laptop.Has(lctx, server, alice.key, mineSI); err != nil || p == nil {
		t.Fatalf("a device of the member asks the same: %+v %v", p, err)
	}
	if got := touched(); !got.After(before) {
		t.Errorf("the question of a device with the client role did not count: %s, and %s before", got, before)
	}
	w.setNow(time.Time{})
	if p, err := nc.Has(nctx, server, bob.key, theirSI); err != nil || p == nil || p.Owner != bob.key {
		t.Fatalf("it asks whether another member's object is there: %+v %v", p, err)
	}
	// A share, of its member's object and of another's: repair reads both.
	shareOf := func(c *Client, ctx context.Context, o *obj, owner identity.Key, n uint8) error {
		got := 0
		_, err := c.GetShare(ctx, server, owner, o.sd.Descriptor.StorageIndex, n, 0, 0, o.sd.Descriptor.Geometry(), func(int, []byte) error { got++; return nil })
		if err == nil && got == 0 {
			return errors.New("no block came")
		}
		return err
	}
	if err := shareOf(nc, nctx, mine, alice.key, 0); err != nil {
		t.Fatalf("it reads a share of an object of its member: %v", err)
	}
	if err := shareOf(nc, nctx, theirs, bob.key, 0); err != nil {
		t.Fatalf("it reads a share of another member's object: %v", err)
	}
	// A share stored: with a task a hub signed, and in no other way, an
	// object of its own member included.
	task := func(o *obj, owner identity.Key, number uint8) *wire.RepairTask {
		dh, _ := o.sd.Descriptor.Hash()
		tk := &wire.RepairTask{Network: "testnet", ID: 1, StorageIndex: o.sd.Descriptor.StorageIndex, Owner: owner, DescriptorHash: dh, Worker: node.dev.ID(),
			Shares: []wire.RepairShare{{Number: number, Server: server}}, Issued: time.Now(), Expires: time.Now().Add(time.Hour)}
		if err := tk.Sign(hubSigner); err != nil {
			t.Fatal(err)
		}
		return tk
	}
	repair := func(o *obj, number uint8, tk *wire.RepairTask) error {
		ps, err := nc.BeginRepairPut(nctx, server, o.sd, number, tk)
		if err != nil {
			return err
		}
		for s := range o.blocks[number] {
			if err := ps.Write(s, o.blocks[number][s]); err != nil {
				ps.Abandon()
				return err
			}
		}
		return ps.Finish()
	}
	if err := put(t, nctx, nc, server, mine, 2); !refusedWith(err, StatusRefused, keylessStores) {
		t.Errorf("it stored a share of an object of its member with no task: %v", err)
	}
	if err := put(t, nctx, nc, server, theirs, 1); !refusedWith(err, StatusRefused, keylessStores) {
		t.Errorf("it stored a share of another member's object with no task: %v", err)
	}
	if err := repair(mine, 2, task(theirs, bob.key, 2)); !isStatus(err, StatusRefused) {
		t.Errorf("it stored a share of its member's object with a task for another object: %v", err)
	}
	// Past its member's cap a device of the member is refused, and the
	// node's share is a repair's: it is not counted as the owner's own.
	w.pol.mu.Lock()
	w.pol.capFor[alice.key] = 0
	w.pol.mu.Unlock()
	if err := put(t, lctx, laptop, server, mine, 3); !isStatus(err, StatusQuota) {
		t.Fatalf("a device of the member past the cap: %v", err)
	}
	if err := repair(mine, 2, task(mine, alice.key, 2)); err != nil {
		t.Fatalf("it stores a share of its member's object with a task: %v", err)
	}
	w.pol.mu.Lock()
	delete(w.pol.capFor, alice.key)
	w.pol.mu.Unlock()
	if err := repair(theirs, 1, task(theirs, bob.key, 1)); err != nil {
		t.Fatalf("it stores a share of another member's object with a task: %v", err)
	}
	if p, err := laptop.Has(lctx, server, alice.key, mineSI); err != nil || p == nil || len(p.Complete) != 3 {
		t.Fatalf("the member's object after the repair: %+v %v", p, err)
	}

	// What it may not.
	later := time.Now().Add(store.Immunity + 2*time.Hour)
	laptopToken, err := SignDelete("testnet", laptopDev.dev, laptopDev.cert, mineSI, mineHash, later)
	if err != nil {
		t.Fatal(err)
	}
	nodeToken := forgedDelete(t, node, mineSI, mineHash, later)
	nodeRoot := forgedRoot(t, node, 9, []byte("a node's root"))
	rv, err := identity.Revoke(alice.seed, identity.Revocation{Network: "testnet", Device: laptopDev.dev.ID()})
	if err != nil {
		t.Fatal(err)
	}
	refused := map[string]error{}
	_, refused["a delete token of its own"] = nc.Delete(nctx, server, nodeToken)
	_, refused["a delete token of a device of the member"] = nc.Delete(nctx, server, laptopToken)
	refused["an object brought back"] = nc.Undelete(nctx, server, mineSI)
	_, refused["the list of the member's objects"] = nc.List(nctx, server)
	refused["a root of its own"] = nc.PutRoot(nctx, server, nodeRoot)
	refused["a root of a device of the member"] = nc.PutRoot(nctx, server, root)
	_, refused["the member's roots"] = nc.GetRoots(nctx, server, alice.key)
	_, refused["what the member holds"] = nc.Usage(nctx, server)
	refused["a revocation"] = nc.Revoke(nctx, server, rv)
	_, _, refused["a request nobody knows"] = nc.exchange(nctx, server, &Request{Type: "take-over"})
	_, _, refused["a status"] = nc.exchange(nctx, server, &Request{Type: TypeView})
	_, _, refused["an action"] = nc.exchange(nctx, server, &Request{Type: TypeAct, Action: "backup-run"})
	_, _, refused["a question about a bucket"] = nc.exchange(nctx, server, &Request{Type: TypeBucket, Ask: []byte("q")})
	for what, err := range refused {
		if !notAKeyless(err) {
			t.Errorf("it asked for %s: %v", what, err)
		}
	}
	if _, err := SignDelete("testnet", node.dev, node.cert, mineSI, mineHash, later); err == nil {
		t.Error("it signed a delete token")
	}
	if _, err := SignRoot("testnet", node.dev, node.cert, 9, []byte("x")); err == nil {
		t.Error("it signed a root")
	}
	if _, err := object.Sign(mine.sd.Descriptor, node.dev, node.cert); err == nil {
		t.Error("it signed an object's descriptor")
	}

	// What it signed is refused whoever brings it.
	if _, err := laptop.Delete(lctx, server, nodeToken); !refusedWith(err, StatusBad, "holds no key signs no delete token") {
		t.Errorf("a delete token it signed, brought by a device of the member: %v", err)
	}
	if err := laptop.PutRoot(lctx, server, nodeRoot); !refusedWith(err, StatusBad, "holds no key signs no root") {
		t.Errorf("a root it signed, brought by a device of the member: %v", err)
	}
	// A descriptor with its signature, as a program other than this agent
	// could make it, for an object of its member.
	other := encode(t, alice, 8192+3, 8)
	forged := *other.sd
	body, _ := forged.Descriptor.Encode()
	forged.Signature, forged.Certificate = node.dev.Sign("object-descriptor", body), *node.cert
	if err := laptop.PutShare(lctx, server, &forged, 0, func(s int) ([]byte, error) { return other.blocks[0][s], nil }); !refusedWith(err, StatusBad, "holds no key signs no descriptor") {
		t.Errorf("a descriptor it signed, brought by a device of the member: %v", err)
	}

	// A deleted object: its owner's devices still read it, and the node
	// does not, an object of its own member as little as another's.
	w.setNow(later.Add(time.Hour))
	if p, err := laptop.Delete(lctx, server, laptopToken); err != nil || p == nil || !p.Tombstoned {
		t.Fatalf("a delete token, by a device with the client role: %+v %v", p, err)
	}
	if err := shareOf(nc, nctx, mine, alice.key, 0); !isStatus(err, StatusTombstoned) {
		t.Errorf("it read a share of a deleted object of its member: %v", err)
	}
	if err := shareOf(laptop, lctx, mine, alice.key, 0); err != nil {
		t.Errorf("a device of the member reads a share of its deleted object: %v", err)
	}
	if err := repair(mine, 3, task(mine, alice.key, 3)); !isStatus(err, StatusTombstoned) {
		t.Errorf("it repaired a deleted object: %v", err)
	}
	if err := laptop.Undelete(lctx, server, mineSI); err != nil {
		t.Fatalf("an object brought back, by a device with the client role: %v", err)
	}
	w.setNow(time.Time{})

	// Nothing of the member's was changed by any of what was refused.
	roots, err := laptop.GetRoots(lctx, server, alice.key)
	if err != nil || len(roots) != 1 || roots[0].Version != 7 || roots[0].Device != laptopDev.dev.ID() {
		t.Fatalf("the member's roots after the node's requests: %+v %v", roots, err)
	}
	w.pol.mu.Lock()
	revoked := len(w.pol.revoked)
	w.pol.mu.Unlock()
	if revoked != 0 {
		t.Fatalf("the server kept %d revocations the node handed it", revoked)
	}
	listed, err := laptop.List(lctx, server)
	if err != nil || len(listed) != 1 || listed[0].Tombstoned {
		t.Fatalf("the member's objects: %+v %v", listed, err)
	}
	// The same requests by a device of the member with the client role.
	if _, err := laptop.Usage(lctx, server); err != nil {
		t.Errorf("usage, by a device with the client role: %v", err)
	}
	if err := laptop.Revoke(lctx, server, rv); err != nil {
		t.Errorf("a revocation, by a device with the client role: %v", err)
	}
	_ = theirHash
}

// By the storage index alone, a device with the client role is answered
// for its own member's object when two members hold one under the index.
// A storage node that holds no key is not: it is answered as a device of
// a third member is, which is that there is no telling whose is meant.
func TestAKeylessDeviceIsNotAnsweredForItsMembersObjectByTheIndexAlone(t *testing.T) {
	w := newWorld(t)
	if err := w.st.AcceptSecondOwners(); err != nil {
		t.Fatal(err)
	}
	server := w.server.dev.ID()
	alice := newMember(t, 2, identity.RoleClient)
	mallory := newMember(t, 3, identity.RoleClient)
	w.pol.mu.Lock()
	w.pol.active[alice.key], w.pol.active[mallory.key] = true, true
	w.pol.mu.Unlock()
	laptop, lctx, _ := client(t, w, alice)
	mc, mctx, _ := client(t, w, mallory)
	o := encode(t, alice, 2*8192+10, 1)
	si := o.sd.Descriptor.StorageIndex
	if err := put(t, lctx, laptop, server, o, 0); err != nil {
		t.Fatal(err)
	}
	if err := put(t, mctx, mc, server, squat(t, mallory, si, 300, 9), 0); err != nil {
		t.Fatal(err)
	}
	unnamed := func(c *Client, ctx context.Context) (*Presence, error) {
		st, resp, err := c.exchange(ctx, server, &Request{Type: TypeHas, StorageIndex: si})
		if err != nil {
			return nil, err
		}
		done(st)
		return resp.Presence, nil
	}
	if p, err := unnamed(laptop, lctx); err != nil || p == nil || p.Owner != alice.key {
		t.Fatalf("a device with the client role, by the index alone: %+v %v", p, err)
	}
	nc, nctx := as(t, w, keylessOf(t, alice))
	if p, err := unnamed(nc, nctx); !refusedWith(err, StatusNotFound, "does not say whose") {
		t.Fatalf("a storage node that holds no key, by the index alone: %+v %v", p, err)
	}
	if p, err := nc.Has(nctx, server, alice.key, si); err != nil || p == nil || p.Owner != alice.key {
		t.Fatalf("the same, naming the owner: %+v %v", p, err)
	}
}

// What a storage node that holds no key may ask is this list and nothing
// else. A request that is added to the protocol has to be written here,
// with the answer, before this test passes: it is not such a node's by
// being new.
func TestTheRequestsOfAKeylessDeviceArePinned(t *testing.T) {
	may := map[string]bool{
		"TypePut": true, "TypeGet": true, "TypeHas": true,
		"TypePutRoot": false, "TypeGetRoots": false, "TypeDelete": false, "TypeUndelete": false, "TypeList": false,
		"TypeRevoke": false, "TypeSeatsEnded": false, "TypeUsage": false, "TypeView": false, "TypeAct": false, "TypeBucket": false,
	}
	src, err := os.ReadFile("proto.go")
	if err != nil {
		t.Fatal(err)
	}
	found := regexp.MustCompile(`(?m)^\s*(Type[A-Za-z]+)\s*=\s*"([a-z-]+)"`).FindAllStringSubmatch(string(src), -1)
	if len(found) < 13 {
		t.Fatalf("read %d request types from the protocol's source, fewer than there are", len(found))
	}
	for _, m := range found {
		name, typ := m[1], m[2]
		yes, known := may[name]
		if !known {
			t.Errorf("%s is a request of the protocol and this test does not say whether a storage node that holds no key may make it", name)
			continue
		}
		if keylessMay(typ) != yes {
			t.Errorf("%s (%q): such a node may ask it: %v, and the list says %v", name, typ, keylessMay(typ), yes)
		}
		delete(may, name)
	}
	for name := range may {
		t.Errorf("%s is in this test and is no request of the protocol", name)
	}
	for _, typ := range []string{"", "take-over", "PUT", "put ", "roots"} {
		if keylessMay(typ) {
			t.Errorf("such a node may ask %q, which is no request of the protocol", typ)
		}
	}
}

// A device of its member answers a storage node that holds no key
// nothing: no status, nothing started, and no question about a bucket,
// which is not even handed on to the S3 interface.
func TestADeviceAnswersAKeylessDeviceNothing(t *testing.T) {
	alice := newMember(t, 2, identity.RoleClient)
	var views, acts, asked int
	remote := &Remote{Member: alice.key,
		View:   func() ([]byte, error) { views++; return []byte(`{}`), nil },
		Act:    func(string) error { acts++; return nil },
		Bucket: func(context.Context, identity.Peer, []byte) ([]byte, error) { asked++; return []byte("heard"), nil }}
	handle := Serve(nil, remote, nil)
	ctx := context.Background()
	far := remoteKey(t)
	for name, roles := range map[string][]string{
		"with the word":    {identity.RoleStorage, identity.RoleKeyless},
		"the storage role": {identity.RoleStorage},
	} {
		node := keylessOf(t, alice, roles...)
		nc := NewClient(LocalOpener(identity.Peer{Device: node.dev.ID(), Member: node.key, Certificate: node.cert}, handle))
		if _, err := nc.View(ctx, far); !notAKeyless(err) {
			t.Errorf("%s: it asked for a device's status: %v", name, err)
		}
		for _, action := range []string{"backup-run", "restore-test", "update-check", "anything"} {
			if err := nc.Act(ctx, far, action); !notAKeyless(err) {
				t.Errorf("%s: it started %q on a device: %v", name, action, err)
			}
		}
		if _, err := nc.Bucket(ctx, far, []byte("q")); !notAKeyless(err) {
			t.Errorf("%s: it asked about a bucket: %v", name, err)
		}
	}
	if views != 0 || acts != 0 || asked != 0 {
		t.Fatalf("a storage node that holds no key was given %d views, started %d things and had %d questions handed on", views, acts, asked)
	}
	// A device of the same member with the client role: all three are its own.
	lc := NewClient(LocalOpener(identity.Peer{Device: alice.dev.ID(), Member: alice.key, Certificate: alice.cert}, handle))
	if _, err := lc.View(ctx, far); err != nil || views != 1 {
		t.Errorf("a device with the client role asked for the status: %v", err)
	}
	if err := lc.Act(ctx, far, "backup-run"); err != nil || acts != 1 {
		t.Errorf("a device with the client role started something: %v", err)
	}
	if _, err := lc.Bucket(ctx, far, []byte("q")); err != nil || asked != 1 {
		t.Errorf("a question of a device with the client role: %v", err)
	}
}

package shareproto

import (
	"bytes"
	"context"
	"crypto/rand"
	"sort"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/store"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// rootsOf puts a root of size bytes of ciphertext on the server for each
// of n more devices of the member, and returns the devices' keys in
// order.
func rootsOf(t *testing.T, w *world, m *member, n, size int) []identity.Key {
	t.Helper()
	var devs []identity.Key
	for i := 0; i < n; i++ {
		d := device(t, m)
		ct := make([]byte, size)
		if _, err := rand.Read(ct); err != nil {
			t.Fatal(err)
		}
		env, err := SignRoot("testnet", d.dev, d.cert, 1, ct)
		if err != nil {
			t.Fatal(err)
		}
		enc, err := env.Encode()
		if err != nil {
			t.Fatal(err)
		}
		if err := w.st.PutRoot(store.RootRecord{Member: m.key, Device: d.dev.ID(), Version: 1, Envelope: enc}); err != nil {
			t.Fatal(err)
		}
		devs = append(devs, d.dev.ID())
	}
	sort.Slice(devs, func(i, j int) bool { return devs[i].Less(devs[j]) })
	return devs
}

// counted is a client of a device of the member, connected to the peers,
// that counts the requests it makes.
func counted(t *testing.T, w *world, m *member, peers ...identity.Key) (*Client, context.Context, *atomic.Int64) {
	t.Helper()
	ep := w.endpoint(t, device(t, m), nil)
	for _, p := range peers {
		ep.Connect(p)
	}
	ctx, cancel := context.WithTimeout(w.ctx, 60*time.Second)
	t.Cleanup(cancel)
	var n atomic.Int64
	return NewClient(func(ctx context.Context, peer identity.Key) (wire.Stream, string, error) {
		n.Add(1)
		return ep.OpenStream(ctx, peer)
	}), ctx, &n
}

// Forty devices whose roots each carry a note at its longest are more
// than one message holds. Before the pages no device of the member read
// any root from such a server, and a backup run stopped at that.
func TestAMembersRootsInPages(t *testing.T) {
	w := newWorld(t)
	peer := w.server.dev.ID()
	// A root with a note of 32 KiB is a little over that in ciphertext.
	devs := rootsOf(t, w, w.server, 40, 33<<10)
	c, ctx, asked := counted(t, w, w.server, peer)

	roots, err := c.GetRoots(ctx, peer, w.server.key)
	if err != nil || len(roots) != 40 {
		t.Fatalf("forty roots: %d %v", len(roots), err)
	}
	for i, e := range roots {
		if e.Device != devs[i] || e.Member != w.server.key || len(e.Ciphertext) != 33<<10 || e.Verify("testnet") != nil {
			t.Fatalf("root %d: device %s, %d bytes, %v", i, e.Device.Short(), len(e.Ciphertext), e.Verify("testnet"))
		}
	}
	// About 1.3 MiB in pages of half a mebibyte.
	if n := asked.Load(); n != 3 {
		t.Fatalf("forty roots came in %d requests", n)
	}

	// An asker of the version before the pages is answered the old way:
	// every root in one message, which these do not fit, as before.
	if _, _, err := c.exchange(ctx, peer, &Request{Type: TypeGetRoots, Member: w.server.key}); err == nil {
		t.Fatal("forty roots with full notes fitted one message")
	}
	// A page is asked for from a device on: the answer begins after it.
	st, resp, err := c.exchange(ctx, peer, &Request{Type: TypeGetRoots, Member: w.server.key, Paged: true, AfterDevice: devs[37]})
	if err != nil || len(resp.Roots) != 2 || resp.Roots[0].Device != devs[38] || resp.Roots[1].Device != devs[39] || resp.More {
		t.Fatalf("the page after the 38th device: %+v %v", resp, err)
	}
	done(st)

	// Another member's device is refused a page as it is refused the whole.
	other := newMember(t, 3, identity.RoleClient)
	w.pol.mu.Lock()
	w.pol.active[other.key] = true
	w.pol.mu.Unlock()
	oc, octx, _ := counted(t, w, other, peer)
	if _, err := oc.GetRoots(octx, peer, w.server.key); !isStatus(err, StatusRefused) {
		t.Fatalf("pages of another member's roots: %v", err)
	}
}

// requestBefore is the request as a server before the pages reads it: it
// has neither of the two fields, and skips them as it skips every field
// it does not know.
type requestBefore struct {
	Type   string       `cbor:"type"`
	Member identity.Key `cbor:"member"`
}

// A storage server of a version before the pages answers the same
// request with every root in one message and says nothing of more: that
// answer is the one page, and it is asked once.
func TestAServerBeforeThePagesIsAskedTheOldWay(t *testing.T) {
	w := newWorld(t)
	devs := rootsOf(t, w, w.server, 10, 33<<10)
	// The server of the version before: get-roots as agent 3.0.65 answers it.
	before := newMember(t, 7, identity.RoleClient, identity.RoleStorage)
	var saw atomic.Int64
	w.endpoint(t, before, func(peer identity.Peer, _ string, st wire.Stream) {
		defer st.Close()
		defer st.CancelRead(0)
		var req requestBefore
		if err := readMsg(st, &req); err != nil || req.Type != TypeGetRoots || req.Member != peer.Member {
			_ = refuse(st, StatusBad, "not a request this test's server answers")
			return
		}
		saw.Add(1)
		recs, err := w.st.Roots(req.Member)
		if err != nil {
			_ = refuse(st, StatusFailed, err.Error())
			return
		}
		resp := Response{Status: StatusOK}
		for _, r := range recs {
			if e, err := DecodeRoot(r.Envelope); err == nil {
				resp.Roots = append(resp.Roots, e)
			}
		}
		_ = writeMsg(st, resp)
	})
	c, ctx, asked := counted(t, w, w.server, before.dev.ID())
	roots, err := c.GetRoots(ctx, before.dev.ID(), w.server.key)
	if err != nil || len(roots) != 10 || asked.Load() != 1 || saw.Load() != 1 {
		t.Fatalf("a server before the pages: %d roots in %d requests, %v", len(roots), asked.Load(), err)
	}
	for i, e := range roots {
		if e.Device != devs[i] || e.Verify("testnet") != nil {
			t.Fatalf("root %d: %s", i, e.Device.Short())
		}
	}
}

// An answer that says more follows and does not move on is no answer:
// the roots of a server are all of them or an error, never a part.
func TestPagesThatDoNotMoveOn(t *testing.T) {
	w := newWorld(t)
	devs := rootsOf(t, w, w.server, 3, 100)
	answers := map[string]func(req *Request, all []*RootEnvelope) Response{
		"the same page again": func(_ *Request, all []*RootEnvelope) Response {
			return Response{Status: StatusOK, Roots: all[:1], More: true}
		},
		"an empty page with more to follow": func(req *Request, all []*RootEnvelope) Response {
			if req.AfterDevice == (identity.Key{}) {
				return Response{Status: StatusOK, Roots: all[:2], More: true}
			}
			return Response{Status: StatusOK, More: true}
		},
		"a page that goes back": func(req *Request, all []*RootEnvelope) Response {
			if req.AfterDevice == (identity.Key{}) {
				return Response{Status: StatusOK, Roots: all[1:3], More: true}
			}
			return Response{Status: StatusOK, Roots: all[:1], More: true}
		},
	}
	b := byte(20)
	for name, answer := range answers {
		b++
		srv := newMember(t, b, identity.RoleClient, identity.RoleStorage)
		var saw atomic.Int64
		w.endpoint(t, srv, func(_ identity.Peer, _ string, st wire.Stream) {
			defer st.Close()
			defer st.CancelRead(0)
			var req Request
			if err := readMsg(st, &req); err != nil {
				return
			}
			saw.Add(1)
			recs, _ := w.st.Roots(req.Member)
			var all []*RootEnvelope
			for _, r := range recs {
				if e, err := DecodeRoot(r.Envelope); err == nil {
					all = append(all, e)
				}
			}
			_ = writeMsg(st, answer(&req, all))
		})
		c, ctx, _ := counted(t, w, w.server, srv.dev.ID())
		roots, err := c.GetRoots(ctx, srv.dev.ID(), w.server.key)
		if err == nil || roots != nil || saw.Load() > 3 {
			t.Errorf("%s: %d roots after %d requests, %v", name, len(roots), saw.Load(), err)
		}
	}
	// The server of this version answers the three in one page.
	c, ctx, asked := counted(t, w, w.server, w.server.dev.ID())
	roots, err := c.GetRoots(ctx, w.server.dev.ID(), w.server.key)
	if err != nil || len(roots) != 3 || asked.Load() != 1 || roots[0].Device != devs[0] || !bytes.Equal(roots[2].Device[:], devs[2][:]) {
		t.Fatalf("three small roots: %d in %d requests, %v", len(roots), asked.Load(), err)
	}
	// And an asker of the version before the pages, which sets neither
	// field, is answered as it always was: the three in one message.
	st, resp, err := c.exchange(ctx, w.server.dev.ID(), &Request{Type: TypeGetRoots, Member: w.server.key})
	if err != nil || len(resp.Roots) != 3 || resp.More {
		t.Fatalf("an asker before the pages: %+v %v", resp, err)
	}
	done(st)
}

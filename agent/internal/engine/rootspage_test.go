package engine

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/shareproto"
	"github.com/adefilippo83/redundanet/agent/internal/store"
)

// A member with forty devices, the root of each carrying a note at its
// longest (32 KiB, RFC 0003): 1.3 MiB of roots on every storage server,
// more than one message holds. Each device reads them all, in pages.
func TestAMemberWithFortyDevicesAndFullNotesReadsItsRoots(t *testing.T) {
	g, alice, _ := newGrid(t)
	e, laptop := g.engineFor(t, alice)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	fullNote := func(i int) string {
		raw := make([]byte, 24<<10)
		if _, err := rand.Read(raw); err != nil {
			t.Fatal(err)
		}
		// 32 KiB of text that does not compress, as a tail is.
		return fmt.Sprintf("s3t1:%02d", i) + base64.RawStdEncoding.EncodeToString(raw)[:32<<10-7]
	}
	notes := map[identity.Key]string{laptop.dev.ID(): fullNote(0)}
	// This device's own root, through the engine.
	if _, err := e.PutRoot(ctx, Root{IndexCap: "", Note: notes[laptop.dev.ID()]}); err != nil {
		t.Fatal(err)
	}
	// Thirty-nine more devices of the member, their roots as each would
	// have published them, on every storage server.
	for i := 1; i < 40; i++ {
		d := deviceOf(t, alice.seed, identity.RoleClient)
		notes[d.dev.ID()] = fullNote(i)
		ct, err := e.sealRoot(Root{WrittenAt: g.clock(), IndexCap: "", Note: notes[d.dev.ID()]})
		if err != nil {
			t.Fatal(err)
		}
		env, err := shareproto.SignRoot("testnet", d.dev, d.cert, 1, ct)
		if err != nil {
			t.Fatal(err)
		}
		enc, err := env.Encode()
		if err != nil {
			t.Fatal(err)
		}
		for _, node := range g.servers {
			if err := node.store.PutRoot(store.RootRecord{Member: alice.key, Device: d.dev.ID(), Version: 1, Envelope: enc}); err != nil {
				t.Fatal(err)
			}
		}
	}
	// What a server holds for the member is more than a message.
	for _, node := range g.servers {
		recs, err := node.store.Roots(alice.key)
		size := 0
		for _, r := range recs {
			size += len(r.Envelope)
		}
		if err != nil || len(recs) != 40 || size <= 1<<20 {
			t.Fatalf("a server holds %d roots of %d bytes: %v", len(recs), size, err)
		}
	}
	roots, err := e.GetRoots(ctx, alice.key)
	if err != nil || roots.Servers != 2 || roots.Answered != 2 || len(roots.Views) != 40 {
		t.Fatalf("roots: %d views from %d of %d servers, %v", len(roots.Views), roots.Answered, roots.Servers, err)
	}
	if err := roots.Trusted(); err != nil {
		t.Fatalf("the reading is not one to build on: %v", err)
	}
	for _, v := range roots.Views {
		if v.Root == nil || v.Root.Note != notes[v.Device] || len(v.Root.Note) != 32<<10 {
			t.Fatalf("the root of device %s: %+v", v.Device.Short(), v.Root != nil)
		}
	}
}

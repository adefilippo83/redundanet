package s3

import (
	"context"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// A storage node that holds no key (RFC 0006) is a device of its member
// to the mesh and no device for a bucket. A bucket shared with every
// device of the member is not shared with it, and neither is one shared
// with it by its key: it is answered as for a bucket that is not there,
// with the word in its certificate or with the storage role alone. The
// same device with the client role is answered.
func TestAKeylessDeviceIsAnsweredForNoBucket(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	k := n.device(own, nil)
	k.must(k.do("PUT", "/forall", nil, nil, nil), 200)
	k.must(k.do("PUT", "/byname", nil, nil, nil), 200)
	k.put("forall", "kept", []byte("kept"))
	k.put("byname", "kept", []byte("kept"))

	var seed identity.Seed
	seed[0] = 41
	dev, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.s.Share(ctx, "forall", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := k.s.Share(ctx, "byname", []identity.Key{dev.ID()}); err != nil {
		t.Fatal(err)
	}
	as := func(roles ...string) identity.Peer {
		cert, err := identity.Issue(seed, identity.Certificate{Network: "testnet", Device: dev.ID(), Roles: roles, IssuedAt: time.Now(), Serial: 4})
		if err != nil {
			t.Fatal(err)
		}
		return identity.Peer{Device: dev.ID(), Member: seed.MemberKey(), Certificate: cert}
	}
	for name, node := range map[string]identity.Peer{
		"with the word":    as(identity.RoleStorage, identity.RoleKeyless),
		"the storage role": as(identity.RoleStorage),
	} {
		gone := hearAs(t, k.s, node, question{Op: askList, Bucket: "nothing"})
		if gone.Status != 403 || gone.Code != "AccessDenied" {
			t.Fatalf("%s: a bucket that is not there: %+v", name, gone)
		}
		for _, bucket := range []string{"forall", "byname"} {
			for what, h := range map[string]*heard{
				"its listing": hearAs(t, k.s, node, question{Op: askList, Bucket: bucket, Max: 10}),
				"an entry":    hearAs(t, k.s, node, question{Op: askEntry, Bucket: bucket, Key: "kept"}),
				"its uploads": hearAs(t, k.s, node, question{Op: askUpload, Bucket: bucket}),
				"a change":    hearAs(t, k.s, node, question{Op: askChange, Bucket: bucket, Recs: []record{{Op: opDelete, Bucket: bucket, Key: "kept"}}}),
			} {
				if h.Status != gone.Status || h.Code != gone.Code || h.Message != gone.Message || len(h.Items) != 0 || h.Entry != nil || h.Upload != nil || len(h.Uploads) != 0 {
					t.Errorf("%s: it asked the bucket %q for %s and was not answered as for a bucket that is not there: %+v", name, bucket, what, h)
				}
			}
		}
	}
	// The same device with the client role: both buckets are shared with
	// it, and the object the node asked to delete is there.
	for name, plain := range map[string]identity.Peer{
		"a computer":                  as(identity.RoleClient),
		"a storage node with the key": as(identity.RoleClient, identity.RoleStorage),
	} {
		for _, bucket := range []string{"forall", "byname"} {
			h := hearAs(t, k.s, plain, question{Op: askList, Bucket: bucket, Max: 10})
			if h.Status != 0 || len(h.Items) != 1 || h.Items[0].Key != "kept" {
				t.Errorf("%s asked the bucket %q for its listing: %+v", name, bucket, h)
			}
		}
	}
}

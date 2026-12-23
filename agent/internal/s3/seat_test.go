package s3

import (
	"context"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// hearAs is hear, for a peer with its certificate.
func hearAs(t *testing.T, s *Service, from identity.Peer, q question) *heard {
	t.Helper()
	q.V = askVersion
	raw, err := identity.Marshal(&q)
	if err != nil {
		t.Fatal(err)
	}
	out, err := s.Kept(context.Background(), from, raw)
	if err != nil {
		t.Fatal(err)
	}
	var h heard
	if err := identity.Unmarshal(out, &h); err != nil {
		t.Fatalf("an answer that does not read: %v", err)
	}
	return &h
}

// A seat (RFC 0005) is answered for the buckets it was lent with and for
// no other, and none is lent yet: a bucket shared with every device of the
// member is not shared with a seat, nor is one shared with the seat's own
// device by name. Each is answered as a bucket that is not there, and
// nothing a seat asked for is made. The same device without the seat's
// certificate is answered.
func TestASeatIsAnsweredForNoBucket(t *testing.T) {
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
	cert, err := identity.Issue(seed, identity.Certificate{Network: "testnet", Device: dev.ID(), Roles: []string{identity.RoleSeat}, IssuedAt: time.Now(), Serial: 4})
	if err != nil {
		t.Fatal(err)
	}
	seat := identity.Peer{Device: dev.ID(), Member: seed.MemberKey(), Certificate: cert}
	plain := identity.Peer{Device: dev.ID(), Member: seed.MemberKey()}

	if _, err := k.s.Share(ctx, "forall", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := k.s.Share(ctx, "byname", []identity.Key{dev.ID()}); err != nil {
		t.Fatal(err)
	}
	gone := hearAs(t, k.s, seat, question{Op: askList, Bucket: "nothing"})
	if gone.Status != 403 || gone.Code != "AccessDenied" {
		t.Fatalf("a bucket that is not there: %+v", gone)
	}
	for _, bucket := range []string{"forall", "byname"} {
		for what, h := range map[string]*heard{
			"its listing": hearAs(t, k.s, seat, question{Op: askList, Bucket: bucket, Max: 10}),
			"an entry":    hearAs(t, k.s, seat, question{Op: askEntry, Bucket: bucket, Key: "kept"}),
			"its uploads": hearAs(t, k.s, seat, question{Op: askUpload, Bucket: bucket}),
			"a change":    hearAs(t, k.s, seat, question{Op: askChange, Bucket: bucket, Recs: []record{{Op: opDelete, Bucket: bucket, Key: "kept"}}}),
		} {
			if h.Status != gone.Status || h.Code != gone.Code || h.Message != gone.Message || len(h.Items) != 0 || h.Entry != nil || h.Upload != nil || len(h.Uploads) != 0 {
				t.Errorf("a seat asked the bucket %q for %s and was not answered as for a bucket that is not there: %+v", bucket, what, h)
			}
		}
		// The same device, were it no seat, is answered: the bucket is
		// shared with it, and the object the seat asked to delete is there.
		h := hearAs(t, k.s, plain, question{Op: askList, Bucket: bucket, Max: 10})
		if h.Status != 0 || len(h.Items) != 1 || h.Items[0].Key != "kept" {
			t.Errorf("a device that is no seat asked the bucket %q for its listing: %+v", bucket, h)
		}
	}
}

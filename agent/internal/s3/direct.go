package s3

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"net/http"
)

// The same changes without HTTP: for the agent's other parts, and for
// tests in their packages.

// MakeBucket makes a bucket. It is folded before this answers: an empty
// tree and its snapshot are written, so that the bucket is in the index,
// where every other part of the agent and every other device of the
// member finds it.
func (g *Gateway) MakeBucket(ctx context.Context, name string) *apiError {
	if !bucketName.MatchString(name) {
		return &apiError{http.StatusBadRequest, "InvalidBucketName", "a bucket's name is 3 to 63 lower-case letters, digits, dots and hyphens"}
	}
	if err := g.ready(ctx); err != nil {
		return asAPI(err)
	}
	if g.awaited(name) {
		return errAwaited
	}
	if g.cfg.Seat {
		return errSeatKeeps
	}
	e := g.commit(ctx, record{Op: opMake, Bucket: name})
	if e != nil && e.Code != "BucketAlreadyOwnedByYou" {
		return e
	}
	// A bucket that was made and whose fold did not complete is folded
	// when it is asked for again.
	g.mu.Lock()
	b := g.buckets[name]
	unfolded := b != nil && b.top == ""
	g.mu.Unlock()
	if unfolded {
		if err := g.Fold(ctx); err != nil {
			return asAPI(err)
		}
	}
	return e
}

// PutBytes stores an object.
func (g *Gateway) PutBytes(ctx context.Context, bucket, key string, body []byte) error {
	if err := g.ready(ctx); err != nil {
		return err
	}
	if _, _, e := splitKey(key); e != nil {
		return e
	}
	caps, small, err := g.store(ctx, bytes.NewReader(body), int64(len(body)), true)
	if err != nil {
		return err
	}
	now := g.cfg.Now()
	sum := md5.Sum(body)
	m := meta{ETag: hex.EncodeToString(sum[:]), Modified: now.UnixNano()}
	if e := g.commit(ctx, record{Op: opPut, Bucket: bucket, Key: key, Entry: entryOf(caps, small, int64(len(body)), &m, now.UnixNano())}); e != nil {
		return e
	}
	return nil
}

// DeleteKey removes a key.
func (g *Gateway) DeleteKey(ctx context.Context, bucket, key string) error {
	if err := g.ready(ctx); err != nil {
		return err
	}
	if e := g.commit(ctx, record{Op: opDelete, Bucket: bucket, Key: key}); e != nil {
		return e
	}
	return nil
}

// GetBytes reads an object whole.
func (g *Gateway) GetBytes(ctx context.Context, bucket, key string) ([]byte, error) {
	if err := g.ready(ctx); err != nil {
		return nil, err
	}
	b := g.bucket(bucket)
	if b == nil {
		return nil, errNoSuchBucket
	}
	elems, folder, e := splitKey(key)
	if e != nil {
		return nil, e
	}
	n, err := g.find(ctx, b, elems)
	if err != nil {
		return nil, err
	}
	if n == nil || n.isDir() || folder {
		return nil, errNoSuchKey
	}
	en := n.e // an object's node is never changed, only replaced
	var buf bytes.Buffer
	if err := g.read(ctx, &buf, &en, 0, en.Size); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Keys lists a bucket's keys in order.
func (g *Gateway) Keys(ctx context.Context, bucket string) ([]string, error) {
	if err := g.ready(ctx); err != nil {
		return nil, err
	}
	b := g.bucket(bucket)
	if b == nil {
		return nil, errNoSuchBucket
	}
	l, _, err := g.list(ctx, b, "", "", false, 1<<30)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(l))
	for i := range l {
		keys = append(keys, l[i].Key)
	}
	return keys, nil
}

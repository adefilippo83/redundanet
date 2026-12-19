package object

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
)

// told is the sources of an object that note what a decoder tells and
// asks them, in order, and fail where the test says.
type told struct {
	e     *encoded
	log   []string
	fails func(share, segment int) error
}

func (c *told) sources(shares ...int) []Source {
	var out []Source
	for _, i := range shares {
		i := i
		out = append(out, Source{Share: i, Hashes: c.e.BlockHashes[i],
			Prime: func(from, to int) { c.log = append(c.log, fmt.Sprintf("prime %d %d-%d", i, from, to)) },
			Read: func(_ context.Context, s int) ([]byte, error) {
				c.log = append(c.log, fmt.Sprintf("read %d %d", i, s))
				if c.fails != nil {
					if err := c.fails(i, s); err != nil {
						return nil, err
					}
				}
				return c.e.blocks[i][s], nil
			}})
	}
	return out
}

func (c *told) taken() []string {
	out := c.log
	c.log = nil
	return out
}

// A decoder tells the k sources it starts with which segments it will
// read, each before any is read, so that sources over a network ask for
// them side by side; a spare is told when the decoder first turns to it,
// from the segment it is at.
func TestTheDecoderTellsItsSourcesWhatItWillRead(t *testing.T) {
	o := newOwner(t, 1, 11)
	p := Params{K: 2, N: 4, SegmentSize: 4096, Cipher: CipherAESGCM}
	data := pattern(2*4096+700, 3)
	c := &told{e: encodeAll(t, o, data, p)}
	ctx := context.Background()

	// Given out of order and with a share the decoder does not need.
	var out bytes.Buffer
	if err := Decode(ctx, &out, c.e.cap, &c.e.Descriptor, &o.conv, c.sources(3, 1, 0)); err != nil || !bytes.Equal(out.Bytes(), data) {
		t.Fatal(err)
	}
	want := []string{"prime 0 0-3", "prime 1 0-3", "read 0 0", "read 1 0", "read 0 1", "read 1 1", "read 0 2", "read 1 2"}
	if got := c.taken(); !reflect.DeepEqual(got, want) {
		t.Fatalf("a whole object:\n got %v\nwant %v", got, want)
	}
	// A range: the segments of the range, and nothing of an empty one.
	out.Reset()
	if err := DecodeRange(ctx, &out, c.e.cap, &c.e.Descriptor, c.sources(0, 1, 2), 1, 3); err != nil || !bytes.Equal(out.Bytes(), data[4096:]) {
		t.Fatal(err)
	}
	want = []string{"prime 0 1-3", "prime 1 1-3", "read 0 1", "read 1 1", "read 0 2", "read 1 2"}
	if got := c.taken(); !reflect.DeepEqual(got, want) {
		t.Fatalf("a range:\n got %v\nwant %v", got, want)
	}
	if err := DecodeRange(ctx, &out, c.e.cap, &c.e.Descriptor, c.sources(0, 1, 2), 2, 2); err != nil {
		t.Fatal(err)
	}
	if got := c.taken(); len(got) != 0 {
		t.Fatalf("an empty range: %v", got)
	}
	// A share that fails from the second segment on: the spare is told
	// when it is first needed, from that segment, once; the share that
	// fails is asked at every segment, and it is its own part to fail
	// fast.
	gone := errors.New("gone")
	c.fails = func(share, segment int) error {
		if share == 1 && segment >= 1 {
			return gone
		}
		return nil
	}
	out.Reset()
	if err := Decode(ctx, &out, c.e.cap, &c.e.Descriptor, &o.conv, c.sources(0, 1, 2, 3)); err != nil || !bytes.Equal(out.Bytes(), data) {
		t.Fatal(err)
	}
	want = []string{"prime 0 0-3", "prime 1 0-3", "read 0 0", "read 1 0",
		"read 0 1", "read 1 1", "prime 2 1-3", "read 2 1",
		"read 0 2", "read 1 2", "read 2 2"}
	if got := c.taken(); !reflect.DeepEqual(got, want) {
		t.Fatalf("with a share that fails:\n got %v\nwant %v", got, want)
	}
	// A source without Prime is read as it always was.
	plain := c.e.sources(0, 1)
	out.Reset()
	if err := Decode(ctx, &out, c.e.cap, &c.e.Descriptor, &o.conv, plain); err != nil || !bytes.Equal(out.Bytes(), data) {
		t.Fatal(err)
	}
}

// A segment that fewer than k sources give is, when the caller says so,
// asked of them once more: they are told again, from that segment, and
// what was decoded before it is neither lost nor written twice. Without
// the caller's word, or with its no, the decoder ends there as it did.
func TestASegmentIsAskedForAgainWhenTheCallerSaysSo(t *testing.T) {
	o := newOwner(t, 1, 11)
	p := Params{K: 2, N: 3, SegmentSize: 4096, Cipher: CipherAESGCM}
	data := pattern(3*4096+5, 4)
	c := &told{e: encodeAll(t, o, data, p)}
	gone := errors.New("gone")
	// Every source fails at segment 1, the first time it is asked for it.
	failed := map[int]bool{}
	c.fails = func(share, segment int) error {
		if segment == 1 && !failed[share] {
			failed[share] = true
			return gone
		}
		return nil
	}
	var asked []string
	ctx := WithRetry(context.Background(), func(segment int, errs []error) bool {
		asked = append(asked, fmt.Sprintf("segment %d, %d errors, %v", segment, len(errs), errors.Is(errs[0], gone)))
		return true
	})
	var out bytes.Buffer
	if err := Decode(ctx, &out, c.e.cap, &c.e.Descriptor, &o.conv, c.sources(0, 1, 2)); err != nil || !bytes.Equal(out.Bytes(), data) {
		t.Fatalf("decode with a segment asked for again: %v (%d of %d bytes)", err, out.Len(), len(data))
	}
	if !reflect.DeepEqual(asked, []string{"segment 1, 3 errors, true"}) {
		t.Fatalf("the caller was asked %v", asked)
	}
	want := []string{"prime 0 0-4", "prime 1 0-4", "read 0 0", "read 1 0",
		"read 0 1", "read 1 1", "prime 2 1-4", "read 2 1",
		"prime 0 1-4", "prime 1 1-4", "read 0 1", "read 1 1",
		"read 0 2", "read 1 2", "read 0 3", "read 1 3"}
	if got := c.taken(); !reflect.DeepEqual(got, want) {
		t.Fatalf("with a segment asked for again:\n got %v\nwant %v", got, want)
	}

	// The same for a range.
	failed, asked = map[int]bool{}, nil
	out.Reset()
	if err := DecodeRange(ctx, &out, c.e.cap, &c.e.Descriptor, c.sources(0, 1, 2), 1, 3); err != nil || !bytes.Equal(out.Bytes(), data[4096:3*4096]) {
		t.Fatalf("a range with a segment asked for again: %v", err)
	}
	if len(asked) != 1 {
		t.Fatalf("the caller was asked %v", asked)
	}
	c.taken()

	// The caller's no, and no caller: the decoder ends at the segment,
	// with what the last source said, having written what came before.
	for _, ctx := range []context.Context{context.Background(), WithRetry(context.Background(), func(int, []error) bool { return false })} {
		failed = map[int]bool{}
		out.Reset()
		err := Decode(ctx, &out, c.e.cap, &c.e.Descriptor, &o.conv, c.sources(0, 1, 2))
		if !errors.Is(err, ErrNotEnoughShares) || !bytes.Equal(out.Bytes(), data[:4096]) {
			t.Fatalf("without a second try: %v, %d bytes written", err, out.Len())
		}
	}
	// A caller that always says yes is asked every time the segment
	// fails: stopping is its part, and a cancelled context stops it too.
	c.fails = func(_, segment int) error {
		if segment == 1 {
			return gone
		}
		return nil
	}
	times := 0
	cctx, cancel := context.WithCancel(context.Background())
	rctx := WithRetry(cctx, func(int, []error) bool {
		if times++; times == 5 {
			cancel()
		}
		return true
	})
	out.Reset()
	if err := Decode(rctx, &out, c.e.cap, &c.e.Descriptor, &o.conv, c.sources(0, 1, 2)); !errors.Is(err, ErrNotEnoughShares) || times != 5 {
		t.Fatalf("a caller that always says yes: %v after %d times", err, times)
	}
}

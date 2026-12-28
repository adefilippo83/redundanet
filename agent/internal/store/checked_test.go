package store

import (
	"context"
	"testing"
	"time"
)

// What a node read back lately is counted from the index, and not more
// often than once in an hour: the count is in every heartbeat, and a
// heartbeat that changed is sent again to every hub.
func TestWhatWasReadBackLately(t *testing.T) {
	s, c := newStore(t)
	o := newOwner(t, 1)
	putAll(t, s, encode(t, o, data(7000, 4)), 0)
	putAll(t, s, encode(t, o, data(7000, 5)), 0)
	want := func(n int64, why string) {
		t.Helper()
		if got, err := s.Checked(); err != nil || got != n {
			t.Fatalf("%s: %d checked, %v; want %d", why, got, err, n)
		}
	}
	want(0, "before any check")
	scrub := func() {
		t.Helper()
		if checked, failed, err := s.Scrub(context.Background(), 1); err != nil || checked != 1 || failed != 0 {
			t.Fatalf("scrub: checked %d failed %d err %v", checked, failed, err)
		}
	}
	c.t = c.t.Add(10 * time.Minute)
	scrub()
	want(0, "within the hour the count stands")
	c.t = c.t.Add(checkedEvery)
	want(1, "an hour on")
	scrub()
	c.t = c.t.Add(checkedEvery)
	want(2, "both read back")
	// A share whose last check is older than the days counts no more:
	// the node is behind with it.
	c.t = c.t.Add(CheckedDays*24*time.Hour - 90*time.Minute)
	want(1, "the first check is older than the days")
	c.t = c.t.Add(2 * time.Hour)
	want(0, "both checks are older than the days")
}

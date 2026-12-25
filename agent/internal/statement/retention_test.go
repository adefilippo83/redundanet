package statement

import (
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/fxamacker/cbor/v2"
)

// kept is a retention as a storage device states it: a lock of 150 days
// in force since it was raised, and a weaker one of 30 that waits.
func kept() Retention {
	return Retention{Head: Head{Seq: 12, At: time.Date(2026, 12, 26, 0, 10, 0, 0, time.UTC)}, Days: 150, Since: time.Date(2026, 12, 25, 1, 46, 12, 0, time.UTC),
		NextDays: 30, NextAt: time.Date(2027, 5, 24, 9, 30, 0, 0, time.UTC), DaySeconds: 86400}
}

// The bytes of a retention's statement and its signature are pinned: a
// change to a field, to the order or to the domain is a change of format.
func TestKnownAnswersOfARetention(t *testing.T) {
	dev, cert := signer(t, "kat")
	r, err := SignRetention(dev, cert, kept())
	if err != nil {
		t.Fatal(err)
	}
	if got, want := hex.EncodeToString(r.Body), retentionKAT; got != want {
		t.Errorf("the retention's bytes:\n got %s\nwant %s", got, want)
	}
	if got, want := hex.EncodeToString(r.Signature), retentionSignatureKAT; got != want {
		t.Errorf("the retention's signature:\n got %s\nwant %s", got, want)
	}
	if got, want := strings.Join(keysOf(t, r.Body), " "), "at day_seconds days device member network next_at next_days seq since v"; got != want {
		t.Errorf("the retention's fields:\n got %s\nwant %s", got, want)
	}

	// A lock in force with nothing waiting: the fields of what waits are
	// not there at all.
	plain := kept()
	plain.NextDays, plain.NextAt = 0, time.Time{}
	p, err := SignRetention(dev, cert, plain)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := hex.EncodeToString(p.Body), retentionPlainKAT; got != want {
		t.Errorf("the bytes of a retention with nothing waiting:\n got %s\nwant %s", got, want)
	}
	if got, want := strings.Join(keysOf(t, p.Body), " "), "at day_seconds days device member network seq since v"; got != want {
		t.Errorf("the fields of a retention with nothing waiting:\n got %s\nwant %s", got, want)
	}
	// A device that never had a lock says no days and no moment; its day
	// it says all the same.
	never, err := SignRetention(dev, cert, Retention{Head: kept().Head, DaySeconds: 86400})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(keysOf(t, never.Body), " "), "at day_seconds days device member network seq v"; got != want {
		t.Errorf("the fields of a retention of no lock:\n got %s\nwant %s", got, want)
	}
	// A lock that waits to be none at all: the moment is there, and no
	// days.
	none := kept()
	none.NextDays = 0
	n, err := SignRetention(dev, cert, none)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(keysOf(t, n.Body), " "), "at day_seconds days device member network next_at seq since v"; got != want {
		t.Errorf("the fields of a retention that waits to be none:\n got %s\nwant %s", got, want)
	}
	if st, err := n.Retention(); err != nil || !st.Waiting() || st.NextDays != 0 || st.Days != 150 {
		t.Errorf("a retention that waits to be none, read back: %+v, %v", st, err)
	}
}

func TestVerifyOfARetention(t *testing.T) {
	dev, cert := signer(t, "kat")
	r, err := SignRetention(dev, cert, kept())
	if err != nil {
		t.Fatal(err)
	}
	sent, err := r.Encode()
	if err != nil {
		t.Fatal(err)
	}
	back, err := Decode(sent)
	if err != nil {
		t.Fatal(err)
	}
	if h, err := back.Verify("kat"); err != nil || h.Seq != 12 || h.Device != dev.ID() {
		t.Fatalf("%+v, %v", h, err)
	}
	if _, err := back.Verify("other"); err == nil {
		t.Error("a retention was taken for another network")
	}
	st, err := back.Retention()
	if err != nil || st.Days != 150 || !st.Since.Equal(kept().Since) || !st.Waiting() || st.NextDays != 30 || !st.NextAt.Equal(kept().NextAt) || !st.FullDays() {
		t.Fatalf("the retention read back: %+v, %v", st, err)
	}
	// One kind's body under another kind's name does not read, either
	// way.
	for _, kind := range []string{KindScrub, KindInventory, KindRestoreTest, KindBackup} {
		swapped := *back
		swapped.Kind = kind
		swapped.Signature = dev.Sign(kind, swapped.Body)
		if _, err := swapped.Verify("kat"); err == nil {
			t.Errorf("a retention was taken for a %s", kind)
		}
	}
	if sc, err := SignScrub(dev, cert, scrubbed()); err != nil {
		t.Fatal(err)
	} else {
		sc.Kind = KindRetention
		sc.Signature = dev.Sign(KindRetention, sc.Body)
		if _, err := sc.Verify("kat"); err == nil {
			t.Error("a scrub was taken for a retention")
		}
	}
	if _, err := r.Scrub(); err == nil {
		t.Error("a retention was read as a scrub")
	}
	// A field this version does not have is an error, not something
	// passed over: a new field is a new version.
	var m map[string]any
	if err := cbor.Unmarshal(r.Body, &m); err != nil {
		t.Fatal(err)
	}
	m["held"] = 3
	more, err := cbor.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	extra := &Signed{Kind: KindRetention, Body: more, Signature: dev.Sign(KindRetention, more), Certificate: *cert}
	if _, err := extra.Verify("kat"); err == nil || !strings.Contains(err.Error(), "retention") {
		t.Errorf("a retention with a field this version does not have: %v", err)
	}

	// A device started for a trial says its day, and nobody takes its
	// days for days.
	trial := kept()
	trial.DaySeconds = 20
	if s, err := SignRetention(dev, cert, trial); err != nil {
		t.Fatal(err)
	} else if st, err := s.Retention(); err != nil || st.FullDays() || st.DaySeconds != 20 {
		t.Errorf("the retention of a device on a trial's day: %+v, %v", st, err)
	}

	// What is not signed, and what a reader refuses when someone signed
	// it all the same.
	for name, change := range map[string]func(*Retention){
		"days below zero":                        func(r *Retention) { r.Days = -1 },
		"days that wait below zero":              func(r *Retention) { r.NextDays = -1 },
		"no day":                                 func(r *Retention) { r.DaySeconds = 0 },
		"a day longer than 24 hours":             func(r *Retention) { r.DaySeconds = 86401 },
		"a lock that waits from no moment":       func(r *Retention) { r.NextAt = time.Time{} },
		"a lock that waits and is not weaker":    func(r *Retention) { r.NextDays = 150 },
		"a stronger lock that waits":             func(r *Retention) { r.NextDays = 365 },
		"no lock, and none that waits to be one": func(r *Retention) { r.Days, r.NextDays = 0, 0 },
	} {
		bad := kept()
		change(&bad)
		if _, err := SignRetention(dev, cert, bad); err == nil {
			t.Errorf("a retention with %s was signed", name)
		}
		h, err := head(dev, cert, bad.Head)
		if err != nil {
			t.Fatal(err)
		}
		bad.Head = h
		if forced, err := seal(dev, cert, KindRetention, bad); err != nil {
			t.Fatal(err)
		} else if _, err := forced.Verify("kat"); err == nil {
			t.Errorf("a retention with %s was taken", name)
		}
	}
	// A clock that was set back is no reason to say nothing: the times
	// are not held to one another.
	back2 := kept()
	back2.Since = back2.At.Add(time.Hour)
	if _, err := SignRetention(dev, cert, back2); err != nil {
		t.Errorf("a retention in force since after it was signed, by a clock that was set back: %v", err)
	}
	if !Known(KindRetention) {
		t.Error("this program does not know the retention")
	}
}

// Made on 25 December 2026 by the code as it was first written, and read
// field by field before they were pinned.
const (
	retentionKAT          = "ab6176016261741a6b2f05d8637365710c646461797318966573696e63651a6b2dcae46664657669636558204fd099ccd47d7893dfe9ec24414ecb0d9b5420232aad30d91c465be33cbe65c4666d656d6265725820adfb803f5041e815299ec043d77aab56b6bdf4fb9b79d2ce327abf01ac57169e676e6574776f726b636b6174676e6578745f61741a6bf3f898696e6578745f64617973181e6b6461795f7365636f6e64731a00015180"
	retentionSignatureKAT = "dc3c3b3251fa3bc11ebce6d2062313d71e3fa4110a2f714f184aa05eae12aca3ffd88e9b84b22b0364cd0012af580b0dffb45a82307e2df181bdede42d96470b"
	retentionPlainKAT     = "a96176016261741a6b2f05d8637365710c646461797318966573696e63651a6b2dcae46664657669636558204fd099ccd47d7893dfe9ec24414ecb0d9b5420232aad30d91c465be33cbe65c4666d656d6265725820adfb803f5041e815299ec043d77aab56b6bdf4fb9b79d2ce327abf01ac57169e676e6574776f726b636b61746b6461795f7365636f6e64731a00015180"
)

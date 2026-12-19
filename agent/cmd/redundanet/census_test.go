package main

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// TestTheShareCensusGoesOutAPageAtATime: what the agent hands the hub
// channel of its store's census is one frame's worth at a time, all of
// the store in the end, and nothing when the hub has the generation.
func TestTheShareCensusGoesOutAPageAtATime(t *testing.T) {
	disk, dataDir := t.TempDir(), t.TempDir()
	st, err := openStore(disk, dataDir, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	// Rows written straight into the index, as many as three frames take
	// and some: the census reads the index and no file.
	const shares = 3*wire.ShareChunk + 17
	db, err := sql.Open("sqlite", filepath.Join(disk, "redundanet3", "index.sqlite")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	owner := make([]byte, 32)
	owner[0] = 7
	for i := 1; i <= shares; i++ {
		si := make([]byte, 16)
		si[0], si[1] = byte(i>>8), byte(i)
		if _, err := tx.Exec(`INSERT INTO shares (si, n, owner, dhash, k, nn, size, state, segments, received, created, last_touched, verified, gen, place)
			VALUES (?, 0, ?, ?, 2, 4, 4096, 'complete', 1, 1, 1000, 1000, NULL, ?, 0)`, si, owner, make([]byte, 32), i); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tx.Exec(`UPDATE meta SET value = ? WHERE key = 'gen'`, shares); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	census := shareCensus(st)
	var frames []*wire.ShareCensus
	take := func(f *wire.ShareCensus) error { frames = append(frames, f); return nil }
	gen, err := census(0, take)
	if err != nil || gen != shares {
		t.Fatalf("the whole census: generation %d of %d, %v", gen, shares, err)
	}
	if len(frames) != 4 {
		t.Fatalf("%d shares went out in %d parts, four were meant to", shares, len(frames))
	}
	seen := map[[16]byte]bool{}
	for i, f := range frames {
		if n := len(f.Added) + len(f.Removed) + len(f.Tombstones); n > wire.ShareChunk || (n < wire.ShareChunk && i < len(frames)-1) {
			t.Fatalf("part %d of %d carries %d entries", i+1, len(frames), n)
		}
		if f.Since != 0 || f.Generation != shares {
			t.Fatalf("part %d is since %d of generation %d", i+1, f.Since, f.Generation)
		}
		for _, e := range f.Added {
			if seen[e.StorageIndex] || e.Size != 4096 || e.K != 2 || e.N != 4 || e.Owner[0] != 7 {
				t.Fatalf("part %d: a share named twice or not as stored: %+v", i+1, e)
			}
			seen[e.StorageIndex] = true
		}
	}
	if len(seen) != shares {
		t.Fatalf("%d of %d shares named", len(seen), shares)
	}

	// The hub has that generation: nothing is read and nothing sent.
	frames = nil
	if gen, err := census(shares, take); err != nil || gen != shares || len(frames) != 0 {
		t.Fatalf("an unchanged generation: %d parts, generation %d, %v", len(frames), gen, err)
	}
	// One share behind: that share and no other.
	if gen, err := census(shares-1, take); err != nil || gen != shares || len(frames) != 1 || len(frames[0].Added) != 1 || frames[0].Since != shares-1 {
		t.Fatalf("one share behind: %d parts, generation %d, %v", len(frames), gen, err)
	}
	// A device that is no storage device has no census to give.
	if shareCensus(nil) != nil {
		t.Fatal("a census without a store")
	}
}

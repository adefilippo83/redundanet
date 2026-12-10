package restore

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// A file the restore test reads back from the newest snapshot that uses
// an object under a delete token reads back all the same, since the owner
// may read within the window: the test passes on it, brings the object
// back, and says so. The walking test and the sample of one snapshot do.
func TestTheRestoreTestBringsBackWhatItReads(t *testing.T) {
	ctx := context.Background()
	t.Run("walk", func(t *testing.T) {
		w := newWalked(t)
		w.set("docs", map[string]int{"a.txt": 1000, "b.txt": 2000})
		a := w.caps[filepath.Join(w.home, "docs", "a.txt")]
		if err := w.e.Delete(ctx, a); err != nil {
			t.Fatal(err)
		}
		v, err := w.run(WalkOptions{Min: 10, For: time.Hour}, time.Second)
		if err != nil || len(v.Failed) != 0 || v.Verified != 2 || v.UnderToken != 1 || v.BroughtBack != 1 {
			t.Fatalf("walk: %+v %v", v, err)
		}
		if w.e.Tombstoned(a) {
			t.Fatal("a.txt's object is still under the token")
		}
	})
	t.Run("sample", func(t *testing.T) {
		w := newWalked(t)
		snap := w.set("docs", map[string]int{"a.txt": 1000, "b.txt": 2000})
		b := w.caps[filepath.Join(w.home, "docs", "b.txt")]
		if err := w.e.Delete(ctx, b); err != nil {
			t.Fatal(err)
		}
		v, err := Verify(ctx, w.e, snap, 5, w.at)
		if err != nil || len(v.Failed) != 0 || v.Verified != 2 || v.UnderToken != 1 || v.BroughtBack != 1 {
			t.Fatalf("sample: %+v %v", v, err)
		}
		if w.e.Tombstoned(b) {
			t.Fatal("b.txt's object is still under the token")
		}
	})
}

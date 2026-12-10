package logfile

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// lines writes n numbered lines of about 100 bytes.
func lines(t *testing.T, path string, n int) {
	t.Helper()
	var b bytes.Buffer
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "line %06d %s\n", i, strings.Repeat("x", 88))
	}
	if err := os.WriteFile(path, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A log over the bound keeps its newest end, from a line's start, beside
// it, and is emptied; one under it is left alone.
func TestTrim(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, Name)
	lines(t, path, 100) // 10,000 bytes
	if done, err := Trim(path, 20000, 3000); err != nil || done {
		t.Fatalf("under the bound: %v %v", done, err)
	}
	if done, err := Trim(path, 5000, 3000); err != nil || !done {
		t.Fatalf("over the bound: %v %v", done, err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Size() != 0 {
		t.Fatalf("the log after: %v %v", fi, err)
	}
	kept, err := os.ReadFile(path + ".1")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(kept, []byte("line ")) || !bytes.HasSuffix(kept, []byte("line 000099 "+strings.Repeat("x", 88)+"\n")) || len(kept) > 3000 || len(kept) < 2800 {
		t.Fatalf("kept %d bytes: %.40q ... ", len(kept), kept)
	}
	// Again later: the kept part is replaced, not added to.
	lines(t, path, 100)
	if done, err := Trim(path, 5000, 1000); err != nil || !done {
		t.Fatalf("the second time: %v %v", done, err)
	}
	if again, _ := os.ReadFile(path + ".1"); len(again) > 1000 {
		t.Fatalf("kept %d bytes the second time", len(again))
	}
	// No log: nothing to do.
	if done, err := Trim(filepath.Join(dir, "none.log"), 1, 1); err != nil || done {
		t.Fatalf("no log: %v %v", done, err)
	}
}

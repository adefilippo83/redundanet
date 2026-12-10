package diag

import (
	"os"
	"path/filepath"
	"testing"
)

// The log's tail reaches into what a trim kept when the log itself is
// short, older lines first; with neither there, it says so.
func TestTailLogReachesIntoTheKeptPart(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "service.log")
	if _, err := TailLog(path, 100); err == nil {
		t.Fatal("no log and no kept part read as a tail")
	}
	if err := os.WriteFile(path+".1", []byte("old 1\nold 2\nold 3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := TailLog(path, 100); err != nil || got != "old 1\nold 2\nold 3\n" {
		t.Fatalf("only the kept part: %q %v", got, err)
	}
	if err := os.WriteFile(path, []byte("new 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := TailLog(path, 100); err != nil || got != "old 1\nold 2\nold 3\nnew 1\n" {
		t.Fatalf("both: %q %v", got, err)
	}
	// The limit holds across the two, whole lines only.
	if got, err := TailLog(path, 14); err != nil || got != "old 3\nnew 1\n" {
		t.Fatalf("limited: %q %v", got, err)
	}
}

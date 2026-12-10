//go:build unix

package logfile

import (
	"os"
	"path/filepath"
	"testing"
)

// As launchd writes the agent's output: a file opened to append. Trimmed
// under the writer, the writer goes on at the new end, and the file does
// not keep a hole where the old lines were. A file not opened to append
// is never taken for the service log, nor is another file.
func TestTrimUnderAnAppendingWriter(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, Name)
	lines(t, path, 100)
	w, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if !Writing(w, path) {
		t.Fatal("an appending writer of the log is not seen as writing it")
	}
	if done, err := Trim(path, 5000, 3000); err != nil || !done {
		t.Fatalf("trim: %v %v", done, err)
	}
	if _, err := w.WriteString("after the trim\n"); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "after the trim\n" {
		t.Fatalf("the log after a line more: %q %v", b, err)
	}

	plain, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Close()
	if Writing(plain, path) {
		t.Fatal("a writer at an offset of its own is taken for the service log")
	}
	other := filepath.Join(dir, "other.log")
	o, err := os.OpenFile(other, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	if Writing(o, path) {
		t.Fatal("another file is taken for the service log")
	}
}

package membership

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// On Windows, with a real file: somebody has it open when it is to be
// replaced, as the agent has each time it looks at the signature, and
// closes it a moment later. The new contents are in place after that.
func TestAFileSomebodyHasOpenIsReplacedWhenItIsFree(t *testing.T) {
	path := filepath.Join(t.TempDir(), "manifest.sig")
	if err := writeFile(path, []byte("revision 5"), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan error, 1)
	go func() {
		time.Sleep(150 * time.Millisecond)
		closed <- f.Close()
	}()
	err = writeFile(path, []byte("revision 6"), 0o644)
	if cerr := <-closed; cerr != nil {
		t.Fatal(cerr)
	}
	if err != nil {
		t.Fatalf("a file that was open for a moment: %v", err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "revision 6" {
		t.Fatalf("the file holds %q: %v", b, err)
	}
}

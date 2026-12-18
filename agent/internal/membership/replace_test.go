package membership

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A rename into place over a file somebody has open is tried again until
// the file is free. It failed at the first refusal: a command run beside
// the agent on Windows could not store the revision it fetched when the
// agent was reading the signature at that moment.
func TestARenameOverAFileInUseIsTriedAgain(t *testing.T) {
	busy := errors.New("the file is in use")
	inUse := func(err error) bool { return errors.Is(err, busy) }
	dir := t.TempDir()
	tmp, path := filepath.Join(dir, "manifest.sig.tmp"), filepath.Join(dir, "manifest.sig")
	if err := os.WriteFile(path, []byte("revision 5"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tmp, []byte("revision 6"), 0o644); err != nil {
		t.Fatal(err)
	}

	// In use three times, then free.
	calls := 0
	rename := func(from, to string) error {
		if calls++; calls <= 3 {
			return busy
		}
		return os.Rename(from, to)
	}
	if err := replace(rename, inUse, 10*time.Second, tmp, path); err != nil {
		t.Fatalf("a file that was free at the fourth try: %v", err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "revision 6" || calls != 4 {
		t.Fatalf("after %d tries the file holds %q: %v", calls, b, err)
	}

	// Another failure is not waited on.
	other := errors.New("no space left")
	calls = 0
	start := time.Now()
	err := replace(func(string, string) error { calls++; return other }, inUse, 10*time.Second, tmp, path)
	if !errors.Is(err, other) || calls != 1 || time.Since(start) > 5*time.Second {
		t.Fatalf("a failure of another kind: %v after %d tries", err, calls)
	}

	// A file that stays in use is that error, once the wait is over.
	calls = 0
	start = time.Now()
	err = replace(func(string, string) error { calls++; return busy }, inUse, 150*time.Millisecond, tmp, path)
	if !errors.Is(err, busy) || calls < 2 {
		t.Fatalf("a file that stays in use: %v after %d tries", err, calls)
	}
	if took := time.Since(start); took < 150*time.Millisecond || took > 5*time.Second {
		t.Fatalf("a file that stays in use was waited for %v", took)
	}

	// What the data directory's files are written with waits two seconds,
	// and on this platform takes a real failure for what it is.
	if err := writeFile(filepath.Join(dir, "missing", "manifest.sig"), []byte("x"), 0o644); err == nil {
		t.Fatal("a file in a folder that is not there was written")
	}
	if err := writeFile(path, []byte("revision 7"), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "revision 7" {
		t.Fatalf("the file holds %q: %v", b, err)
	}
}

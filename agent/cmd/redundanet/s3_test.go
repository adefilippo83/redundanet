package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The S3 interface is not turned on beside an earlier agent that would
// harm a bucket if the device were put back to it.
func TestTheS3Guard(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "redundanet")
	asked := 0
	says := func(v string, err error) func(context.Context, string) (string, error) {
		return func(_ context.Context, old string) (string, error) {
			asked++
			if old != exe+".old" {
				t.Fatalf("asked %s for its version", old)
			}
			return v, err
		}
	}
	// No earlier agent is kept: a device that was installed at this
	// version, or whose earlier one was removed.
	if err := s3Guard(exe, says("3.0.1", nil)); err != nil || asked != 0 {
		t.Fatalf("no earlier agent: %v, asked %d times", err, asked)
	}
	if err := os.WriteFile(exe+".old", []byte("an earlier agent"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"3.0.66", "3.0.67", "3.1.0", "4.0.0-alpha.1", "dev"} {
		if err := s3Guard(exe, says(v, nil)); err != nil {
			t.Fatalf("beside an earlier agent at %s: %v", v, err)
		}
	}
	for _, v := range []string{"3.0.65", "3.0.66-rc.1", "3.0.9", "2.7.40"} {
		err := s3Guard(exe, says(v, nil))
		if err == nil || !strings.Contains(err.Error(), v) || !strings.Contains(err.Error(), exe+".old") || !strings.Contains(err.Error(), "remove that file") {
			t.Fatalf("beside an earlier agent at %s: %v", v, err)
		}
	}
	// One that does not say what it is is one from before, as far as the
	// guard knows.
	err := s3Guard(exe, says("", errors.New("exec format error")))
	if err == nil || !strings.Contains(err.Error(), "did not say its version") || !strings.Contains(err.Error(), "remove that file") {
		t.Fatalf("beside an earlier agent that does not answer: %v", err)
	}
}

// The guard reads what `redundanet version` prints. (No binary is run
// here: a test binary asked for its version runs its tests.)
func TestTheVersionABinarySays(t *testing.T) {
	if v, err := versionIn(versionString()); err != nil || v == "" || strings.ContainsAny(v, " (") {
		t.Fatalf("this build's own `version` reads as %q: %v", v, err)
	}
	if v, err := versionIn("redundanet 3.0.65 (linux/arm64, go1.27.3)\n"); err != nil || v != "3.0.65" {
		t.Fatalf("the line of a release reads as %q: %v", v, err)
	}
	for _, said := range []string{"", "redundanet", "PASS\nok", "usage: redundanet COMMAND"} {
		if v, err := versionIn(said); err == nil {
			t.Fatalf("%q read as the version %q", said, v)
		}
	}
	if v, err := versionOf(context.Background(), filepath.Join(t.TempDir(), "nothing")); err == nil {
		t.Fatalf("no binary said %q", v)
	}
}

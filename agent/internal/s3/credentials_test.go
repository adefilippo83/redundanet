package s3

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
)

// With --s3-credentials the device's key pair is also in a file of its
// own, which a program of this machine reads as it would the file an AWS
// command line keeps: there once the pair is made, changed when the pair
// is renewed, and written again when the agent starts. It is the owner's
// alone, as the settings are.
func TestTheKeyPairInAFileOfItsOwn(t *testing.T) {
	m, d := ids()
	e := engine.NewFake(m, d, 2, 4)
	dir := t.TempDir()
	file := filepath.Join(t.TempDir(), "credentials")
	named := func(c *ServiceConfig) { c.Credentials = file }
	want := func(when string, k Keys) {
		t.Helper()
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("%s: %v", when, err)
		}
		if string(b) != "[default]\naws_access_key_id = "+k.Access+"\naws_secret_access_key = "+k.Secret+"\n" {
			t.Fatalf("%s: the file does not hold the device's key pair in the form of an AWS credentials file", when)
		}
		if runtime.GOOS != "windows" {
			if fi, err := os.Stat(file); err != nil || fi.Mode().Perm() != 0o600 {
				t.Fatalf("%s: the file is not the owner's alone: %v %v", when, fi, err)
			}
		}
		if _, err := os.Stat(file + ".tmp"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s: the file it was written through is left: %v", when, err)
		}
	}

	s := service(t, e, dir, named)
	if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a file was written for a device that has no key pair: %v", err)
	}
	addr, k, err := s.On("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	want("after the pair was made", k)
	k2, err := s.Keys(true)
	if err != nil || k2 == k {
		t.Fatalf("a new key pair: %v", err)
	}
	want("after the pair was renewed", k2)
	if rp := ask(t, addr, k2, "PUT", "/bkt", nil); rp.Status != 200 {
		t.Fatalf("a request signed with the pair of the file: %d %s", rp.Status, rp.Body)
	}
	// Turned off, the pair is still the device's and the file stays.
	if err := s.Off(); err != nil {
		t.Fatal(err)
	}
	want("after off", k2)
	s.Stop()

	// The agent starts again, with a file that is gone, as one kept in
	// memory is after a container's restart.
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	s2 := service(t, e, dir, named)
	want("after the agent started again", k2)
	if st := s2.Status(context.Background()); st.On {
		t.Fatalf("writing the file turned the interface on: %+v", st)
	}
	s2.Stop()

	// A file that cannot be written stops nothing: the interface is
	// turned on and answers whoever has the pair.
	nowhere := filepath.Join(t.TempDir(), "no", "such", "directory", "credentials")
	s3 := service(t, e, dir, func(c *ServiceConfig) { c.Credentials = nowhere })
	addr3, k3, err := s3.On("127.0.0.1:0")
	if err != nil || k3 != k2 {
		t.Fatalf("on, with a file that cannot be written: %v", err)
	}
	if rp := ask(t, addr3, k3, "HEAD", "/bkt", nil); rp.Status != 200 {
		t.Fatalf("a request, with a file that cannot be written: %d", rp.Status)
	}
	s3.Stop()

	// Without the flag nothing is written beside the settings.
	other := t.TempDir()
	s4 := service(t, engine.NewFake(m, d, 2, 4), other, nil)
	if _, _, err := s4.On("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	names, err := os.ReadDir(other)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if !n.IsDir() && n.Name() != filepath.Base(SettingsFile(other)) {
			t.Fatalf("a device that names no file wrote %s", n.Name())
		}
	}
}

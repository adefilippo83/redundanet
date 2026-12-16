package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adefilippo83/redundanet/agent/internal/release"
	"github.com/adefilippo83/redundanet/agent/internal/version"
)

// The release commands for an index that takes more than one signature:
// `release sign` makes the first, `release cosign` adds one, and `release
// verify` counts them against the keys it is given, with status 3 for an
// index that is good and short.
func TestTheReleaseCommandsWithAQuorum(t *testing.T) {
	dir := t.TempDir()
	index := filepath.Join(dir, "index.yaml")
	sigFile := filepath.Join(dir, "index.sig")
	text := fmt.Sprintf("revision: 4\nreleases:\n  - version: 3.2.0\n    channel: stable\n    assets:\n      %s: {url: https://example.org/a.tar.gz, sha256: %s, size: 10}\n", release.Target(), strings.Repeat("ab", 32))
	if err := os.WriteFile(index, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	key := func(name string) (path, public string) {
		t.Helper()
		path = filepath.Join(dir, name+".key")
		out, err := printed(t, func() error { return runRelease([]string{"keygen", "--key", path}) })
		if err != nil {
			t.Fatal(err)
		}
		i := strings.LastIndex(out, ": ")
		return path, strings.TrimSpace(out[i+2:])
	}
	aKey, a := key("a")
	bKey, b := key("b")
	cKey, c := key("c")
	_, stranger := key("stranger")
	trust := strings.Join([]string{a, b, c}, ",")
	verify := func(args ...string) (string, int, error) {
		t.Helper()
		out, err := printed(t, func() error { return runRelease(append([]string{"verify", "--index", index}, args...)) })
		var own *exitError
		status := 0
		if errors.As(err, &own) {
			status = own.status
		} else if err != nil {
			status = 1
		}
		return out, status, err
	}

	// No signature file yet: cosign says how the first one is made.
	if _, err := printed(t, func() error { return runRelease([]string{"cosign", "--key", bKey, "--index", index}) }); err == nil || !strings.Contains(err.Error(), "release sign") {
		t.Fatalf("cosign without a signature file: %v", err)
	}
	if out, err := printed(t, func() error { return runRelease([]string{"sign", "--key", aKey, "--index", index}) }); err != nil || !strings.Contains(out, "signed release index revision 4 as "+a[:8]) {
		t.Fatalf("sign: %v %s", err, out)
	}
	// The same key signs the same index again, as a run that is repeated
	// does: its own signature is no other key's, and it is written again.
	if out, err := printed(t, func() error { return runRelease([]string{"sign", "--key", aKey, "--index", index}) }); err != nil || !strings.Contains(out, "signed release index revision 4 as "+a[:8]) {
		t.Fatalf("the same key signing the same index again: %v %s", err, out)
	}
	one, _ := os.ReadFile(sigFile)
	if strings.Contains(string(one), "cosignatures") {
		t.Fatalf("a file with one signature:\n%s", one)
	}

	// One of three where two are asked: said with who has and who has
	// not, and status 3.
	out, status, err := verify("--trust", trust, "--quorum", "2")
	if status != statusTooFew || !strings.Contains(out, "release index revision 4: 1 of the 2 signatures asked for; signed: "+a[:8]+"; not yet: "+b[:8]+", "+c[:8]) {
		t.Fatalf("one signature of two: status %d, %v\n%s", status, err, out)
	}
	// Against the first key alone it is good, in the words of one key.
	if out, status, err := verify("--trust", a); status != 0 || !strings.Contains(out, "by the release key "+a[:8]) {
		t.Fatalf("one signature, one key asked: status %d, %v\n%s", status, err, out)
	}
	// Against a key that did not sign it is wrong, not short: status 1.
	if _, status, err := verify("--trust", stranger); status != 1 || err == nil || !strings.Contains(err.Error(), "the release key is "+stranger[:8]) {
		t.Fatalf("one signature, another key asked: status %d, %v", status, err)
	}

	// The second signer adds a signature; the first is kept.
	if out, err := printed(t, func() error { return runRelease([]string{"cosign", "--key", bKey, "--index", index}) }); err != nil || !strings.Contains(out, "added the signature of "+b[:8]+" to release index revision 4, which now carries 2") {
		t.Fatalf("cosign: %v %s", err, out)
	}
	two, _ := os.ReadFile(sigFile)
	if !strings.HasPrefix(string(two), string(one)) || !strings.Contains(string(two), "cosignatures:") {
		t.Fatalf("after the second signature the file does not begin with the file of one:\n%s", two)
	}
	out, status, err = verify("--trust", trust, "--quorum", "2")
	if status != 0 || !strings.Contains(out, "by 2 release keys ("+a[:8]+", "+b[:8]+") where 2 are asked for") {
		t.Fatalf("two signatures of two: status %d, %v\n%s", status, err, out)
	}
	if out, status, _ := verify("--trust", trust, "--quorum", "3"); status != statusTooFew || !strings.Contains(out, "2 of the 3 signatures asked for") || !strings.Contains(out, "not yet: "+c[:8]) {
		t.Fatalf("two signatures of three: status %d\n%s", status, out)
	}
	// The same key again adds nothing and leaves the file as it is.
	if out, err := printed(t, func() error { return runRelease([]string{"cosign", "--key", bKey, "--index", index}) }); err != nil || !strings.Contains(out, "nothing added") {
		t.Fatalf("cosign again: %v %s", err, out)
	}
	if again, _ := os.ReadFile(sigFile); string(again) != string(two) {
		t.Fatal("a signature that added nothing changed the file")
	}
	// `release sign` does not write over the others' signatures of this
	// index.
	if _, err := printed(t, func() error { return runRelease([]string{"sign", "--key", cKey, "--index", index}) }); err == nil || !strings.Contains(err.Error(), "release cosign") {
		t.Fatalf("sign over other keys' signatures: %v", err)
	}
	if again, _ := os.ReadFile(sigFile); string(again) != string(two) {
		t.Fatal("a refused `release sign` changed the file")
	}
	// It does write over a signature file of another index: a new
	// revision starts with one signature, as always.
	next := strings.Replace(text, "revision: 4", "revision: 5", 1)
	if err := os.WriteFile(index, []byte(next), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := printed(t, func() error { return runRelease([]string{"cosign", "--key", cKey, "--index", index}) }); err == nil || !strings.Contains(err.Error(), "not the one that was signed") {
		t.Fatalf("cosign of an index the file is not of: %v", err)
	}
	if out, err := printed(t, func() error { return runRelease([]string{"sign", "--key", cKey, "--index", index}) }); err != nil || !strings.Contains(out, "revision 5") {
		t.Fatalf("sign of a new revision over the file of the one before: %v %s", err, out)
	}
	if fresh, _ := os.ReadFile(sigFile); strings.Contains(string(fresh), "cosignatures") {
		t.Fatalf("the file of a new revision:\n%s", fresh)
	}

	// With --counted a key that is no release key of this build is
	// refused, by both commands, and nothing is written.
	before, _ := os.ReadFile(sigFile)
	for _, cmd := range []string{"sign", "cosign"} {
		if _, err := printed(t, func() error { return runRelease([]string{cmd, "--counted", "--key", bKey, "--index", index}) }); err == nil || !strings.Contains(err.Error(), "is not a release key of this build: its signature would not count") {
			t.Errorf("release %s --counted with a key this build does not carry: %v", cmd, err)
		}
	}
	if after, _ := os.ReadFile(sigFile); string(after) != string(before) {
		t.Error("a refused signature changed the file")
	}

	// What the flags refuse, each in its own words.
	for what, c := range map[string]struct {
		args []string
		why  string
	}{
		"a quorum without the keys":       {[]string{"--quorum", "2"}, "--quorum goes with --trust"},
		"a quorum above the keys":         {[]string{"--trust", trust, "--quorum", "4"}, "--trust: the release quorum is 4 with 3 release keys"},
		"a key that does not read":        {[]string{"--trust", "not-a-key"}, "--trust: "},
		"one key twice":                   {[]string{"--trust", a + "," + a}, "--trust: the release key " + a[:8] + " is listed twice"},
		"a signature file that is absent": {[]string{"--trust", a, "--sig", filepath.Join(dir, "none.sig")}, "none.sig"},
	} {
		if _, status, err := verify(c.args...); status != 1 || err == nil || !strings.Contains(err.Error(), c.why) {
			t.Errorf("%s: status %d, %v", what, status, err)
		}
	}
}

// The repository's own index verifies with the keys this build carries,
// by `release verify` without any flag: the command a signer runs last.
func TestReleaseVerifyOfTheRepositorysIndex(t *testing.T) {
	out, err := printed(t, func() error {
		return runRelease([]string{"verify", "--index", filepath.Join("..", "..", "..", "releases", "index.yaml")})
	})
	if err != nil || !strings.Contains(out, "by the release key ") {
		t.Fatalf("release verify of releases/index.yaml: %v\n%s", err, out)
	}
}

// The release keys and the quorum as source writes them: read as they
// are, and refused when they could not be met, so that a build never goes
// on with another rule than the one written.
func TestTheReleaseKeysOfABuild(t *testing.T) {
	var keys []string
	for i := 0; i < 3; i++ {
		k, err := release.NewKey()
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, k.Public().String())
	}
	trust, err := trustFrom(keys, 2)
	if err != nil || len(trust.Keys) != 3 || trust.Quorum != 2 || trust.Need() != 2 {
		t.Fatalf("three keys and a quorum of two: %+v, %v", trust, err)
	}
	for i, k := range trust.Keys {
		if k.String() != keys[i] {
			t.Errorf("key %d is %s, source says %s", i, k, keys[i])
		}
	}
	if trust, err := trustFrom(keys[:1], 1); err != nil || len(trust.Keys) != 1 || trust.Need() != 1 {
		t.Errorf("one key: %+v, %v", trust, err)
	}
	// No key: a build that never updates itself, whatever the number.
	if trust, err := trustFrom(nil, 1); err != nil || !trust.None() {
		t.Errorf("no key: %+v, %v", trust, err)
	}
	for what, c := range map[string]struct {
		keys   []string
		quorum int
	}{
		"a quorum above the keys":  {keys, 4},
		"a quorum of none":         {keys, 0},
		"a key that does not read": {[]string{keys[0], "not-a-key"}, 1},
		"one key twice":            {[]string{keys[0], keys[0]}, 1},
	} {
		if trust, err := trustFrom(c.keys, c.quorum); err == nil || !trust.None() {
			t.Errorf("%s: %+v, %v", what, trust, err)
		}
	}
	// What this source writes reads, and is what the updater is given.
	own, err := releaseTrust()
	if err != nil || own.None() || own.Need() < 1 || own.Need() > len(own.Keys) {
		t.Fatalf("the release keys in this source: %+v, %v", own, err)
	}
	u, err := newUpdater(t.TempDir(), "stable", nil, nil)
	if err != nil || !u.Enabled() && version.Version != "dev" {
		t.Fatalf("the updater of this build: %v", err)
	}
}

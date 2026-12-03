package main

import (
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// printed runs a command and returns what it wrote to standard output.
func printed(t *testing.T, run func() error) (string, error) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	runErr := run()
	os.Stdout = old
	_ = w.Close()
	out, _ := io.ReadAll(r)
	_ = r.Close()
	return string(out), runErr
}

// joined makes a data directory that has joined a network, with an
// identity on it made for the test.
func joined(t *testing.T, dir, network, repository string) {
	t.Helper()
	if _, err := inviteFor(dir, inviteText(t, network, repository), "", false); err != nil {
		t.Fatal(err)
	}
	seed, err := identity.NewSeed()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := createIdentity(dir, network, seed, true, 1, nil); err != nil {
		t.Fatal(err)
	}
}

// The default of --network is the network of the data directory a command
// is pointed at. With --data-dir, which is how the service user's commands
// on a storage node are run, a command means that directory's network,
// whichever flag is typed first, and a network that is named stays.
func TestTheNetworkFollowsTheDataDirectory(t *testing.T) {
	builtin := defaultNetwork()
	if builtin == "" {
		t.Skip("a build without a network built in")
	}
	nowhere := httptest.NewServer(http.NotFoundHandler())
	defer nowhere.Close()
	own, lab, fresh := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("REDUNDANET_DATA_DIR", own)
	joined(t, lab, "labnet", nowhere.URL)

	flags := func(args ...string) (dir, network string) {
		t.Helper()
		fs := flag.NewFlagSet("any", flag.ContinueOnError)
		d, n := commonFlags(fs)
		if err := fs.Parse(args); err != nil {
			t.Fatal(err)
		}
		return *d, *n
	}
	check := func(wantDir, wantNetwork string, args ...string) {
		t.Helper()
		if dir, network := flags(args...); dir != wantDir || network != wantNetwork {
			t.Errorf("%v: directory %q, network %q; want %q and %q", args, dir, network, wantDir, wantNetwork)
		}
	}
	check("", builtin)
	check(lab, "labnet", "--data-dir", lab)
	check(lab, "labnet", "--data-dir="+lab)
	check(fresh, builtin, "--data-dir", fresh)
	check(lab, "other", "--data-dir", lab, "--network", "other")
	check(lab, "other", "--network", "other", "--data-dir", lab)
	check("", "other", "--network", "other")

	// A command finds the identity there without being told the network.
	out, err := printed(t, func() error { return identityShow([]string{"--data-dir", lab}) })
	if err != nil || !strings.Contains(out, "labnet") {
		t.Errorf("identity show --data-dir, on a directory that joined labnet: %v\n%s", err, out)
	}

	// The person's own directory joins labnet too. A directory that has
	// joined nothing still means the built-in network, not theirs.
	if _, err := inviteFor(own, inviteText(t, "labnet", nowhere.URL), "", false); err != nil {
		t.Fatal(err)
	}
	check("", "labnet")
	check(fresh, builtin, "--data-dir", fresh)
}

// On a storage node root has no device of its own, and the documentation
// says `sudo redundanet3 identity show`: with no flags it is the node's
// identity, on the node's network.
func TestRootOnANodeSeesTheNode(t *testing.T) {
	builtin := defaultNetwork()
	if builtin == "" {
		t.Skip("a build without a network built in")
	}
	nowhere := httptest.NewServer(http.NotFoundHandler())
	defer nowhere.Close()

	// Root's own directory is under a home of the test's, with nothing
	// in it; the node's is beside it.
	home, node := t.TempDir(), t.TempDir()
	for _, k := range []string{"HOME", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(k, home)
	}
	t.Setenv("REDUNDANET_DATA_DIR", "")
	own, err := dataDir("")
	if err != nil || !strings.HasPrefix(own, home) {
		t.Skipf("the default data directory here is not under the test's home: %s (%v)", own, err)
	}
	joined(t, node, "labnet", nowhere.URL)
	root := true
	oldDir, oldRoot := nodeDir, isRoot
	nodeDir, isRoot = node, func() bool { return root }
	defer func() { nodeDir, isRoot = oldDir, oldRoot }()

	check := func(wantDir, wantNetwork string, args ...string) {
		t.Helper()
		fs := flag.NewFlagSet("any", flag.ContinueOnError)
		d, n := commonFlags(fs)
		if err := fs.Parse(args); err != nil {
			t.Fatal(err)
		}
		nodeForRoot(fs, d, n)
		if *d != wantDir || *n != wantNetwork {
			t.Errorf("%v: directory %q, network %q; want %q and %q", args, *d, *n, wantDir, wantNetwork)
		}
	}
	check(node, "labnet")
	check(node, "other", "--network", "other")
	check(home, builtin, "--data-dir", home)
	out, err := printed(t, func() error { return identityShow(nil) })
	if err != nil || !strings.Contains(out, "labnet") {
		t.Errorf("identity show as root on a node: %v\n%s", err, out)
	}

	// Anyone else has their own directory, and so has a root who named
	// one in the environment.
	root = false
	check("", builtin)
	root = true
	t.Setenv("REDUNDANET_DATA_DIR", home)
	check("", builtin)
	t.Setenv("REDUNDANET_DATA_DIR", "")

	// A root with a device of its own means that one.
	seed, err := identity.NewSeed()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := createIdentity(own, builtin, seed, false, 1, nil); err != nil {
		t.Fatal(err)
	}
	check("", builtin)

	// A machine that is no node: nothing to point at.
	nodeDir = t.TempDir()
	if err := os.Remove(identityPath(own)); err != nil {
		t.Fatal(err)
	}
	check("", builtin)
}

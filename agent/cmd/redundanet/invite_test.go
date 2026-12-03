package main

import (
	"bytes"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/adefilippo83/redundanet/agent/internal/enrol"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/membership"
)

// inviteText is an invite for a network whose manifest is served, or not,
// at the given address.
func inviteText(t *testing.T, network, repository string) string {
	t.Helper()
	var operator identity.Key
	operator[0] = 9
	desc, err := (&membership.Descriptor{Network: network, Repository: repository, Operators: []identity.Key{operator}}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	text, err := (&enrol.Invite{Version: 1, Descriptor: desc, Code: bytes.Repeat([]byte{7}, enrol.CodeBytes)}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	return text
}

// An invite names the network a device joins, and is refused, before
// anything is changed, on a device that belongs to another network.
func TestInviteFor(t *testing.T) {
	// A place that serves no manifest: joining says so and goes on.
	nowhere := httptest.NewServer(http.NotFoundHandler())
	defer nowhere.Close()
	text := inviteText(t, "testnet", nowhere.URL)

	d := t.TempDir()
	if inv, err := inviteFor(d, "", "testnet", false); inv != nil || err != nil {
		t.Fatalf("no invite given and none kept: %+v, %v", inv, err)
	}
	if _, err := inviteFor(d, "rn3:inv:nonsense", "testnet", false); err == nil {
		t.Error("a text that is no invite was taken")
	}
	if _, err := inviteFor(d, text, "othernet", true); err == nil || !strings.Contains(err.Error(), "testnet, not othernet") {
		t.Errorf("an invite for another network than --network names: %v", err)
	}
	if entries, _ := os.ReadDir(d); len(entries) != 0 {
		t.Errorf("a refused invite left %d files in the data directory", len(entries))
	}

	// Taken: the network is joined and the invite is kept for the request,
	// for the person alone to read.
	inv, err := inviteFor(d, text, "the-built-in-one", false)
	if err != nil || inv == nil || inv.network != "testnet" || !strings.HasPrefix(inv.joined, "joined testnet") {
		t.Fatalf("an invite on a new device: %+v, %v", inv, err)
	}
	desc, err := membership.LoadDescriptor(filepath.Join(d, membership.DescriptorFile))
	if err != nil || desc.Network != "testnet" {
		t.Errorf("the device did not join the invite's network: %+v, %v", desc, err)
	}
	info, err := os.Stat(filepath.Join(d, inviteFile))
	if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		t.Errorf("the kept invite: %v, %v", info, err)
	}
	// A later run without the invite finds it, and with --network naming
	// the same network too.
	if again, err := inviteFor(d, "", "testnet", true); err != nil || again == nil || again.network != "testnet" {
		t.Errorf("the invite kept from an earlier run: %+v, %v", again, err)
	}
	forgetInvite(d)
	if again, err := inviteFor(d, "", "testnet", false); again != nil || err != nil {
		t.Errorf("after the invite was forgotten: %+v, %v", again, err)
	}

	// A device that joined another network.
	other := t.TempDir()
	if _, err := inviteFor(other, inviteText(t, "othernet", nowhere.URL), "", false); err != nil {
		t.Fatal(err)
	}
	forgetInvite(other)
	if _, err := inviteFor(other, text, "", false); err == nil || !strings.Contains(err.Error(), "serves one network") {
		t.Errorf("an invite on a device that joined another network: %v", err)
	}
	if desc, _ := membership.LoadDescriptor(filepath.Join(other, membership.DescriptorFile)); desc == nil || desc.Network != "othernet" {
		t.Error("a refused invite changed the network the device had joined")
	}
	// A device with an identity on another network, joined or not.
	third := t.TempDir()
	st := testState(t, identity.RoleClient)
	st.Network = "othernet"
	if err := identity.Save(identityPath(third), st, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := inviteFor(third, text, "", false); err == nil || !strings.Contains(err.Error(), "serves one network") {
		t.Errorf("an invite on a device with an identity elsewhere: %v", err)
	}
	if _, err := os.Stat(filepath.Join(third, membership.DescriptorFile)); err == nil {
		t.Error("a refused invite joined its network all the same")
	}
}

func TestJoinAddress(t *testing.T) {
	if got := joinAddress(nil); got != "" {
		t.Errorf("no manifest: %q", got)
	}
	m := &manifest.Manifest{Hubs: []manifest.Hub{{Name: "a"}, {Name: "b", Join: "https://hub.example.net/n/x/join"}, {Name: "c", Join: "https://other.example.net/join"}}}
	if got := joinAddress(m); got != "https://hub.example.net/n/x/join" {
		t.Errorf("the first hub with a join address: %q", got)
	}
	if got := joinAddress(&manifest.Manifest{Hubs: []manifest.Hub{{Name: "a"}}}); got != "" {
		t.Errorf("no hub with a join address: %q", got)
	}
}

// The request goes to the join address the manifest names, signed, and
// what the hub answers is said in one line.
func TestInviteRequest(t *testing.T) {
	st := testState(t, identity.RoleClient)
	nowhere := httptest.NewServer(http.NotFoundHandler())
	defer nowhere.Close()
	d := t.TempDir()
	inv, err := inviteFor(d, inviteText(t, "testnet", nowhere.URL), "", false)
	if err != nil {
		t.Fatal(err)
	}
	status := http.StatusCreated
	var got enrol.Request
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		if req.URL.Path != "/n/testnet/join/request" || identity.Unmarshal(body, &got) != nil {
			t.Errorf("the hub was sent %s, %d bytes", req.URL.Path, len(body))
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"request": 41, "state": "pending"}`)
	}))
	defer hub.Close()
	m := &manifest.Manifest{Hubs: []manifest.Hub{{Name: "hub", Join: hub.URL + "/n/testnet/join"}}}

	said, sent := inv.request(d, m, st, "alice", 250)
	if !sent || !strings.Contains(said, "request 41 is with the administrator") || !strings.Contains(said, identity.DisplayCode(st.Member)) {
		t.Errorf("a request the hub took: %s", said)
	}
	if err := got.Verify("testnet"); err != nil || got.Name != "alice" || got.ContributionGB != 250 || got.Member != st.Member || !bytes.Equal(got.Code, inv.invite.Code) || got.DeviceName == "" {
		t.Errorf("what the hub was sent: %+v, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(d, inviteFile)); err != nil {
		t.Error("the invite is gone while the member is not listed yet")
	}
	// The hub fails: the invite is kept for another try.
	status = http.StatusInternalServerError
	if said, sent := inv.request(d, m, st, "alice", 0); sent || !strings.Contains(said, "not sent") || !strings.Contains(said, "again") {
		t.Errorf("a hub that fails: %s", said)
	}
	if _, err := os.Stat(filepath.Join(d, inviteFile)); err != nil {
		t.Error("the invite is gone after a try that did not reach the hub")
	}
	// The hub does not take the invite: it is of no use any more.
	status = http.StatusForbidden
	if said, sent := inv.request(d, m, st, "alice", 0); sent || !strings.Contains(said, "does not take this invite") || !strings.Contains(said, "new one") {
		t.Errorf("an invite the hub refuses: %s", said)
	}
	if _, err := os.Stat(filepath.Join(d, inviteFile)); err == nil {
		t.Error("an invite the hub refused is still kept")
	}
	// A network whose manifest names no join address takes no invites.
	if said, sent := inv.request(d, &manifest.Manifest{Hubs: []manifest.Hub{{Name: "hub"}}}, st, "alice", 0); sent || !strings.Contains(said, "names no join address") {
		t.Errorf("no join address: %s", said)
	}
}

// A hub that needs a member name, or another one, says so, and the person
// at the terminal gives it: the request goes again with that name. Nobody
// at the terminal, or no name given, and the hub's line is what is said.
func TestInviteRequestAsksTheName(t *testing.T) {
	st := testState(t, identity.RoleClient)
	nowhere := httptest.NewServer(http.NotFoundHandler())
	defer nowhere.Close()
	d := t.TempDir()
	inv, err := inviteFor(d, inviteText(t, "testnet", nowhere.URL), "", false)
	if err != nil {
		t.Fatal(err)
	}
	free := "carol"
	var names []string
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		var got enrol.Request
		if identity.Unmarshal(body, &got) != nil || got.Verify("testnet") != nil {
			t.Errorf("the hub was sent a request that does not hold together")
		}
		names = append(names, got.Name)
		switch got.Name {
		case "":
			http.Error(w, "a member name is needed (--name)", http.StatusUnprocessableEntity)
		case free:
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"request": 7, "state": "pending"}`)
		default:
			http.Error(w, "that member name is taken: choose another (--name)", http.StatusUnprocessableEntity)
		}
	}))
	defer hub.Close()
	m := &manifest.Manifest{Hubs: []manifest.Hub{{Name: "hub", Join: hub.URL + "/n/testnet/join"}}}
	answers := func(given ...string) *[]string {
		var whys []string
		nameAsked = func(why string) string {
			whys = append(whys, why)
			if len(given) == 0 {
				return ""
			}
			next := given[0]
			given = given[1:]
			return next
		}
		return &whys
	}
	asking := nameAsked
	t.Cleanup(func() { nameAsked = asking })

	// No name given, one taken, then a free one.
	whys := answers("alice", "carol")
	said, sent := inv.request(d, m, st, "", 0)
	if !sent || !strings.Contains(said, "request 7 is with the administrator") || strings.Join(names, ",") != ",alice,carol" {
		t.Errorf("a name asked twice: %s (the hub was sent the names %q)", said, names)
	}
	if len(*whys) != 2 || !strings.Contains((*whys)[0], "a member name is needed") || !strings.Contains((*whys)[1], "taken") {
		t.Errorf("the person was told: %q", *whys)
	}
	// Nobody to ask: the hub's line, and the invite is kept.
	names = nil
	answers()
	said, sent = inv.request(d, m, st, "", 0)
	if sent || !strings.Contains(said, "a member name is needed") || !strings.Contains(said, "the invite is still good") || len(names) != 1 {
		t.Errorf("nobody to ask: %s (%d requests)", said, len(names))
	}
	if _, err := os.Stat(filepath.Join(d, inviteFile)); err != nil {
		t.Error("the invite is gone after a request the hub could not take as it is")
	}
	// A person who keeps giving taken names is asked so many times.
	names = nil
	whys = answers("a", "b", "c", "d", "e")
	said, sent = inv.request(d, m, st, "zed", 0)
	if sent || len(names) != namesAsked+1 || len(*whys) != namesAsked || !strings.Contains(said, "taken") {
		t.Errorf("names that are all taken: %s (%d requests, asked %d times)", said, len(names), len(*whys))
	}
}

// The join form is the community network's. A device that joined another
// network is told who admits it, by whether it keeps an invite; and its
// commands mean that network without being told, so `setup`, run again as
// the installer says to, finds the identity it made.
func TestOnAnotherNetwork(t *testing.T) {
	nowhere := httptest.NewServer(http.NotFoundHandler())
	defer nowhere.Close()
	d := t.TempDir()
	t.Setenv("REDUNDANET_DATA_DIR", d)

	// Nothing joined: the network is the one built in, whose form it is.
	builtin := defaultNetwork()
	if builtin == "" {
		t.Skip("a build without a network built in")
	}
	if got := deviceNetwork(); got != builtin {
		t.Errorf("a device that joined nothing means %q, the built-in network is %q", got, builtin)
	}
	if got := wayIn(d, builtin); got != askByForm {
		t.Errorf("on the built-in network a member asks by %q", got)
	}
	if got := networkArg(builtin); got != "" {
		t.Errorf("a next step on the built-in network names it: %q", got)
	}

	// Joined by invite.
	if _, err := inviteFor(d, inviteText(t, "labnet", nowhere.URL), "", false); err != nil {
		t.Fatal(err)
	}
	if got := wayIn(d, "labnet"); got != askByInvite {
		t.Errorf("with an invite kept a member asks by %q", got)
	}
	if got := wayIn(d, builtin); got != askByForm {
		t.Errorf("an invite for another network changed how the built-in one is asked: %q", got)
	}
	if got := deviceNetwork(); got != "labnet" {
		t.Errorf("after joining labnet the commands mean %q", got)
	}
	fs := flag.NewFlagSet("any", flag.ContinueOnError)
	_, network := commonFlags(fs)
	if err := fs.Parse(nil); err != nil || *network != "labnet" {
		t.Errorf("--network defaults to %q after joining labnet (%v)", *network, err)
	}
	if networkArg("labnet") != "" || networkArg(builtin) != " --network "+builtin {
		t.Errorf("next steps name the network: labnet %q, built-in %q", networkArg("labnet"), networkArg(builtin))
	}
	// The flag still wins.
	fs = flag.NewFlagSet("any", flag.ContinueOnError)
	_, network = commonFlags(fs)
	if err := fs.Parse([]string{"--network", "other"}); err != nil || *network != "other" {
		t.Errorf("--network other gave %q (%v)", *network, err)
	}

	// The invite is gone, as once the member is listed or the hub refused
	// it: on this network the administrator is asked, never the form.
	forgetInvite(d)
	if got := wayIn(d, "labnet"); got != askForOne {
		t.Errorf("without an invite, on another network, a member asks by %q", got)
	}
	// An invite that does not read is no invite.
	if err := os.WriteFile(filepath.Join(d, inviteFile), []byte("rn3:inv:nonsense\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := wayIn(d, "labnet"); got != askForOne {
		t.Errorf("with a file that is no invite a member asks by %q", got)
	}

	for name, c := range map[string]struct{ admission, request, want string }{
		"listed":                {"listed", "", "member: listed in the manifest"},
		"the community's form":  {"waiting", askByForm, "opens the join form"},
		"an older agent's word": {"waiting", "", "opens the join form"},
		"by invite":             {"waiting", askByInvite, "your request is with the administrator"},
		"no invite":             {"waiting", askForOne, "ask its administrator for one"},
		"no manifest yet":       {"", "", ""},
	} {
		got := admissionLine(c.admission, c.request)
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: status says %q", name, got)
		}
		if c.request != askByForm && c.request != "" && (strings.Contains(got, "join form") || strings.Contains(got, "maintainer")) {
			t.Errorf("%s: a member of another network is sent to the community's form: %q", name, got)
		}
	}
}

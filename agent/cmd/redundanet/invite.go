package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/enrol"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/membership"
	"golang.org/x/term"
)

// inviteFile keeps an invite in the data directory between runs of
// `setup`, until the manifest lists the member: the request is sent again
// when the first try did not reach the hub. The invite is a secret until
// it is used, so the file is the person's alone to read.
const inviteFile = "invite"

// invited is an invite `setup` works with.
type invited struct {
	invite  *enrol.Invite
	network string
	joined  string // what joining the network said
}

// inviteFor reads the invite given to `setup`, or the one kept from an
// earlier run, and joins its network. Nil when there is none. A device
// serves one network: an invite for another network than the one this
// device has an identity on, or than the one named with --network, is
// refused before anything is changed.
func inviteFor(d, given, network string, networkGiven bool) (*invited, error) {
	text := strings.TrimSpace(given)
	if text == "" {
		kept, err := os.ReadFile(filepath.Join(d, inviteFile))
		if err != nil {
			return nil, nil
		}
		text = strings.TrimSpace(string(kept))
	}
	inv, desc, err := enrol.ParseInvite(text)
	if err != nil {
		return nil, err
	}
	if networkGiven && network != desc.Network {
		return nil, fmt.Errorf("the invite is for the network %s, not %s", desc.Network, network)
	}
	if _, err := os.Stat(identityPath(d)); err == nil {
		if _, err := loadState(identityPath(d), desc.Network); err != nil {
			return nil, fmt.Errorf("the invite is for the network %s, and this device already has an identity that is not for it (a device serves one network): %w", desc.Network, err)
		}
	}
	if have, err := membership.LoadDescriptor(filepath.Join(d, membership.DescriptorFile)); err == nil && have.Network != desc.Network {
		return nil, fmt.Errorf("the invite is for the network %s, and this device has joined %s (a device serves one network)", desc.Network, have.Network)
	}
	// The data directory may not be there yet: a storage node is given its
	// invite before anything else of it exists.
	if err := os.MkdirAll(d, 0o700); err != nil {
		return nil, err
	}
	joined, err := joinFromOffer(d, desc.Network, inv.Descriptor)
	if err != nil {
		return nil, fmt.Errorf("joining the network of the invite: %w", err)
	}
	if err := os.WriteFile(filepath.Join(d, inviteFile), []byte(text+"\n"), 0o600); err != nil {
		return nil, fmt.Errorf("keeping the invite for the request: %w", err)
	}
	return &invited{invite: inv, network: desc.Network, joined: joined}, nil
}

// The ways a member the manifest does not list yet asks to be admitted.
const (
	askByForm   = "form"   // the network built into the agent: the community's join form
	askByInvite = "invite" // an invite is kept here: the request is with the network's hub
	askForOne   = "ask"    // another network and no invite: its administrator gives one
)

// wayIn says how a member of this device's network asks to be admitted.
// The join form is the community network's, the one built into the agent:
// a member of another network is never sent to it. Such a network admits
// by invite, kept in the data directory from the request on.
func wayIn(d, network string) string {
	if kept, err := os.ReadFile(filepath.Join(d, inviteFile)); err == nil {
		if _, desc, err := enrol.ParseInvite(strings.TrimSpace(string(kept))); err == nil && desc.Network == network {
			return askByInvite
		}
	}
	if b, err := builtinDescriptor(); err == nil && b.Network == network {
		return askByForm
	}
	return askForOne
}

// forgetInvite drops the kept invite: the member is listed, or the hub
// will not take it.
func forgetInvite(d string) { _ = os.Remove(filepath.Join(d, inviteFile)) }

// joinAddress is where a network's hub takes join requests: the join
// address of the first hub the manifest gives one for.
func joinAddress(m *manifest.Manifest) string {
	if m == nil {
		return ""
	}
	for _, h := range m.Hubs {
		if h.Join != "" {
			return h.Join
		}
	}
	return ""
}

// nameAsked asks the person at the terminal for the member name they
// want, after the hub's line on why it is needed. "" when nobody is
// there to ask, or when they give none.
var nameAsked = func(why string) string {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return ""
	}
	fmt.Printf("the hub says: %s\n", why)
	return strings.ToLower(ask("Member name (lowercase letters, digits and dashes; empty to stop): "))
}

// namesAsked is how many times a person is asked for another name.
const namesAsked = 3

// storesUnlisted says whether this device still has something to ask a
// hub for when the manifest lists its member: it has the storage role,
// the manifest does not list it under storage, and its member has not
// said that it is no storage server of theirs. A storage node of a listed
// member is in that place once it is paired.
func storesUnlisted(d string, m *manifest.Manifest, st *identity.State) bool {
	c := st.Certificate.Certificate
	if m == nil || !slices.Contains(c.Roles, identity.RoleStorage) {
		return false
	}
	if yes, known := serverChoice(d); known && !yes {
		return false
	}
	for _, s := range m.Storage {
		if s.Device == c.Device {
			return false
		}
	}
	return true
}

// request sends this device's join request to the network's hub and says
// what became of it in one line, and whether the hub has it. A request
// the hub cannot take as it is, for want of a member name or because the
// name is taken, is sent again with the name the person then gives. For a
// member the manifest lists it is the same request, and what it asks for
// is this storage device's place in the manifest.
func (inv *invited) request(d string, m *manifest.Manifest, st *identity.State, name string, contributionGB int) (said string, sent bool) {
	join := joinAddress(m)
	if join == "" {
		return "the manifest of this network names no join address, so its hub takes no invites: ask the administrator how to join", false
	}
	deviceName, _ := os.Hostname()
	var a *enrol.Answer
	var err error
	for asked := 0; ; asked++ {
		var r *enrol.Request
		if r, err = enrol.NewRequest(st, inv.invite.Code, name, deviceName, contributionGB); err != nil {
			return "the request could not be made: " + err.Error(), false
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		a, err = enrol.Send(ctx, &http.Client{Timeout: 30 * time.Second}, join, r)
		cancel()
		var unfit *enrol.Unfit
		if !errors.As(err, &unfit) || asked == namesAsked {
			break
		}
		next := nameAsked(unfit.Why)
		if next == "" {
			break
		}
		name = next
	}
	switch {
	case err == nil && memberListed(m, st.Member):
		return fmt.Sprintf("sent to the hub: request %d is with the administrator, who lists this storage device after comparing this code with its member:\n          %s", a.Request, identity.DisplayCode(st.Member)), true
	case err == nil:
		return fmt.Sprintf("sent to the hub: request %d is with the administrator, who admits you after comparing this code with you:\n          %s", a.Request, identity.DisplayCode(st.Member)), true
	case errors.Is(err, enrol.ErrRefused):
		forgetInvite(d)
		return err.Error() + "; ask the administrator for a new one", false
	default:
		var unfit *enrol.Unfit
		if errors.As(err, &unfit) {
			return "not sent: " + err.Error() + "; the invite is still good, run the command again with what the hub asks for", false
		}
		return "not sent: " + err.Error() + "; run the command again to try once more", false
	}
}

// send is `join-request` with an invite: the request goes to the hub of
// the invite's network, unless the manifest has everything this device
// could ask for: its member, and the device itself when it stores.
func (inv *invited) send(d, name string, contributionGB int) error {
	st, err := loadState(identityPath(d), inv.network)
	if err != nil {
		return fmt.Errorf("this device has no identity yet (%w); run redundanet setup --invite", err)
	}
	m, err := membership.Open(membershipConfig(d, inv.network))
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	m.Refresh(ctx)
	cancel()
	man := m.Manifest()
	if man == nil {
		return fmt.Errorf("the manifest of %s could not be fetched: %s", inv.network, m.Status().LastError)
	}
	if memberListed(man, st.Member) && !storesUnlisted(d, man, st) {
		forgetInvite(d)
		fmt.Printf("member %s is listed in manifest revision %d; nothing to request\n", st.Member.Short(), man.Revision)
		return nil
	}
	said, sent := inv.request(d, man, st, name, contributionGB)
	fmt.Println(said)
	if !sent {
		return errors.New("the request is not with the hub")
	}
	return nil
}

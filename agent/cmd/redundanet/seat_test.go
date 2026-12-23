package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// This agent holds a seat to its list when one asks it something, and
// does not run as one: an identity whose certificate is a seat's is
// refused at the start, and any other is not.
func TestAnAgentDoesNotRunAsASeat(t *testing.T) {
	var seed identity.Seed
	seed[0] = 6
	for _, c := range []struct {
		roles []string
		seat  bool
	}{
		{[]string{identity.RoleSeat}, true},
		{[]string{identity.RoleClient}, false},
		{[]string{identity.RoleClient, identity.RoleStorage}, false},
		{[]string{identity.RoleHub}, false},
	} {
		dev, err := identity.NewDeviceKey()
		if err != nil {
			t.Fatal(err)
		}
		cert, err := identity.Issue(seed, identity.Certificate{Network: "testnet", Device: dev.ID(), Roles: c.roles, IssuedAt: time.Now(), Serial: 1})
		if err != nil {
			t.Fatal(err)
		}
		st := &identity.State{Network: "testnet", Member: seed.MemberKey(), DeviceSeed: dev.Seed(), Certificate: *cert}
		err = noSeat(st)
		if c.seat && (err == nil || !strings.Contains(err.Error(), "does not run as a seat")) {
			t.Errorf("an agent would start with the roles %v: %v", c.roles, err)
		}
		if !c.seat && err != nil {
			t.Errorf("an agent would not start with the roles %v: %v", c.roles, err)
		}
		if !c.seat {
			continue
		}
		// What the agent, the hub and the commands that reach the network
		// by themselves start from: the identity on the disk is a seat's,
		// and nothing is started.
		dir := t.TempDir()
		if err := identity.Save(identityPath(dir), st, nil); err != nil {
			t.Fatal(err)
		}
		rc, err := loadRuntime(context.Background(), dir, "testnet", "", "", false, nil)
		if err == nil || !strings.Contains(err.Error(), "does not run as a seat") || rc != nil {
			t.Errorf("an agent started from a seat's identity on the disk: %v", err)
		}
	}
}

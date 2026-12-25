package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/api"
	"github.com/adefilippo83/redundanet/agent/internal/service"
)

// status, open and logs talk to the running agent through its local API.

func localClient(dir string) (*api.Client, error) {
	d, err := dataDir(dir)
	if err != nil {
		return nil, err
	}
	// On a node set up by the node installer the agent's data lives under
	// /var/lib/redundanet3. Root with no agent of its own talks to that
	// one, so `sudo redundanet3 backup list` works without the flags the
	// service user needs.
	if dir == "" && os.Getenv("REDUNDANET_DATA_DIR") == "" && runtime.GOOS == "linux" && os.Geteuid() == 0 {
		if _, err := os.Stat(filepath.Join(d, "api.addr")); err != nil {
			if _, err := os.Stat(filepath.Join(nodeDataDir, "api.addr")); err == nil {
				d = nodeDataDir
			}
		}
	}
	addr, token, err := api.ReadClientConfig(d)
	if err != nil {
		return nil, err
	}
	return api.NewClient(addr, token), nil
}

// admissionLine is what `status` says of the member's place in the
// manifest. A member who waits is told who admits them and how they ask:
// the join form is the community network's, and a member of another
// network is not sent to it. On a storage node the join commands are the
// service user's, not root's, and the one command root has for the request
// is `node init`, which makes it again on a node that has its identity.
func admissionLine(admission, request string, onNode bool) string {
	switch admission {
	case "listed":
		return "member: listed in the manifest"
	case "waiting":
		again, form := "redundanet join-request sends it again", "redundanet join-request opens the join form filled in"
		if onNode {
			again, form = "sudo redundanet3 node init sends it again", "sudo redundanet3 node init prints the link to the join form, filled in"
		}
		switch request {
		case askByInvite:
			return "member: not in the manifest yet; your request is with the administrator of the network, who admits you after comparing your member code with you (" + again + ")"
		case askForOne:
			return "member: not in the manifest yet; this network takes new members by invite: ask its administrator for one, then redundanet setup --invite INVITE"
		}
		return "member: not in the manifest yet; " + form + ", and the maintainer admits you by signing"
	}
	return ""
}

func runStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	dir, _ := commonFlags(fs)
	asJSON := fs.Bool("json", false, "print the full snapshot as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	c, err := localClient(*dir)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s, err := c.Status(ctx)
	if err != nil {
		return fmt.Errorf("the agent did not answer: %w", err)
	}
	if *asJSON {
		b, _ := json.MarshalIndent(s, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if s.Setup != nil {
		fmt.Printf("redundanet %s, up %s, no identity yet\n", s.Version, s.Uptime)
		switch s.Setup.Phase {
		case "pairing":
			fmt.Printf("setup: waiting for a device of yours to answer: run redundanet device pair there and paste this code when asked:\n  %s\n", s.Setup.Code)
		case "confirm":
			fmt.Println("setup: a phrase was shown on the page; confirm three of its words there")
		case "done":
			fmt.Println("setup: identity written; the agent is starting")
		default:
			fmt.Println("setup: open the page with `redundanet open`, or run `redundanet setup` here")
		}
		if s.Setup.Error != "" {
			fmt.Println("setup:", s.Setup.Error)
		}
		return nil
	}
	fmt.Printf("%s %s, up %s, network %s\n", "redundanet", s.Version, s.Uptime, s.Network)
	fmt.Printf("member %s (%s), device %s\n", s.Member, s.MemberCode, s.Device)
	if s.Keyless {
		fmt.Println("key: none. This storage node holds no key of its member: it stores and repairs for the network, and backs up nothing of its own")
	}
	onNode := s.Service != nil && strings.HasPrefix(s.Service.Detail, "system unit")
	if line := admissionLine(s.Admission, s.Request, onNode); line != "" {
		fmt.Println(line)
	}
	switch s.StorageNote {
	case "requested":
		fmt.Println("storage: the request to list this device as a storage server is with the administrator of the network; it stores nothing for the network until a manifest revision lists it")
	case "unlisted":
		fmt.Println("storage: this device has the storage role and the manifest does not list it, so it stores nothing for the network; if it is your storage server: redundanet join-request --this-device")
	case "norole":
		fmt.Println("storage: the manifest lists this device as a storage server and its certificate has no storage role, so it stores nothing; tell the maintainer, or `redundanet reset` and set it up as a server")
	}
	if s.Membership != nil {
		m := s.Membership
		fmt.Printf("manifest revision %d, %d members, %d hubs", m.Revision, m.Members, m.Hubs)
		if m.Expired {
			fmt.Print(", signature expired")
		}
		if m.LastError != "" {
			fmt.Printf(", last fetch failed: %s", m.LastError)
		}
		if m.Source != "" {
			fmt.Printf(", fetched from the hub at %s: the address this device was given did not give it", m.Source)
		}
		fmt.Println()
	}
	if s.Transport != nil {
		for _, h := range s.Transport.Hubs {
			state := "down"
			if h.Up {
				state = "up over " + h.Carrier + ", seen as " + h.Observed
			}
			fmt.Printf("hub %s: %s\n", h.Hub, state)
		}
		for _, p := range s.Transport.Sessions {
			path := "no path"
			switch {
			case p.Direct != "" && p.Relay:
				path = "direct " + p.Direct + " and relay"
			case p.Direct != "":
				path = "direct " + p.Direct
			case p.Relay:
				path = "relay"
			}
			fmt.Printf("peer %s: %s\n", p.Peer[:8], path)
		}
	}
	if s.Update != nil {
		u := s.Update
		switch {
		case !u.Enabled:
			fmt.Println("updates: disabled in this build")
		case u.Available != "":
			fmt.Printf("updates: %s available (running %s)\n", u.Available, u.Running)
		default:
			fmt.Printf("updates: none newer on the %s channel\n", u.Channel)
		}
	}
	if s.Service != nil {
		fmt.Println(serviceLine(*s.Service))
	}
	return nil
}

// serviceLine is what `status` says of the service that runs the agent.
func serviceLine(sv service.Status) string {
	kind := ""
	if strings.HasPrefix(sv.Detail, "system unit") {
		kind = " (system unit redundanet-agent)"
	}
	switch {
	case sv.Running && sv.StopsAtLogout:
		return "service: installed and running, but it stops when you log out: lingering is off (`redundanet service install` says how to turn it on)"
	case sv.Running:
		return "service: installed and running" + kind
	case sv.Installed:
		return "service: installed, not running" + kind
	}
	return "service: not installed"
}

func runOpen(args []string) error {
	fs := flag.NewFlagSet("open", flag.ContinueOnError)
	dir, _ := commonFlags(fs)
	noBrowser := fs.Bool("print", false, "only print the link")
	if err := fs.Parse(args); err != nil {
		return err
	}
	c, err := localClient(*dir)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// With a device named, the page opens on that device of the member:
	// by the name this device knows it under, or by the start of its key.
	target := ""
	if fs.NArg() > 1 {
		return errors.New("usage: redundanet open [--print] [DEVICE]")
	}
	if fs.NArg() == 1 {
		snap, err := c.Status(ctx)
		if err != nil {
			return fmt.Errorf("the agent did not answer: %w", err)
		}
		if target, err = ownDevice(snap.Devices, snap.Device, fs.Arg(0)); err != nil {
			return err
		}
	}
	link, err := c.LoginLinkTo(ctx, target)
	if err != nil {
		return fmt.Errorf("the agent did not answer: %w", err)
	}
	fmt.Println(link)
	fmt.Fprintln(os.Stderr, "the link works once and for two minutes")
	if !*noBrowser {
		openInBrowser(link) // the link is printed anyway; a headless box has no browser
	}
	return nil
}

func runLogs(args []string) error {
	fs := flag.NewFlagSet("logs", flag.ContinueOnError)
	dir, _ := commonFlags(fs)
	n := fs.Int("n", 100, "lines")
	if err := fs.Parse(args); err != nil {
		return err
	}
	c, err := localClient(*dir)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	lines, err := c.Logs(ctx, *n)
	if err != nil {
		return err
	}
	for _, l := range lines {
		var v struct {
			Time  time.Time `json:"time"`
			Level string    `json:"level"`
			Msg   string    `json:"msg"`
			Attrs string    `json:"attrs"`
		}
		if json.Unmarshal(l, &v) == nil {
			fmt.Printf("%s %-5s %s %s\n", v.Time.Format("15:04:05"), v.Level, v.Msg, v.Attrs)
		}
	}
	return nil
}

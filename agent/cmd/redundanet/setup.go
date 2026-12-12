package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/membership"
	"github.com/adefilippo83/redundanet/agent/internal/release"
	"github.com/adefilippo83/redundanet/agent/internal/service"
)

// runSetup walks a laptop through everything after the install, in order,
// and can be run again at any time: each step reports what is already done
// and does what is missing. Binary, identity, network, service, admission,
// join request, page. A storage node is laid out by `node install` instead.
func runSetup(args []string) error {
	fs := flag.NewFlagSet("setup", flag.ContinueOnError)
	dir, network := commonFlags(fs)
	channel := fs.String("channel", release.ChannelStable, "release channel for self-update: stable or early")
	storage := fs.Bool("storage", false, "this computer is my storage server: a machine that stays on all day, named in the join request")
	noBrowser := fs.Bool("print", false, "print the links instead of opening the browser")
	invite := fs.String("invite", "", "the invite the administrator of a network gave you: joins that network and sends your request to its hub")
	name := fs.String("name", "", "with an invite: the member name you ask for, when the invite does not fix one")
	contribution := fs.Int("contribution", 0, "with an invite: the storage you contribute, in GB, when the invite does not fix it")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *network == "" && *invite == "" {
		return errors.New("--network is required")
	}
	if runtime.GOOS == "linux" && os.Geteuid() == 0 {
		return errors.New("setup is for the device you sit at, as yourself; a storage node is laid out by the one-line installer with --node DIR, and from then on its command is `sudo redundanet3`")
	}
	d, err := dataDir(*dir)
	if err != nil {
		return err
	}
	step := func(name, format string, a ...any) { fmt.Printf("%-9s %s\n", name, fmt.Sprintf(format, a...)) }

	// 0. An invite, given now or kept from an earlier run: it names the
	// network, which this device joins before anything else.
	networkGiven := false
	fs.Visit(func(f *flag.Flag) { networkGiven = networkGiven || f.Name == "network" })
	inv, err := inviteFor(d, *invite, *network, networkGiven)
	if err != nil {
		return err
	}
	if inv != nil {
		*network = inv.network
		step("invite", "for the network %s: %s", inv.network, inv.joined)
	}

	// 1. The binary: the agent updates itself by renaming a new version
	// into the executable's directory, so that directory must be writable.
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe, _ = filepath.EvalSymlinks(exe)
	switch {
	case strings.HasPrefix(exe, filepath.Join(d, "bin")+string(filepath.Separator)):
		step("binary", "%s, where the agent can update it", exe)
	case dirWritable(filepath.Dir(exe)):
		step("binary", "%s; the agent can update it there, but the usual place is bin/ in the data directory (the one-line installer puts it there)", exe)
	default:
		step("binary", "warning: %s is in a directory you cannot write, so the agent cannot update itself; run the one-line installer: curl -fsSL https://redundanet.com/install.sh | sh", exe)
	}

	// 2. The identity.
	path := identityPath(d)
	if _, err := os.Stat(path); err != nil {
		if !term.IsTerminal(int(os.Stdin.Fd())) {
			return errors.New("this device has no identity and setup needs a terminal to make one: run it in a terminal, or `identity init`, `identity init --from-phrase` or `identity pair` by hand")
		}
		fmt.Println("identity  none yet. Which is it?")
		fmt.Println("            1  I am new here: create my identity (a twelve-word phrase, shown once)")
		fmt.Println("            2  I have my recovery phrase: put my identity on this device")
		fmt.Println("            3  another device of mine is nearby: pair with it (the phrase stays there)")
		choice := ask("          > ")
		common := []string{"--data-dir", d, "--network", *network}
		if *storage {
			common = append(common, "--storage")
		}
		fmt.Println()
		switch choice {
		case "1":
			err = identityInit(common)
		case "2":
			err = identityInit(append(common, "--from-phrase"))
		case "3":
			err = identityPair([]string{"--data-dir", d, "--network", *network})
		default:
			return errors.New("setup stopped: answer 1, 2 or 3")
		}
		if err != nil {
			return err
		}
		fmt.Println()
	}
	st, err := loadState(path, *network)
	if err != nil {
		return err
	}
	step("identity", "member %s (%s), device %s, roles %s", st.Member.Short(), identity.DisplayCode(st.Member), st.Certificate.Certificate.Device.Short(), strings.Join(st.Certificate.Certificate.Roles, ", "))

	// 3. The network: built in, or joined by hand; fetch the manifest once.
	listed := false
	m, err := membership.Open(membershipConfig(d, *network))
	if err != nil {
		step("network", "%v: run `redundanet network join <descriptor>`", err)
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		m.Refresh(ctx)
		cancel()
		ms := m.Status()
		if ms.LastError != "" && m.Manifest() == nil {
			step("network", "%s: the manifest could not be fetched yet: %s", ms.Network, ms.LastError)
		} else {
			step("network", "%s, manifest revision %d, %d members, %d hubs", ms.Network, ms.Revision, ms.Members, ms.Hubs)
			listed = memberListed(m.Manifest(), st.Member)
			if listed {
				step("member", "listed in the manifest: this device is admitted")
			} else {
				if inv != nil {
					step("member", "not in the manifest yet: the administrator of the network admits you (the request below)")
				} else {
					step("member", "not in the manifest yet: the maintainer admits you by signing your join request (below)")
				}
			}
		}
	}

	// 4. The service.
	sv, linger, err := ensureService(serviceStatus, func() (service.Spec, error) { return agentSpec(exe, d, *network, *channel) })
	if err != nil {
		return err
	}
	if sv.Installed {
		if !sv.Running {
			sv = waitRunning(15 * time.Second)
		}
		sayService(step, sv, linger)
	}

	// 5. The join request, while the member is not listed; for a listed
	// member, a paired storage node the manifest does not list yet.
	devices, _ := loadDevices(d)
	devices = withSelf(d, st, devices)
	if inv != nil {
		// With an invite the request goes to the network's hub, and the
		// administrator admits the member; there is no form to fill.
		// A listed member whose computer is their storage server, and
		// not in the manifest as one yet, still has that to ask for.
		if listed && !storesUnlisted(d, m.Manifest(), st) {
			forgetInvite(d)
		} else if m != nil {
			said, _ := inv.request(d, m.Manifest(), st, *name, *contribution)
			step("request", "%s", said)
		}
	} else if wayIn(d, *network) != askByForm {
		// The join form is the community network's. On another network,
		// without an invite, the administrator is the one to ask.
		if !listed {
			step("request", "the network %s takes new members by invite: ask its administrator for one, then run redundanet setup --invite INVITE", *network)
		} else if m != nil {
			if p := devicePrefill(m.Manifest(), st.Member, devices); p != nil {
				step("request", "storage node %s (device %s) is paired and not in the manifest yet: ask the administrator of the network to list it", p.DeviceName, p.DeviceKey)
			}
		}
	} else if !listed {
		link := joinRequestURL(prefillFor(st, devices))
		step("request", "the join form, filled in from this device:\n          %s\n          fill the member name and the contribution, then open the issue on GitHub; `redundanet status` says when you are listed", link)
		if !*noBrowser {
			openInBrowser(link)
		}
	} else if m != nil {
		if p := devicePrefill(m.Manifest(), st.Member, devices); p != nil {
			link := joinRequestURL(*p)
			proof := "with the node's certificate as proof"
			if p.Certificate == "" {
				proof = "it needs the node's certificate, which `sudo redundanet3 identity show --certificate` prints on the node"
			}
			step("request", "storage node %s is paired but not in the manifest yet; the form that adds it, %s:\n          %s", p.DeviceName, proof, link)
			if !*noBrowser {
				openInBrowser(link)
			}
		}
	}

	// 6. The page.
	if c, err := localClient(d); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		link, err := c.LoginLink(ctx)
		cancel()
		if err == nil {
			step("page", "%s (the link works once, for two minutes)", link)
			if !*noBrowser {
				openInBrowser(link)
			}
		}
	}
	if listed {
		fmt.Println("\nnext: redundanet backup add NAME FOLDER   # your first backup set; redundanet open shows the page again")
	} else if inv != nil {
		fmt.Println("\nnext: the administrator admits you; run redundanet setup again any time to see where things stand")
	} else if wayIn(d, *network) != askByForm {
		fmt.Println("\nnext: ask the administrator of the network for an invite, then redundanet setup --invite INVITE")
	} else {
		fmt.Println("\nnext: send the join request; run redundanet setup again any time to see where things stand")
	}
	return nil
}

// ensureService installs the service where it is missing. On Linux a
// service that is installed and stops at logout, because lingering was
// refused, is asked for lingering again: after root's one command, or
// with polkit installed since, this run finds it on. Such a service is
// not an error: linger says what is missing, and the setup goes on to the
// join request, which does not wait for it.
func ensureService(status func() service.Status, spec func() (service.Spec, error)) (sv service.Status, linger *service.LingerError, err error) {
	sv = status()
	switch {
	case !sv.Installed:
		s, err := spec()
		if err != nil {
			return sv, nil, err
		}
		if _, err := serviceInstall(s); err != nil && !errors.As(err, &linger) {
			return sv, nil, fmt.Errorf("installing the service: %w", err)
		}
		sv = status()
	case sv.StopsAtLogout:
		if err := serviceLinger(); err != nil && !errors.As(err, &linger) {
			return sv, nil, fmt.Errorf("lingering: %w", err)
		}
		sv = status()
	}
	return sv, linger, nil
}

// sayService is the setup's line for an installed service, and under it
// what is missing where the service stops at logout.
func sayService(step func(name, format string, a ...any), sv service.Status, linger *service.LingerError) {
	switch {
	case sv.Running && sv.StopsAtLogout:
		step("service", "installed and running, but it stops when you log out")
	case sv.Running:
		step("service", "installed and running, starts at login")
	default:
		step("service", "installed, not running yet: `redundanet service status` and `redundanet logs` say more")
	}
	switch {
	case linger != nil:
		step("", "%s", linger.Why())
		step("", "to keep it running, %s", linger.Remedy())
	case sv.StopsAtLogout:
		step("", "lingering is off for your user: `redundanet service install` says how to turn it on")
	}
}

// ask reads one line from the terminal.
func ask(prompt string) string {
	fmt.Print(prompt)
	line, _ := stdin.ReadString('\n')
	return strings.TrimSpace(line)
}

// dirWritable reports whether this user can create files in dir.
func dirWritable(dir string) bool {
	f, err := os.CreateTemp(dir, ".redundanet-write-check-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

// waitRunning polls the service status until it runs or the time is up.
func waitRunning(timeout time.Duration) service.Status {
	deadline := time.Now().Add(timeout)
	for {
		sv := serviceStatus()
		if sv.Running || time.Now().After(deadline) {
			return sv
		}
		time.Sleep(500 * time.Millisecond)
	}
}

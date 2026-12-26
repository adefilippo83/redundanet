package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/adefilippo83/redundanet/agent/internal/enrol"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/node"
	"github.com/adefilippo83/redundanet/agent/internal/release"
	"github.com/adefilippo83/redundanet/agent/internal/service"
	"github.com/adefilippo83/redundanet/agent/internal/version"
)

// `node` is the storage node's install, from the binary itself, as root
// on Linux: what agent/deploy/node/install.sh does, then pairing, so one
// command and a `device pair` on the laptop make a node. A member with no
// other device makes the node's identity on the node itself: `node init`.

func runNode(args []string) error {
	if len(args) == 0 {
		return errors.New("node: a subcommand is needed: install, init, reset, drop-key, uninstall, status")
	}
	if runtime.GOOS != "linux" {
		return errors.New("node: a storage node is a Linux machine; on a laptop use `service install`")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "install":
		return nodeInstall(rest)
	case "init":
		return nodeInit(rest)
	case "reset":
		return nodeReset(rest)
	case "drop-key":
		return nodeDropKey(rest)
	case "uninstall":
		return nodeUninstall(rest)
	case "status":
		return nodeStatus(rest)
	}
	return fmt.Errorf("node: unknown subcommand %q", sub)
}

func nodeConfig() node.Config {
	return node.Config{Root: "/", Run: func(name string, args ...string) (string, error) {
		out, err := exec.Command(name, args...).CombinedOutput()
		if err != nil {
			return string(out), fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
		}
		return string(out), nil
	}}
}

// serviceStatus is the state of the service that runs the agent on this
// machine: on a Linux storage node the system unit `node install` writes,
// everywhere else the per-user service `service install` writes.
func serviceStatus() service.Status {
	if runtime.GOOS == "linux" {
		cgroup, _ := os.ReadFile("/proc/self/cgroup")
		cfg := nodeConfig()
		if installed, running, state := node.ServiceState(cfg, string(cgroup)); installed {
			return service.Status{Installed: true, Running: running, Path: "/etc/systemd/system/" + node.UnitName, Detail: "system unit, " + state}
		}
	}
	return serviceQuery("")
}

var needRoot = func() error {
	if os.Geteuid() != 0 {
		return errors.New("node: run it with sudo")
	}
	return nil
}

func nodeInstall(args []string) error {
	fs := flag.NewFlagSet("node install", flag.ContinueOnError)
	network := fs.String("network", defaultNetwork(), "the network to join")
	channel := fs.String("channel", release.ChannelStable, "release channel for self-update: stable or early")
	storage := fs.String("storage-path", "", "the storage disk, mounted; the store goes in its redundanet3 directory")
	allowRoot := fs.Bool("allow-root-disk", false, "accept a storage path that is not a mount point")
	noPair := fs.Bool("no-pair", false, "lay the node out and stop; pair or finish later")
	invite := fs.String("invite", "", "the invite the administrator of a network gave for this node: the node joins that network, and sends its request to the network's hub once it is paired")
	if err := fs.Parse(args); err != nil {
		return err
	}
	named := false
	fs.Visit(func(f *flag.Flag) { named = named || f.Name == "network" })
	if err := nodeNetwork(*invite, network, named, node.DataDir); err != nil {
		return err
	}
	if *storage == "" || *network == "" {
		return errors.New("usage: sudo redundanet3 node install --storage-path /mnt/storage [--invite INVITE | --network NAME] [--channel stable|early] [--allow-root-disk] [--no-pair]")
	}
	if err := needRoot(); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cfg := nodeConfig()
	cfg.Network, cfg.Channel, cfg.StoragePath, cfg.Exe, cfg.AllowRootDisk = *network, *channel, *storage, exe, *allowRoot
	rep, err := node.Install(cfg)
	if err != nil {
		return err
	}
	for _, s := range rep.Steps {
		fmt.Println(s)
	}
	// The version is this binary's own: root does not run the copy the
	// service user owns to ask it.
	fmt.Printf("installed redundanet %s; from here on, commands on this node are sudo redundanet3 ..., the copy root owns at %s\n", version.Version, node.OperatorBinary)
	if _, err := os.Stat(filepath.Join(node.DataDir, "identity")); err == nil {
		fmt.Println("this node already has an identity; starting the service")
		if err := startNode(); err != nil {
			return err
		}
		return requestNode(rep.Binary, *invite)
	}
	// The invite's network is joined before the pairing, as the service
	// user: the pairing finds the network's hub through it, and the
	// invite stays in the node's data directory for the request.
	if *invite != "" {
		if err := asServiceUser(rep.Binary, "network", "join", "--data-dir", node.DataDir, strings.TrimSpace(*invite)); err != nil {
			return fmt.Errorf("joining the network of the invite: %w", err)
		}
	}
	if *noPair {
		fmt.Println("laid out without an identity. Next, one of:")
		fmt.Println("  sudo redundanet3 node init      no other device of yours: the node makes its identity here and shows the recovery phrase once")
		again := "--storage-path " + *storage
		if *allowRoot {
			again += " --allow-root-disk"
		}
		fmt.Printf("  sudo redundanet3 node install %s      a pairing code, for a device of yours to answer\n", again)
		fmt.Println("  install.sh finish with a certificate file, for a node that cannot reach the hub")
		return nil
	}
	if err := pairNode(*network, rep.Binary, *invite != ""); err != nil {
		return err
	}
	return requestNode(rep.Binary, *invite)
}

// nodeNetwork sets the network a node is installed for when --network
// does not name it: the one of its invite, or the one a node laid out
// before has joined, so that the install run again means the same
// network. A node serves one network: an invite for another network than
// the one named with --network is refused before anything is laid out.
func nodeNetwork(invite string, network *string, named bool, dataDir string) error {
	if strings.TrimSpace(invite) == "" {
		if !named {
			*network = networkOf(dataDir)
		}
		return nil
	}
	_, desc, err := enrol.ParseInvite(invite)
	if err != nil {
		return err
	}
	if named && *network != desc.Network {
		return fmt.Errorf("the invite is for the network %s, not %s", desc.Network, *network)
	}
	*network = desc.Network
	return nil
}

// requestNode sends the node's request to its network's hub, as the
// service user, when the node holds an invite: the one given now, or the
// one kept from the install. The hub's administrator then has the node's
// lines, and lists it. Without an invite there is nothing to send: the
// node's member requests it from their own device, or the maintainer is
// given the lines the pairing printed.
func requestNode(bin, invite string) error {
	args := []string{"join-request", "--data-dir", node.DataDir}
	if invite = strings.TrimSpace(invite); invite != "" {
		args = append(args, "--invite", invite)
	} else if _, err := os.Stat(filepath.Join(node.DataDir, inviteFile)); err != nil {
		return nil
	}
	fmt.Println()
	if err := asServiceUser(bin, args...); err != nil {
		return fmt.Errorf("the node is installed, and its request did not go to the hub (%w); run the same install again to send it", err)
	}
	return nil
}

// pairNode shows a pairing code on a node that has no identity, waits for
// a device of the member to answer it, and starts the service. Without an
// invite it then prints the node's lines for the manifest; with one, the
// request that follows carries them to the hub. The pairing runs as the
// service user, so the identity is its own.
func pairNode(network, bin string, invited bool) error {
	fmt.Println()
	fmt.Printf("On a device of yours that has its identity, with the phrase at hand (on this network or anywhere: the hub relays the exchange):\n  redundanet device pair%s --storage\n", networkArg(network))
	fmt.Println("The node then holds no key of yours: it stores for the network and backs up nothing of its own. For a node that also backs up its own files, add --with-key to that command, and encrypt this node's disk.")
	fmt.Printf("No other device of yours? Stop this with Ctrl-C, then: sudo redundanet3 node init\n\n")
	if err := runAsServiceUser(bin, "identity", "pair", "--network", network, "--data-dir", node.DataDir); err != nil {
		return fmt.Errorf("pairing did not complete (%w); run the install again for a new code, or install.sh finish with a certificate file", err)
	}
	if err := startNodeService(); err != nil {
		return err
	}
	if invited {
		return nil
	}
	st, err := identity.Load(filepath.Join(node.DataDir, "identity"), network, nil)
	if err != nil {
		return nil
	}
	dev, err := st.Device()
	if err != nil {
		return nil
	}
	host, _ := os.Hostname()
	fmt.Println()
	fmt.Println("to be counted, the node must be listed under storage: in the manifest; these are its lines for the join request or the pull request:")
	fmt.Print(node.StorageEntry(dev.ID().String(), host))
	return nil
}

// nodeInit makes the identity of a node on the node itself, for a member
// who has no other device to pair it from: a new member, whose recovery
// phrase is shown once on this terminal, or with --from-phrase a member
// who types theirs. The node has the storage role and is its member's
// storage server, so the request that follows names it. Run again on a
// node that has its identity, it makes the request again and changes
// nothing: an identity is not replaced in place.
func nodeInit(args []string) error {
	fs := flag.NewFlagSet("node init", flag.ContinueOnError)
	fromPhrase := fs.Bool("from-phrase", false, "a member already: type the recovery phrase instead of making one")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("usage: sudo redundanet3 node init [--from-phrase]")
	}
	if err := needRoot(); err != nil {
		return err
	}
	st := inspectNode()
	if !st.Installed {
		return errors.New("node init: this machine is not laid out as a storage node (sudo redundanet3 node status); the one-line installer with --node DIR --no-pair lays it out, and this command then makes its identity")
	}
	network := st.Env["NETWORK"]
	if network == "" {
		network = defaultNetwork()
	}
	bin := filepath.Join(node.DataDir, "bin", "redundanet")
	if st.Identity {
		fmt.Println("this node has its identity already (sudo redundanet3 identity show), and an identity is not replaced in place: sudo redundanet3 node reset starts over. Its request:")
		return requestFromNode(bin)
	}
	return initNode(network, bin, *fromPhrase)
}

// initNode makes the identity as the service user, so the file is its
// own, makes the node's request and starts the service. The request comes
// first: it fetches the member list, and so does an agent as it starts,
// into the same file. A service that does not start is said and is no
// failure: on the Raspberry Pi image the agent waits for its disk.
func initNode(network, bin string, fromPhrase bool) error {
	args := []string{"identity", "init", "--storage", "--network", network, "--data-dir", node.DataDir}
	if fromPhrase {
		args = append(args, "--from-phrase")
	}
	fmt.Println()
	if err := runAsServiceUser(bin, args...); err != nil {
		return fmt.Errorf("the identity was not made (%w); sudo redundanet3 node init makes it", err)
	}
	// A node that showed a pairing code first made a device key for it and,
	// on the Raspberry Pi image, kept the code's secret. The identity made
	// here has a key of its own: the two go, now that it is there.
	for _, name := range []string{"device-key.pending", pairingStateFile} {
		_ = os.Remove(filepath.Join(nodeDir, name))
	}
	reqErr := requestFromNode(bin)
	fmt.Println()
	if err := startNodeService(); err != nil {
		fmt.Printf("%s is enabled and did not start (%v); on the Raspberry Pi image it starts once the disk labeled REDUNDANET is mounted, elsewhere sudo systemctl status %s says why\n", node.UnitName, err, node.UnitName)
	}
	return reqErr
}

// requestFromNode asks for the node's place from the node itself, as the
// service user. On the network built in, it prints the link to the join
// form, filled in from the node, for a browser on any device; a node that
// kept an invite sends its request to the hub of the invite's network.
func requestFromNode(bin string) error {
	fmt.Println()
	if err := runAsServiceUser(bin, "join-request", "--print", "--data-dir", node.DataDir); err != nil {
		return fmt.Errorf("the request was not made (%w); sudo redundanet3 node init makes it again", err)
	}
	return nil
}

// What the node commands ask of the system, as variables for the tests,
// which are not root and run where there is no systemd.
var (
	runAsServiceUser = asServiceUser
	startNodeService = startNode
	inspectNode      = func() node.Status { return node.Inspect(nodeConfig()) }
)

// asServiceUser runs the binary as the service user with the terminal
// attached, through runuser or sudo, whichever the system has.
func asServiceUser(bin string, args ...string) error {
	var cmd *exec.Cmd
	if p, err := exec.LookPath("runuser"); err == nil {
		cmd = exec.Command(p, append([]string{"-u", node.User, "--", bin}, args...)...)
	} else if p, err := exec.LookPath("sudo"); err == nil {
		cmd = exec.Command(p, append([]string{"-u", node.User, bin}, args...)...)
	} else {
		return errors.New("neither runuser nor sudo is installed to run the pairing as the service user")
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

func startNode() error {
	if out, err := exec.Command("systemctl", "enable", "--now", node.UnitName).CombinedOutput(); err != nil {
		return fmt.Errorf("starting the service: %w: %s", err, strings.TrimSpace(string(out)))
	}
	fmt.Printf("%s enabled and started; the agent as it sees itself: sudo redundanet3 status\n", node.UnitName)
	return nil
}

func nodeUninstall(args []string) error {
	fs := flag.NewFlagSet("node uninstall", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := needRoot(); err != nil {
		return err
	}
	removed, err := node.Uninstall(nodeConfig())
	if err != nil {
		return err
	}
	fmt.Printf("service stopped and %d files removed; %s (identity, settings, updates) and the store under the storage path stay, yours to delete\n", len(removed), node.DataDir)
	return nil
}

func nodeStatus(args []string) error {
	fs := flag.NewFlagSet("node status", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	st := node.Inspect(nodeConfig())
	fmt.Printf("installed: %v\nservice:   %s\nidentity:  %v\nbinary:    %s\n", st.Installed, st.Active, st.Identity, st.Binary)
	for _, k := range []string{"NETWORK", "CHANNEL", "STORAGE_PATH"} {
		if v, ok := st.Env[k]; ok {
			fmt.Printf("%-10s %s\n", strings.ToLower(k)+":", v)
		}
	}
	return nil
}

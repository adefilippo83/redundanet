# Installing the RedundaNet 3 agent

RedundaNet 3 is one static binary named `redundanet`. On a computer or a server there are no containers and nothing else to install. One line installs it on macOS, Linux and Windows, and the agent then keeps itself up to date from the signed release index. Joining the network is the next page: [join.md](join.md).

Runs on Linux (x86-64, ARM64 and 32-bit ARMv7, including Raspberry Pi), macOS (Apple silicon and Intel) and Windows. Every build passes the same test suite on all three systems.

## Which way in

| You have | The way |
| --- | --- |
| A computer and a Linux server | [One line](#one-line) on the computer, then [one line and a pairing code](#linux-storage-node-one-line-and-a-pairing-code) on the server |
| A computer and a Raspberry Pi | [One line](#one-line) on the computer, then the [Raspberry Pi](#raspberry-pi) image, paired with the code it shows |
| Only a server or a Raspberry Pi | [A storage node on its own](#a-storage-node-on-its-own): the machine makes its identity itself |
| A Kubernetes cluster to back up | Not this page: the agent runs in a pod, from its image, beside restic or Velero. [kubernetes.md](kubernetes.md) |

The website's [Install page](https://redundanet.com/installation.html) has the three as numbered steps, in ten languages. This page is the long form: every option, and the way by hand.

## Before you start: the disk

A computer these steps set up keeps your encryption key in its identity file, and the file is not sealed, since the agent starts by itself. So does a storage node that makes its identity itself or that you pair with `--with-key`. A storage node paired from your computer the usual way holds no key of yours ([below](#a-node-paired-without-your-key)). Turn on disk encryption first on each device that keeps the key: FileVault on a Mac, BitLocker or device encryption on Windows, LUKS on Linux. The device also holds the files it backs up, so the same step protects both. The Raspberry Pi image does not encrypt its card. [security.md](security.md#which-devices-hold-the-key-and-their-disks) says what a device that is taken gives away, and what to do about a node that has to start by itself.

## One line

In a terminal on macOS and Linux:

```bash
curl -fsSL https://redundanet.com/install.sh | sh
```

On a machine without `curl` (a minimal Debian has only `wget`), `wget -qO- https://redundanet.com/install.sh | sh` does the same, and the script then downloads with `wget` too. The script runs the downloaded binary once before it installs it. On a machine whose temporary directory does not allow that (a `/tmp` mounted `noexec`, as hardened systems have it) it says so and unpacks under the data directory instead, or under `/var/lib` for a storage node.

On Windows, in PowerShell opened as administrator (right-click PowerShell and choose "Run as administrator"; Windows PowerShell 5.1, which every Windows 10 and 11 has, or PowerShell 7):

```powershell
irm https://redundanet.com/install.ps1 | iex
```

The scripts are [docs/install.sh](install.sh) and [docs/install.ps1](install.ps1) in the repository, served by the website, and short enough to read first. Each finds your platform, reads the release index, downloads the newest stable release and refuses it unless its sha256 and size match the index. It puts the binary at `bin/redundanet` in your data directory (`bin\redundanet.exe` on Windows), where the agent can replace it when it updates itself (a directory owned by root would refuse the rename), and puts it on your PATH: on macOS and Linux a link at `/usr/local/bin/redundanet`, the one step that asks for your password; on Windows the folder is added to your user PATH, with nothing to approve, and terminals opened from then on find it. The installed binary then checks the index's signature itself, with the release key built into it; the script does not, and with `--node` that step is not run. A first install therefore trusts GitHub and the website, and the signature protects the updates that follow: [security.md](security.md), "The manifest and the repository". A copy fetched this way carries no quarantine mark, so macOS runs it at once. Last, on a laptop or desktop, it installs the agent as a service that starts at login and opens the agent's page in your browser.

Options: `--channel early` installs the newest release of either channel and puts the service on it, `--version 3.0.92` a given release, `--bin PATH` puts the link elsewhere. On Windows a piped script takes no arguments, so the first two go in the environment before the line, `$env:REDUNDANET_CHANNEL = "early"` or `$env:REDUNDANET_VERSION = "3.0.92"`; or run it with parameters: `& ([scriptblock]::Create((irm https://redundanet.com/install.ps1))) -Channel early`. Run the line again to move to another release by hand; the agent does that on its own anyway. A service installed earlier is left alone; `redundanet service install` points it at the new binary.

The page walks you through the rest. With no identity yet it asks which case you are in: new here (a twelve-word phrase, shown once and never again: write it down and keep it like a passport, your member key comes from it and so does every device you certify, and there is no reset; then three of the words are asked back), an existing member with the recovery phrase at hand (typed into the page, this device gets a certificate of its own), or a member with another device nearby to pair with (the page shows a code, the phrase stays on the other device). Under "Advanced" the first two offer "Use this computer as a storage server": leave it off unless this computer stays on all day and is to keep other members' shares on its own disk. Disk is normally contributed with a storage node, a separate machine you pair after or before you join (next section); ticking the box does not do that, it makes the computer you sit at the server, with the storage role in its certificate, and the join request then names it. A computer has the role from the moment its identity is made or not at all: to change your mind, `redundanet reset`. The phrase appears only there, on a page served on 127.0.0.1 and reached through a one-time link, never over the network. Once the identity exists the same page becomes the device's page: it says whether you are listed in the manifest yet and, until you are, links to the join form filled in from this device.

The terminal does the same: `redundanet setup` walks the device through identity, service, join request and page, step by step, and can be run again at any time; `--storage` makes this computer your storage server (below), `--print` prints the links instead of opening the browser. By hand, the same is `redundanet identity init` (`--from-phrase` for an existing member, `--passphrase` to seal the identity file on disk), `redundanet service install`, `redundanet open` and `redundanet join-request`. An agent started before the identity exists, by the service or by hand, serves the page alone with the setup and continues as the agent once the identity is there; `redundanet status` says "no identity yet" until then.

The network is built into the binary: its name, its hub, the operator keys that sign the manifest and where the manifest is served. There is nothing to paste and no `--network` flag to type; the agent fetches the signed manifest the first time it needs it, and `redundanet network status` shows what it got. A device that never joined by hand follows the built-in descriptor across releases, so a new hub or a new set of operator keys reaches it with the next release (operator keys normally change through the signed manifest itself; the descriptor is what replaces them when a key was stolen). Another network, or one handed to you out of band, is joined with `redundanet network join <descriptor>` and pinned from then on; see [operators.md](operators.md).

Then send the join request `setup` opened: [join.md](join.md). Your devices are admitted once the maintainer has signed the manifest with you in it; `redundanet status` and the local page say "listed in the manifest" from then on.

### macOS

Apple silicon is tested on the live network; the Intel build passes the test suite but has not run there yet. The service is a launchd agent that starts at login and runs `redundanet agent` through a launcher, a copy of the binary kept at `launcher/redundanet` in the data directory and never replaced. macOS keys the permissions it grants a program, such as access to Documents, to the program's identity, and for an unsigned binary that identity changes with every update; because the agent runs as the launcher's child, a permission granted once to the launcher survives the agent's self-updates. The data directory is `~/Library/Application Support/redundanet`. A service that backs up Documents, Desktop or Downloads needs Full Disk Access for the agent; `backup add` says so when a folder is guarded and names the setting to change, and the grant goes to the launcher, once. `redundanet service status` and `redundanet service uninstall` do what they say.

### Linux laptop or desktop

The service is a systemd user unit with lingering, so it runs while you are logged out too. The data directory is `~/.config/redundanet` (or `$XDG_CONFIG_HOME/redundanet`); the service log is in the user journal (`journalctl --user -u redundanet.service`). A headless machine that contributes disk is a storage node: next section.

**Lingering on a machine without polkit.** Lingering is what keeps a user's services running after logout. A user may ask for their own, and the login manager puts the question to polkit; on a machine without it, such as a minimal Debian or most containers, it refuses with `Could not enable linger: Access denied`. The service is then installed and running, and stops when you log out. The installer and `redundanet setup` say so and go on, `redundanet service install` says so and exits 1, and each names the command that mends it, which needs no package and is run once as root:

```bash
loginctl enable-linger YOUR-USER-NAME
```

With polkit installed instead (`polkitd` on Debian and Ubuntu), running `redundanet setup` or `redundanet service install` again turns lingering on. Until one of the two is done, `redundanet service status` has `"stops_at_logout": true`, `redundanet status` and the page say that the agent stops when you log out, and nothing else is different.

## Linux storage node: one line and a pairing code

A storage node contributes disk and runs the agent as a system service, headless, under its own user. Paired, the phrase never reaches the node: a device of yours certifies it through a one-time code. Neither does your key: a node paired this way holds no key of yours, stores for the network and backs up nothing of its own ([below](#a-node-paired-without-your-key)). (With no other device of yours, the node makes its identity itself: [A storage node on its own](#a-storage-node-on-its-own).) With the storage disk mounted, as root on the node:

```bash
curl -fsSL https://redundanet.com/install.sh | sudo sh -s -- --node /mnt/storage
```

The same download and checks as above, then `redundanet node install`: the service user `redundanet3`, the data directory `/var/lib/redundanet3` (identity, manifest copy, census state, `versions/` for updates), the binary at `/var/lib/redundanet3/bin/redundanet` owned by the service user so the updater can rename a new version into place, a second copy at `/usr/local/bin/redundanet3` owned by root, which is the one you run (`sudo redundanet3 ...`), the unit `redundanet-agent`, the settings in `/etc/redundanet3/agent.env` (`NETWORK`, `CHANNEL`, `STORAGE_PATH`), the share store in `/mnt/storage/redundanet3` with the unit drop-in that makes it writable for the confined service, and a pairing code on the screen. It refuses a storage path that is not a mount point, so shares never land on the system disk by accident. A machine with one disk and nothing else to mount, a container or a small virtual server, says so knowingly with `--allow-root-disk` after the path, here or on `node install`:

```bash
curl -fsSL https://redundanet.com/install.sh | sudo sh -s -- --node /srv/redundanet --allow-root-disk
```

The store then shares the disk with the system, and its floor is all that keeps it from filling it: a store takes no share while less than 10 GiB of its disk is free. `--channel early` is accepted here too.

On your laptop, with the phrase at hand, on the same network as the node or anywhere else:

```bash
redundanet device pair --storage
```

It asks for the code the node shows, then for the phrase.

### A node paired without your key

`redundanet device pair --storage` makes a storage node that holds no key of yours. Its identity file has the node's own key and a certificate with the roles `storage` and `keyless`, and no member secret. It stores shares, repairs them and checks them, which needs no key, and whoever takes the node or its disk reads none of your backups. On the node, `sudo redundanet3 status` says `key: none`.

Such a node backs up nothing of its own: `backup`, `restore`, `s3` and `seats` on it answer that it holds no key. For a node that should also back up its own folders, pair it with the key instead:

```bash
redundanet device pair --storage --with-key
```

Such a node is your client as well: it holds the key that reads every backup you have, and its disk should be encrypted ([security.md](security.md#which-devices-hold-the-key-and-their-disks)). On the page, "Pair a device" has two boxes: "The new device contributes disk", and under it the one that gives the node your key.

A node on an older version of the program gives no answer to a pairing without the key, and the command on your computer says so: update the node and pair again. The try uses one of the three a pairing code allows.

A node that was set up with the key keeps it through every update, until you have it give the key up ([A node that gives up your key](#a-node-that-gives-up-your-key)). Nothing goes the other way: a node without the key is given it by setting it up again ([Starting over](#starting-over)).

The two reach each other directly on the same network, or through the hub when they cannot: the hub relays the same sealed frames and learns nothing but that a pairing happened. The node receives its identity and the network through the code, joins and starts; nothing is copied by hand. Your laptop records the node (key, host name, roles) in `devices.yaml` in its data directory, so `redundanet setup` and `redundanet join-request` put it in the join form; the node prints its `storage:` lines too. It contributes only once the maintainer lists it under `storage:` in the manifest.

A node that cannot reach the hub over HTTPS? The runbook's script keeps the certificate-file flow over SSH: [../agent/deploy/node/README.md](../agent/deploy/node/README.md).

On a node, name the full path in every command and run the ones that talk to the running agent as root:

```bash
sudo redundanet3 status
sudo redundanet3 logs -n 100
```

The local page stays on `127.0.0.1:4470`. Over SSH: `ssh -L 4470:127.0.0.1:4470 node`, then `sudo redundanet3 open --print` and open the link it prints. To change the channel, edit `CHANNEL` in `/etc/redundanet3/agent.env` and `systemctl restart redundanet-agent`.

### A node that gives up your key

A storage node that holds your key, one you set up with `node init` or paired with `--with-key`, goes on without it and stays the device it is. It keeps its device key, so its entry in the manifest stands and no join request is needed, and it keeps every share it stores. On the node:

```bash
sudo redundanet3 node drop-key
```

It says what will change, asks for the word `yes` and shows a pairing code. On a computer of yours that holds the key:

```bash
redundanet device pair --storage
```

It asks for the code, then for the phrase. The computer makes the node a certificate with the roles `storage` and `keyless` for the key the node has, and hands it over with no member secret. The node takes what it is handed only if it is this one change, for its own key, your member and its network, and writes its identity file again without the secret. The computer then revokes the certificate the node had, by its serial, and prints that record's `revocations:` lines: send them to the maintainer for the manifest, as after any revocation. The node's service starts again, and at that start the agent removes what the node kept as a device with the key: its backup settings but for the two caps on its traffic, its local database, and what the S3 interface kept. `sudo redundanet3 status` then says `key: none`.

What to know first:

- **The node backs up nothing from then on.** What it backed up stays on the network as it is at that moment: your computers list and restore it, and a cleanup counts it, as before. Nothing prunes those snapshots any more and no command removes them later, so they go on counting against your allocation for as long as the node is your device. Take its folders into the backup of another device first, or leave the node its key.
- **It is refused while the node keeps a bucket or has seats that are not ended.** Take the bucket over on another device of yours (`redundanet s3 copy`, [s3.md](s3.md)) and delete it on the node with the tool that uses it, end the seats, then run the command again. The node's agent has to be running, and most of the storage servers have to answer it, for the command to know.
- **The key was on that disk.** The command takes the key out of the identity file. It does not clean the disk, and a copy of the disk made before still has the key ([security.md](security.md#a-storage-server-that-holds-no-key)).
- **Your computer has to know the change.** A computer on an older version of the program hangs up on the node's code and changes nothing. What it says does not name the cause: it may say that the node gave no answer and should be updated, where it is the computer that should. Update the computer and run `device pair --storage` again. A pairing with `--with-key`, and one from the page, do not answer such a node either.
- **The hub has to know the change too.** The hub's status page (<https://hub.redundanet.com/> on the built-in network) says which version of the program the hub runs, beside the hub's key: make the change when that is the version your node runs, or a later one. A hub on an older version shows no version there. It takes the revocation for the end of the node: each time the node is off its channel it drops it from its count, and has what the node stores repaired onto other servers at once. Nothing is lost by that, and it costs the network traffic and space until the hub is updated.
- **It is one way.** A node without the key is given it only by setting it up again ([Starting over](#starting-over)).

On a device that is not laid out as a node the command is `redundanet identity drop-key`: it writes the identity and asks you to start the agent again.

## A storage node on its own

A member whose only machine is the storage node has no device to pair it from. The node then makes its identity itself, in two commands. On a Linux server, with the storage disk mounted, the first lays the node out as above and shows no pairing code:

```bash
curl -fsSL https://redundanet.com/install.sh | sudo sh -s -- --node /mnt/storage --no-pair
```

The second makes the identity:

```bash
sudo redundanet3 node init
```

The node shows a twelve-word recovery phrase once, on this terminal, and asks three of its words back. Write it down on paper and keep it like a passport: your member key comes from it, there is no reset, and it is what puts your identity on another device one day. The node then prints the link to the join form, filled in with your member key and the node, and starts its service. Open the link in a browser on any device, a phone included (nothing in it is secret), add your member name and your contribution, and open the issue on GitHub: [join.md](join.md). `--allow-root-disk` and `--channel early` go on the first line as before.

They are two commands because the second needs the terminal, for the phrase and the three words. The first is piped into `sudo`, and where `sudo` runs a command in a terminal of its own (Ubuntu 26.04 does), a piped command that reads from the terminal is stopped and stays so. On the Raspberry Pi image the node is laid out already, and the second command is all there is to run.

With `--from-phrase`, `node init` is for a member who has their phrase and no device at hand: the phrase is typed instead of made, and the link is the form that adds the node to that member. Run again on a node that has its identity, `node init` prints the link again (on a network that admits by invite, it sends the request again) and changes nothing: an identity is never replaced in place, and `sudo redundanet3 node reset` is how a node starts over.

What is different from pairing: the phrase passes once through the node's terminal, so make the identity over SSH from a computer you trust, or at the node's own keyboard. The words are not kept on the node. What it keeps is the member secret, the key that reads your backups, as a computer of yours does and as a node paired with `--with-key` does: a node on its own is the device that backs up and restores for its member, so it cannot go without. Encrypt its disk ([security.md](security.md#which-devices-hold-the-key-and-their-disks)).

Such a node is its member's client as well: once the maintainer has listed you, `sudo redundanet3 backup add NAME FOLDER` backs up a folder of the node. The node's service does not see `/home`, and it restores only under `/var/lib/redundanet3`: [backups.md](backups.md) says what it can reach.

## Raspberry Pi

Each stable release carries a ready-to-boot image, `redundanet-rpi-<version>-arm64.img.xz`, with the agent installed as a storage node and nothing else. Flash it, boot it, and give it its identity one of two ways. Pair it from a device of yours with the code it writes to the SD card's boot partition (`redundanet device pair --storage`, which asks for the code, from anywhere: the hub relays the exchange; the code is the same after every reboot until the Pi is paired). Paired so, the Pi holds no key of yours ([above](#a-node-paired-without-your-key)), which suits a card that is not encrypted and comes out of the board in a second; `--with-key` is for a Pi that also backs up its own folders. Or, with no other device of yours, make its identity on the Pi itself over SSH with `sudo redundanet3 node init` ([above](#a-storage-node-on-its-own)); the Pi then holds the key, and the code leaves the card within a minute. Give it a disk labeled `REDUNDANET`: the Pi mounts it on its own and runs the agent only while it is mounted, so shares never land on the SD card; `sudo redundanet-install disk /dev/sda` over SSH formats one. The steps are in [rpi-image/README.md](../rpi-image/README.md). A Pi running any other 64-bit Linux is a Linux storage node: the one line above picks the `linux-arm64` release on its own. Raspberry Pi 5 is the tested board; Pi 4 has not been measured.

An older Pi, or any Pi on a 32-bit system, is a Linux storage node too: the same line picks the `linux-arm` release, built for ARMv7 (Raspberry Pi 2 and later; a 32-bit system on a Pi 3 or 4 counts, whatever kernel it runs). There is no 32-bit image. This build's tests run under emulation, not on a board, and encryption and encoding have no hand-tuned code on 32-bit ARM, so expect backups and repair to be slower. ARMv6 (Raspberry Pi 1 and the first Zero) has no release, and the installer says so.

## Another network, with an invite

The one line above joins the community network, which is built into the agent. To join another network you need an invite from its administrator: one line of text that starts with `rn3:inv:`. On macOS and Linux:

```
curl -fsSL https://redundanet.com/install.sh | sh -s -- --invite rn3:inv:...
```

On Windows, in PowerShell opened as administrator:

```
$env:REDUNDANET_INVITE = "rn3:inv:..."; irm https://redundanet.com/install.ps1 | iex
```

The script installs the same way and then runs `redundanet setup --invite` in the terminal: it makes your identity (the phrase is shown once), joins that network, installs the service for it, and sends your request to that network's hub. The administrator admits you after comparing your member code with you; `redundanet setup` run again says where things stand, and from then on the commands on that device mean that network without `--network`. With the agent already installed and no identity on the device yet, `redundanet setup --invite rn3:inv:...` does the same. A device serves one network: one that is on the community network cannot take an invite to another.

A storage node on such a network takes an invite too, as root, with the path of its storage disk:

```
curl -fsSL https://redundanet.com/install.sh | sudo sh -s -- --node /mnt/storage --invite rn3:inv:...
```

The node joins the network of the invite and shows a pairing code. Pair it from a device of yours that has its identity on that network, with `redundanet device pair --storage`, the code and your phrase; the node then sends its request to that network's hub, and the administrator lists it as a storage device after comparing your member code with you. Until then `sudo redundanet3 status` on the node says that the request is with the administrator, and the same line run again sends the request again. An invite is good for one device: each node takes one of its own.

## A second device, without the phrase

On the new device, after the one line, `redundanet setup` offers it as the third choice; by hand:

```
redundanet identity pair
```

It shows a code and waits ten minutes. On a device of yours that already has its identity, anywhere, run this, paste the code when asked, then type the phrase:

```
redundanet device pair
```

Add `--storage` if the new device will contribute disk and back up nothing of its own: it is then a storage node that holds no key of yours ([above](#a-node-paired-without-your-key)), and `--storage --with-key` is for a computer that does both. The new device now holds its identity and the network; finish with `redundanet service install`. The phrase never leaves the device you typed it on; the code is good for one device and ten minutes. The two devices reach each other directly on the same network, or through the hub from anywhere: the code names the hub, and the hub relays the sealed frames without being able to read them. With the phrase at hand and no other device nearby, `setup`'s second choice, or `redundanet identity init --from-phrase`, puts your identity on the new device directly. For a machine with no second device beside it, the storage node flow above and the Raspberry Pi image remain.

## Windows

The Windows build passes the test suite and has had a short trial on the live network, as a client. The one line above is run in PowerShell opened as administrator (right-click PowerShell and choose "Run as administrator"): it does not work in a window without those rights. The binary goes to `%AppData%\redundanet\bin\redundanet.exe`, that folder is added to your user PATH (terminals opened from then on find `redundanet`; the one you ran it in is told too), the service is a logon task that restarts on failure, and the page opens. The data directory is `%AppData%\redundanet`.

By hand instead: take `redundanet-<version>-windows-amd64.zip` from the newest release on the [download page](https://redundanet.com/download.html) and check its sha256 as described there; the binary inside is `redundanet-<version>-windows-amd64\redundanet.exe`. Put it at `%AppData%\redundanet\bin\redundanet.exe`, where the agent can replace it when it updates itself, add that folder to your PATH, open a terminal and run `redundanet version`. Then:

```powershell
redundanet service install     # a logon task with restart on failure; the agent serves its page with the setup
redundanet open                # the page walks you through the rest; or redundanet setup here
```

The Windows binary carries a version resource (product name and version in its properties) and is unsigned for now, so Windows may warn before it runs; the script checks the sha256 against the index, and so can you, as the download page shows.

An antivirus may also stop it, for the same reason: the binary is unsigned and new to it. The script unpacks the download into `%AppData%\redundanet\bin` and runs it only from there, never from the temporary folder, which is the pattern such tools react to most. If yours still moves `redundanet.exe` to quarantine, the script says so and stops. Restore the file from the quarantine, add an exception for the folder `%AppData%\redundanet`, and run the one line again. What it caught is the file the release index lists: the script refuses a download whose sha256 differs.

## By hand, without the script

Every release is at <https://github.com/adefilippo83/redundanet/releases>, as `redundanet-<version>-<os>-<arch>.tar.gz`, with a zip on Windows:

| Platform | Archive | Binary inside |
| --- | --- | --- |
| Linux x86-64 | `redundanet-<version>-linux-amd64.tar.gz` | `redundanet-<version>-linux-amd64/redundanet` |
| Linux ARM64, Raspberry Pi 5 | `redundanet-<version>-linux-arm64.tar.gz` | `redundanet-<version>-linux-arm64/redundanet` |
| Linux ARMv7 (32-bit), Raspberry Pi 2 and later | `redundanet-<version>-linux-arm.tar.gz` | `redundanet-<version>-linux-arm/redundanet` |
| Apple silicon Mac | `redundanet-<version>-darwin-arm64.tar.gz` | `redundanet-<version>-darwin-arm64/redundanet` |
| Intel Mac | `redundanet-<version>-darwin-amd64.tar.gz` | `redundanet-<version>-darwin-amd64/redundanet` |
| Windows x86-64 | `redundanet-<version>-windows-amd64.zip` | `redundanet-<version>-windows-amd64\redundanet.exe` |

Every release's sha256 and size are in the signed release index, `releases/index.yaml` on the main branch (raw: <https://raw.githubusercontent.com/adefilippo83/redundanet/main/releases/index.yaml>), signed by the maintainer's offline release key in `releases/index.sig`. The release page also carries `sha256sums.txt`. Compare the hash of what you downloaded with the index entry for your platform:

```bash
shasum -a 256 redundanet-<version>-darwin-arm64.tar.gz     # macOS
sha256sum redundanet-<version>-linux-amd64.tar.gz          # Linux
```

```powershell
Get-FileHash redundanet-<version>-windows-amd64.zip         # Windows
```

Windows signing through SignPath and macOS notarization are set up in the release workflow but not yet active, so every binary is unsigned; Linux binaries are never code-signed. The index is the way to verify a download on every platform, and once installed, the agent only ever updates to what the index names, after verifying the signature on the index.

Unpack the archive and put the binary where the agent can replace it: for a laptop that is `bin/redundanet` in the data directory, with a link on your PATH, which is what the script does (on Windows `bin\redundanet.exe` in `%AppData%\redundanet`, with that folder on your PATH); a copy owned by root in `/usr/local/bin` runs, but the agent cannot update it. A browser's download on macOS is quarantined: allow it once in System Settings, Privacy and Security, after the first refusal, or clear the mark with `xattr -d com.apple.quarantine ./redundanet`.

## Channels and updates

The service follows the `stable` channel unless installed with `--channel early`. The running agent checks the signed index on start and every hour, downloads a newer release that fits its channel (or one that the manifest's `min_version` requires), verifies hash and size, runs the candidate in probation for up to two minutes, keeps the old binary as `redundanet.old`, and rolls back by itself if the new one does not reconnect. A candidate that does not report healthy in time (no hub answered, or the peers did not come back) is recorded and tried again by itself after 6 hours, then after 24 hours; after a third failure, or when the candidate exits by itself, the version waits for `redundanet update retry VERSION` (on a storage node, `sudo redundanet3 update retry VERSION`). A probation cut short because the service was stopping counts for nothing. The candidate passes when the hubs answer and the devices the agent had sessions with are back. The hubs: every hub the manifest lists, or after 30 seconds at least one of them, so a network with two hubs still updates while one is down. The devices: all of them, or after 30 seconds at least half of all and at least half of the storage devices among them. A failed version that the manifest's `min_version` requires is tried once more for each new manifest revision. `redundanet update status` and the page say when the next attempt is.

```bash
redundanet update check
redundanet update apply
redundanet update status
```

## Starting over

A device's identity is not replaced in place: `identity init`, `identity pair` and the page refuse while the data directory holds one. The one exception is a storage node that gives up your key and stays the device it is ([above](#a-node-that-gives-up-your-key)). To give a device a new identity (a new phrase after the old one was disclosed or lost, or the same phrase without the storage role), reset it and set it up again.

On a laptop:

```bash
redundanet reset
```

It says what it removes, asks for the word `reset`, and leaves the program and the service in place: the agent runs without an identity and `redundanet open` shows the setup, as after the first install. On a storage node, the Raspberry Pi image included:

```bash
sudo redundanet3 node reset
```

The node shows a new pairing code at once; answer it from a device of yours with `redundanet device pair --storage` (add `--with-key` for a node that also backs up its own folders), or, with no other device of yours, stop it with Ctrl-C and run `sudo redundanet3 node init`. The settings (storage path, channel) stay. The node comes back with a new device key, whatever it was before: the manifest names a storage node by that key, so send the join form again for the maintainer to list the new one in the old one's place.

Both keep the share store, which holds other members' shares. `--wipe-store` empties it, and is refused while the manifest lists the device as a storage server: ask the maintainer to take the node out first.

A reset changes nothing on the network. With a new phrase you are a new member: tell the maintainer before you send the new join request, so that the old entry leaves the manifest first (your member name is free again then). With the same phrase, revoke the device's old key from a device of yours; the reset prints the line.

## Uninstall

```bash
redundanet service uninstall
```

Then remove the data directory, which holds the binary too, and the link `/usr/local/bin/redundanet`; nothing else was written. A storage node has the files under `/var/lib/redundanet3`, `/etc/redundanet3` and the store in `STORAGE_PATH/redundanet3`; tell the maintainer first, so the node leaves the manifest and the shares it held are repaired elsewhere.

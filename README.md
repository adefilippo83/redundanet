<p align="center">
  <a href="https://redundanet.com"><img src="docs/img/logo.svg" alt="RedundaNet" width="440"></a>
</p>

# RedundaNet

[![Agent CI](https://github.com/adefilippo83/redundanet/actions/workflows/agent.yml/badge.svg)](https://github.com/adefilippo83/redundanet/actions/workflows/agent.yml)
[![License](https://img.shields.io/github/license/adefilippo83/redundanet)](LICENSE)

Community-run encrypted backup. Members give each other disk; everyone's data is encrypted on their own devices and spread over the others' machines.

**Website**: [https://redundanet.com](https://redundanet.com). **Status page**: [https://hub.redundanet.com/](https://hub.redundanet.com/).

## What it is

RedundaNet 3 is a backup network run by its members. Each member runs one program, the `redundanet` agent, on the devices they want backed up and on the machines they contribute disk from. The agent scans your folders every day, encrypts every file on your device, splits it into erasure-coded shares, and places the shares on other members' storage servers. Nobody but you can read your data: not the storage servers, not the hub, not the maintainer. You get an allocation on the network in proportion to the disk you contribute.

RedundaNet 3 is one static binary, written in Go, with no containers, no Python and no Docker. It runs as a user service on a laptop and as a system service on a storage node. Where a container is the only way to run a program, in a Kubernetes pod, there is an image that holds that binary and nothing else ([agent/deploy/image](agent/deploy/image/README.md)), and a chart that backs up a namespace of a cluster with it ([docs/kubernetes.md](docs/kubernetes.md)). Membership is a signed file in this repository; releases are listed in a signed index; the agent updates itself from that index and rolls back on its own if a new version does not come up. The network is small, with one maintainer, and this README says so where it matters.

## How it works

A backup set is one or more folders. Once a day the agent scans them, encrypts every object with a key derived from your member secret and the object's content, splits it with erasure coding k-of-n (2-of-4 on the live network today; the number is set by the signed manifest and can change through a declared transition), and places the shares on other members' storage servers, across members. Snapshots follow a retention policy; restores are per file, folder or snapshot. Every week a restore test reads files back and compares them with their sources; in 90 days it goes through everything the snapshots hold. Nothing can be deleted in its first 7 days on a storage server, and a deletion becomes final only 30 days later; until then it can be undone.

Storage servers scrub their shares monthly. The hub schedules repair of under-placed objects without involving the owner, and the status page shows it.

Your identity is a 12-word phrase shown once by `redundanet identity init`. Every device gets a certificate signed by the member key derived from it; devices authenticate each other over QUIC with TLS 1.3. Member and storage lists live in `manifests/manifest.yaml`, signed offline by the maintainer's operator key; agents fetch it every five minutes.

The agent reaches the hub outbound. Devices connect to each other directly through hole punching when they can, otherwise through the hub's relay. No inbound firewall rule is needed.

More in [docs/architecture.md](docs/architecture.md).

## Back up a Kubernetes cluster

A cluster can keep its backups on the network too, and come back from a member's twelve words when it is lost:

- **A namespace, with its volumes.** A Helm chart runs the agent and restic in one pod, which stores the namespace's objects and the files of the volumes you name, on a schedule.
- **A whole cluster, with Velero.** Velero keeps its backups in a bucket of the network, through the agent that runs beside its server: the objects of the cluster and the files of its volumes.
- **Without the twelve words in the cluster.** A pod can run on a seat that a device of yours outside the cluster lends it. The seat opens one bucket and nothing else of yours, and is ended from that device.
- **The way back.** On a new cluster the phrase makes a new device, which takes over the lost one's backups, and the restore runs. A cluster that held seats is lent new ones, and the phrase is not typed.

What a pod stores is encrypted in the pod before it leaves it, as on a laptop, and no gateway stands in between. Both ways were tried on a test cluster, up to the loss of the whole cluster's state, and the page gives the way back as it was run: [docs/kubernetes.md](docs/kubernetes.md).

## Platforms

Runs on Linux (x86-64, ARM64 and 32-bit ARMv7, including Raspberry Pi), macOS (Apple silicon and Intel) and Windows. Every build passes the same test suite on all three systems. Linux (including Raspberry Pi 5) and Apple-silicon Macs run on the live network; Windows and Intel Macs do not yet.

## Install

One line installs the newest release, checked against the release index; the installed agent verifies the index's signature from then on ([what a first install trusts](docs/security.md)). In a terminal on macOS and Linux:

```bash
curl -fsSL https://redundanet.com/install.sh | sh
```

On Windows, in PowerShell opened as administrator:

```powershell
irm https://redundanet.com/install.ps1 | iex
```

- macOS and Linux laptops: the line also installs the agent as a user service that starts at login (launchd on macOS, a systemd user unit on Linux) and opens its page in your browser, which makes your identity and links to the join form filled in. `redundanet setup` does the same in a terminal.
- Windows: the PowerShell line does the same, and needs PowerShell opened as administrator ("Run as administrator"): the binary under `%AppData%\redundanet`, its folder on your user PATH, a logon task that restarts on failure, and the page in your browser.
- Linux storage node: `curl -fsSL https://redundanet.com/install.sh | sudo sh -s -- --node /mnt/storage` lays the agent out under `/var/lib/redundanet3` as a system service and shows a pairing code for your laptop; paired this way, the phrase never reaches the node, and the node holds no key to your backups. With no other device of yours, add `--no-pair` and then run `sudo redundanet3 node init`: the node makes its identity itself and shows the phrase once, on its terminal, and it holds your key as a computer of yours does.

Step by step, per platform, and the way by hand: [docs/install.md](docs/install.md).

## Join

Install the agent on your laptop: the page it opens creates your identity and links to the form at [redundanet.com/join.html](https://redundanet.com/join.html) with your key in it (`redundanet setup` does the same in a terminal). The network itself is built into the binary, so there is nothing to join by hand. The form opens a GitHub issue; a workflow turns it into a pull request; the maintainer reviews, signs the manifest and merges. Your devices are admitted within five minutes of the merge.

```bash
curl -fsSL https://redundanet.com/install.sh | sh
```

The whole flow, including what a storage node needs: [docs/join.md](docs/join.md).

## Backups and restores

```bash
redundanet backup add NAME FOLDER [FOLDER...] [--exclude a,b]
redundanet backup list
redundanet restore list
redundanet restore start DEVICE SNAPSHOT [PATH] --to DIR
```

Sets, schedule, excludes, skipped files, restore tests, cleanup and the 30-day window: [docs/backups.md](docs/backups.md).

## Status page

[https://hub.redundanet.com/](https://hub.redundanet.com/) shows how many storage devices the stored objects can lose and still be read, the last 90 days of the network and of each storage device as the hub saw them, members, devices, repair, and per member the day of the last backup and the restore tests of the last weeks. The same numbers are at `/status.json`, the hub's history at `/history.json`, and `/metrics` is for a monitoring system. None of them shows an IP address, a path or a storage index. Your own device's view is the local page: `redundanet open`.

## Security and privacy

RedundaNet has no accounts of its own, no analytics and no telemetry. Asking to join the community network takes a GitHub account, because the join request is an issue in this repository. What the software sends to hubs, storage servers and GitHub, and what stays on your device, is spelled out in [PRIVACY.md](PRIVACY.md), with who is responsible for what under the GDPR; the short version, with the articles, is at <https://redundanet.com/gdpr.html>. The threat model in short, what the hub can and cannot do, what a lost device or a lost phrase means: [docs/security.md](docs/security.md). To report a vulnerability in private: [SECURITY.md](SECURITY.md).

## Code signing policy

Free code signing provided by [SignPath.io](https://about.signpath.io), certificate by [SignPath Foundation](https://signpath.org).

The Windows binary of a release is signed by SignPath Foundation after the maintainer approves the request. The signature says the binary was built by the release workflow of this repository, from the tagged source, on GitHub's runners, and has not changed since; the certificate names SignPath Foundation as the publisher, not RedundaNet. The macOS binaries are signed with the maintainer's Apple Developer ID and notarized by Apple. Linux binaries carry no signature of their own. On every platform the agent installs only what the [release index](releases/README.md) names, after verifying the maintainer's signature on the index, so a self-update never rests on the platform's signing alone. Each release page states whether its binaries are signed.

Status: Windows signing through SignPath and macOS notarization are set up in the release workflow but not active yet: every binary released so far is unsigned, and the signed release index is the way to verify a download on every platform. Linux binaries are never code-signed; the index covers them.

Team:

- Authors, who commit without a further review: Alessandro De Filippo ([@adefilippo83](https://github.com/adefilippo83)).
- Reviewers, who review every change proposed by anyone else before it is merged: the same.
- Approvers, who approve each signing request: the same.

Team members use two-factor authentication on GitHub and SignPath. Every change, AI-assisted ones included, is reviewed by the maintainer before it reaches `main`, and releases are built only from tags on `main`.

Privacy: see the section above and [PRIVACY.md](PRIVACY.md). The agent installs a service only when asked (launchd on macOS, systemd on Linux, a scheduled task at logon on Windows) and says what it did; `redundanet service uninstall` removes it.

## AI assistance policy

RedundaNet is designed and maintained by Alessandro De Filippo. Substantial
parts of the code are written with AI assistance (Claude); every change is
human-reviewed, gated by CI (gofmt, go vet, a build and the whole test suite
with the race detector, on Linux, macOS and Windows), and proven on the live
production network before release. Bugs, like credit, land on the human.

Project instructions for AI coding tools live in [CLAUDE.md](CLAUDE.md). AI-assisted contributions are welcome under the same rule as everything else: you review, test, and own what you submit.

## Release and update policy

Releases are tagged `agent/vX.Y.Z` and built by the release workflow. Every release's sha256 and size go into `releases/index.yaml`, which the maintainer signs offline with the release key (`releases/index.sig`); the public half is embedded in every build. The agent installs only what the index names. There are two channels: `stable` (the default: every release without a pre-release suffix) and `early` (pre-releases as soon as they are out, and every stable release too). The running agent checks the index hourly, downloads the asset, verifies hash and size, runs the new version in probation for up to two minutes, keeps the old binary as `redundanet.old`, and rolls back by itself if the new one does not reconnect. A release can be withdrawn from the index. Policy and the maintainer's steps: [releases/README.md](releases/README.md).

## RedundaNet 2 (ended)

RedundaNet 2 was the earlier product: a Python command line tool, Docker Compose, a Tinc VPN and Tahoe-LAFS. It ended on 13 November 2026, when its hubs were shut down; the old grid can no longer be read or written. The Python package `redundanet` on PyPI (2.7.40 was the last) is that old tool, not the RedundaNet 3 binary; on a node that ran RedundaNet 2 both exist, the Python one on PATH as `redundanet` and the Go one as `redundanet3` (`/usr/local/bin/redundanet3`, a copy root owns; the service runs its own at `/var/lib/redundanet3/bin/redundanet`). Its code, containers and documentation are no longer in this repository; they are in its history, at the tag `v2.7.40`. Former members move over, and retire what is left of the old stack on their nodes, with [docs/migration.md](docs/migration.md).

## Documentation

The index of every page is [docs/README.md](docs/README.md). How the network is run, who signs what and how to run your own: [COMMUNITY.md](COMMUNITY.md). Design: [rfcs/0001-redundanet-3.md](rfcs/0001-redundanet-3.md).

## Development

```bash
cd agent && go test -race ./...     # the agent's gate; CI runs it on Linux, macOS and Windows
cd agent && go build ./cmd/redundanet
```

The join pipeline's Python scripts in `.github/scripts` have their own small gate (`poetry run pytest`, `poetry run ruff check .github/scripts`). Contributions go through a pull request; the template lists the checks.

## License

GNU General Public License v3.0; see [LICENSE](LICENSE).

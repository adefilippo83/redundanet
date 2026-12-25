# Joining RedundaNet

This page is for a new member. A former RedundaNet 2 member files the same request, and follows [migration.md](migration.md) to retire the old stack on their nodes. Install the agent first: [install.md](install.md).

Joining takes an identity on your laptop, a form on the website, and a pull request the maintainer signs. Your member name and member key are public in the repository's history forever; see [../PRIVACY.md](../PRIVACY.md).

## 1. Your identity, on your laptop

The page the installer opened asks which case you are in; as a new member, choose the first. It shows a twelve-word phrase once and asks for three of the words back. Write the phrase down and keep it like a passport: it is your member key, every device you ever certify comes from it, and nobody can recover it for you. The page then shows your member key (52 characters) and this laptop's device key, and links to the join form of step 3 with the key filled in. In a terminal, `redundanet setup` does the same; by hand, `redundanet identity init` (`--passphrase` seals the identity file on disk), `redundanet service install` and `redundanet join-request`.

The network needs no step of yours: its name, its hub, the operator keys and where the signed manifest is served are built into the binary, and the agent fetches the manifest the first time it needs it. `redundanet network status` shows what your device believes about the network. Your device is not admitted yet: that happens when the manifest lists you, and `redundanet status` says "not in the manifest yet" until then.

## 2. If you contribute disk: prepare your storage node

A member who contributes disk lists at least one storage device, and the form names one only when you made it one: a node you paired with `redundanet device pair --storage`, or the computer you sit at when you set it up as your storage server. A computer is never listed just because it has the storage role. Prepare the node now, before the form: one line on the node and a pairing command on your laptop, in [install.md](install.md), "Linux storage node". From 3.0.92 a node paired so holds no key of yours: it stores for the network and backs up nothing of its own, and `--storage --with-key` is for a node that does both. Pairing records the node on your laptop, so `redundanet setup` and `redundanet join-request` fill its key and name into the form; the node prints them too, and `sudo redundanet3 status` on it shows them again. The node needs at least 10 GiB free above its floor. Your contribution in GB is what you promise the network from that disk.

## 3. The form

Fill the form at <https://redundanet.com/join.html>; `redundanet setup` and `redundanet join-request` open it with your member key and your storage node already in place, so you add the member name and the contribution. It opens a GitHub issue, so you need a GitHub account; your GitHub login, lowercased, is your member name unless you choose another lowercase name. Names are lowercase letters, digits and hyphens.

The issue title is `[Join Request] Member: <name>` and the body starts with the heading `## RedundaNet 3 membership` followed by a Markdown table with exactly these rows:

| Row | Required |
| --- | --- |
| `Member name` | yes |
| `Member key` | yes, the 52-character key from step 1 |
| `Contribution GB` | yes, 0 if you contribute no disk |
| `Device key` | when Contribution GB is above 0 |
| `Device name` | when Contribution GB is above 0 |
| `UDP port` | optional: a port you forward on your router, so your node is reached directly more often |
| `Notes` | optional |

Leave the optional cells empty. The form also has a terms checkbox: the member name and key are public in the repository's history forever.

Nothing leaves the page until you open the issue on GitHub; the website loads no analytics.

## 4. What happens next

1. A workflow validates the request and opens a pull request adding you under `members:` (name, key, contribution_gb, joined, status: active) and your node under `storage:` (member, device, name, udp_port when given), and raising `revision` by one.
2. The maintainer reviews, signs `manifest.sig` offline with the operator key, and merges.
3. Every agent applies the new revision within five minutes. Your devices are admitted from then on; `redundanet network status --refresh` shows the new revision.

A member without a storage device needs `contribution_gb: 0` with an `allocation_gb` and a `sponsor` (another member or the reserve), which the maintainer sets.

## 5. First backup

```bash
redundanet backup add NAME FOLDER
```

The service `setup` installed starts at login and runs the first backup two minutes after it starts, then daily. `redundanet backup list` follows it; `redundanet open` shows the local page. On macOS a folder under Documents, Desktop or Downloads needs Full Disk Access for the agent; `backup add` says so. Everything about sets and restores: [backups.md](backups.md).

## Your allocation

Your allocation is derived from your contribution and the encoding overhead: contribution, less the network's reserve, times k/n. `redundanet validate --manifest manifests/manifest.yaml` on a checkout of the repository prints every member's allocation. The status page shows what you use against it.

## Adding a storage node later

A listed member adds a storage node without a new membership request. Pair the node from your laptop as in [install.md](install.md), "Linux storage node" (one line on the node, `redundanet device pair --storage` on the laptop, which asks for the node's code), then on the laptop:

```bash
redundanet join-request
```

It opens the same form in its "add a storage node" mode with your member name, the node's key and name, and the node's certificate filled in; add the UDP port if you forward one and your new total contribution if it changes, then open the issue. The certificate is the proof: your member key signed it for this device with the storage role when you paired, and the workflow verifies that with `redundanet identity verify-certificate` before it checks the keys against the manifest and opens the pull request. A node paired before 3.0.8 has no certificate on your laptop; `sudo redundanet3 identity show --certificate` on the node prints it, for the form's certificate field. The node's `redundanet3` has to be 3.0.47 or later for that, which `sudo redundanet3 version` tells: it is the copy root owns, it does not follow the agent's updates, and running the node's one-line installer again refreshes it.

The issue the form opens has the title `[Join Request] Storage device: <name> for <member>` and a body with the heading `## RedundaNet 3 storage device`, a table with the rows `Member name`, `Device key`, `Device name`, `UDP port` (optional), `Contribution GB` (optional, the new total) and `Notes`, and a section `## Device certificate` holding the one-line certificate. The workflow adds the node under `storage:`, rewrites your `contribution_gb` when you gave a new total, raises the revision, and the maintainer signs and merges as for a new member.

## More devices

Every device of yours is certified from the phrase. On a second device, `redundanet setup` offers the two ways: pairing, without moving the phrase (on the new device `redundanet identity pair` shows a one-time code; on a device of yours that has its identity, on the same network or anywhere else (the hub relays the exchange when the two cannot reach each other), the page's "Add a device" form under Devices and network takes the code and the phrase, or in a terminal `redundanet device pair` asks for the code and the phrase, certifies the new device and hands it the identity and the network; add `--storage` if the new device contributes disk, which makes it a storage node that holds no key of yours, or `--storage --with-key` for one that also backs up its own folders), or typing the phrase on the new device (`redundanet identity init --from-phrase`). A plain `identity init` on a second device would make a new member. Devices need no manifest change: servers accept any device whose certificate chains to a listed member.

For a device reached over SSH only, the certificate file does the same in three commands:

```bash
redundanet identity device-key                              # on the new device: prints its device key
redundanet identity certify --device <KEY> > cert           # where you type the phrase
redundanet identity accept-certificate cert                 # back on the new device
```

The certificate file carries your member secret: copy it over SSH, accept it, then delete both copies. With `certify --storage` the device is a storage node that holds no key, and the file has the certificate and no secret; `--storage --with-key` puts the secret in it.

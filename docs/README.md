# RedundaNet documentation

RedundaNet 3 is the current product. One page per topic; every page stands on its own.

- [install.md](install.md): download, verify and install the agent on macOS, Linux and Windows; a storage node on a Linux server or a Raspberry Pi, paired from your computer (it then holds no key of yours) or on its own.
- [join.md](join.md): become a member: identity, the join form, what happens next, more devices.
- [migration.md](migration.md): for former RedundaNet 2 members: the agent on each node, the join request, native backup sets, the restore test, `migrate-node`, what the end of RedundaNet 2 means.
- [backups.md](backups.md): backup sets, schedule, excludes, skipped files, restores, restore tests, cleanup and the 30-day window.
- [s3.md](s3.md): the S3 interface, for tools such as restic and rclone: turning it on by command or from the page, what a bucket is, history, a copy, setting back, a bucket shared by your devices, its limits.
- [kubernetes.md](kubernetes.md): backing up a namespace of a Kubernetes cluster with a pod that holds the agent and restic: the chart, the pod's identity, what is backed up, and the way back from the twelve words when the namespace or the cluster is lost; Velero with the agent beside it, for a whole cluster with the files of its volumes; and seats, with which a cluster holds no word of the phrase, lent ahead or signed by an issuer that the pods ask.
- [configuration.md](configuration.md): the v3 manifest keys, `agent.env`, `backup.yaml`, data directories, channels, the local API.
- [operators.md](operators.md): editing and signing the manifest, more than one operator and their quorum, revocations, encoding transitions, grace and minimum version, the retention lock, the hub runbooks.
- [security.md](security.md): the threat model in short: keys and phrase, which devices hold the key and their disks, what the hub sees, device revocation, the local page, phrase loss, a lost device, a cluster on seats, an issuer of seats.
- [architecture.md](architecture.md): what runs today: agent, hub, storage servers, manifest, release index, and the package map.
- [cli.md](cli.md): every command of the `redundanet` binary with its flags.
- [faq.md](faq.md): short answers to the questions members ask.
- [../COMMUNITY.md](../COMMUNITY.md): how the network is governed and how to run your own.
- [../PRIVACY.md](../PRIVACY.md): what the software sends, to whom, and what stays on your device.
- [../releases/README.md](../releases/README.md): the signed release index and how a release is published.
- [../rfcs/README.md](../rfcs/README.md): the designs, one RFC for each, with what of each is built. [RFC 0001](../rfcs/0001-redundanet-3.md) is the product's.

The website at [https://redundanet.com](https://redundanet.com) is the hand-written HTML in this folder, served by GitHub Pages.

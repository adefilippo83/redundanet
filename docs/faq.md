# Frequently asked questions

**Does it run on Windows?**
A Windows build is provided and passes the test suite, and has had a short trial on the live network, as a client. The Intel Mac build passes the test suite and has not run there yet. Tested on Linux (x86-64 and ARM64, including Raspberry Pi 5) and Apple silicon Macs. The Windows binary is unsigned for now; the one-line installer for Windows checks it against the signed release index, and so can you ([install.md](install.md)).

**Can it back up a Kubernetes cluster?**
Yes. A Helm chart runs the agent and restic in a pod that backs up one namespace: its objects and the files of the volumes you name. A cluster that runs Velero can keep Velero's backups of its objects on the network instead, with the agent beside Velero's server. Either way what is stored is encrypted in the pod, and when the namespace or the whole cluster is lost it comes back on another cluster from the member's twelve words. Velero's backups hold the files of volumes too, and a pod can run on a seat that a device of yours outside the cluster lends it: the cluster then holds no word of the phrase and no key of yours, and comes back without the phrase being typed. The install, the way back, what was tried and the limits: [kubernetes.md](kubernetes.md).

**What if somebody takes over my cluster?**
With seats they hold what the cluster holds: its seats, and no key of yours. They can read the bucket's backups and, unless the seats only read, delete them. They cannot change the bucket's history, which a device of yours outside the cluster keeps: there you end the seats and set the bucket back to a state from before the attack. An attack seen within a day costs nothing that was stored. After the bucket's history days, 7 unless you set more, there is nothing to go back to, and what was read stays read. [kubernetes.md](kubernetes.md#a-cluster-that-was-taken) has the drill this comes from.

**What happens if the hub is down?**
There is one hub today. With it down there are no new connections, no repair scheduling and no status page; existing direct connections between devices continue. Your data is on the storage servers, not on the hub, and nothing on the hub is needed to recover it.

**Where is my data?**
On other members' storage servers, as encrypted, erasure-coded shares: every object is split into n shares of which any k rebuild it (2-of-4 on the live network today), placed across members. The status page shows the servers and the grid's health; `redundanet object check CAP` from one of your devices prints which servers hold an object's shares.

**Can the maintainer, or a storage server, read my files?**
No. Every object is encrypted on your device with a key derived from your member secret and the content. Servers and the hub see ciphertext, sizes, your member key and timing; never names or contents. What exactly they see is in [../PRIVACY.md](../PRIVACY.md).

**Who is responsible for my data under the GDPR?**
You are, for what you back up: only your devices hold the key. Your own files are a personal matter, which the GDPR leaves out. If you keep other people's personal data for work you are its controller, and the community network, whose members sign no contract with you, is not the place for it: run a network of your own. The operator answers for the member list and for what the hub holds about you. <https://redundanet.com/gdpr.html> has the articles, and [PRIVACY.md](../PRIVACY.md#under-the-gdpr) says how to ask for what is held about you.

**Which of my devices hold the encryption key? Should I encrypt their disks?**
Every computer that backs up keeps the member secret in the identity file, and where the agent starts by itself that file is not sealed. A storage node is one of two kinds. One paired from your computer with `redundanet device pair --storage` holds no key: it stores for the network, backs up nothing of its own, and whoever takes it reads none of your backups. One that also backs up its own files holds the key: a node set up with `sudo redundanet3 node init`, or one paired with `--storage --with-key`. `sudo redundanet3 status` on the node says `key: none` when it holds none. Turn on disk encryption on every device that holds the key: FileVault on a Mac, BitLocker or device encryption on Windows, LUKS on Linux. It protects the key and, on the same disk, the files the device backs up. The Raspberry Pi image does not encrypt its card. More in [security.md](security.md#which-devices-hold-the-key-and-their-disks).

**Can my storage node back up its own files?**
Only a node that holds your key. A node paired without it has nothing to encrypt a file with, and `backup` on it says so. Decide when you pair it: `--storage` alone for a node that only stores, `--storage --with-key` for one that also backs up, on an encrypted disk. A node that holds the key gives it up in place: `sudo redundanet3 node drop-key` on the node, answered with `redundanet device pair --storage` on a computer of yours. It stays the same device in the manifest and backs up nothing from then on ([install.md](install.md#a-node-that-gives-up-your-key)). There is no command the other way: a node without the key is given it by setting it up again (`sudo redundanet3 node reset`, then pair it with `--with-key`), and it is then a new device with a new key, which the manifest has to list in the old one's place ([join.md](join.md)). Either way a disk that held the key once may still hold it ([security.md](security.md#a-storage-server-that-holds-no-key)).

**Is my phrase still right?** Run `redundanet identity check` on any of your devices and type it: the command says whether it derives the member key this device was certified under, and writes nothing. Do it once after writing the phrase down.

**How do I add a second laptop?** `redundanet identity pair` on the new one shows a code; `redundanet device pair` on a device that already has your identity asks for that code and your phrase, certifies it and hands over the network. The phrase is never typed on the new device. See [install.md](install.md).

**What if I lose the phrase?**
The data is unreadable to everyone, by design; there is no escrow and nobody can recover it for you. A new identity is a new member entry, and the maintainer retires the old one. Keep the phrase like a passport. Seal the identity file with `--passphrase` if the device is shared.

**What if someone else has seen my phrase?**
Treat the identity as lost to you: whoever holds the phrase can certify a device of their own and read your backups. Tell the maintainer at once, who removes your member entry, which shuts every device under that phrase out within five minutes. Then start over with a new phrase: `redundanet reset` on each laptop, `sudo redundanet3 node reset` on each storage node, set them up again and send a new join request ([install.md](install.md), "Starting over"). What you had backed up under the old phrase is purged by the servers after the grace period; back it up again under the new identity.

**What if I lose a device?**
Revoke it from any other device of yours: `redundanet device revoke --device KEY`. The agent sends the signed record to every storage server and hub within seconds, and the maintainer adds it to the manifest for good; the device is refused from then on. Until then it can read what your devices can read and write as that device, but anything it deletes stays recoverable for 30 days. Revoking stops the device; it does not change the secret that device held, which reads your data and is the same on all your devices. What that leaves open, and when a new identity is the answer: [security.md](security.md), "What a lost device can do".

**How much space do I get?**
The local page and `redundanet backup list` show "allocation: X of Y GB used"; a run is refused once the allocation is used up, and says so.
Your allocation is your contribution, less the network's reserve, times k/n. With the live network's 15 percent reserve and 2-of-4, 1000 GB contributed gives 425 GB. `redundanet validate --manifest manifests/manifest.yaml` prints every member's allocation; the status page shows what you use against it. A member without a storage device gets an allocation from a sponsor or the reserve, set by the maintainer.

**How do updates work?**
The agent checks the signed release index every hour, installs only what the index names after verifying the hash, runs the new version in probation for up to two minutes, keeps the old binary as `redundanet.old` and rolls back on its own if the new one does not reconnect. A backup run or restore test that the update interrupts is not counted as failed: it runs again with the new version. `redundanet update check` and `redundanet update apply` do it by hand. Channels: `stable` (the default) and `early`.

**How do I leave?**
Tell the maintainer. You are marked leaving in the manifest; servers keep your shares for the grace period (30 days by default) and then drop them. Then `redundanet service uninstall` and remove the data directory. Your member name and key stay in the repository's history.

**Something is wrong. How do I report it?**
Run `redundanet diagnostics`. It writes a zip with versions, the manifest revision, the service state, hubs and peers as counts, your backup sets with folders as label plus hash, restore tests, error kinds and counts, a disk check and the last log lines with paths, URLs and addresses replaced (by pattern: have a look at `log.txt` in the zip first). It works with the agent down. Open an issue on GitHub and attach it by hand; nothing is ever uploaded automatically.

**How do I know my backups are good?**
Every week the agent reads files back and compares them with their sources, and in 90 days it has gone through everything you back up; `redundanet backup list` shows the result and the streak, and so does the status page. `redundanet backup verify` runs a test now. A real restore to a scratch folder with `redundanet restore start` is the proof that counts.

**Is there a bandwidth cap or a settings page?**
Yes. The local page has a Settings card for the schedule, the retention policy, excludes, a bandwidth cap and the release channel, and each has a command too ([backups.md](backups.md#settings)).

**I was a RedundaNet 2 member. What must I do?**
Create your identity on your laptop, put the agent on each node, send the join request, make native backup sets for what `backup-sync` pushed to the old grid, pass a restore test, and retire the Docker stack with `migrate-node`. Step by step: [migration.md](migration.md). RedundaNet 2 ended on 13 November 2026: its hubs are shut down and the old grid can no longer be read or written.

**Why are there two programs called `redundanet`?**
The Python package `redundanet` on PyPI is the RedundaNet 2 command line tool, which ended with that product. RedundaNet 3 is one Go binary from the GitHub releases. On a node that ran RedundaNet 2 both exist: the Python one on PATH as `redundanet`, the Go one as `redundanet3` (`/usr/local/bin/redundanet3` for you, `/var/lib/redundanet3/bin/redundanet` for the service).

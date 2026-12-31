# Command reference

Every command of the `redundanet` binary, version 3.0.92. `redundanet help` prints the list. On a laptop the command is `redundanet`; on a Linux storage node it is `sudo redundanet3`, the copy of the program that root owns at `/usr/local/bin/redundanet3`, which finds the node's data directory on its own for the commands that talk to the running agent.

Two flags are accepted by most commands:

- `--data-dir DIR`: the data directory (default: the platform's user config directory under `redundanet/`, or `$REDUNDANET_DATA_DIR`).
- `--network NAME`: the network name, as in the manifest. The default is the network this device has joined, as its data directory says, and on a device that has joined none the network built into the binary, `redundanet`. With `--data-dir` it is the network that directory has joined. So the flag is not typed on the community network, nor on a device or a storage node that joined another network with an invite or a descriptor; it names the network where the directory has joined none yet.

Exit status is 0 on success, 1 on an error, 2 for a usage error.

## Setting up a device

```
redundanet setup [--storage] [--channel early] [--print]
redundanet setup --invite INVITE [--name NAME] [--contribution GB] [--storage] [--channel early] [--print]
```
Walks the device you sit at through everything after the install, in order, and can be run again at any time: each step says what is already done and does what is missing. It checks that the binary sits where the agent can update it (bin/ in the data directory, where the one-line installer puts it). It makes the identity when there is none, asking which case applies: a new member (`identity init`, the phrase shown once), an existing member with the recovery phrase at hand (`identity init --from-phrase`), or another device of the member nearby to pair with (`identity pair`). It fetches the manifest of the built-in network and says whether the member is listed. It installs and starts the service. While the member is not listed, it opens the join form filled in (`join-request`). Last, it opens the local page. `--storage` makes this computer the member's storage server when it makes the identity (the storage role in its certificate, and the join request names it; for a machine that stays on all day); `--print` prints the links instead of opening the browser. A storage node is laid out with `node install` instead, and `setup` refuses to run as root on Linux.

With `--invite`, the device joins another network than the one built in: the one whose administrator gave you the invite, a line of text that starts with `rn3:inv:` and holds that network's descriptor and a one-time code. `setup` joins that network first, then goes through the same steps for it, and where it would open the join form it sends a request to that network's hub instead: your member key, this device's key and certificate, the name you ask for (`--name`, when the administrator did not fix one), the storage you offer (`--contribution`, in GB, when you offer any and it was not fixed) and the code, signed with this device's key. The request goes to the `join` address the network's signed manifest gives for its hub, not to an address in the invite. The hub's answer is a request number; the administrator then compares your member code with you and admits you by signing a manifest revision. The invite is kept in the data directory (`invite`, yours alone to read) until the manifest lists you, so `setup` run again sends the request again if the first try did not arrive; a hub that refuses the invite (unknown, used by another device, or past its end) says so and the invite is dropped. A device serves one network: an invite for another network than the one this device has an identity on or has joined is refused before anything changes.

```
redundanet join-request [--print] [--this-device]
redundanet join-request [--invite INVITE] [--name NAME] [--contribution GB]
```
Opens the join form on the website with the fields filled in from this device. For a member not yet listed: the member key, and the first storage node this device paired (`device pair --storage` records it in `devices.yaml` in the data directory), or this device itself when its member said it is their storage server; the contribution is 0 when there is no storage device. A device is never named for its storage role alone: its member says so when the identity is made (the page's "Use this computer as a storage server", or `--storage`), with `join-request --this-device`, or by answering the question `join-request` asks once, in a terminal, on a device that has the role and no answer on record (kept in `storage-server` in the data directory). For a listed member: the form's "add a storage node" mode for the first such device the manifest does not list, with the member name and the node's certificate as proof (where this device has none on record, `identity show --certificate` on the node prints it). Nothing is sent: the member reviews the form and opens the GitHub issue from it. Says so and stops when there is nothing to request. On a device that joined with an invite, or given one with `--invite`, there is no form: the command sends the request to the hub of the invite's network, as `setup --invite` does at its end, and exits with an error when the hub does not have it. A member the manifest lists has nothing left to ask for, and the invite is dropped, unless this device has the storage role and the manifest does not list it under `storage:`: then the same request goes to the hub and asks for the device's place there, which is how a storage node of a listed member is added, and `status` says `storage: the request to list this device as a storage server is with the administrator of the network` until a revision lists it. When the hub needs a member name, or the one asked for is taken, both commands say so and, on a terminal, ask for one and send the request again; the invite stays good meanwhile. The join form is the community network's: on another network, without an invite, `join-request` and `setup` say that the network admits by invite and name its administrator as the one to ask, for a new member and for a paired storage node the manifest does not list, and the agent's page does the same.

## Member commands

```
redundanet identity init [--storage] [--passphrase] [--yes] [--from-phrase]
```
New member on this device: shows the twelve-word phrase, checks three words back, writes the identity file (device key, member secret, certificate) and prints the member key, its display code and the device key. `--storage` makes this computer the member's storage server: the storage role, and the join request names it. `--passphrase` seals the file. `--yes` skips the three words (scripts only). `--from-phrase` is an existing member on a new device: the recovery phrase is typed instead of made, nothing is shown, and the device gets a certificate with a serial of its own.

```
redundanet identity show [--certificate]   # --certificate prints this device's certificate as one line, the proof a storage device request carries; on a storage node, sudo redundanet3 identity show is the node's
redundanet identity check                # the phrase you type must derive this device's member key; nothing is written
redundanet identity take [--seat-file FILE]   # makes the seat on the input, or in FILE, the identity of a device that has none (s3.md, "A device on a seat"); one seat, never from the command line, and it writes over no identity
redundanet identity pair [--wait 10m] [--code-file PATH]   # new device: shows a one-time code and waits for a device of yours to certify it; --code-file also writes the code to PATH and keeps the same code across runs until pairing completes
redundanet identity drop-key [--wait 10m] [--code-file PATH] [--yes]   # a storage node that holds your key: shows a code, takes a certificate without the key for the device key it has, and writes its identity again with no member secret; on a node, sudo redundanet3 node drop-key
redundanet device pair [--storage [--with-key]]   # existing device: asks for the new device's code and for the phrase, certifies the new device and hands over the identity and the network; --storage makes a storage node that holds no key of yours, --storage --with-key one that holds it and backs up its own folders
```
Member key, its ten-group display code, device key, roles, certificate date and serial; on a storage node that holds no key, `identity show` adds `key: none`. `device pair` without `--storage` makes a computer of yours, with the `client` role and your key. With `--storage` it makes a storage node with the roles `storage` and `keyless`: what is handed over has the device's certificate and no member secret, so the node stores and repairs for the network and can read, back up and restore nothing of yours ([security.md](security.md#a-storage-server-that-holds-no-key)). With `--storage --with-key` the node has `client` and `storage` and your key; `--with-key` without `--storage` is an error. `device pair --storage` is also what answers a storage node that holds your key and runs `node drop-key` ([install.md](install.md#a-node-that-gives-up-your-key)): the node keeps its device key, the command checks that it is a storage node of your member that holds the key, certifies that key with `storage` and `keyless`, and once the node has confirmed it revokes the certificate the node had, by its serial, and prints the `revocations:` lines for the manifest. With `--with-key`, without `--storage` or from the page such a node is not answered, and nothing changes. `identity drop-key` is refused on a seat, on a hub, on a node that holds no key and on a device with no storage role, and while the node keeps a bucket or has a seat that is not ended; it needs the node's agent running to know. It writes a note, `key-dropped`, beside the identity, and at its next start the agent removes what the node kept as a device with the key and the note with it. A new device on an older version of the program gives no answer to a pairing without the key: the command says so, nothing is certified or recorded, and the try uses one of the three a code allows. On a storage node that holds no key, `device pair`, `device revoke`, `identity certify` and `identity check` stop before they ask for the phrase, which is not typed on such a node. The two devices reach each other directly on the same network or, when they cannot, through a hub: the code names the hubs' status pages, and `device pair` takes only the phrase of the member the device it runs on belongs to and refuses another member's before anything is sent (a device whose identity file is sealed with a passphrase does not compare), tries the direct addresses first, then each hub's mailbox under `/pair/`, with the same sealed frames either way. The code names the new device's key, and the identity is handed only to the device that proves it holds that key, so reading the code is not enough to receive it; each exchange is sealed under a key of its own. `device pair` asks for the code instead of taking it on the command line, where other users of the machine could read it (a code given as an argument still works, with a note). `device pair` also records the new device (key, host name, roles, certificate) in `devices.yaml` in the data directory, where `setup` and `join-request` find the storage node for the join form. `identity pair --code-file PATH` is for a device whose code is read from a file rather than a screen, the Raspberry Pi image's boot partition: the code's secret and port are kept in `pairing.state` in the data directory, so the next run shows the same code, and both files go once pairing completes.

```
redundanet identity verify-certificate [--network NAME] FILE|-
```
Reads a certificate in the one-line form `identity show --certificate` prints, checks the member's signature over it and prints what it certifies as JSON: network, member key, device key, roles, serial, issue time. With `--network` (default: the built-in network) a certificate for another network is refused. The join workflow runs it on the certificate a listed member attaches when adding a storage node, then checks the member and device keys against the manifest itself. It says nothing about whether the member is in the manifest or the device is revoked.

```
redundanet network join [descriptor|invite]
```
Joins the network built into the binary or, with a descriptor, the one it names: pins its operator keys, fetches the manifest and its signature, verifies them and keeps the pair on disk. Nobody has to run it for the built-in network: a device that never joined by hand is seeded from the built-in descriptor the first time the agent, `network status` or pairing needs it, and follows that descriptor across releases. A descriptor given here is pinned until the next one. A network's name is lowercase letters, digits and dashes, as in a manifest, and a descriptor with another name is refused wherever it comes from: a link, an invite or a pairing. With an invite in place of a descriptor the device joins the invite's network and keeps the invite, for the request `join-request` sends once the device has its identity; `node install --invite` does that for a storage node before it is paired, so that the pairing finds the network's hub.

```
redundanet network status [--refresh]
```
What the device believes about its network, as JSON; `--refresh` fetches first. `signed_by` names the operators who signed the member list in force, and `operator_quorum` is there when the next one takes the signatures of more than one. A list the device refused is in `last_error`, for example one that carries fewer signatures than the network asks for.

```
redundanet service install [--network NAME] [--channel early]
redundanet service status
redundanet service uninstall
```
Installs this binary as a user service that starts at login: a launchd agent on macOS, a systemd user unit with lingering on Linux, a logon task on Windows. The service runs `agent --network NAME --data-dir DIR [--channel early]`. On Linux, where the login manager refuses the user lingering (a machine without polkit), the service is installed and running and stops at logout: `install` prints where the unit is, then the refusal and the command for root that mends it, and exits 1; `status` has `"stops_at_logout": true` until the user lingers; `setup` says the same under its service step and goes on ([install.md](install.md#linux-laptop-or-desktop)). On macOS it runs that through a launcher: a copy of the binary made once at `launcher/redundanet` in the data directory and never replaced, which starts the agent as its child and starts it again when it exits. macOS keys the permissions it grants a program (Documents, Desktop, Downloads, Full Disk Access) to the program's code identity, and for an ad-hoc signed binary that identity is the file's hash, so every self-update would be a new program to it; macOS attributes a child's file access to the process launchd started, so a permission granted once to the launcher covers every version of the agent underneath. Deleting the launcher file and installing the service again makes a new one, at the cost of one more prompt.

```
redundanet reset [--wipe-store] [--channel stable|early] [--yes]
sudo redundanet3 node reset [--wipe-store] [--no-pair] [--yes]
```
Takes the device back to before it had an identity: how a member starts over after a phrase was disclosed or lost, or gives a device another role, since an identity is not replaced in place (the one exception is a storage node that gives up the key, `node drop-key`). It says what it will remove, asks for the word `reset` (`--yes` does not ask), stops the service, and removes from the data directory everything but the program (`bin/`, on macOS `launcher/`), the updater's downloads and record (`versions/`, `updates/`), `network.yaml`, the service log (`service.log`, `service.log.1`) and the lock of a container's volume (`pod.lock`): the identity, the backup settings, the local database, the manifest copy, the list of paired devices. On a laptop the service is then put back, on the channel the updater recorded (`--channel` names another), and runs without an identity, so `redundanet open` shows the setup. A reset of another directory (`--data-dir`) leaves the service alone, since the service serves the default one. On a storage node the settings in `/etc/redundanet3/agent.env` and the unit stay, and the node shows a new pairing code at once, as `node install` does; `--no-pair` stops before that. The share store and its record stay, because the shares are other members'; `--wipe-store` empties it and is refused while the manifest copy on the device lists the device under `storage:`. Nothing reaches the network: the member stays in the manifest until the maintainer removes them, and the device's old key stays certified until its member revokes it; the command prints the `device revoke` line for it.


```
redundanet launch -- EXECUTABLE ARGS...
```
What the macOS launcher runs: starts the program, starts it again when it exits (two seconds later, ten after a quick failure), and stops it when launchd stops the service.

```
redundanet status [--json]
```
What the running agent sees: version, uptime, member and device, `key: none` on a storage node that holds no key of its member (`keyless` in the JSON), whether the member is listed in the manifest yet (`admission` in the JSON: `listed` or `waiting`) and, for one who waits, how they ask to be admitted (`request`: `form`, the join form of the community network; `invite`, the request is with the hub of the network the device joined by invite; `ask`, another network and no invite, which its administrator gives), manifest revision, hubs and their carrier, peers and their paths, updates, service state.

```
redundanet open [--print] [DEVICE]
```
Opens the local page in the browser through a one-time link that works for two minutes; `--print` only prints the link, for an SSH tunnel. With `DEVICE`, the page opens on the view of another device of yours: its name as the page's "Devices and network" view shows it, the start of its device key, or the whole key. That view is drawn by this device from what the other one answers over the network: its version, how long it has run, its hub connection, its backup sets with their last runs, its repair figures on a storage node and its last 60 log lines, with three buttons, back up now, run a restore test, check for updates. Restore, settings, pairing and everything else are done on the device itself. See [security.md](security.md), "Your other devices".

```
redundanet logs [-n 100]
```
The running agent's recent log lines.

```
redundanet backup add NAME FOLDER [FOLDER...] [--exclude a,b]                           # NAME cannot begin with s3:
redundanet backup limit [--upload KBPS] [--download KBPS]   # caps on what this device sends and receives over the mesh, kilobytes per second, 0 for none; the one backup command a storage node that holds no key answers
redundanet backup schedule [--every 24h] [--verify-every 168h] [--verify-for 10m] [--cleanup-every 168h]   # backups at most hourly, the others at most daily; a restore test reads for a minute to a day
redundanet backup retention [--days N] [--daily N] [--weekly N] [--monthly N]           # keep everything N days, then one a day, a week, a month
redundanet backup exclude NAME --exclude a,b                                            # replaces the set's own excludes; --exclude "" clears them
redundanet backup remove NAME
redundanet backup list
redundanet backup run [NAME]
redundanet backup verify
redundanet backup cleanup [--dry-run] [--force]
redundanet backup rebalance
```
Backup sets of the running agent. `list` shows each set's last run, skipped files by reason, the schedule, the restore tests and the streak; for a run in progress it shows the percentage, the files checked of those in the set, the bytes dealt with of those to store, the bytes sent and the time left ([how the percentage is measured](backups.md#progress-of-a-run)). `run` starts a run now. `verify` asks for a restore test. `cleanup` deletes what nothing references: `--dry-run` counts and deletes nothing, `--force` lifts the bound on how much one run may delete (more than half of what the grid holds, unless the reachable set is as large as at the last cleanup that completed on the device). It also brings back what the snapshots reference and a server holds under a delete token, and counts what they reference and no server holds; it prints those counts when they are not zero, and `list` repeats them for the last cleanup and the last restore test ([Cleanup and the 30-day window](backups.md#cleanup-and-the-30-day-window)). `rebalance` converts the device's objects to the new encoding while the manifest declares a transition.

```
redundanet restore list
redundanet restore browse DEVICE SNAPSHOT [PATH]
redundanet restore start DEVICE SNAPSHOT [PATH] --to DIR [--overwrite]
redundanet restore status
```
Restore from the running agent. `list` shows every device's snapshots from the servers' roots, the buckets of the S3 interface among them as sets named `s3:NAME`. `browse` lists a directory without fetching what is not asked for. `start` restores a snapshot or a path under it into `DIR`, in the background; `--overwrite` replaces files that exist. `status` reports progress, the result and each exception.

```
redundanet s3 on [--addr 127.0.0.1:4471]
redundanet s3 off
redundanet s3 status
redundanet s3 ready
redundanet s3 key [--new]
redundanet s3 make BUCKET
redundanet s3 history BUCKET [--days N]
redundanet s3 copy BUCKET NEW [--at STATE] [--device DEVICE]
redundanet s3 set-back BUCKET --at STATE
redundanet s3 share BUCKET [--device DEVICE ...]
redundanet s3 unshare BUCKET [--device DEVICE ...]
redundanet s3 attach BUCKET [--from DEVICE]
redundanet s3 detach BUCKET
redundanet s3 standby BUCKET [--after 2m | --off]
redundanet s3 take BUCKET
```
The S3 interface of the running agent, for tools that store to S3 such as restic and rclone ([s3.md](s3.md)). `on` starts it on a loopback address of this machine, `127.0.0.1:4471` unless `--addr` gives another (an address that is not loopback is refused), and prints the address and the device's key pair, made the first time; the setting is kept, so the interface comes back with the agent. `off` closes the port and folds what waits into the buckets' snapshots; the buckets stay on the network. `status` shows the address, each bucket's keys, bytes, last change and history days, the changes that wait for a fold, the last fold, and whether a cleanup waits for `--force`. `key` prints the key pair, `--new` replaces it at once. `make` makes an empty bucket, for a tool that stores to a bucket and does not make one; a bucket of that name that is there is left as it is. `history` lists a bucket's earlier states and with `--days` sets for how many days it keeps one a day (7 unless set, 1 to 3650). `copy` makes the bucket `NEW` from `BUCKET` as it is, as it was at a state with `--at`, or from another device of yours with `--device` and that device's key; no bytes move. `set-back` makes a bucket what it was at a state and keeps what it was until then for its history days. `make`, `copy` and `set-back` need the interface on. `share`, on the device that keeps a bucket, lets your other devices write to it and read it through their own interface: every device of yours, or with `--device` the ones named, the flag again for another; it needs the interface on, and is refused on a device started with `--no-remote`. `unshare` takes that back, from all or from the devices named: a request that is being answered ends and the next is refused. Of a bucket that devices stand by for, `share` is answered once the storage servers hold the change, and `unshare` names a device that waits still because it claims the bucket just then ([s3.md](s3.md#a-device-that-stands-by)). `attach`, on another device with its interface on, has that interface answer the bucket too; without `--from` it finds the device that keeps the bucket, and asks for `--from` when two of your devices have one of that name. `detach` ends that and changes nothing of the bucket; a device that stood by for the bucket stands by for it no longer. A device is named to these four as to `redundanet open`: by its whole key always, and by its name or the start of its key when this device knows it. `status` also shows the buckets the device shares, with whom and with how many changes from each since the agent started, and the buckets it is attached to, with the device that keeps each and whether it answers ([s3.md](s3.md), "A bucket shared by your devices"). On a device whose agent was started with `--s3-attach` it also shows the buckets named there that are not attached yet, each with what is in the way. `ready` is for whatever starts a program beside the agent, such as a container's startup probe or a script that waits: it ends with 0 and the word `ready` when the device has its identity, the interface listens and has read its buckets, the key pair is in the file `--s3-credentials` names, and every bucket named with `--s3-attach` is attached to a device that answered for it within the last 30 seconds. Otherwise it ends with 1 and one line that begins `not ready:` and says the first thing in the way; it is so too when no agent runs. It asks once and waits for nothing, so whatever asks, asks again. Its line names no bucket ([s3.md](s3.md), "A device that attaches by itself"). The page's S3 view does all of it but `make` and `copy --device` ([s3.md](s3.md), "From the page").

`standby`, on a device attached to a bucket, has it stand by for the device that keeps the bucket ([s3.md](s3.md#a-device-that-stands-by)): it asks that device every ten seconds, and takes the bucket when no answer came for two minutes, or for the time `--after` gives (ten seconds to a day), and it can read the roots of your devices surely. The device that keeps the bucket has to answer when a device first stands by, and gives the bucket a number then; from that moment it reads the roots before it answers OK for a change. `--off` ends the standing by and leaves the bucket its number. A device a bucket was taken from stands by for it by itself once it has let the bucket go, with the wait of the device that took it, and takes it back only after that device answered it once; `standby` without `--after` leaves a device the wait it stands by with, and `--off` ends that standing by too. `take` takes the bucket now, by the same rule, on a device that is attached to the bucket and that the bucket is shared with: the device claims it, reads the roots, and gives way when another device claims it or took it. It prints the number the device keeps the bucket at, or says that it gave way. Both need a device that holds your key, with the interface on and not started with `--no-remote`, and both are refused while the binary the updater keeps beside the agent is from before this. `status` lists, under "buckets that several of your devices can keep", each such bucket with who keeps it, at which number, and who stands by, the devices that wait still after an `unshare`, and whether every device of yours counts for the bucket still. The two commands are the command line's alone: the page has no button for them.

```
redundanet seats
redundanet seats make N
redundanet seats lend NAME --bucket BUCKET [--bucket BUCKET ...] [--count N] [--read-only] [--out FILE]
redundanet seats appoint NAME --bucket BUCKET [--bucket BUCKET ...] [--read-only] [--hours 24] [--days N] [--out FILE] [--yes]
redundanet seats end NAME
redundanet seats revoke [--seat-file FILE | --made-before MOMENT]
redundanet seats show [--seat-file FILE]
redundanet issuer --file FILE --listen ADDRESS (--local | --kubernetes) [--standby KEY ...]
```
Seats of the running agent: identities made ahead for devices that come and go and hold no key of yours, such as the pods of a cluster ([s3.md](s3.md#seats-for-devices-that-hold-no-key-of-yours)). With no subcommand, the list: each seat by the short name of its device, free, lent (to which name, with which buckets, since when) or ended. `make` asks for the recovery phrase and makes seats until N are free (a device holds at most 1024); it also revokes the ended ones. `lend` takes free seats, one or `--count`, lends them under NAME with the buckets named, which this device keeps, and prints them to its output, a line each, or with `--out FILE` writes them to a file for its owner alone: a line is the whole seat. The S3 interface is on, and the agent was not started with `--no-remote`. The same `lend` again gives the same seats; another count or other buckets under that name are refused. With `--read-only` the seats read those buckets and change nothing in them, which is for what only restores: this device refuses them every change, and the list and `redundanet s3 status` say "to read only". A name is lent one way or the other, and the same command with the other is refused, since a lending is not changed. `end` ends the seats lent under NAME: they are answered nothing from then on and are never lent again; a change of theirs that was waiting is not made. `revoke` asks for the phrase and hands a revocation of every ended seat to the storage servers and the hubs; a seat leaves the list once a hub or every storage server took it, and the command ends with an error when one got less far. With `--seat-file` it revokes the seats in a file of lines instead, which needs no list. A device keeps at most 256 revocations of one member, seats and devices together, and `revoke` says how many this device keeps. The phrase is held to this device's member: another member's is refused before anything is done. `show` says which device each seat of a file is: it reads seats from its input, or from the file `--seat-file` names, a line each, and prints for each, in the order read, the key of its device, its network and the key of the device that made it (`DEVICE  network NAME  made by DEVICE`). It takes no seat, asks no agent and reads no data directory, so it runs anywhere, and it prints nothing of a seat's text; a line that is no seat is named by its number. It is how whatever hands seats out tells a seat that is taken from one that is free ([kubernetes.md](kubernetes.md#velero-with-seats)). No seat's text is an argument of any of these.

`appoint` asks for the recovery phrase and appoints an issuer, which signs seats that end ([s3.md](s3.md#seats-that-end)): it makes the issuer's key, signs its appointment, has the agent lend the buckets to every seat that issuer signs, and writes the issuer, one line, to its output or with `--out FILE` to a file for its owner alone. The line is written once, and the device keeps nothing that signs. `--hours` is how long a seat lasts (1 to 168), `--days` a number of days after which the issuer signs nothing; with `--read-only` its seats read and change nothing. Before it asks for the phrase it asks a hub's status which versions the storage devices run, says which would refuse a seat that ends, and asks whether to go on; `--yes` does not ask. The list shows an issuer with its name, its buckets, its hours and its public key, which is what a device is told with `--issuer`. `end` ends an issuer's lending as it ends seats: every seat the issuer signed or signs is answered nothing by this device. `revoke` revokes an ended issuer with one revocation, whatever it signed, and leaves room for 32 revocations of devices: when the seats to revoke do not fit it revokes none. `revoke --made-before MOMENT` (`now`, or a time such as `2026-12-29T10:00:00Z` or `2026-12-29`, never one still to come) asks for the phrase and hands the network one record that ends every seat of the member whose certificate is older and every issuer whose appointment is, the lent ones too; it is not one of the 256, and what it ends leaves the list. `show` reads an issuer's file too and prints its public key, its network, the device that keeps its buckets and the hours of its seats.

`issuer` runs an issuer: a program of its own that holds the issuer's file and nothing else, has no data directory and reaches no storage server and no hub. It answers a device that proves a key with a seat for that key, for the hours of its appointment. One of two flags says who may ask. `--local` is one machine: the address is a loopback one, such as `127.0.0.1:4474`, and every program that reaches it is given a seat. `--kubernetes` is a cluster, for an issuer that runs in a pod ([kubernetes.md](kubernetes.md#an-issuer-in-the-cluster)): the address may be any, such as `:4474`, and a question has to carry a token that the cluster made for the asking pod and for this issuer (audience `redundanet-issuer:KEY`). The issuer checks the token against the cluster's public keys, which it reads from the cluster's own server, and reads the pod the token names: a seat is signed for a pod of the issuer's own namespace that carries the label `redundanet.com/seat` and has neither ended nor is being deleted, and for the first key that pod asked with. It needs the right to read a pod of its namespace and no other, and does not start outside a pod or where it cannot read the cluster's keys. The issuer is read from `--file` and never from the command line, and nothing of it is logged, nor is a token. It stops at once when its appointment has ended or the machine's clock is before the appointment. `--standby KEY`, once for each, names the devices that stand by for the one that keeps the buckets, by their whole keys: the issuer hands them to a device with its seat, and the device follows a bucket to one of them. A key that is not whole, the keeping device's own, the issuer's own or one named twice is refused, and so are more than fifteen.

```
redundanet update check [--channel early]
redundanet update apply [--channel early]
redundanet update status [--channel early]
redundanet update retry VERSION
redundanet update channel stable|early          # chosen on this device, kept with the updater's state, wins over the service's flag
```
The self-updater by hand. `check` names the newest release that fits the channel; `apply` installs it (restart the agent or the service to run it); `status` is the updater's record; `retry` allows a version that failed probation to be installed again.

```
redundanet node install --storage-path DIR [--invite INVITE | --network NAME] [--channel stable|early] [--allow-root-disk] [--no-pair]   # Linux, as root: lays the storage node out, pairs it, starts the service; with an invite the node joins the invite's network and, once paired, sends its request to that network's hub (run again, it sends it again); with --no-pair it shows no pairing code and stops once the node is laid out: `node init`, a pairing or a certificate file comes after
redundanet node init [--from-phrase]              # Linux, as root, on a node that is laid out and has no identity: for a member with no other device to pair the node from. Makes the node's identity on the node, with the storage role, as the service user: a new member's recovery phrase is shown once on this terminal and three of its words asked back; with --from-phrase a member types theirs. Then makes the node's request and starts the service: on the built-in network it prints the link to the join form, filled in from the node, to open in a browser on any device; a node that kept an invite sends the request to that network's hub. Run again on a node that has its identity, it makes the request again and changes nothing
redundanet node status | uninstall                # the node's layout and service; uninstall keeps the data directory and the store
redundanet node reset [--wipe-store] [--no-pair] [--yes]   # Linux, as root: the node back to before its identity, then a new pairing code; see `reset` above
redundanet node drop-key [--yes]                  # Linux, as root, on a node that holds its member's key: `identity drop-key` as the service user, then the service started again; the node stays the device it is and holds no key from then on
```
A Linux storage node, as root; on the node these are typed `sudo redundanet3 node ...` ([install.md](install.md)).

```
redundanet diagnostics [--out FILE]
```
Writes the bundle to send when something is wrong (default `redundanet-diagnostics-DATE.zip` in the current directory). Works with the agent down. Paths, URLs and addresses are replaced before anything is written (a path by a short hash, whole, spaces included); this works by pattern, so look through `log.txt` in the zip before sending it. Nothing is uploaded.

```
redundanet version
```
The version, platform and Go version of this binary.

## Device commands

```
redundanet identity device-key
```
On a headless node: makes the device key, keeps it pending, prints it and the two commands that follow.

```
redundanet identity certify --device KEY [--storage [--with-key]] [--serial N] > file
```
Where the phrase is typed: asks for the phrase, certifies the device key and writes the certificate to standard output, with the member secret for a device that holds it. Without `--storage` that is a computer of yours. `--storage` makes a storage node that holds no key: the file has the certificate, with the roles `storage` and `keyless`, and no member secret. `--storage --with-key` makes a storage node that holds the key, and the file carries it. Copy the file to the device over SSH and delete both copies after acceptance; a file with the member secret reads your backups for whoever copies it on the way.

```
redundanet identity accept-certificate <file>
```
Back on the device: checks the certificate against the pending key and the network, writes the identity file, removes the pending key. A certificate without the `client` role is taken only with the word `keyless` in it and with no member secret in the file, and the identity it makes holds none. Where an earlier version of the program is kept beside it (`redundanet.old`), the command adds a note: that version, put back by hand, does not run on this identity.

```
redundanet device revoke --device KEY
```
On any device of the member: asks for the phrase, signs a revocation record, and the running agent applies it and sends it to every storage server and hub within seconds. The record is printed too, to add to the manifest under `revocations:`; the operator signs and merges, which carries it to whoever was not reachable. `--serial N` revokes one certificate; the default revokes every certificate of the device. One certificate revoked leaves the device, which goes on with another: a hub keeps it on its page and a cleanup counts what it backed up. Every certificate revoked is a device you no longer have: a hub drops it, and 30 days after the revocation a cleanup no longer counts what only that device's backups name.

## Operator commands

```
redundanet operator init [--key operator.key]
```
Makes the offline operator key and prints the public half for the manifest's `operators` list.

```
redundanet validate [--manifest manifests/manifest.yaml]
```
Parses the v3 half of the manifest (v2 keys set aside, anything else unknown is an error), applies the rules, prints errors, warnings and the allocation per member; exits 1 on errors.

```
redundanet manifest sign [--key operator.key] [--manifest manifests/manifest.yaml] [--out FILE] [--base FILE]
```
Validates, then writes `manifest.sig` beside the manifest (or `--out`): the operator's signature over the network, the revision, the time and the file's hash. It is the first signature of a manifest, and it refuses to write over the signatures other operators gave the same manifest. With `--base`, the manifest in force that this revision replaces, it refuses a key that neither that manifest nor the revision lists as an operator.

```
redundanet manifest cosign [--key operator.key] [--manifest manifests/manifest.yaml] [--sig FILE] [--base FILE]
```
Adds this operator's signature to a `manifest.sig` another operator started, for a network whose manifest sets `operator_quorum`. It signs the same record, so the time stays the first signer's. It refuses unless the manifest on disk is the one the file signs, every signature already there verifies, and the file's time is not more than five minutes ahead of the clock. An operator who has signed already adds nothing and gets no error. `--base` as for `sign`.

```
redundanet manifest verify [--manifest FILE] [--sig FILE] [--base FILE | --trust KEY,... [--quorum N]]
```
Checks the signatures against the file. With `--base`, the manifest in force that this revision replaces, it counts them twice and names who signed: against that manifest's operators and its `operator_quorum`, as a device does that follows the network, and against the revision's own operators and quorum, as a device does that joins now with a descriptor made from it. With `--trust` it counts against the keys given and asks for `--quorum` of them, one unless said. With neither it makes the second count alone, which proves consistency, not authenticity. Reports the age and whether `signature_max_age_days` has passed. Exit status 3 means the signatures are good and fewer than asked for either count, with who signed and who has not on standard output; 1 is any other failure.

```
redundanet network descriptor [--manifest manifests/manifest.yaml] --repository URL
```
Prints the network descriptor (name, hubs, operator keys and their quorum where the manifest sets one above 1, where the manifest is served) for invite links and for the one built into the binary, `Network` in `agent/internal/version`, which a test keeps equal to the manifest. `URL` is the base under which `manifests/manifest.yaml` and `manifest.sig` are served, for example `https://raw.githubusercontent.com/OWNER/REPO/main`.

```
redundanet hub [--network NAME] [--udp :4433] [--tcp :4443] [--probe-udp :655] [--status 127.0.0.1:4480]
               [--channel stable|early] [--no-update]
               [--manifest FILE --sig FILE] [--status-every 1h] [--probation] [--probation-peers KEYS] [--trial-day 10m] [-v]
```
Runs hub mode: rendezvous and relay on `--udp` (QUIC) and `--tcp` (TLS carrier; empty disables), and the status page with `status.json`, `history.json` and `metrics` on `--status` (empty disables). What the hub remembers of the network day by day is in `history.sqlite` in its data directory. `--probe-udp` is a second UDP port from which devices learn how their routers behave (empty, the default, for none): the hub knocks from it on each device that connects and tells a device the address its question came from, and each device shows the outcome as "Direct connections" on its page and as `reach` on the status page. A device behind a router then measures two more things: it opens four sockets one after the other, asks the port from each, and reports the differences between the public ports they got (a router that hands ports out in order can be predicted); and it asks its router, with NAT-PMP and UPnP and without opening a port, which address it holds outside, to tell a home router (`public`) from a provider's (`carrier`), or `silent` when the router does not say. Both are in `redundanet status --json` under `transport.nat` (`gaps`, `kept`, `across`, `router`) and beside `reach` on the status page, as numbers and words and never an address. The gaps decide the label: ports handed out in order are `predictable`, and so are unrelated ports out of a narrow band, whose width the device works out from the ports it was seen at on its present address (`band`). `pooled` says the four sockets got more than one public address, and `pcp` that something upstream answers the port control protocol at its well-known address, which the device asks with one packet that opens nothing. The same port is what a port search reads a router's counter from: two devices that cannot punch each other's known address tell each other, through the hub, where their routers' ports are or will be, and punch there (each search is one line among a peer's events in `redundanet status --json`, under `transport.sessions`). A hub without `--probe-udp` has no searches. `--manifest` runs from a signed file instead of the joined network. `--probation` and `--probation-peers` are used by the updater. Runbook: [../agent/deploy/hub/README.md](../agent/deploy/hub/README.md).

```
redundanet storage status [--storage-path DIR]
redundanet storage has [--storage-path DIR] STORAGE_INDEX
redundanet storage drop [--storage-path DIR] [--reason TEXT] [--owner MEMBER_KEY] STORAGE_INDEX SHARE_NUMBER
```
This node's own share store, beside the running agent; run as the service user. `status` prints the retention lock the store enforces and since when, a weaker one the manifest asks for with the time until which the present one stays in force, how many objects their owners deleted are still kept, for how many days and when the first goes, how many members who left or were removed still have data here and for how many days each is kept, a shorter grace the manifest names with the time until which the one in force stays ([operators.md](operators.md#grace-minimum-version-signature-age)), and how many roots are kept ([operators.md](operators.md#the-retention-lock)). `has` reports the owner's member key, the descriptor and the complete and partial shares held, once for each member that holds an object under that storage index: that is one member, unless a second one stored under an index it saw announced. `drop` removes one share on purpose, with the reason recorded in the log; the census tells the hub within seconds, which is how repair is drilled. `--owner` is needed only when two members hold that share number under the index, and `drop` says so. `--storage-floor-gb N` (default 10) is accepted for symmetry with the agent.

```
redundanet object put|get|has|check|repair|delete [--network NAME] [--out FILE] [--timeout 30s] FILE|CAP
```
Drives the engine by hand on a standalone endpoint with the device's identity and manifest. `put FILE` stores a file and prints its read capability; `get CAP` writes it to standard output or `--out`; `has FILE` says whether the member already stores that content; `check CAP` prints the storage index, the health and the holders; `repair CAP` is the owner's repair; `delete CAP` sends delete tokens to every server. `--timeout` is per server operation.

## Checking an evidence report

```
redundanet report verify FILE [--trust OPERATOR_KEY_OR_DESCRIPTOR]...
```
Checks a hub's monthly evidence report with the file and the operator keys you trust, and nothing else: no agent need run, the machine need not be a member of the network and nothing is fetched. A report is what a hub that keeps devices' statements says of one month of a network; the community's hub keeps none and makes no report. The file is a tar archive of the hub's signed record, the manifest revisions that were in force and the statements the devices signed. Four things have to hold:

1. The first manifest revision in the file is signed by an operator you trust, and each later one by an operator the revision before it names.
2. The hub's key is a hub of those manifests, and the record is signed with it.
3. Every statement the record lists is in the file with the hash the record gives; it is signed by its device; the device's certificate is by a member the manifest in force listed when the hub had the statement; and the device was not revoked in that revision. A revision is in force from when the hub says it began to serve it, or, where the hub noted no time, from when its operator signed it.
4. Nothing is in the file that the record does not list.

It then prints what the report says: the revisions; each device's backup runs, how many ended well, stopped part way or ended in an error, on how many days one ended well, the last that did with what its snapshot holds, and since when every backup set of the device has a backup; each device's restore tests, how many passed, what the last one read back and how far the walk through the data is; each storage server's scrubs and what it signed that it holds, beside whether the hub's own table agreed; the retention lock each storage server signed that it enforces, since when and with any weaker lock that waits, under a line that says how many storage servers of the last revision state the days that revision asks for; each member's placement when the report was made; the repairs and deletions of the month; the devices the hub heard and on how many days; and the statement numbers the hub did not have. It ends with `ok` and exit status 0 only when all four hold. A report that does not check is printed too, under a line that says so, with each problem named, and the command exits 1.

For the retention lock only a statement counts: a storage server that signed none is listed as having stated nothing, and one started with `--trial-day` is shown with the day it counts by and is not counted, since its days are not days ([operators.md](operators.md#the-retention-lock)).

`--trust` takes an operator key or the network's descriptor (`rn3:net:...`), which names the operators; give it more than once for several. Take the key from the network's operator, not from whoever handed you the report. Without `--trust` the command uses the operators of the network this program was built for, and only for a report of that network.

A report is a whole network's or one member's, and the hub's signature covers which. A member's report is for a member that shows its own proof to somebody else, and the command says whose it is on its first line. For such a report a fifth thing has to hold:

5. The member is a member of those manifests, every statement is signed by a device that member certified, and the record names no other member: the placement, the deletions and the devices are that member's.

A member's report has the member's backup runs and restore tests. It has no scrub, no inventory and no retention: those are what a storage server says of what it holds, which is every member's whose shares are on it, so they are in the network's report alone. A file with one is refused, whoever's the storage server is. The manifests in the file list every member's name and key, as they do on every device of the network.

A report says what was signed and when the hub had it. It does not say that a device told the truth: a statement is as true as its signer, and the device is its member's. The times are the hub's and the devices' own clocks.

## Maintainer commands

```
redundanet release keygen [--key release.key]
```
Once, offline: makes the release key and prints the public half to embed in builds. CI never holds the key.

```
redundanet release add --fragment index-fragment.yaml [--assets DIR] [--index releases/index.yaml]
```
Puts a release's fragment into the index, rewritten in place with its revision raised, before anyone signs; it takes no key. With `--assets`, a directory with the release's archives as downloaded, it refuses unless each archive has the hash and the size the fragment gives. `scripts/sign.sh release` runs it.

```
redundanet release sign [--key release.key] [--index releases/index.yaml] [--counted]
```
Signs the release index; writes `index.sig` beside it. It refuses to write over a signature file of this same index that other release keys signed. Flow: [../releases/README.md](../releases/README.md).

```
redundanet release cosign [--key release.key] [--index releases/index.yaml] [--sig FILE] [--counted]
```
Adds this release key's signature to an `index.sig` another release key started, where the source asks for more than one. It signs the same record, so the time stays the first signer's. It refuses unless the file is of this index, every signature in it verifies and its time is not more than five minutes ahead of the clock; a key that has signed already adds nothing. With `--counted`, `sign` and `cosign` refuse a key that is not a release key of the build that runs them, whose signature would not count.

```
redundanet release verify [--index releases/index.yaml] [--sig FILE] [--trust KEY,... [--quorum N]]
```
Checks the release index as a build checks it before it installs: against the release keys and the number written in this build's source, or against `--trust` and `--quorum`. It prints who signed, and ends with status 3 when the signatures are good and fewer than asked, 1 for anything else that fails.

## Node commands

```
redundanet agent [--network NAME] [--data-dir DIR] [--api 127.0.0.1:4470] [--storage-path DIR] [--storage-floor-gb 10]
                 [--channel stable|early] [--no-update] [--no-remote] [--portmap] [--tcp-only] [--connect KEY,...] [--listen :0]
                 [--s3] [--s3-credentials FILE] [--s3-attach BUCKET[=DEVICE] ...]
                 [--seat-from ADDRESS --issuer KEY [--seat-token FILE]]
                 [--manifest FILE --sig FILE] [--status-every 1h] [--loopback-candidates] [--probation] [--probation-peers KEYS] [--trial-day 10m] [-v]
```
Runs the agent; the service and the node unit run this. Started before the device has an identity, it serves the local page alone with the setup wizard (a new member's phrase shown once and three words asked back, an existing member's phrase typed in, or a pairing code for another device of the member) and continues into normal operation in the same process once the identity exists, whether the page or the CLI made it; the page's session carries over. Until then `status` says "no identity yet" and where the wizard stands. `--api` is the local API and page, loopback only. `--storage-path` is the disk a storage device stores on (the store lives in its `redundanet3` directory) and `--storage-floor-gb` the free gigabytes below which the store refuses writes. `--portmap` asks the router for a port mapping; `--tcp-only` reaches hubs over TCP only (without it a channel that had to come up over TCP goes back to UDP when the hub answers there); `--connect` keeps sessions with the named devices; `--listen` is the UDP address to bind. `--manifest` runs from a signed file instead of the joined network, for tests. `--seat-from ADDRESS --issuer KEY` is for a device on a seat that ends ([s3.md](s3.md#seats-that-end)): the agent asks the issuer at ADDRESS, which has to answer with the public key KEY, for another seat at half of the life of the one it has, and before it connects when it starts with one that is past that; `--seat-token FILE` is a token shown to an issuer that wants one. They are refused on a device whose identity is no such seat, and without them the agent on such a seat asks nobody and its interface answers `503` from the seat's end. `--probation`, `--probation-peers` and `--loopback-candidates` are for the updater and tests. `--no-remote` makes the device answer none of the member's other devices: no status and no action from `redundanet open DEVICE` on another of them, and no bucket shared with them (`redundanet s3 share` is refused). `--s3` turns the S3 interface on at each start of the agent, as `redundanet s3 on` with no address does, for a device that is set up by its command line, such as a container: a key pair is made the first time, the same refusals apply, and one that refuses is logged while the agent goes on; `s3 off` turns the interface off until the agent's next start with the flag. `--s3-credentials FILE` also writes the device's S3 key pair to FILE in the form of an AWS credentials file (a `[default]` section with `aws_access_key_id` and `aws_secret_access_key`), for its owner alone: when the agent starts, when the pair is made and when it is renewed. It is for a program of the same machine that is not given the data directory, and that names the file in `AWS_SHARED_CREDENTIALS_FILE`; a file that cannot be written is logged and stops nothing. `--s3-attach BUCKET` is for a device nobody types at: the agent attaches by itself to that bucket, which another device of yours keeps and shares, as `redundanet s3 attach` does for a person, and keeps to it; the flag is given again for another bucket, and `BUCKET=DEVICE` names the device that keeps it by its key, so that no other is asked. Until the bucket is attached a tool that asks for it is told to ask again (`503`), and the device makes no bucket of that name ([s3.md](s3.md), "A device that attaches by itself"). A name that cannot be a bucket's, or one given twice, stops the start. `--trial-day` is for trying the waits a storage device keeps data for, on a network made for that: it takes a day to be that long, from one second to 24 hours, for everything the device counts in days (the 7 days before a delete token is taken, the 30 after it, the grace, the days on the list, the retention lock). The agent refuses it on the network built into the binary and warns at every start, and a store that an agent has opened with a longer day, as every store in use has been, does not open with a shorter one; `redundanet hub` takes the same flag for the days it counts before a surplus hint.

```
redundanet pod [--join DESCRIPTOR] [--phrase-file FILE [--seats N] | --seat-file FILE | --seat-from ADDRESS --issuer KEY [--seat-token FILE]]
               [--no-update] [--data-dir DIR] [--network NAME] [AGENT FLAGS]
```
The agent as a container runs it, and what the image starts ([agent/deploy/image](../agent/deploy/image/README.md)); not on Windows. A container has no installer, no service manager and often no terminal, so at every start `pod` does what those do for a laptop, and then the agent takes its place in the same process. First it takes the device's volume for itself: a lock on the file `pod.lock` of the data directory, held until the agent exits. A second container on the same volume waits there, and says so in its log every minute, until the first is gone, because a device is one agent; a volume that takes no such lock is said in the log and is not refused. `--join DESCRIPTOR` is for a network other than the built-in one: a data directory that has joined no network takes the descriptor and fetches the member list once (a fetch that fails is logged, and the agent fetches again). One that has joined that network keeps what it has, so a later start never puts the operator keys of the descriptor back, and one that has joined another network is refused, as is an invite. `--phrase-file FILE` gives a data directory that has no identity one from the member's phrase in FILE, as `identity init --from-phrase` does of a phrase typed: one more device of that member, with the client role. For the identity the file is read once and not again (with `--seats` it is read at each start while it is there), nothing of the phrase is logged, and an error names the file and never a word of it; a phrase that does not check out, or a file that does not read, stops the start. While the file is not there the container waits and does not end: it looks for the file every two seconds, since a cluster puts a Secret made later into a volume that is mounted, and goes on as well when the device is given its identity another way meanwhile. It says so in its log once, and the agent does not run while it waits. `--seats N` (with `--phrase-file`, 1 to 1024) makes seats at each start until N are free, as `redundanet seats make N` does of a phrase typed ([s3.md](s3.md#seats-for-devices-that-hold-no-key-of-yours)): before the agent runs, in the device's `seats.json`, and with no word of the phrase or of a seat in the log, which says how many were made. It never stops the start: where the phrase file is gone or is another member's, or the seats' file does not read, the log says that no seat is made at this start, and the agent runs. `--seat-file FILE` (not with `--phrase-file`) gives a data directory that has no identity the one seat FILE holds, as `redundanet identity take` does ([s3.md](s3.md#a-device-on-a-seat)): the device then holds no key of the member, and the agent on it is the S3 interface for the buckets the seat was lent with (`--s3 --s3-attach BUCKET` among the agent's flags) and nothing else. While the file is not there the container waits. At a later start it goes on with the seat it took, with the file there or not; a file that then holds another seat, or a device whose identity is no seat's, stops the start. Nothing of the seat is logged. `--seat-from ADDRESS --issuer KEY` (not with the two above) gives a data directory that has no identity a seat that ends ([s3.md](s3.md#seats-that-end)): the device makes a key, asks the issuer at ADDRESS, which has to answer with the public key KEY, and waits while it gives no seat, asking again after a second, then after two and four, and then every five seconds. `--seat-token FILE` is a token shown to an issuer that wants one, read at each asking: in a cluster, the pod's own token for that issuer. At a later start the device goes on with the seat it has; an identity that is no seat of that issuer stops the start. The three flags are the agent's too and are given to it, since it is the agent that asks for another seat at half of each seat's life. Without `--phrase-file`, `--seat-file` and `--seat-from` the agent starts and waits for its identity, as it does on a laptop, and the log says how it gets one: `redundanet identity pair` or `redundanet identity init --from-phrase`, run in the container from a terminal. The agent that runs is the device's own copy, `DATA/bin/redundanet`, because an agent updates itself by replacing the file it runs from: `pod` puts its own binary there the first time, and again when it is the later version or when the copy does not say its version (one made for another kind of machine), keeping the copy it replaces as `redundanet.old`; a copy that is the later one runs as it is. With `--no-update` the binary `pod` was started from runs, nothing is copied and the agent looks for no release; a data directory whose copy is the later version is then refused, with both versions named. Where the container has no writable temporary directory, the agent is given `DATA/tmp`, emptied at each start. Every other flag is the agent's and is given to it as it is; `--probation` and `--probation-peers` are refused.

```
sudo redundanet3 migrate-node [--dry-run] [--force] [--rollback] [--compose-dir DIR] [--env-file FILE]
```
Linux, as root, on a node that runs the agent beside the RedundaNet 2 stack: retires the stack. Refuses while the folder `backup-sync` pushed to the old grid is not held by a native set with a complete run and a passed restore test on this device, or while no hub is connected; `--force` overrides and the plan names what is lost. `--dry-run` prints the plan and changes nothing. The stack is stopped whole, every profile named, tinc last; files and Tahoe shares stay on disk. `--rollback` starts every recorded service again in one `up`, tinc first, and forgets the migration. `--compose-dir` and `--env-file` override where the compose file and the `.env` are installed. Guide: [migration.md](migration.md).

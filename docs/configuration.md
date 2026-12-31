# Configuration

RedundaNet 3 has little to configure. The network's parameters are in the signed manifest; a device has a data directory, a `backup.yaml` and, on a storage node, `agent.env`. This page lists all of it.

## The manifest (schema 3)

`manifests/manifest.yaml` in the repository is the source of truth for membership. The agent follows only a revision whose `manifests/manifest.sig` an operator key signed, fetches it every five minutes, and applies a newer signed revision at once. It fetches at the address it was given when it joined; when that address does not answer, or gives an older revision than the one in force, it asks the hubs the manifest lists, in its order, each at its `status` address under `/manifests/`. A revision is taken on its operators' signature wherever it came from, so a hub can give an old one, which changes nothing, and cannot make one. When the newest revision is signed by too few of the operators the device knows, it asks the same address for the revisions in between, each under `/manifests/revisions/NUMBER/`, and takes them in order on the same terms: see [operators.md](operators.md#more-than-one-operator-the-quorum). `redundanet network status` says when the list came from a hub. It also fetches as soon as a command run on the device (`setup`, `join-request`, `network status --refresh`) has fetched a higher revision and kept it in the data directory, so a member who was just admitted is not told otherwise by the running agent for five more minutes. The agent refuses a key it does not know, so a typo is caught. Until revision 9 the file also carried the RedundaNet 2 keys (`nodes`, `introducer_furl`, and `version`, `domain`, `vpn_network`, `tahoe`, `quota` under `network`); they are gone from the file, and the parser still sets exactly those aside so that an older revision reads.

Top level:

| Key | Meaning |
| --- | --- |
| `schema` | `3`; the agent refuses any other value. |
| `revision` | A whole number, at least 1 and small enough for 64 bits, raised by one with every change; an agent applies only a revision above the last one it applied. A number written with a fraction or an exponent is refused. |
| `network` | The network's parameters, below. |
| `operators` | The keys whose signature makes a manifest take effect: a list of `name` and `key`. Any one of them signs, unless `network.operator_quorum` asks for more. |
| `hubs` | The hubs: `name`, `key` (the hub's device key), `relay` (host:port of the QUIC relay), `tcp` (host:port of the TLS carrier; without it, port 443 on the relay's host), `status` and `join` (https URLs, optional). `status` is where the hub's status page is, where devices look for its pairing mailbox, under `/pair/`, and where a device asks for the manifest, under `/manifests/`, when the address it joined with does not give it. `join` is where a device with an invite sends its join request, under `/request`; a network without one takes no invites. The hub of this program answers neither `/manifests/` nor `/request`: a network that wants them serves them itself at those addresses. A running agent keeps a channel to every hub listed, in this order: it dials a hub that a revision adds when it applies the revision, within five minutes of its publication, and leaves a hub that a revision takes off. |
| `members` | One entry per member, below. |
| `storage` | One entry per storage device: `member`, `device` (its device key), `name`, and optionally `udp_port`, a port between 1024 and 65535 the member forwards on their router. |
| `revocations` | Signed device revocation records, added by the operator from the output of `redundanet device revoke`, or of `redundanet device pair --storage` when it answered a storage node that gave up its member's key; every agent and server refuses a revoked certificate from then on. |

`network`:

| Key | Default | Meaning |
| --- | --- | --- |
| `name` | required | The network name: lowercase letters, digits and dashes. Devices are certified for it. |
| `encoding` | required | `{k: K, n: N}`: every object is split into N shares of which any K rebuild it. 2-of-4 on the live network today. Applies to new uploads: a storage server takes an owner's share under this encoding and, during a transition, under the one it retires, and refuses any other ([operators.md](operators.md#changing-k-of-n)). |
| `encoding_transition` | none | `{from, to, deadline}`: a k-of-n change in progress. `to` must equal `encoding`; the deadline is a date. Until it, servers account shares under `from` at zero when a member stores under `to`, so members convert without deleting first (a new share under `from` is still measured against everything the member holds); `validate` warns once it has passed. While the manifest carries it, storage servers still take shares under `from` and repair objects under it: remove it once every member has converted. |
| `reserve_percent` | 15 | The share of contributions held back for repair, 0 to 50. Allocations come out of the rest. |
| `grace_days` | 30 | How long servers keep a leaving or unlisted member's shares and roots, on their own clocks, before purging them. More days apply at once; fewer apply on each server only after the days of the grace it has in force ([operators.md](operators.md#grace-minimum-version-signature-age)). |
| `retention_lock` | none | `{days: N}`, N from 30 to 365: storage servers drop nothing in less than N days, whoever asks. A deleted object, a leaving or removed member's data, a surplus share and the roots of earlier days all wait that long. Setting or raising it applies at once; lowering it or taking it out applies on each server only after the days in force have run on its own clock. The key in any other shape is an error. [operators.md](operators.md#the-retention-lock) has the rules. |
| `min_version` | none | The lowest agent version admitted; the self-updater installs a release that satisfies it. MAJOR.MINOR.PATCH with an optional pre-release suffix. |
| `signature_max_age_days` | 90 | Past this age of `manifest.sig`, a node keeps working for devices it already admitted and refuses new ones until an operator re-signs. |
| `quota_headroom` | 2 | Servers refuse a member's writes past this multiple of the member's budget; the exact budget is the client's. |
| `objects_per_gb` | 1000 | The object-count bound per GB of allocation. |
| `repair_after_hours` | 72 | A server silent this long is dead: its shares count no more and repair is scheduled. Down is ten minutes without a heartbeat. |
| `operator_quorum` | 1 | How many of the listed operators must sign the revision after this one: a whole number from 1 to the number of operators. A device counts a revision's signatures against the operators and the quorum of the manifest it has in force, so the key takes effect from the next revision on. The key with nothing under it, or with a number in words, is an error. [operators.md](operators.md#more-than-one-operator-the-quorum) has the rules. |

A member entry:

| Key | Meaning |
| --- | --- |
| `name` | Lowercase letters, digits and dashes, unique. The GitHub login for members who joined through the form. |
| `key` | The member key, 52 characters. |
| `contribution_gb` | The disk the member contributes. A member above 0 lists at least one storage device; a member at 0 is client-only. |
| `allocation_gb` | Client-only members: the allocation the community granted, not negative. A contributing member's allocation is computed, never declared. |
| `sponsor` | Client-only members: `{member, gb}`, whose contribution pays for the allocation; `reserve` for the network's reserve. The sponsor is a member who contributes storage, and `gb` covers the allocation. |
| `vouched_by` | Invite and confirmation signatures, when a member was invited by another. |
| `legacy_pgp` | A record from the time of RedundaNet 2, no longer in the file since revision 10: `fingerprint` (the full 40 characters) and `signature`, a PGP detached signature over the member key. Nothing writes or checks it; the parser still accepts it so that an older revision reads. |
| `joined` | A date, YYYY-MM-DD: a day that exists, as every date in the file. |
| `status` | `active` or `leaving`. |
| `leaving_since` | A date, required when leaving, forbidden when active. |

The allocation of a contributing member is `contribution_gb` less the reserve, times k/n. `redundanet validate --manifest manifests/manifest.yaml` applies every rule, warns on capacity, and prints the allocation per member.

## agent.env (storage node)

A Linux storage node installed with `install.sh` reads `/etc/redundanet3/agent.env`:

| Variable | Meaning |
| --- | --- |
| `NETWORK` | The network name, `redundanet`. |
| `CHANNEL` | The release channel the self-updater follows: `stable` or `early`. |
| `STORAGE_PATH` | The disk the node contributes. The share store lives in `STORAGE_PATH/redundanet3`. |

Change a value and `systemctl restart redundanet-agent`. The unit runs the agent as the system user `redundanet3` with its data under `/var/lib/redundanet3`.

## backup.yaml

The agent's job file lives in the data directory. `backup add` and `backup remove` edit `sets`; the Settings card of the local page and the `backup schedule`, `retention`, `exclude` and `limit` commands edit the rest ([backups.md](backups.md#settings)). The file can be edited by hand too, and is read when the agent starts:

```yaml
version: 2
sets:
  - name: documents
    folders:
      - /home/me/Documents
    excludes:
      - "*.iso"
every: 24h            # between runs of each set
verify_every: 168h    # between restore tests; 7 days
verify_for: 10m       # how long one restore test goes on reading; a minute to a day
cleanup_every: 168h   # between cleanups of unreferenced objects; 7 days
upload_kbps: 0      # bandwidth caps on the device's mesh traffic, kilobytes per second; 0 is none
download_kbps: 0
retention:
  days: 7             # keep everything this long
  daily: 30           # then one per day
  weekly: 12          # then one per week
  monthly: 12         # then one per month
```

`excludes` are base-name globs or relative path prefixes beside the defaults listed in [backups.md](backups.md). Durations are Go durations (`24h`, `168h`).

## Data directories

| Platform | Data directory |
| --- | --- |
| macOS | `~/Library/Application Support/redundanet` |
| Linux | `~/.config/redundanet` |
| Windows | `%AppData%\redundanet` |
| Linux storage node | `/var/lib/redundanet3`, the service's binary at `/var/lib/redundanet3/bin/redundanet`, the operator's at `/usr/local/bin/redundanet3` |

`--data-dir` or the `REDUNDANET_DATA_DIR` environment variable override it. On a node, root without an agent of its own talks to the node's agent without flags, and `sudo redundanet3 identity show` reads the node's identity; the commands that write there, the other identity commands and the join commands, run as the service user with `--data-dir`, as the installer does. With `--data-dir` a command means the network that directory has joined, so `--network` is not typed there either.

What is in it:

| File | What |
| --- | --- |
| `identity` | The device key, the member secret and the device certificate. On a storage node that holds no key the member secret is not in it: the field is there and holds zeros, and an agent that finds a secret beside such a certificate does not start. Sealed with XChaCha20-Poly1305 under an Argon2id key when made with `--passphrase`; otherwise the file mode is its protection, as on a headless node. An agent started as a service cannot be asked for a passphrase, so the file the installers make is not sealed, on a computer and on a storage node alike: the disk's encryption is what protects it when the machine is taken ([security.md](security.md#which-devices-hold-the-key-and-their-disks)). The member signing key is never in it. |
| `key-dropped` | Only on a storage node that gave up its member's key, from the moment its identity was written again to the agent's next start: the agent then removes what the node kept as a device with the key, and this note last. |
| `network.yaml` | The network descriptor the device joined with: the pinned operator keys, their quorum where it is more than one, the hubs, where the manifest is served. |
| `manifest.yaml`, `manifest.sig` | The last good signed manifest, for offline starts. |
| `backup.yaml` | Above. |
| `runs.json`, `cleanup.json`, `conversion.json` | The last run of every backup set, the report of the last cleanup and the word of the last conversion, kept across restarts so that an update does not read as sets that never ran. |
| `devices.yaml` | The devices this one paired: key, host name, roles and certificate. `setup` and `join-request` find the storage node for the join request there. |
| `storage-server` | The member's answer to whether this computer is their storage server. |
| `invite` | On a device that joined with an invite: the invite, the owner's alone to read, until the manifest lists the member. |
| `revocations.cbor` | The revocations the device keeps between starts. |
| `local.sqlite` | The device's local database: files by scan key and hash, capabilities, placement, restore tests. A cache, rebuilt when lost. It records the member and the device it served: under a new device key its root counters start again, and under another member it is emptied. |
| `statements.json` | Only on a device whose hub asked for signed statements: the statements no hub has acknowledged yet (backup runs and restore tests, and on a storage server its scrub, its inventory and its retention lock), kept for at most 100 days and no more than the newest 512 of each kind, and the number the next one of each kind gets. Mode 0600. Lost or written by another device key, it starts empty, and the hub says how far the device's statements went. |
| `s3.json` | Only on a device where the S3 interface was turned on or given a setting ([s3.md](s3.md)): whether it is on, its address, its key pair and each bucket's history days. Mode 0600. The key pair guards the interface's port and encrypts nothing. |
| `s3-shared.json` | Only on a device that shared a bucket of the S3 interface with the member's other devices, or attached to one ([s3.md](s3.md), "A bucket shared by your devices"): the buckets it shares, each with every device or with the devices named by their keys, and the buckets it is attached to, each with the device that keeps it. Mode 0600. It names buckets. It is not on the network: lost, the device shares or attaches again. A file this version does not read is left as it is: the device shares nothing and is attached to nothing, `redundanet s3 status` says why, and its own buckets are answered as before. |
| `s3-unsharing.json` | Only on a device that took a bucket back from a device that could take it, and only until it has read that the device does not claim the bucket ([s3.md](s3.md), "A device that stands by"): the buckets, each with the devices that wait still, by their keys. Mode 0600. It names buckets. Read strictly: a file the agent does not read is not written over, and while it is there the device goes by what the root of every device of yours says of its buckets and takes such a bucket back from none. |
| `s3-listings/`, `s3-readback.json` | The S3 interface's copies of the folder listings it read from the network, at most 256 MB, removed and read again without loss; and where the restore test's pass through the buckets stopped. They name buckets and keys, and are the owner's alone. |
| `api.addr`, `api.token` | Where the local API listens and the token the CLI proves itself with, mode 0600. The CLI signs its requests with the token and never sends it. |
| `service.log` | The service's output on macOS; Linux uses the journal. At start and once a day, when it is over 50 MB, the agent moves its newest 10 MB to `service.log.1` and the log starts again empty; the diagnostics bundle reads across both. A status line with every session the device holds is written a minute after start and then hourly (`--status-every`). |
| `seats.json` | Only on a device that made seats ([s3.md](s3.md#seats-for-devices-that-hold-no-key-of-yours)): the book of them, free, lent or ended. A file this version does not read lends nothing, answers no seat and is not written over. |
| `seat-keeper.json` | Only on a device on a seat: the device that made its seat, the one it attaches to. An agent on a seat does not start without it. |
| `seat-standbys.json` | Only on a device on a seat whose issuer names devices that stand by for that one (`redundanet issuer --standby`): their keys, as the issuer last gave them. The device follows a bucket to one of them. A file the agent does not read is said in the log, and the device follows to none until its seat is signed again. |
| `spool/` | Staging for uploads. |
| `bin/` | The agent's own copy of the program, `redundanet`, which the updater replaces, and the one before it, `redundanet.old`. |
| `launcher/` | On macOS: the copy of the program the service starts the agent through, made once and never replaced. |
| `pod.lock` | In a container: the lock by which one agent holds the device's volume. |
| `versions/`, `updates/state.yaml` | Downloaded releases and the self-updater's record, including candidates that failed probation. |
| `device-key.pending` | On a headless node between `identity device-key` and `identity accept-certificate` only. |
| `pairing.state` | On a device that waits to be paired with `identity pair --code-file`: the code's secret and port, so the next run shows the same code. Gone once the pairing is done. |

A storage node also has its store in `STORAGE_PATH/redundanet3`: share files, a SQLite index and a marker that ties the store to its disk, of which the data directory keeps a copy (`storage-id`). A hub keeps `census.json` and `placement.sqlite`.

Removing the data directory removes everything the agent knows; `redundanet service uninstall` removes the service.

## Channels

`stable` is the default; `early` gets pre-releases first, and every stable release too. A laptop chooses at `redundanet service install [--channel early]`; a node sets `CHANNEL` in `agent.env`. `redundanet update check|apply|status [--channel early]` query and drive the updater by hand.

## The local API

The agent serves its API and page on `127.0.0.1:4470` (`redundanet agent --api 127.0.0.1:4470`), never on the LAN. The CLI reads `api.addr` and `api.token` from the data directory. A browser gets in only through `redundanet open`, whose link works once and for two minutes, sets an HttpOnly, SameSite=Strict session cookie and leads to the session's own address (`/s/<key>/`), the only path the cookie is sent to; every form carries a CSRF token; the API refuses any request whose Host is not loopback and any change whose Origin is not the page; no GET changes anything; the page loads its stylesheet and its one script from the agent itself and nothing from anywhere else. Its language is the browser's until one is chosen in its menu (cookie `redundanet_lang`). A headless node is reached over an SSH tunnel: `ssh -L 4470:127.0.0.1:4470 node`, then `sudo redundanet3 open --print`.

The S3 interface, when it is turned on, listens on a port of its own, `127.0.0.1:4471` unless `redundanet s3 on --addr` gave another loopback address, and takes only requests signed with the device's key pair ([s3.md](s3.md)). Its commands go through the local API like every other.

## Agent flags

The service passes `agent --network NAME --data-dir DIR [--channel early]`. The other flags of `redundanet agent` (`--storage-path`, `--storage-floor-gb`, `--portmap`, `--tcp-only`, `--no-update`, `--no-remote`, `--api`, and `--trial-day`, which is for trials only) are listed in [cli.md](cli.md); the node unit sets the storage ones from `agent.env`.

## Settings that the page and the commands change

`s3.json` holds the S3 interface's setting, address, key pair and each bucket's history days; `redundanet s3 on|off|key|history` change it ([s3.md](s3.md)). `s3-shared.json` holds what `redundanet s3 share|unshare|attach|detach` set. `backup.yaml` holds the schedule, the retention policy, the bandwidth caps and each set's excludes, all changeable from the local page (Settings, and each set's card under Backups) or `redundanet backup schedule|retention|exclude|limit`. The update channel chosen on a device is kept in `updates/state.yaml` as `chosen_channel` and wins over the service's `--channel` flag from the next check on; `redundanet update channel stable|early` sets it, from the agent or from another process.

# Privacy policy

This page says what the RedundaNet software sends, to whom, and what stays on
your device. It describes what the code does today. The code is the
reference; this page is kept beside it and changes with it, and git shows
what changed and when.

RedundaNet is run by its members, not by a company. It has no accounts of its
own, no analytics, no crash reporting and no telemetry. The software talks only to the network you joined and to
the places it fetches its own updates from. The rest of this page lists
exactly those exchanges, and [Under the GDPR](#under-the-gdpr) says who is
responsible for what the community network holds about a member.

## What the project does not collect

- RedundaNet has no accounts of its own: nothing is registered with the
  project to use it. Asking to join the community network takes a GitHub
  account, because the request is an issue in the public repository (see
  "The manifest and the repository" below).
- Nothing in the software reports usage, errors or statistics to the
  maintainers.
- The local page and the command line talk only to the agent on the same
  computer: it listens on 127.0.0.1 and asks for a token kept in the data
  directory.
- The diagnostics bundle (`redundanet diagnostics`) is written to a file on
  your computer with paths, URLs and addresses replaced by pattern; a name
  in a form the patterns do not know stays, so look through its `log.txt`
  first. It is never uploaded. You send it by hand, to whom you choose.
- The website redundanet.com is a static site on GitHub Pages. It loads no
  analytics and no third-party scripts, and stores only your language choice
  in your browser. Its join form builds a GitHub issue in your browser;
  nothing leaves the page until you open that issue on GitHub. GitHub serves
  the site and GitHub's privacy statement applies to its server logs.

## Who the software talks to

A RedundaNet network has three kinds of parties, all of them members or
volunteers of that network:

- Hubs: a few always-on machines listed in the manifest, run by the network's
  operators. They introduce devices to each other, relay traffic between
  devices that cannot reach each other directly, collect the census and
  publish the public status page.
- Storage servers: members' devices that contribute disk. They hold encrypted
  shares of other members' backups.
- The source repository on GitHub: the manifest (who is a member) and the
  release index (what the current version is) live there.

### What a device sends to the hubs

Every minute the RedundaNet 3 agent sends each hub a heartbeat with:

- the software version, operating system and architecture, uptime, roles and
  the manifest revision in force;
- for a storage server: free and total bytes of the contributed disk, its
  state, the number and bytes of shares held, the date of the last integrity
  check, how many of the shares were read back and checked in the last 40
  days, and the write floor;
- which other devices it currently reaches, by device key, and whether
  directly or through a relay;
- the self-updater's last word;
- the date of the last backup and whether it was partial, the date of the
  last restore test, whether it passed, and how many weeks in a row tests
  have passed;
- while the network changes its encoding, how many of its snapshots it has
  converted, of how many;
- which hubs it has a channel to, and what it learned about its router
  (below);
- whether it volunteers as a repair worker.

A storage server also sends the hubs its share census: for every share it
holds, the storage index, share number, owner member key, size, encoding and
descriptor hash, plus the tombstones of deleted objects. The hub uses it to
compute placement health and to schedule repairs.

Because the device connects to the hub, the hub also sees the public IP
address and port the connection comes from. It uses them to introduce the
device to its peers and writes them in its own log. To find a direct path
between two devices behind routers that give another port for every
destination, each tells the other, through the hub, how its router hands
out ports, a few ranges of its own public ports, which of them the packets
it just sent to the other came out of, how many packets it sent and how
many ports its router gave to something else meanwhile; the
hub passes that on with the sender's address and keeps none of it. When two devices of a
member pair through the hub, the hub relays their sealed frames for a few
minutes and sees only the two addresses and that a pairing happened, not
the keys or the identity inside. Hub logs and the hub's
placement table (which server holds which share, with sizes and times) stay
on the hub operator's machine, under that operator's retention.

Every few minutes a hub also notes what it sees, in a history of its own
that it keeps on its machine. Of the network: one row a day with how many
storage devices were online, how many objects and bytes were stored, how
much space was free, and for how much of the day the network was fully
placed. Of each storage device the manifest lists: for each day, how many
of the hub's looks found it online, kept for 400 days. And a short list of
what happened, kept for 90 days: a storage device that was away and for
how long (to the day), a new manifest revision, a new version of the hub,
repair that began and ended. It keeps no such record of a device that is a
client only: when a laptop is open is its owner's business. The history
holds no address. Each hub keeps its own, of what it heard itself, and
hands it to no other hub.

A hub can also ask devices for signed statements: of each run of a backup
set and each restore test of a device, and from a storage server of what
its daily check did, of what it holds for each member and of the retention
lock it enforces. They are counts, sizes and times, with no path, no file
name and no bucket name. A device signs one only for a hub that asked. The
community's hub does not ask.

A device that joins a network with an invite sends that network's hub its
member key, its device key, its certificate and the invite's one-time
code. A member who revokes a device or a seat sends the signed revocation
to the hubs and the storage servers, which pass it on.

### What the hubs publish

Each hub publishes a public status page and a `status.json` beside it,
its history (above) as `history.json`, and the same counts for a
monitoring system at `metrics`. Per
device the page and `status.json` show: the device name from the manifest, the device key, the
member name, online state, how it connects and since when, when it was last
seen, software version, operating system and architecture, uptime, manifest
revision, free and total bytes, storage state, number of shares and bytes
stored, how many of those shares it read back and checked in its last 40
days, how many peers it reaches directly or through a relay, how reachable
its router leaves it for a direct connection (one word, with whether it has
public IPv6), who holds its public address (its own router, something beyond
it such as the provider, or unknown), how its router hands out ports (the
differences between a few public ports and the width of the band, or of
the few ranges together, they fall in, never a port; whether it got more than one public address at once; and
whether something upstream answers the port control protocol), and relayed
byte counts. Per member: name, status, contribution and allocation, devices
and how many are online, bytes stored, object counts, the day of the last
backup and the restore-test streak. Plus grid totals and repair counters,
how many storage devices the stored objects can lose and still be read,
and what the loss of every storage device of one member would leave.
`history.json` and `metrics` name only the storage devices the manifest
lists, and `metrics` names them without their keys.
IP addresses are not published.

To learn who holds its public address, a device behind a router asks that
router for the address it has outside, with NAT-PMP and UPnP, at most once
an hour. It opens no port on the router with this question, and the
address stays on the device: only the one-word answer is sent. With it goes
one packet to 192.0.0.9, the address at which a provider's equipment may
answer the port control protocol; the packet asks only whether anything is
there.

The status page is served by the hub itself at hub.redundanet.com, a
server rented from Hetzner in Germany. Its web server sees the IP address
of whoever opens the page, as any web server does, and keeps no access
log.

### What a storage server receives

Backups never leave your device in the clear. Each file is split into
objects; each object is encrypted on your device with a key derived from your
member secret and the object's own content; the ciphertext is erasure coded
into shares, and only shares go to storage servers. File names, folder
structure and the index of your snapshots are themselves stored inside
encrypted objects.

With each share a server receives a descriptor signed by your device: the
storage index, size, segment size, encoding parameters, cipher, hashes of the
ciphertext and of the shares, and the owner member key. The server records
those fields per share, together with when the share was created, last
touched and last verified, and the delete tombstones you issue. So a storage
server, and the hub, learn that your member stores an object of a given size
at a given time, and how much you store in all. They cannot read names or
contents.

Your device's root, the pointer to your latest snapshot index, is stored on
the servers as an encrypted envelope.

Other nodes may repair your objects without you: they rebuild and move shares
from ciphertext alone, never with a key.

### Connections between devices

Devices talk to each other over QUIC with TLS 1.3, authenticated by their
device keys. When two devices connect directly, each sees the other's IP
address. When they cannot, a hub relays the packets; the relay forwards
end-to-end encrypted packets it cannot read, and counts the bytes.

### The manifest and the repository

Membership is a signed file in the public git repository,
`manifests/manifest.yaml`. Joining means publishing in it: your member name
(a GitHub handle), your member key, your contribution and allocation, the day
you joined and your status; your device names and keys; the hubs' names,
keys and addresses. The repository is public and git keeps every revision: a
member can be removed from the current manifest, but earlier revisions
remain in the history. Revisions up to 9 also carried the RedundaNet 2 node
entries (host names, VPN addresses, public IP addresses, GPG fingerprints,
ports and regions) and, for two members, a PGP fingerprint and signature;
revision 10 removed them from the current file, not from the history.

Devices fetch the manifest and its signature from the repository every five
minutes (and from a hub's status address when the repository does not
answer), check the release index and its signature on GitHub every hour, and
download new releases from GitHub releases. GitHub sees the device's IP
address and the user agent `redundanet/3`; no identifier is sent.

Applications to join are made on GitHub, in issues, discussions and pull
requests, and are public there under GitHub's terms.

## RedundaNet 2, the Docker stack

RedundaNet 2 ended on 13 November 2026. Its two hubs, one on fly.io and one on the
Hetzner server, were shut down and removed, and with them its status page
and the samples it kept. Nodes that still run the old stack no longer reach
a hub. Nothing of RedundaNet 2 is in the current manifest; what earlier
revisions published is described above.

## What stays on your device

- Your identity file, with your device key and your member secret, and the
  network descriptor. The file is sealed with a passphrase only when you
  asked for one; as the installers make it, the file's mode and the disk's
  encryption are what protect it. A storage node paired without your key
  has no member secret in it.
- A local database of the files in your backup sets: paths, sizes,
  modification times, hashes and the capabilities to read the objects back;
  and the record of your restore tests.
- The service log, with operational messages that include peer addresses.
- The backup configuration: sets, folders, excludes, schedule.
- With the S3 interface: its key pair, the names of the buckets you share
  or attach to, the seats you made, and a cache of folder listings.

None of it is sent anywhere. What your own devices tell each other, over
the network's encrypted connections and only between devices of one
member: a device's status, with its last log lines, when you open one
device's page from another, and the questions about a bucket that one of
your devices keeps for the others. Removing the data directory removes it all; the
`redundanet service uninstall` command removes the service.

## Retention and deletion

- An object you delete is tombstoned on every server. The tombstone takes
  effect after 7 days of immunity on the server's clock, the share data is
  purged 30 days after the tombstone, and the record is dropped 90 days
  after the purge. Where a network's manifest sets a retention lock, the 30
  days and the grace period below are the lock's days when those are more;
  the community network sets none.
- A member who leaves is removed from the manifest; servers keep that
  member's shares for the grace period the manifest sets, then drop them.
- Hub placement tables and logs follow the hub operator's retention. A
  hub's history keeps a storage device's days for 400 days and what
  happened for 90; the network's own daily row stays.
- The manifest's git history is permanent.

## Under the GDPR

This section is about the community network at redundanet.com. Another
network is its own operator's, who answers for it.

**Who is responsible.** For the manifest and for what the community hub
receives, keeps and publishes, the controller is the network's operator,
named in [COMMUNITY.md](COMMUNITY.md#the-operator). For what you back up it
is you: the operator and the other members hold no key that opens it. Your
own files are a personal matter, which the GDPR leaves out (Article
2(2)(c)). If what you back up is other people's personal data, kept for
work, you are its controller, and the community network is not the place
for it: its members sign no contract with you (Article 28). The articles,
and what is not settled, are at <https://redundanet.com/gdpr.html>.

**What, why and on what basis.**

| What | Why | Basis |
|---|---|---|
| Your member name, member key, device names and keys, contribution, allocation and day of joining, in the public manifest | So that every device can check for itself who is a member and how much each may store, without trusting a server | Legitimate interests (Article 6(1)(f)): a member list anyone can verify. The join form says so before you send it |
| What your devices report to the hub, and the hub's table of which server holds which share | To have lost shares rebuilt, and to show that backups are held and tested | Legitimate interests (Article 6(1)(f)) |
| The figures of each member on the status page | So that members can see that every member's data is held, and that every member gives what they said | Legitimate interests (Article 6(1)(f)) |
| The addresses devices connect from, in the hub's log | To connect devices to each other, and to find faults and misuse | Legitimate interests (Article 6(1)(f)) |

**Where.** The hub is a server rented from Hetzner in Germany. The
manifest, the join requests and the website are on GitHub, a company in the
United States, under GitHub's own terms and privacy statement. Your shares
are on other members' storage devices, wherever those members are: they are
encrypted on your device, and no member and no operator holds a key.

**How long.** As [Retention and deletion](#retention-and-deletion) says. The
hub's log is the system journal of its server, which drops its oldest
lines as it reaches the limit set for it.

**Your rights.** You can ask the operator for a copy of what the manifest
and the hub hold about you, have a mistake put right, object, and leave
(Articles 15 to 17 and 21). Leaving takes you out of the manifest in force
and, after the grace period, your shares off every server. One limit is
said before you join: the manifest is a file in a public git repository,
and its past revisions are kept, because a device that was away checks the
signatures of the revisions it missed. Your member name and keys stay in
those revisions.

**How to ask.** Write to admin@redundanet.com. The operator answers within a
month (Article 12(3)). A public issue is not the place for a request that
names you.

**Complaints.** You can complain to the data protection authority of the
country where you live or work (Article 77).

**What is not done.** Nothing here decides anything about a person by
itself, nobody is profiled, and nothing is sold or given for advertising.

## Children

RedundaNet is a tool for people running their own machines. It is not
directed at children.

## Contact and changes

Questions about this policy go to the maintainers through the repository's
issues. A request about your own data goes in private to
admin@redundanet.com ([Under the GDPR](#under-the-gdpr)). This page is kept with the code: every change is a commit, and the
history shows what changed and when.

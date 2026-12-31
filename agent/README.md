# RedundaNet 3 agent

The one binary of [RFC 0001](../rfcs/0001-redundanet-3.md): agent, hub and
CLI. This directory is its Go module, `github.com/adefilippo83/redundanet/agent`,
the whole product. RedundaNet 2, the Python code that preceded it, ended on
13 November 2026 and is no longer in this repository. The spike that preceded it is under `../spike/` and is
reference material, not this code's ancestor.

The binary, package by package:

| Package | What it does | Status |
| --- | --- | --- |
| `internal/identity` | Seed and twelve-word phrase, member signing key and member secret, device keys, device certificates and revocations, the identity file at rest, and the TLS wire identity with its one verification function; a certificate's role `seat` (RFC 0005) stands alone in it, and a peer carries its certificate so that every server, hub and device reads the role there (`Peer.Seat`); the role `keyless` (RFC 0006) goes with `storage` and with no other, and a certificate without `client` that is no seat's is that of a storage node that holds no key, with the word or without (`Peer.Keyless`) | Done, with tests |
| `internal/enrol` | Joining a network by invite: the invite text (a network descriptor and a one-time code), the join request a device signs with its key (member key, device key, certificate, the name and the storage asked for), and sending it to the join address the signed manifest gives for the hub. The request admits nobody: an operator still lists the member in a signed revision |
| `internal/pairing` | Adding a device without moving the phrase: the new device shows a one-time code and listens, an existing device of the member, where the phrase is typed, certifies it and hands over the identity and the network descriptor; every exchange is sealed under a one-time key agreement and the code's secret, the new device signs the agreement with its device key, and the hubs relay the same sealed frames when the two are not on one network (`relay.go`); a pairing that makes a storage node without the key (RFC 0006) says so in its first sealed frame and in no other, so that a new device on an older version gives no answer and is not certified (`PairWithoutKey`); a storage node that holds the key and asks for a certificate without it says so in its hello and in no other frame, is answered by one exchange (`PairNode`) and confirms only the identity it put in force (`Listener.Again`) | Done, with tests |
| `internal/manifest` | The v3 manifest: strict parser that sets aside the RedundaNet 2 keys an older revision carried, the validation rules of the RFC's Membership section, allocations, the operator key and `manifest.sig` with the count of its signatures against the quorum of the manifest in force, invite and confirmation signatures behind `vouched_by`, and the connection policy (`Allow`, `MayWrite`) from the manifest and the revocation list | Done, with tests |
| `internal/membership` | The device's live view of the network: the network descriptor (the invite link's payload and the trust anchor), the fetch loop for `manifest.yaml` and `manifest.sig` from the repository, and from the hubs the manifest lists when the repository does not give it (`Refresh`), the revisions in between by number when the newest is signed by too few of the operators the device knows (`between`), verification against the pinned operators, the last good copy on disk for offline starts, operator rotation through a manifest the current keys signed, or, for a stolen key, through a descriptor whose keys differ from both the last descriptor's and the pinned ones (`anchor.go`: the list on disk stays in force, its revision the floor, the dropped keys never return through a manifest), the list on disk kept across restarts also after its signer left, expiry (known devices stay, new ones wait for a re-sign), persisted revocations, and one `Allow` the transport keeps for good; a file of the data directory is renamed into place, and on Windows the rename is tried again for two seconds while the agent or a command beside it has the file open | Done, with tests |
| `internal/release` | The signed release index: versions, channels, withdrawn flags, per-target assets with hashes, the signatures of `index.sig` counted against the build's own release keys and quorum (`VerifyTrust`), and one key's rotation chain; download with hash and size checks and extraction of the executable from tar.gz or zip | Done, with tests |
| `internal/update` | The two-stage self-update: fetch and verify the index, pick a release (channel, `min_version`, failed ones retried after a backoff or not at all), download, run the candidate on probation, rename it into place keeping the old binary, ask to be restarted | Done, with tests |
| `internal/service` | The per-user service: a launchd agent on macOS, a systemd user unit with lingering on Linux (where the login manager refuses lingering, the service runs, the install says what is missing and the status says it stops at logout), a logon task with restart on failure on Windows | Done, definitions tested; installs tried by hand |
| `internal/logfile` | The bound on the service log where the agent's output is a file, which is macOS: at start and once a day, a `service.log` over 50 MB keeps its newest 10 MB as `service.log.1` and starts again empty. On Linux the journal bounds itself, and the Windows task writes no file | Done, with tests |
| `internal/node` | A Linux storage node laid out from inside the binary, as `agent/deploy/node`'s installer does: the service user, the directories, the binary in place, the unit and its store drop-in, the socket buffers; what runs as root is explicit, injectable and tested on a scratch root | Done, with tests |
| `internal/reset` | A device back to before it had an identity: what belongs to the identity goes, the program, the updater's record and the network descriptor stay, and the share store is emptied only when asked; and what a storage node that gave up its member's key no longer keeps (`ClearKey`), by a list of what stays | Done, with tests |
| `internal/migrate` | `migrate-node`: retires the RedundaNet 2 stack on a node that already runs the agent, as containers and never as files, the whole stack at once, so `--rollback` starts it again | Done, with tests |
| `internal/api` | The local HTTP API and page on 127.0.0.1: a token in `api.token` with which the CLI checks the agent and signs its requests, never sending it, a session cookie (HttpOnly, SameSite=Strict, limited to the session's own address `/s/<key>/`) that a one-time link from `redundanet open` starts for the browser, a CSRF token on every change, Host and Origin checks on every request, no GET that changes anything, and a content policy that allows the agent's own stylesheet and script only. The page is seven server-rendered views (`templates/`, view model in `view.go`; the S3 one, `s3view.go`, only on a device that has the interface, with the key pair on the one page read after the form that asks for it, and with the forms that share a bucket with the member's other devices and attach one another device keeps) and an eighth, read-only one of another device of the member (`remote.go`: this device asks the other over the mesh and draws the view itself, with three actions) in ten languages (`locales/*.json`, English the reference; `TestDictionaries` keeps keys and format verbs in step and forbids unused keys); `static/app.js` refreshes the parts marked `data-live`. On a storage node that holds no key (RFC 0006) every request that needs the key answers one line (`noKeyHere`), the caps on the device's traffic are the runtime's (`GET /api/limits`), and the page has no pairing form and says that the key is not on the device. `REDUNDANET_PAGE_PREVIEW=127.0.0.1:4499 go test -v ./internal/api -run TestPreview -timeout 0` serves it with sample data | Done, with tests |
| `internal/logbuf` | The last 500 log records in memory, for the page and `redundanet logs` | Done, with tests |
| `internal/wire` | The hub channel protocol: typed frames with CBOR control messages, relay payloads, the census heartbeat, the hub-signed repair task with the worker's report and the surplus release hint, the frames that carry a device's signed statement and a hub's acknowledgement of it, the synthetic relay address, and the stream interface the protocols speak with its in-process loopback pair | Done, with tests |
| `internal/transport` | The mesh endpoint: one UDP socket owned by quic-go, the hub channel (QUIC, or TLS over TCP when UDP is blocked; a channel on TCP tries the hub over UDP again at waits that double and moves when the hub welcomes the device there, `hubClient.again`, tested with a socket that refuses or keeps the packets to the hub in `udpagain_test.go`), relayed connections over hub datagrams, hole punching through quic-go's non-QUIC packet hook, port mapping, and a session per peer with a relay and a direct connection, new streams on the best live one; no session with oneself, that path is refused; `nat.go` is the device's side of the NAT probe (`wire/probe.go`): what the hub's second port says about the router, how the router hands ports to new sockets and who holds the public address (the router is asked through `Config.RouterAddress` and `Config.CarrierPCP`, which the agent sets to `portmap.External` and `portmap.Upstream`), the label corrected by the gaps between sockets opened together and by the band of ports seen at one address; a punch from an address the hub never named is punched back at (`session.opened`), and a container runtime's bridges are no candidates, as labels and port differences in the status and the census; `seek.go` is the port search (`wire/seek.go`): a session without a direct connection, on the side that dials, exchanges router labels and ports with the peer through the hub, and the two punch at the ports where the other's mapping is (around the counter readings a session takes when it begins writing to a peer, `session.mark`) or is about to be, one search at a time per device, tested between two simulated routers (`seek_test.go`); a device whose readings come out three times in a row at another public address than its channel's takes that address for its own (`natState.sameAddress`), since a channel outlives a change of it; `NoPath` says, without waiting, that a peer has had no connection for three rounds of rendezvous, and `Connected` that it has one now; a device on a seat (`Config.Seat`) leaves a peer that refused its certificate, at the handshake or by closing with the word that it no longer admits the device, alone for half a minute, then twice as long each time up to ten minutes, and until a connection to it is filed again a request to it is answered at once that there is no path (`session.wasRefused`, `refused_test.go`); no other device does | Done, with end-to-end tests |
| `internal/hub` | Hub mode's rendezvous and relay: address reflection, sticky dialer roles, datagram relay with bounded dropping queues, a TLS carrier for UDP-blocked devices, the NAT probe's second UDP port (`probe.go`, 64 answers per device at once and one more every second), the port search's messages passed between two devices with the sender's address set by the hub (`Server.seek`), the census hook, status; from a seat (RFC 0005) it takes the frames that connect and relay and no other (`seatFrame`), and asks it for no statement; from a storage node that holds no key (RFC 0006) it takes what a storage node sends and no revocation (`keylessFrame`) | Done, tested through the transport |
| `internal/collector` | The hub's status collector: keeps each device's census heartbeat (version, uptime, platform, roles, manifest revision, free space, peers), the placement table in SQLite from the share census, keyed by owner and storage index, with the RFC's copies, dead-server, quiescence and surplus rules, the repair scheduler (phase 2, M5: signed tasks to volunteering nodes, the one-scheduler rule between hubs, expiry and retry, blocked when the live servers lack room above their floors, surplus hints), joins them with the manifest and the live channels, counts how many storage devices each object can lose and what the loss of one member's devices would leave (`spare.go`), keeps a history of what it saw day by day in a SQLite file of its own (`history.go`), and serves the status page, `status.json`, `history.json` and `metrics` (`metrics.go`, the Prometheus text format, written by hand). Publishes names, roles, versions, liveness, free space, relay traffic and placement and repair counts; never an address, a path or a storage index | Done, with tests |
| `internal/diskfree` | Free and total space of the filesystem that holds a path, for the census | Done, with tests |
| `internal/portmap` | PCP, NAT-PMP and UPnP port mapping, from the spike; the three kinds of UPnP gateway are looked for side by side; `External` and `Upstream` ask the router for its outside address and whether anything answers PCP at its well-known address, opening nothing | Done |
| `internal/ratelimit` | The bandwidth caps (RFC F8): one limit for what the device sends and one for what it receives, in kilobytes per second, 0 for none; a token bucket with a second's worth of burst | Done, with tests |
| `internal/object` | The native engine's format (RFC 0001, phase 2, M1): segments, the convergent key and storage index, AES-256-GCM per segment, Reed-Solomon shares, BLAKE3 share roots, the signed deterministic descriptor, of version 1, or of version 2 when the key is the writing device's own, which a seat signs and no other device does (`signerFits`), read and verify capabilities, the two-pass encoder, the verifying decoder, which tells the shares it starts from which segments it will read before it reads any and a spare when it first turns to it, and asks a segment that too few shares gave once more when its caller says so, and the share stream layout; pure, pinned by known-answer tests | Done, with tests `OwnSecret` is the secret a seat's objects take their keys from, made from the device key alone. |
| `internal/store` | A storage node's share store (phase 2, M2): share files in the object format, the SQLite index keyed by owner and storage index (a second owner under an index is refused until `AcceptSecondOwners`, which the agent calls on its first run as the installed version, never as an update candidate on probation), partial and complete states with resume, what each owner holds (`totals.go`: the sums a quota and a heartbeat are answered from are kept in a table of their own by triggers on the shares, so neither reads the shares, and they are counted again once a day), the free-space floor, root records, the census delta (read a page at a time, by generation), the scrub, the daily look for index rows whose file is not on the disk (a page of the index at a time; dropped and told to the census; nothing is dropped without the marker or when more than a quarter of the index is missing), the marker that ties the store to its disk, and the server's half of deletion (M5): delete tokens applied past the 7-day immunity on the server's own clock, tombstones purged after the 30-day window with the record kept, undelete within it, the per-owner listing, membership-driven deletion after the grace period, the retention lock that lengthens each of those waits to its days and makes a weaker lock wait as long (`lock.go`), the scrub's counts for each day and the inventory with a hash over each member's list; a member's roots by pages | Done, with tests |
| `internal/repair` | The node side of repair without the owner (phase 2, M5): a worker that takes the hub's signed task, fetches the descriptor and k shares from the holders (its own store for shares it holds), regenerates the missing numbers without the key, checks them against the signed share roots and stores them where the task says (its own store when the task names it), then reports; and the surplus release, given up only after confirming with the other holders directly that every share number stays accounted for, each holder counted for no more share numbers than placement gives one server | Done, with tests |
| `internal/surplus` | The rule by which a holder of a surplus share gives its copy up, which the hub weighs its hints by too: in a package of its own so that the node's repair worker and the hub's collector use the same one. A holder takes the word only of storage servers it has seen on the list for a week without a break, or for the days of a retention lock | Done, with tests |
| `internal/shareproto` | The storage protocol between devices: one stream per request, CBOR messages, blocks streamed; the server applies the RFC's checks in order, the client resumes a share from where the server stopped, and sends a share of an object of one segment whole, its one block with the request, since a server lets go of a stream it has answered without reading it to the end; a share is read over one request for the segments wanted, its blocks taken as they come, and a read gives a server up when it has not answered a request, or has sent nothing of a block, for the wait it was given (`source.go`: the sources a decoder reads from, each with one request open and one block ahead); every request ends with its context (`exchange`), with `ErrSilent` when its time ran out on a server that took it and did not answer, and a store's bytes go out in pieces, given up when the server takes none for `Client.Stall` or gives no verdict for as long (`send`, `await`): the bound is on a server that takes nothing, not on a share's time; `has` and `get` name the owner whose object they are about, and a request without one is answered as a version before the field expects; roots travel as signed envelopes, and a member's roots are answered in pages of half a message, the asker going on from the last device it was given (a server before the pages answers the same request with every root at once, which is the one page); a device reaches its own server over the local opener, in process, so a storage node never dials itself; `view` and `act` (`remote.go`) are what every device, storage node or not, answers a device of its own member: its status, and one of the actions the agent names; `bucket` is a question about a bucket the device keeps for them (RFC 0004), carried as the S3 interface encodes it and read by nothing here, answered within `BucketTime` and ended when the asking device closes its side, which waits a little longer than that and no more; a seat (RFC 0005) is held to its list here (`seat.go`): on a storage server a share of an object that it signed itself and a read of its own member's, on a device a question about a bucket, and a delete token or a root that a seat signed is refused whoever brings it; a storage node that holds no key (RFC 0006) is held to its list beside it (`keyless.go`): a storage server gives it, for every object, what it gives a device of another member, so it stores a share only with a hub's repair task, and a device of its member answers it nothing | Done, with tests through a real hub |
| `internal/seat` | Seats (RFC 0005): a seat's text, which is its device key, its certificate with the one role `seat` and the key of the device that made it, one line with a version and a sum, read strictly; and the book of the device that keeps them, `seats.json`, read strictly and written by the agent alone: seats are added, lent under a name with buckets, ended, and leave it when revoked. `Book.Lent` is the one place that says whether a seat was lent with a bucket, and in the same answer whether to read only: while a lending only reads the book has version 2, which an agent from before such lendings does not read, and version 1 byte for byte otherwise. What a device that takes a seat keeps is here too (`taken.go`): the identity a seat becomes, which has no member secret, and `seat-keeper.json`, the device that made the seat, read strictly, with `seat-standbys.json` beside it, the devices its issuer names as standing by for that one, a file of its own so that the first is byte for byte what it was. What goes with a bucket that another device takes is in `carried.go`: `Book.Issued`, the issuers a bucket is lent to, as the keeping device's root says them, and `Book.Adopt`, which lends the bucket to them on the device that took it and never to one that was ended there. An issuer (RFC 0007) is here as well (`issuer.go`): its text, one line with a version and a sum of its own, read strictly, which holds the key that signs, the appointment the member signed and the device that keeps the buckets; `Issuer.Sign`, which signs a seat that ends for a key; and its entry in the book, by its public key and the serial of its appointment, with which the book has version 3. `Book.Lent` goes by the certificate a question came with: by the device's key for a seat the member signed, by the issuer and the appointment for a seat that ends. |
| `internal/issuer` | The issuer as a program answers for it and as a device asks it (RFC 0007): TCP with TLS 1.3 under a protocol name of its own, both ends presenting a leaf of their own key, one question and one answer with a version, read strictly and bounded in size and in time. The asking device holds the address to the issuer's key before it sends anything, and holds the answer to a seat that ends, for its own key, by that issuer. The server signs for the key the device proved; `May` is the one place that says who is given a seat, `Listen` the one place its listener is made, which refuses an address that is not a loopback IP when whoever reaches the port may ask, and it bounds the questions of an address and holds a name to the first key that asked under it. `Local` is one answer to who may ask, every program of this machine, and `Cluster` (`kube.go`) the other: a pod of the issuer's namespace, by a token of its own that the issuer checks itself against the cluster's public keys, for the issuer's audience and no other, and by the pod as the cluster's server shows it, which has to be that pod, labelled, living and not being deleted. Its one right in the cluster is to read a pod of its namespace, and no token is logged. It has no identity on the network and no data directory. |
| `internal/engine` | The client engine (phase 2, M3): the RFC's `Engine` interface, its native implementation over the storage protocol (spool and dedup, where a server's word that an object is stored counts only with the owner-signed descriptor and for no more shares than placement gives one server, one encoding pass feeding a stream per share, the shares of an object begun, sent a segment at a time and finished side by side, what `Has` learned of the servers taken by the `Put` that follows within five seconds in place of a second question, placement across members with the small-network doubling and a retry on a refusal, verified reads and ranges, where after the question of who holds what the shares an object is decoded from are asked for side by side, each over one request, with the hash lists of the others, and a read that a server did not answer asks again once, the question or the segment it was at, and then ends with `ErrUnreachable`, or with `ErrOutOfReach` as well when servers were left unasked for being out of reach, check and the owner's repair, roots sealed under the member's root key and confirmed by a majority of servers, a reading of the roots that says whether it is sure (enough answers, and this device's own root not older than the one it confirmed), delete tokens to every server, the per-member listing, reads of a tombstoned object within the window, a cache whose word is probed on the servers once it is six days old, and a server the transport has had no path to for a while left out of a question to every server and of an upload's offers, in place of being waited for each time, as is for a minute a server that refused a share because its disk is below its floor or away, or, for shares as large as the one refused and larger, because the owner is at its cap there, and a server that had a request's whole time and gave no answer given two seconds a request and no share for a minute while the transport still has a connection to it, until it answers (`silent.go`)) and a fake with the same contract for the jobs' tests | Done, with tests With a seat's certificate (RFC 0005) it takes no member secret, makes an object's key from a secret of the device's own and signs version 2 of the descriptor; roots, usage, deletes, listings of objects and repair answer `ErrSeat`. On the certificate of a storage node that holds no key (RFC 0006) no engine is built. |
| `internal/rebalance` | The owner's side of a k-of-n change (phase 2, M5): with a transition in the manifest, each device walks its snapshots, reads every object still under the old encoding, stores it again under the new one, rewrites the directories up to the top and the index, updates the scan rows before anything is published, and publishes the root after each snapshot; a read that fails is tried again after a pause, and a stopped run resumes where it was, finding what it stored inside an unfinished snapshot by its content instead of reading it again | Done, with tests |
| `internal/diag` | The diagnostics bundle (phase 2, M6): one zip the member sends by hand, built from the running agent when it answers and from the data directory and the service log when it does not; an allowlist of versions, the manifest revision, the service state, hubs and peers as counts, the backup sets with folders as label plus hash, restore tests, cleanup, error kinds and counts, a disk check, and the last log lines with every path, URL and address redacted | Done, with tests |
| `internal/cleanup` | The owner's cleanup job (phase 2, M5): the reachable set over every root of the member, walked on the grid, against what the servers hold for the member; a delete token for each object nothing references; refused without the root quorum, when any root or directory cannot be read, and when a run would delete more than half of what the grid holds, unless forced or the reachable set is as large as at the last completed run; roots of devices revoked longer ago than the window no longer count; what a root's note names is referenced as what its index names is, and a note that is not read stops the run; a read that servers did not answer is tried again three times over a few minutes before the run stops, and the report says when a run stopped for want of answers; the walk reads several listings at once (`walker`, on `internal/flight`), each once, and the first that does not read ends it with no other begun | Done, with tests |
| `internal/localdb` | The device's local database: objects by plaintext hash and encoding, placement, the root version counter, and the scan cache with the choice of a set's files whose turn it is to be asked of the servers; a cache, rebuilt when lost | Done, with tests |
| `internal/snapshot` | The snapshot format (phase 2, M4): directory objects with versioned entries (file, directory, symlink, skipped; inline bytes under 256 B; chunk capabilities above 64 MiB), the index object listing a device's snapshots, both read back before they are given out to be stored, with room for 16 million items in one folder, and retention; a listing has entry version 1, a backup's, 2, which is 1 plus what an object of a bucket carries besides its bytes (RFC 0003), or 3, a listing of pages for a folder with many names (`pages.go`: `WritePaged` cuts the pages by the names themselves and `Unpaged` reads a folder whole from them, holding each page to what the listing above it says; a page is stored deflated behind a mark); all are read, a listing keeps its version and its form when a conversion stores it again, and the snapshots of a set named `s3:` are a bucket's, which retention leaves alone | Done, with tests |
| `internal/head` | The one writer of a device's root: a backup run and a conversion hand it a change, which it makes to the index as the storage servers hold it at that moment and publishes under one lock, so neither drops what the other published; it reads the root by the rule in `Roots.Trusted`, publishes nothing over a root of this device that does not open, and every root it writes carries the note of the root before it; a test fails when another package writes a root. The S3 interface holds it while it is on (`Hold`): the root is then read once, the index is kept in memory, a root is written for each group of changes that wait in the note (`Commit`) and for each fold, which moves changes from the note into the index in one root (`Fold`), and a backup run's change is made beside them without dropping either; `Release` gives the head back to reading the root for each change; `Held.Wrote` tells the S3 interface of each root it wrote and whether a majority confirmed it, which is what a device that keeps a numbered bucket counts its reading from | Done, with tests |
| `internal/tail` | The form of what a root's note carries (RFC 0003): the changes a device's buckets wait with, as records in deterministic CBOR, deflated, in base64 under a prefix with the form's version; what a record names is in its entry, a file's capabilities as objects and a folder's as a listing to walk; decoded strictly, and a note that is not a tail of this version is an error and never an empty tail. The cleanup reads it, and `internal/s3` writes it | Done, with tests and known answers |
| `internal/s3` | The S3 interface (RFC 0003, [docs/s3.md](../docs/s3.md)), off until `redundanet s3 on`. `Gateway` answers the protocol: Signature Version 4 with the device's one key pair, buckets as sets named `s3:NAME`, objects in pieces of 4 MiB, a listing of entry version 2 for each folder, in pages when it has many names and the earlier agent kept beside this one reads them (`Config.Pages`), read on demand and kept on disk. A change is a record in the tail the root's note carries, and is answered OK only when its root has its majority; an entry over 1 KiB travels as a listing of one entry, so that every device's cleanup counts its pieces; the tail folds into a snapshot at 16 KiB, after two quiet minutes or an hour, and never passes 32 KiB (`503 SlowDown` when the fold fails). History (hours for a day, days for the bucket's history days, the last state of a deleted bucket, what a set-back replaced in the hidden set `s3:.kept.NAME`, and what the bucket held before a key was taken away in the hidden set `s3:.before.NAME`: `guard` has the committer fold first, and `pruneBuckets` is the one place a state is dropped), a copy, a set-back and taking over another device's bucket are pointers at trees. `ReadBack` is the restore test's pass. `Service` is what the agent runs: the settings in `s3.json`, the listener (loopback or nothing), on and off while the agent runs, the commands behind `redundanet s3`. The log names no bucket and no key; a test reads it. A bucket shared by a member's devices (RFC 0004): `keeper.go` is the four questions between the devices, with their version and bounds, the keeping device's side (`kept`, and `keptChange`, which holds a change to the form of an object) and the asking side (`Asker`); `attached.go` is a gateway's requests for a bucket another device keeps, of which it holds nothing; `shared.go` is `s3-shared.json`, `Share`, `Unshare`, `Attach`, `Detach` and `Service.Kept`, the one place that decides who is answered; `auto.go` is a device that attaches by itself (RFC 0005, `--s3-attach`): the names given at start, the loop that finds the one device that answers for each and follows a take-over, the refusal of every request for a name that is not attached yet (`errAwaited`), and `Ready`, the answer to `redundanet s3 ready`; `switch.go` is the rule by which a bucket moves from one device of the member to another (RFC 0007): the records that stand in a device's tail through every fold (`keeps`, `claims`, `stands by`, the wait a device took a bucket with, and whom a bucket is shared with and lent to), the reading of the member's roots that a device which keeps a numbered bucket makes after its own root was confirmed and before it answers OK (`checked`, `may`), and `Take` with `decide`, where a device writes its claim, reads, gives way or makes the bucket its own from the root of the device that kept it last, answering nothing for it until all of it is here; `standby.go` is who tries and when: a device that stands by (`Standby`, `standRound`), a device that let a bucket go and stands by for it in its turn, with the wait of the one that took it and only once that one has answered it (`standAgain` in `switch.go`, `stand`), the devices that follow a bucket to whoever keeps it now (`follow`), and the devices a seat may follow to, which its issuer names (`SetStandbys`) | Done, with tests; the exits of RFC 0003's step 3 and of RFC 0004's step 2 are run with released binaries; RFC 0005's step 2 (`auto.go`) is tried on a test cluster with a build of it, and its exit with released binaries is not On a seat (`Config.Seat`, `ServiceConfig.Keeper`) the interface has no head and keeps no bucket: it attaches to the device that made the seat or to one its issuer names as standing by for that one (`ServiceConfig.Standbys`), and to no other. |
| `internal/backup` | The backup job against the engine interface: scan with the per-platform change key, the rolling re-hash and the rolling confirmation (unchanged files' objects asked of the servers every two weeks, stored again when fewer than k shares are left and no more servers are silent than the encoding spares shares), default excludes, per-file failures counted and listed, dedup through the local database and the engine, chunking, directory and index objects bottom-up, the root published even after an interruption as a partial snapshot; the change-detection key with the file id and change time on every platform (a handle per file on Windows), cloud placeholders skipped and counted (iCloud's evicted files on macOS, OneDrive's online-only files on Windows), the privacy probe that reports a folder the service cannot read with the setting to change before a run, default excludes for macOS, Windows and Linux, and the progress of a run: a count before it (names, sizes and the scan cache, no contents, given up after ten minutes), then a percentage that weighs everything the run does by about the time it takes and moves while an object is sent, with the time left from the pace observed; the rolling confirmation of unchanged files, chosen among the files the set's own last snapshot holds (`localdb.ConfirmDue`) and asked of the servers eight at a time ahead of the walk (`askAhead`); several files with the servers at once (`inflight.go`): the walk stays one and in order, a file that is asked about, read or stored is left to the background, eight at once and no more than 32 MiB together (the room of `internal/flight`), the same bytes are stored by one of them at a time, a folder's object is stored by whoever dealt with the last thing in it, and the caller's clock and progress keep one caller | Done, with tests on the fake engine |
| `internal/restore` | List a member's device roots and indexes, browse a snapshot without fetching what is not asked for, restore through a root opened on the target folder (no name, `..` or symlink takes a write out of it) with temporary names and renames, mtime and permission bits after the data, name mapping and a report that is complete with exceptions, and the unattended restore test, which walks: the files no test read back for longest, from every set's newest snapshot, each reached through the snapshot's directories, for a bounded time; several files read at once in a restore and in a restore test (`inflight.go`, on `internal/flight`): a restore's exceptions stay in the snapshot's order and a folder's time is set after what is in it, a name is held while it is written, so two entries that are one file to the target are written beside each other (`take`), a name with no room for the temporary ending is written under a short name of its own in the same folder (`beside`), and an entry is given its name only if what is at the name is what was there when it was taken (`settle`), the folders of the top are restored one after the other, and a test's records, clock and free space keep one caller; a read of a restore or of a restore test that failed for want of an answer (`ErrUnreachable`, `ErrOutOfReach`) is made again from the file's beginning after each of `readPauses`, until one read has used them all (`read`, `patience`) | Done, with tests |
| `internal/flight` | What a job has with the storage servers at the same time: a room for so many pieces of work and so many bytes of them together, where a piece larger than the room goes alone and one that waits is not passed by smaller ones, and a pool that does what it is given and what that pushes, stops at the first error and begins nothing after a stop. The backup, the restore, the restore tests and the cleanup's walk take their turn in it | Done, with tests |
| `internal/statement` | What a device signs about itself for a hub that asks for it: the statement of a run of a backup set (`backup`: times, counts, sizes and how the run ended) and of a restore test (counts, sizes and times under the domain `restore-test`, with the device's certificate), a storage server's of one day's scrub (`scrub`), of what it holds per member (`share-inventory`) and of the retention lock it enforces (`retention`), their check, and the outbox, `statements.json`, that keeps what no hub acknowledged and the next number of each kind | Done, with tests and known answers |
| `internal/report` | A hub's monthly evidence report, for whoever has to check one: the record a hub signs under the domain `evidence-report`, the tar file it travels in with the manifests and the statements, and `Verify`, which checks all of it against the operator keys the reader trusts and reads nothing else. `redundanet report verify` prints the result. A report is a whole network's (version 1 of the record) or one member's (version 2, which names the member): `own` holds every row of a member's record to that member and its statements to backup runs and restore tests, and `Verify` holds each statement's certificate to the member. No hub of this program writes a report: `Seal` and `Write` are there for the tests and for a hub that does | Done, with tests and a known answer |
| `internal/jobs` | The agent's job runner: `backup.yaml` with the sets, the schedule (daily runs, weekly restore test), one run at a time, restore in the background, a job that did not complete tried again after a day, a cleanup that stopped for want of answers after an hour, and the status the page and the census show | Done, with tests |
| `internal/semver` | Version strings: MAJOR.MINOR.PATCH with an optional pre-release suffix such as `-alpha.1`, ordered as Semantic Versioning orders them, shared by the release index, the manifest's `min_version` and the running-version check | Done, with tests |
| `internal/version` | The build's version string | Done |
| `cmd/redundanet` | The binary. The agent is built one of three ways, by the device's certificate: for a device that holds its member's key (`runAgent`), for a seat (`seatAgent`), and for a storage node that holds no key (`keylessAgent`, RFC 0006: the repair worker beside the store and its server, and no engine). Today: `setup`, `identity` (init, show, check, pair, drop-key and the certificate steps), `device` (pair, revoke), `operator`, `manifest`, `validate`, `network` (descriptor, join, status), `agent`, `hub`, `service`, `reset`, `launch`, `pod`, `node` (install, init, reset, drop-key, uninstall, status), `update` (status, check, channel, retry, apply), `release`, `object` (put, get, has, check, repair, delete), `storage` (has, drop), `backup` (add, remove, list, run, verify, cleanup, schedule, retention, exclude, limit, rebalance), `restore` (list, browse, start, status), `status`, `join-request`, `open`, `logs`, `diagnostics`, `migrate-node`, `version` | Growing |

Not built: the hub's manifest mirror and join endpoint (the issue form on
the website is the join path). The agent is a host service and needs no
container; for a pod, where a container is the only way to run a program,
an image of the binary alone is built from each stable release, and
`redundanet pod` is what it starts ([deploy/image](deploy/image/README.md)).
A Helm chart puts that image in a pod with restic, to back up a namespace
of a cluster ([deploy/chart](deploy/chart/redundanet-backup/README.md)).
A patch puts it beside Velero's server, for Velero's backups of a
cluster's objects ([deploy/velero](deploy/velero/README.md)), and a
policy has a cluster add it to any pod that asks with a label
([deploy/pods](deploy/pods/README.md)). Those pods are handed seats of a
pool, or ask an issuer that runs in the cluster for seats that end
([deploy/issuer](deploy/issuer/README.md)).

## Running it today

```
redundanet network descriptor --manifest manifests/manifest.yaml --repository https://raw.githubusercontent.com/OWNER/REPO/main
    An operator prints the network descriptor: name, hubs, operator keys,
    where the signed manifest is served. It goes into invite links.

redundanet device revoke --device KEY [--serial N]
    Any device of the member, with the phrase: signs a revocation record
    and hands it to the running agent, which applies it here and sends it
    to every storage server and hub within seconds; the record is printed
    too, for `revocations:` in the manifest, which carries it to whoever
    was not reachable. Serial 0, the default, covers every certificate of
    the device, the case of a lost one.

redundanet network join [descriptor|invite]
    Joins the network built into the binary (version.Network) or the one a
    descriptor names: pins its operator keys, fetches the manifest and its
    signature, verifies them and keeps the pair on disk. Nobody runs it for
    the built-in network: a device that never joined by hand is seeded from
    the built-in descriptor when the agent, `network status` or pairing
    first needs it, and follows that descriptor across releases; a
    descriptor given here is pinned. Every --network flag defaults to the
    network the data directory has joined, the one --data-dir names or
    the device's own, and to the built-in network's name where it has
    joined none. An invite in place of a descriptor joins the invite's
    network and is kept for the request this device sends to that
    network's hub once it has its identity.

redundanet network status [--refresh]

redundanet hub   [--network NAME] [--udp :4433] [--tcp :4443] [--status 127.0.0.1:4480]
                 [--channel stable|early] [--no-update] [--trial-day 10m]
redundanet agent [--network NAME] [--connect DEVICEKEY,...] [--portmap] [--tcp-only] [--storage-path DIR] [--storage-floor-gb N]
                 [--trial-day 10m]
    Without an identity it serves the local page alone, with the setup
    wizard, and continues as the agent once the page or the CLI made one.
redundanet object put|get|has|check|repair|delete [--network NAME] FILE|CAP
redundanet storage status [--storage-path DIR]
redundanet storage has|drop [--storage-path DIR] [--owner MEMBER_KEY] STORAGE_INDEX [SHARE_NUMBER]
redundanet backup add NAME FOLDER... | remove NAME | list | run [NAME] | verify | cleanup [--dry-run] [--force] | rebalance
redundanet backup limit [--upload KBPS] [--download KBPS]   # bandwidth caps on this device's mesh traffic, 0 for none
redundanet backup schedule [--every 24h] [--verify-every 168h] [--verify-for 10m] [--cleanup-every 168h]
redundanet backup retention [--days N] [--daily N] [--weekly N] [--monthly N]
redundanet backup exclude NAME --exclude a,b                # replaces the set's own excludes
redundanet update channel stable|early                       # chosen on this device, over the service's flag
redundanet diagnostics [--out FILE]
redundanet restore list | browse DEVICE SNAPSHOT [PATH] | start DEVICE SNAPSHOT [PATH] --to DIR | status
```

Both long-lived commands need this device's identity file and a joined
network; they refresh the manifest every five minutes, from the address
the device joined with or, when that does not answer or is behind, from
a hub the manifest lists, and at once when
a command run beside them has kept a higher revision in the data
directory, apply a newer signed revision on the spot, and close connections to devices the new
policy no longer admits. When the newest revision is signed by too few of
the operators the device knows, they ask the same address for the
revisions in between by number and apply each in order (`between` in
`internal/membership`). The hub channels follow the revision as well
(`Endpoint.SetHubs`): a hub it adds is dialled at once, a hub it no longer
lists is told goodbye and dialled no more, one listed at other addresses is
left and dialled there, and a hub listed as before keeps its channel. Every agent sends each hub a census heartbeat when
the channel comes up and every minute after: version, uptime, platform,
roles, the manifest revision it applied, free space on `--storage-path` for
a storage device, which peers it reaches directly or through a relay, and,
on a network with several hubs, which of them it has a channel to: a
change there is told at the next look, five seconds at most, as a peer
reached or lost is.
A storage device also opens its store in the `redundanet3` directory of
`--storage-path`, serves the storage protocol on the mesh, scrubs its shares
at a rate that covers them monthly, drops from its index once a day the
shares whose file is not on the disk, counts again that day what its index
keeps of each owner's shares, and sends each hub its share census as
deltas since the generation that hub last received, with the date its
oldest integrity check dates from and its free-space floor. The census is
read from the index a page at a time and each page is sent before the next
is read, so the whole list a new channel asks for is never in memory at
once.
Pairing (RFC 0001, "Adding a device") is how a member adds a laptop without
typing the phrase on it: `identity pair` on the new device shows a code,
`rn3:pair:` and base32 of the device's addresses, a 160-bit secret and the
device's key, and listens on a TCP port; `device pair` on a device that
has the identity asks for the code and the phrase and connects to one of
those addresses. The two send each other a one-time X25519 key in the
clear, then exchange four messages sealed with AES-GCM under a key HKDF
derives from the agreement and the secret, salted with both one-time keys:
open, the new device's key with its signature over the two one-time keys,
the offer (the identity as `identity certify` makes it, plus the network
descriptor), done. The existing device sends the offer only when the key
that answered is the one in the code and the signature verifies, so the
offer opens only on the device the code was made on. A code of version 1
or 2, from a device on a much older version, has no key and is paired by the earlier
exchange, sealed under the secret alone; a new device answers only the
exchange with the agreement. Only the
holders of the code can take part, a wrong code opens nothing, three
failed connections end the code, and it is good for ten minutes and one
device. The two reach each other directly on the same network or, failing
that, through a hub: the code names the hubs' status pages, each hub keeps
a mailbox per pairing under `/pair/` (a room derived from the code's secret,
a queue per direction, ten minutes; at most eight rooms open per source
address and two full frames unread per room), and the same sealed frames travel
through it, so the hub learns only that a pairing happened and from which
addresses. The new device then holds its identity and the network, and
installs its service. The headless flows (`install.sh`, the Pi image) stay
for machines without a second device of the member at all.

The settings live in `backup.yaml` of the data directory and change from
the local page's Settings card, from the commands above, or by hand: the
schedule (`every`, `verify_every`, `cleanup_every`; backups at most hourly,
the others at most daily, the scheduler re-arms at once; `verify_for`, how
long one restore test goes on reading, a minute to a day), the retention
policy, the bandwidth caps and each set's own excludes. The update channel
is chosen with `update channel`, kept with the updater's state, and wins
over the service's `--channel` flag from the next check on.
Before every run the agent asks the storage servers what they hold for the
member (`usage`, share bytes under the current encoding) and sets that,
times k/n, against the manifest's allocation: the local page and `backup
list` show "allocation: X of Y GB used", and a run is refused once the
allocation is used up, with the way out in the message. The servers bound
the member with headroom anyway; this is the exact budget on the client
side (RFC "Quota").

The bandwidth caps of the RFC (F8) pace every mesh stream of the device,
opened or accepted, so a backup never takes more than its share of a home
uplink: `backup limit --upload 2000 --download 0` caps what the device
sends at 2000 kB/s and leaves what it receives free. The caps live in
`backup.yaml` as `upload_kbps` and `download_kbps`, apply at once and
survive restarts, and show in `backup list` and on the local page. A token
bucket grants a second's worth of burst after idle time, never more. The
in-process path to the device's own store is never paced.
The agent runs the backup sets in `backup.yaml` of its data directory
(daily by default, two minutes after start first, and on `backup run`),
the restore test weekly (a file saved by an earlier version with the
monthly default it then had moves to weekly on load), the cleanup
weekly, and restores in the background. The restore test and the cleanup
are counted from the last one on record (the local database for the
test, `cleanup.json` in the data directory for the cleanup), so a
restart does not start the week again: the scheduler looks every ten
minutes and runs what is due, and one that did not complete is tried
again a day later; `backup` and `restore` are thin
clients of its API. Every restore test is kept in the local database and
listed on the local page and by `backup list`, and the last one survives
a restart. The heartbeat carries the day of the last backup, the day of
the last passing restore test and how many weeks in a row had a passing
one, which the hub page shows per member: the month the G2 gate measures
reads as "4 weeks in a row" there.
On macOS a service reading Documents, Desktop or Downloads needs Full
Disk Access, and the agent says so: `backup add` probes each folder as
the service and refuses one the system guards, with the setting to
change, and the local page and `backup list` show the same line for a
folder that becomes unreadable later. A OneDrive online-only file on
Windows and an evicted iCloud file on macOS are listed as skipped, "not
on this computer", never pulled down; the local page and `backup list`
count the skipped files by reason, and `restore browse` shows each one's. The change-detection key carries
the file id and change time on Windows too, through a handle per file.
When something is wrong, `redundanet diagnostics` writes a bundle to send
by hand, and the local page has a button for it. It works with the agent
down, from the data directory and the service log, and holds only what
the RFC allows: versions, the manifest revision, the service state, hubs
and peers as counts, the backup sets with each folder as the set's label
plus a hash, the restore tests, the cleanup, warnings and errors by kind
and count, a disk check, and the last log lines with every path, URL and
address replaced. Nothing is uploaded.
Deletion follows the RFC's two phases and its one invariant. The cleanup
job (`backup cleanup`, weekly on its own) reads every root of the member
under the quorum rule, walks the indexes, snapshots and directories on
the grid to the reachable set, lists what every server holds for the
member, and sends a delete token signed by the device for each object
nothing references; it refuses to run when a root or a directory cannot
be read, and refuses to delete more than half of what the grid holds
unless forced or the reachable set is still at least nine tenths as
large as at the last run that completed on the device (a conversion
leaves more than half behind with the set unchanged; the size is kept
in `cleanup.json`). A server tombstones the object only when the owner has
not touched it for 7 days on the server's own clock and the token is
newer than the last touch; within the 30-day window the owner's devices
still read it, `undelete` brings it back, and a new upload clears it;
after the window the shares go and the record stays, so repair never
fills a deleted object in. Pruning a snapshot drops it from the index and
leaves the deletion of what it alone referenced to the next cleanup. Two
checks on the device keep a root from pointing at a deleted object: a
file that comes back after a run away is probed on the servers before its
cached capability is reused, and an object the cache has not confirmed
for six days is probed too; both touch the object on every server. The
other way round, a cleanup brings back an object the roots reference
that a server lists under a tombstone (another device's cleanup sent the
token while a backup run had not published yet), asking each such server
to `undelete` it before it deletes anything, dry runs and refusals
included, and beside a root, a note or a listing that did not read, after
which the run stops with nothing deleted; it counts as missing what the roots reference and no server
lists, when every server answered. The restore test does the same for
the objects of the files it reads back, from where the read found the
shares (`engine.WithReadHealth`, through the context, so a wrapper
around the engine does not hide it), and passes on them. A backup run of six days
or more is followed by a cleanup at once. A
server that finds a member leaving or unlisted notes the time and purges
their shares and roots only once the manifest's `grace_days` have run on
its own clock with the manifest still saying so; a member who reappears
clears the note. The store goes by the grace it has in force, kept in its
index (`grace.go`, `ApplyGrace`): more days are in force at once, fewer
only after the days of the grace in force, and a member is kept for the
grace that was in force when they were noted, when that is the longer.
A storage server that gives a surplus share up marks it as going first
(`Store.Going`) and tells every other device what it holds without it
(`Store.Answer`), and gives up one share at a time (`internal/repair`):
two servers hinted together do not both give up the same share number.
A manifest may set `network.retention_lock: {days: N}`, N from 30 to 365
(`manifest.RetentionLock`; the key in any other shape is a parse error).
A storage server then drops nothing in less than N days, and the whole of
it is in `internal/store` (`lock.go`), so no caller can forget it: the
tombstone window is N days (`PurgeTombstones`), a grace below N is N
(`ApplyMembership`), the week of `surplus.Settled` is N days
(`ListedFor`; the hub asks `surplus.SettledFor` of the manifest), and
`PutRoot` keeps, beside the newest root and the ten versions before it,
the newest root received on each day for N days. `ApplyLock` is told what
the manifest asks at the agent's start, with every revision applied and
at every tick of the maintenance, before anything is dropped: more days
are enforced at once, also for what already waits; fewer, or none, wait
the days in force on the store's own clock from when they were first
asked, in the one-row table `retention`, and a manifest that asks again
for the lock in force ends the wait. `storage status` prints it, and
for a hub that asks the server signs it as a `retention` statement at
its first look of each day, UTC, at its first after a start and at a
look that finds another lock than it signed last (`retentionStatement`
and `onceADay` in `cmd/redundanet`, a look a minute): what `Store.Lock`
holds, with the day the store counts by.
`--trial-day` on `agent` and `hub` (`store.Config.Day`,
`collector.Config.Day`) takes a day to be shorter for all of these and
for the immunity. It is refused on the network built into the binary,
and a store keeps the day it counts by in the same table and does not
open with a shorter one (`store.ErrDay`), so the flag works on a store
made for a trial and on no other.
A k-of-n change is declared in the manifest as `encoding_transition:
{from, to, deadline}` beside the new `encoding`; `validate` refuses a
transition whose `to` is not the encoding and warns once the deadline
has passed. Until the deadline every server accounts shares under the
old encoding at zero, so a member near budget converts without deleting
first; the hub page shows the conversion as a bar, converted of all
objects that are not old copies, with the old encoding's bytes and
whether they count yet, and per member the objects under the old
encoding: still to convert while a device of the member says it has
snapshots left (each reports how many it has converted, of how many,
with its heartbeat, as its last run found; `conversion.json` keeps that
across restarts, so the first run after an update, which counts a
snapshot only once it has walked all of it, does not unsay it), old copies awaiting deletion once every device of
the member that backs up says it has none left or the member has
deleted them, and plainly under the old encoding when no device says.
Each device converts what its
own root references (`backup rebalance`, and on its own while a
transition is declared: ten minutes after the agent starts, fifteen
minutes after a run that did not complete, every six hours after one
that did): fetch, decode, store under the new
encoding, rewrite the directories and the index, publish the root after
each snapshot. The old objects fall to the cleanup. Once every member
has converted, the operators remove the transition.
No address and no path travel in it. The hub's collector keeps the
heartbeats in `census.json`, what it saw day by day in `history.sqlite`
(`history.go`: a row a day for the network and for each storage device,
and what happened; a file of its own, since a write to the placement
table makes the next reading of every share) and the share census in
`placement.sqlite`,
the grid-wide placement table of the RFC's "Health" section: per object
the distinct shares held on servers that are not dead (a server is down
after ten minutes without a heartbeat and still counts; dead after
`repair_after_hours`, 72 by default, and counts no more), the spread over
servers against min(n, servers not dead), surplus, tombstones (an object
is deleted, and out of repair, when most of the servers that hold a share
of it or report a tombstone for its owner and descriptor report one; where
servers disagree on the descriptor, each server has one vote), and
whether it needs repair at once (it had been fully placed) or after the
24-hour quiescence window (it never was). The window runs from the last
change to the object's shares. A node sends its whole list on every new
channel; the hub compares it with the table, so only a share that
appeared or went away counts as a change, and a reconnect of a holder does
not start the window again. Every census carries the node's whole list
of tombstones, over as many frames as it takes; the hub takes the list
when the last frame is in, writing only what changed, and keeps the one
before until then. An object that never had every share, and of which
a server told a share in the last fifteen minutes, is arriving: its
shares are still coming in, as they do for a few seconds at a time while
a backup runs, and it is in no other count (not under-placed, not
unreadable, not in the objects per number of copies or per devices they
can lose) until it has them all or the fifteen minutes have passed. The
computation that is kept ends when the first object arrives no more, as
it does when one grows out of its quiescence window. The page and
`status.json`
carry the counts only: objects per number of copies, under-placed,
unreadable, arriving, due for repair, and per member its under-placed objects and
what it stores, as data (each encoding's share bytes times k over n, the
measure of the allocation beside it) and as shares. Sizes on the page are
in decimal units, what their labels say.
Every minute the hub that schedules repair (the first in manifest order
whose status page is fresh; the others take over when it has been gone
ten minutes) turns each object due into a task signed by its device key:
the missing share numbers, where each goes (a live server with room above
its floor that does not hold it, servers holding nothing of the object
first, at most ceil(n / servers not dead) per server and never more than
the server itself takes from a repair, never a plan that
leaves the object on fewer than k servers), the holders to fetch from,
and an expiry. An object under an encoding the network does not repair
(`Repairs` in `internal/manifest`) is planned nothing, and the log says
how many there are when that number changes. A storage node volunteers as a worker in its heartbeat;
the task goes to one that is not a target when there is one, at most two
tasks at a time each. The worker fetches the descriptor and k shares,
regenerates the missing numbers without the key, checks them against the
signed share roots and stores them; the receiving server checks the task
before it accepts a share from a device that is not the owner's, lets a
repair write pass the owner's cap but never its own floor, and never
crosses a tombstone. The task closes when the share census shows the
object placed, when the worker reports, at its expiry, or at the next tick
when its worker has no channel or one that began after the task was
issued, since the task was handed over on a channel that is gone; after
any of the last three the object waits ten minutes before another task,
twice as long for each task of its own that ended so in the last six
hours and up to three hours (`retryWait`), and it is planned after the
objects none of whose tasks did, so that one object that cannot be
repaired does not keep the workers from the others.

What the hub takes an object to be is the servers' word by a majority
and never one row's (`read` in `placement.go`): the descriptor most of
the servers that hold it report, and under it the k and the n most of
them say, a vote a server and none for a server whose own rows say two
pairs. A row that says another pair, or a share number the pair has no
room for, is left out and the object is counted with the conflicts;
where no majority says one pair the object is not counted as placed.
Where the servers say different sizes for its shares, the size is the
middle one of each server's largest, the lower of two.

A storage server holds what it is given to the manifest in force, in
three rules that are the manifest's own (`Stores`, `Repairs` and
`PerServer` in `internal/manifest`) and that the server asks through its
policy (`Encoder` in `internal/shareproto`, in `put`): an owner's device
stores under the network's encoding or the one a transition retires; a
repair is for those and for an encoding that asks no more of the
network; no object has segments above `object.DefaultSegmentSize`; and a
repair leaves a store with no more share numbers of an object than
placement gives one server (`BeginRepair` in `internal/store`, held
again in `Put.Complete`, so that of repairs that come together no more
end than that). The worker asks the same of a descriptor before it
rebuilds anything (`checkDescriptor` in `internal/repair`), and of its
own store. When no live server has
room for a share the page says "blocked: X short above the floors", which
tells the community to add disk. When a server returns from the dead and
an object has more complete shares than n, the hub hints at the holder
with the most shares; that holder asks the other holders itself and gives
its copy up only once every share number stays complete without it, each
other holder believed for no more numbers than placement gives a server
(`surplus.Releasable`). That bound is counted in servers of the list, so a
holder takes the word only of the storage servers it has seen on the list
for a week without a break (`surplus.Settled`, kept in its store by its
own clock) and does not ask the others: a server new to the list, or back
on it, is believed for nothing until then, however many of them the list
names. The hub weighs a hint by the same rule on its own
table first, on the servers it has itself seen on the list for a week,
trying each holder of each number held twice, and sends one
only when it passes: an object one server holds two numbers of, on a
network of more servers than n, keeps its surplus copy unhinted, and so
does a copy that only a new server duplicates. One
holder is sent at most 16 hints a minute, and an object is hinted, or
weighed again, once an hour; a deleted one is not, since its copies go
with the purge.
Tasks live in `placement.sqlite` with the table, so a hub restart neither
loses nor doubles them. `storage drop`, run on a node as the service user
beside the running agent, removes one share on purpose: the census
reports the loss within seconds and, since the object had been fully
placed, the hub issues a task at once. That is how repair is drilled on
a live network, and `object check CAP` from any device of the owner
prints the storage index and the holders to pick from.
The collector serves the status page, `status.json`, `history.json` and
`metrics` on
`--status`, all four from one status computed at most once in thirty seconds, counted from when it was ready: a request is answered from the last status at once while the next is computed, and waits only when the last is older than two minutes. The collector's loop has the next one computed ten seconds after the hub starts and after every scheduling pass (`warm`), whose reading of the table it shares, so a request finds a status in memory; each answer is kept compressed beside it.
A status, and the repair scheduler's round every minute, classify every object of the placement table. That takes one reading of the table, the usage summed in the same reading, and the result is kept: it is answered again without reading anything while nothing was written to the table, the same servers count, the manifest's encoding and transition are the same, and no object has grown out of its quiescence window. On a table of 150,000 objects that is about a second of a laptop's time when something changed, where it was three for every status, and none when nothing did. `BenchmarkPlacement` in `internal/collector` measures it, and `TestOneReadingSaysWhatTwoSaid` holds the result to what the two readings before it gave.

The table is read off the collector's lock (`placed`). The lock is held to take the counts of what was written and to begin a reading of the table as it is at that moment, on a second connection to the file that only reads (`reading`), and once more to keep what was computed; in between, heartbeats, censuses and the reports of tasks are taken as they come, and the reading does not see what they write. A computation read while something was written is kept under the counts it was read at, so whoever asks next reads the table again; one computation is made at a time. A tick decides on the table as it was when its reading began and on the tasks as they are when it decides, so a task that ended in between has its object left alone until the next tick (`Schedule`). A table kept in memory, as some tests have, has one connection and is read under the lock. `BenchmarkHeartbeatWhileTheTableIsRead` measures the longest a heartbeat waits, `TestAReadingOffTheLockSaysWhatOneUnderItSays` holds the result to the reading under the lock.
It takes nothing from another host and sends the page nowhere.
A hub entry in the manifest names its QUIC relay as `relay: host:port` and,
when its TLS carrier is not on port 443 of the same host, `tcp: host:port`.
`--manifest FILE` runs them from a signed file
instead, trusting the operators that file lists, for tests and for the hub
that serves the repository it is listed in. The agent serves the storage
protocol on the mesh and logs a status snapshot every minute.

```
redundanet status [--json]      # what the running agent sees, through its local API
redundanet open                 # the local page, through a one-time link that logs the browser in
redundanet logs [-n 100]

redundanet service install [--network NAME] [--channel early]  # this binary, as a user service that starts at login
                                                              # (on macOS through a never-replaced launcher copy, so macOS's permissions survive updates)
redundanet launch -- EXECUTABLE ARGS...                        # what that launcher runs: the program, again when it exits
redundanet node install --storage-path DIR [--invite INVITE | --network NAME] [--channel stable|early] [--allow-root-disk] [--no-pair]   # Linux, as root: a storage node laid out, paired and started; with an invite, on the invite's network, and its request sent to that network's hub
redundanet node init [--from-phrase]            # a node with no other device of its member: its identity made on the node (the phrase shown once, or typed), the request made, the service started
redundanet node status | uninstall
redundanet node reset [--wipe-store] [--no-pair] [--yes]   # the node back to before its identity, then a new pairing code
redundanet reset [--wipe-store] [--channel stable|early] [--yes]   # a laptop back to before its identity; the program and the service stay
redundanet service status | uninstall

redundanet update check | apply | status [--channel early]
redundanet release keygen --key release.key                 # maintainer, once, offline
redundanet release sign --key release.key --index releases/index.yaml
redundanet release cosign --key release.key --index releases/index.yaml   # one more release key's signature
redundanet release verify --index releases/index.yaml       # as a build checks it; status 3 for good and too few
```

The agent serves its API and page on `127.0.0.1:4470` (`--api`), never on
the LAN; a headless node is reached over an SSH tunnel. The CLI finds the
address and the token in the data directory (`api.addr`, `api.token`,
mode 0600); it asks the program at that address to prove it holds the
token (`GET /api/prove`), sends nothing when it cannot, and signs each
request with the token instead of sending it (`internal/api/proof.go`). A
browser gets in only through `redundanet open`, whose link works once and
for two minutes, sets a session cookie and leads to the session's own
address, `/s/<key>/`: the cookie's path is that prefix, so the browser
sends it to no other port's pages, and a request is the session's only
with the cookie and the key both (`keyed` in `auth.go`; the page's links
are relative so they stay under it); every
form on the page carries a CSRF token, the API refuses any request whose
Host is not loopback and any change whose Origin is not the page, and no
GET changes anything. These are the guards the RFC's Browser safety
section lists.

Self-update needs a release version and the release keys. The keys, and
how many of them must have signed an index (`ReleaseKeys`,
`ReleaseQuorum`: one and one today), are
written in `internal/version`; the version is set by
`scripts/build-agent.sh` when a release is built, and a plain build is
`dev`, which never updates itself and says so. The running
agent checks the signed index hourly and on start. When a newer release
fits its channel, or the manifest's `min_version` requires one, it
downloads the asset, checks its hash and size, closes its own endpoint,
starts the candidate as `agent --probation` on the same identity, and waits
up to two minutes for the candidate to report that the hubs answered and
the peers the agent had came back. The hubs: every one, or after thirty
seconds one of them, so that a hub that is down does not keep every
device of a network with two hubs from an update (`hubsBack`). The
peers: all of them, or after thirty seconds
at least half of all and at least half of the storage devices among them,
so a laptop that went to sleep meanwhile does not fail the update and no
single storage device decides it, unless it is the only one the agent had
a session with (`peersBack` in
`cmd/redundanet`; the hub's probation applies the same rule to its
connected devices). Only then is the new binary renamed
into place, the old one kept beside it as `redundanet.old`, and the agent
exits so the service starts the new version. While the endpoint is
closed the jobs start nothing, and a backup run, restore test or cleanup
that fails in that time is set aside (`jobs.Runner.HandingOver`): it is
not recorded, no statement is signed of it, and it runs again in the new
version, or in this one at its next time. A candidate that fails is
recorded and the agent restarts its endpoint and carries on. What happens
next depends on how it failed: a candidate that exited by itself
(`update.ErrCandidateExited`) waits for `update retry`; one that ran out of
time is tried again after `RetryAfter` (agent 6 h then 24 h, hub 24 h
twice) and waits for `update retry` after one failure more than that; a
probation whose context was cancelled, the service stopping, is not
recorded. The state file keeps `failed` as the map of reasons older
binaries read, with time, attempts and the next attempt in `failed_info`
beside it. A failed version the manifest's `min_version` requires (the
running version is below it, the failed one is not) is tried once more for
each manifest revision, whatever its wait (`Updater.required`); the attempt
is counted before it runs.
The release key rotates only through records in the index signed by the
key being retired, so a binary that embeds an old key still verifies a
newer index; nothing in the manifest can name a release. A build that
carries several release keys counts the signatures of `index.sig` against
those and has no rotation records: its keys change with a release
(`releases/README.md`).

What the membership rules do, in the words of the RFC: a manifest takes
effect only with a valid operator signature and a revision above the last
applied; the operators list changes only through a manifest the current
keys signed; a signature older than `signature_max_age_days` keeps the
node working for devices it has already admitted and refuses new ones
until an operator re-signs; a revocation is applied at once, persisted, and
survives every later manifest.

With several hubs, a session asks them in the manifest's order, one at a
time (`session.ask`): a hub that says the peer is not with it has had its
turn and the next is asked at once; so has a hub that said the peer is
with it when nothing connected through it for fifteen seconds; when every
hub had its turn the round begins again with the first. What a hub that
has the peer said stands when another says it has not.

How a session comes up: the agent asks a hub for the peer's candidates; the
device the hub names dials through the relay at once, both punch the
candidates, and the dialer opens a second, direct connection on the first
address that answers, ranked LAN, global IPv6, public IPv4. A punch
carries a random number per run, an open is answered with an ack that
echoes it, and only an ack with a number of this session's last two runs
(30 s) confirms the address it came from; a session keeps at most 32
confirmed addresses and drops one whose direct dial fails. A session that
has no direct connection after twenty seconds, on the side that dials,
starts a port search when the routers allow one (`transport/seek.go`,
the RFC's "Searching for the port"): between two routers that count, one
device opens ports and measures which of its own each packet left from
(`open`, `Endpoint.reading`), and the other reads its counter and aims
(`fire`), or writes to all of them when its router picks out of a band
(`try`). A device whose packets reach its router out of order when they
leave together (`burstInOrder`, wireless links mostly) writes them 30 ms
apart. A run during which the router gave ports to something else is
named with how many (`Opening.Over`, 8 at most), and the device that aims
moves its aim up by the likely number, one more and one fewer in turn
(`strays`). The public ports a device was seen at are kept as up to four
ranges more than 1,024 ports apart (`portBand`): a router that picks out
of a few narrow ranges far from each other counts as one with a band as
wide as the ranges together, and each range is searched. Some routers
hand a household a block of ports (128 on the live network) and another
one when that is used up, so a device behind a router that picks asks
from five new sockets where it picks at that moment (`Endpoint.seenNow`),
names that first, and writes to no more of the peer's ports than it named
there, in an order spread over all of them (`spread`). When those five
ports are in one block of 128 that begins at a multiple of 128, or spread
over one of 256 or 512 that does, the device names the block and no
margin around it and writes a sixteenth fewer packets than the block has
ports (`blockAround`); toward a peer whose router counts it names nothing
else, since the ranges it was seen in before are of no use there. The side that
opens toward a band reads its counter every 64 packets, and again when
the last reading got no answer. Toward a peer
with one public port, a device behind a router that counts names the
ports around its last marks and then every port from the lowest it was
seen at up to where the counter stands, and the ports it was seen at
above the counter when that has come round, 1,024 ports in all at most
(`session.spans`). The hub writes
to a device from one goroutine per device, with a bounded control queue
(64 frames) and a ten-second write deadline: a full queue or a late write
closes that device's connection, and `Server.Send` never waits. The candidates
are a peer's own claim passed on by the hub, so both the hub and the device
keep only literal addresses with a port, no name to look up, and a bounded
number (`wire.Addrs`, 32 announced). New streams take
the direct connection while it lives and the relay otherwise; a connection
that dies takes its streams with it, and the request layer retries. There
is no QUIC path migration: quic-go cannot migrate off a dead path (see the
G0 record), and the RFC only asks for a resume within seconds.

## Build and test

```
cd agent
go test -race ./...
go build ./cmd/redundanet
```

`deploy/hub/` holds the systemd unit and the install runbook for the hub on
hub-hetzner; `deploy/node/` the unit, installer and runbook for a storage node.

Go 1.27 or later, no cgo. `.github/workflows/agent.yml` runs the tests on
Linux, macOS and Windows and cross-compiles every target; a tag `agent/vX.Y.Z`,
or `agent/vX.Y.Z-alpha.N` for a pre-release, builds a draft release with
checksums (`agent-release.yml`). The Windows binary carries a version
resource (product name and version in its properties) generated at release
time from `cmd/redundanet/versioninfo.json`. The workflow signs the Windows
binary through SignPath Foundation and signs and notarizes the macOS
binaries with a Developer ID as soon as the secrets its header names exist;
until then those jobs are skipped and the binaries ship unsigned.

## Identity commands

```
redundanet setup [--storage] [--channel early] [--print]
    The device you sit at, step by step and again any time: binary where
    the agent can update it, identity (new, from the phrase, or paired),
    the manifest and whether the member is listed, the service, the join
    form filled in while not listed, the page.
redundanet join-request [--print]
    The join form on the website, filled in from this device: member key
    and the storage node it paired, or, for a listed member, the form's
    "add a storage node" mode with the node's certificate as proof. Nothing
    is sent; the member reviews.

redundanet identity init [--storage] [--passphrase] [--from-phrase]
    New member on this device: shows the phrase, checks three words, writes
    the identity file (device key, member secret, certificate). With
    --from-phrase an existing member types the phrase instead, and the
    device gets a certificate of its own.

redundanet identity show [--certificate]
    --certificate prints this device's certificate as one line, the proof a
    listed member's storage device request carries.
redundanet identity verify-certificate [--network NAME] FILE|-
    Checks a certificate in that form and prints what it certifies as JSON;
    the join workflow runs it on a storage device request.
redundanet identity check
    Types the phrase and says whether it is the one this device was
    certified under; nothing is written. The check to run after writing
    the phrase down, and whenever in doubt.
redundanet identity pair [--wait 10m]
    The new device's side of pairing: makes its device key, shows a
    one-time code and waits. Nothing is typed here but the command.
redundanet device pair [--storage]
    The existing device's side: asks for the code, then the phrase (a code
    given as an argument works too, with a note that other users of the
    machine can read it there); reaches the new device
    through the code, certifies its key and hands over the identity and
    the network descriptor, sealed under the code. The phrase never moves.
    The new device (key, host name, roles) goes on record in devices.yaml,
    for the join request.
    Member key, its ten-group display code, device key, roles.

redundanet identity device-key            (on a headless node)
redundanet identity certify --device KEY [--storage] > file   (where the phrase is typed)
redundanet identity accept-certificate file   (back on the node)
    The headless flow of the RFC: the node makes its own key, the member
    certifies it on a laptop, the certificate travels back as a file. The
    phrase never reaches the node; the file carries the member secret and is
    deleted after acceptance.
```

The identity file lives in the platform's user config directory under
`redundanet/` (`--data-dir` or `REDUNDANET_DATA_DIR` override it). With
`--passphrase` it is sealed with XChaCha20-Poly1305 under an Argon2id key;
without, as on a headless node, the file mode is its protection, as the RFC
says. OS keystores come later and change only that file.

## Operator commands

```
redundanet operator init --key operator.key
    Makes the offline operator key and prints the public half for the
    manifest's operators list.

redundanet validate --manifest manifests/manifest.yaml
    Parses the v3 half of the manifest (v2 keys are set aside, anything else
    unknown is an error), applies the RFC's rules, prints errors, warnings
    and the allocation per member; exits 1 on errors.

redundanet manifest sign --key operator.key --manifest manifests/manifest.yaml
    Validates, then writes manifests/manifest.sig, the operator's
    signature over the network, the revision, the time and the file's
    hash. Nodes apply only a signed manifest. It is a manifest's first
    signature and does not write over other operators' signatures of it.

redundanet manifest cosign --key operator.key --manifest manifests/manifest.yaml
    Adds this operator's signature over the same record, for a network
    whose manifest sets network.operator_quorum. The manifest on disk must
    be the one the file signs and every signature in it must verify.

redundanet manifest verify --manifest ... [--sig ...] [--base FILE | --trust KEY,... [--quorum N]]
    Checks the signatures against the file. With --base, the manifest in
    force that this revision replaces, it counts them as a device does:
    against that manifest's operators and its quorum. Without --base or
    --trust it uses the operators listed in the manifest itself, which
    proves consistency, not authenticity; agents pin the keys from the
    network descriptor they joined with. Exit status 3: good signatures,
    fewer than asked.

sudo redundanet3 migrate-node [--dry-run] [--force] [--rollback]
    On a node that runs the agent beside what is left of the RedundaNet 2 stack:
    retires the stack. Refuses while the folder backup-sync pushed to the
    old grid is not held by a native set with a complete run and a passed
    restore test on this device, or while no hub is connected; --force
    overrides, and the plan names what is lost. The plan lists the stack's
    containers by service (asked of Docker itself, since compose does not
    see a service whose profile is off) and every profile the compose file
    defines. Then one `docker compose down` through the installed compose
    file, its override and .env, with every profile named, so the Tahoe
    services go too, every container at once and tinc last by its
    dependencies; a container that survives puts the stack back and fails
    the command, since it would run on tinc's dead network namespace.
    Then a marker in the data directory. The compose files, the .env and
    the Tahoe share directories stay on disk until the member deletes
    them. --rollback is `compose up -d
    --force-recreate` naming every service the marker recorded, tinc
    first by its dependencies, and removes the marker: the stack is never
    restarted one container at a time. The agent is untouched throughout.

A device revocation takes the direct path first, the RFC's "Losing a
device": the agent applies the member's signed record, delivers it to every
storage server over the storage protocol (`revoke`) and to every hub over
the channel; a hub keeps it, sends it to every connected device at once and
to each device that connects later, so a server that was offline learns it
on its next connection. A hub then holds every channel it has to its policy
again and closes the channel of a device it no longer admits
(`Server.Recheck` in `internal/hub`), and does the same when it applies a
new manifest, as a device does for its sessions (`Endpoint.Recheck`): a
revoked device, a seat among them, does not keep a channel it made before. `membership.AddRevocation` keeps one record per
certificate (member, device, serial; the earliest date wins), only for a
member the manifest lists as active or leaving, at most 256 per member; a
record of a member not listed waits in memory (at most 64) for a manifest
that lists it, and a hub passes on only a record that changed its list. The manifest carries it for good: the operator
appends the printed record under `revocations:` (member key, device key,
serial, revoked_at, signature), raises the revision and signs; `validate`
checks every record's signature against the member's key and warns when
one names a listed storage device.
```

## Encodings, fixed here

- Keys and device IDs: 32 bytes as 52 lowercase base32 characters.
- Signed records: deterministic CBOR (RFC 8949 core), signature by Ed25519
  over `"redundanet/3/<domain>\0" || record`, one domain per record kind.
- Protocol messages (channel frames, share messages): the same CBOR, but
  a receiver skips fields it does not know, so devices and hubs may run
  different versions; signed records stay strict.
- Key derivation: HKDF-SHA256 from the seed with the labels in
  `internal/identity/member.go`; the test `TestKnownAnswers` pins them.
- Display code: ten groups of four base32 characters of a hash of the key.
- `manifest.sig`: YAML with network, revision, issued_at, sha256 of the
  file, the operator key and a base64 Ed25519 signature over the
  deterministic CBOR of the first four, under the domain `manifest`.
- Invites and confirmations: deterministic CBOR records signed by the
  inviter's device under the domains `invite` and `invite-confirmation`; the
  manifest keeps the nonce, the expiry and both signatures in `vouched_by`.
- Statements: a deterministic CBOR record signed by a device under the
  domain that is its kind's name: `backup`, `restore-test`, `scrub`,
  `share-inventory`, `retention`. It travels as
  `{kind, body, signature, certificate}`: the body is the bytes that were
  signed, the certificate the device's, signed by its member. Every body
  begins with `v` (1), `network`, `member`, `device`, `seq` (one higher
  with each statement of the kind from the device) and `at`. A `backup`,
  one for each run of a backup set, adds `started` (the moment the run's
  snapshot is known by), `sets` (the device's backup sets), `oldest`
  (the oldest of the sets' last runs that ended well, absent while a
  set has none), `files`, `bytes`, `uploaded` and `skipped` of the run's
  snapshot, and `partial` or `failed` when the run did not end well: a
  partial run published what it had stored, a failed one ended in an
  error and its counts are zero. It names no set. A restore
  test adds `snapshot_at`, `sets`, `sets_tested`, `files`, `bytes`,
  `sampled`, `read`, `read_bytes`, `compared`, `failed`, and, from a test
  that walks through the data, `cycle_since`, `cycle_files`,
  `cycle_bytes` and `cycle_days`: since when the walk runs, which is when
  the test that began it began and never later than `at`, what was read
  back since then, and the days a walk is meant to take. From a walking
  test `files` and `bytes` are what the walk goes through, the files
  stored as objects of their own; from a test of a sample they are the
  snapshot's. A `scrub` adds `day` (as `2026-12-06`, UTC), `shares` and
  `bytes` held when the day was closed, `checked`, `failed` and
  `unreadable`, and `all_since` unless a share was never checked. A
  `share-inventory` adds `day`, `generation` (of the share list, as the
  share census counts it) and `owners`, in the order of their keys:
  `member`, `shares`, `bytes` and `list`, the SHA-256 over the member's
  shares in the order of storage index and share number, each as the 16
  bytes of the index, one byte of the number and the 32 bytes of the
  descriptor hash. A `retention`, which a storage device signs once a
  day and after a start, adds `days` (what its store enforces, 0 for no
  lock), `since` (absent on a store that never had a lock), `next_at`
  while a weaker lock waits (when it comes into force) with `next_days`
  (absent when that lock is none at all), and `day_seconds`, how long
  the store takes a day to be: 86400, except on a device started with
  `--trial-day`, whose days nobody reads as days. It is the store's own
  word (`Store.Lock`), never what the manifest asks. Times are whole
  seconds. A reader takes
  a version it knows and no field beyond it; `TestKnownAnswers`,
  `TestKnownAnswersOfABackup`, `TestKnownAnswersOfAStorageDevice` and
  `TestKnownAnswersOfARetention` in
  `internal/statement` pin the bytes and the signatures. On the channel a
  hub names the kinds it takes in its welcome, each with the highest
  `seq` it holds from the device; frame 16 carries a statement to such a
  hub and frame 17 the hub's acknowledgement.
- Evidence report: a deterministic CBOR record a hub signs with its key
  under the domain `evidence-report`, for one calendar month, UTC: `v`
  (1, or 2 for one member's), `network`, `hub`, `member` (in version 2
  and in no other: whose the record is), `from`, `to`, `made`,
  `recorded` (since when
  the hub kept its daily records, absent when that is before the month),
  and seven lists, each in a fixed order with nothing twice. In version
  2 every row is the member's: `placement`, `deletions` and `devices`
  name no other member, a run in `missing` is of a device the record
  lists, and `statements` has backup runs and restore tests alone, since
  a scrub, an inventory and a retention are what a storage device says
  of what it holds for every member. A record of version 1 has no `member`, not even an empty one.
  `revisions`, by number: `revision`, `sha256` of the manifest file and
  `since`, when the hub began to serve it; absent where the hub did not
  note the time, and a reader then goes by when the revision was signed,
  which its signature file says. `statements`, by kind, device
  and number: `kind`, `device`, `seq`, `sha256` of the statement as the
  device sent it, `received`, and for an inventory `compared` (`agrees`,
  `differs`, `not compared` or `waiting`) with `differing`, the members
  the hub's table held something else for. `missing`, runs of numbers
  the hub did not have in the month, between the last it had before and
  the last it had in it: `kind`, `device`, `first`, `last`. `placement`, by
  member: `member`, `objects`, `placed`, `under_placed`, `unreadable`,
  `bytes` before coding. `repairs`: `ordered`, `done`, `failed`.
  `deletions`, by member: `member`, `objects`. `devices`, by key:
  `device`, `member`, `roles`, `days` heard and `version`. Times are
  whole seconds. The file is a tar archive: `report.cbor`, `report.sig`
  (the signature in base64, one line),
  `revisions/NUMBER/manifest.yaml` and `manifest.sig` for each revision
  listed, and `statements/KIND/DEVICE-NUMBER.cbor` for each statement
  listed, and nothing else. A reader takes a version it knows and no
  field beyond it; `TestKnownAnswer` and
  `TestKnownAnswerOfAMembersReport` in `internal/report` pin the bytes
  and the signature of each version.
- TLS: 1.3 only, ALPN `redundanet/1`, no resumption, a self-signed Ed25519
  leaf with the device certificate in a critical extension under the
  project's OID 1.3.6.1.4.1.67508.1.1 (IANA private enterprise number
  67508, arc .1 for RedundaNet 3, .1.1 for this extension). Only that arc
  is read (`tls.go`).

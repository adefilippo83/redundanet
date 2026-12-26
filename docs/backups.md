# Backups and restores

The agent does the work; `backup` and `restore` ask it through the local API, so the service must be running. On a laptop the command is `redundanet`; on a storage node it is `sudo redundanet3`, the copy root owns, which finds the node's data directory on its own.

A storage node backs up only when it holds its member's key: one set up with `sudo redundanet3 node init` or paired with `--storage --with-key` (`sudo redundanet3 status` says which kind a node is). A node paired with `--storage` alone holds no key and has nothing to encrypt a file with: `backup` and `restore` on it answer that this is done on a computer of yours, and the one command of this page it takes is `backup limit` ([install.md](install.md#a-node-paired-without-your-key)). A node that gave its key up backs up nothing more; what it backed up before is listed and restored on your computers.

**On a storage node** the agent is the service user `redundanet3`, confined by its unit, and that decides what it can reach:

- It backs up a folder that `redundanet3` can read and that is not under `/home`, `/root` or `/run/user`, which the service does not see. A folder there is refused with "is not a directory", one the user cannot read with "the service cannot read this folder". Keep what the node backs up somewhere like `/srv` or on a data disk, readable by everyone or by `redundanet3`.
- It restores only into its own data directory: `--to /var/lib/redundanet3/restored`, for example, from where root moves the files. Any other destination fails with "read-only file system". Do not restore to `/tmp`: the service has a `/tmp` of its own, the restore reports done, and the files are not in yours.

## Backup sets

A backup set is a name and one or more folders:

```bash
redundanet backup add NAME FOLDER [FOLDER...] [--exclude a,b]
redundanet backup list
redundanet backup remove NAME
```

A set's name cannot begin with `s3:`: such names are the buckets of the S3 interface ([s3.md](s3.md)), whose snapshots a backup's retention leaves alone: a bucket's own history keeps and drops them. A set that was given such a name before is still backed up, the agent's log says so at each start, and none of its snapshots is dropped any more: remove it and add it under another name.

`--exclude` adds base-name globs or relative path prefixes beside the defaults. The defaults are caches, the systems' own folders and the cloud providers' databases, on every platform at once: `.DS_Store`, `.Trash`, `.Trashes`, `Library/Caches`, `.Spotlight-V100`, `.fseventsd`, `.TemporaryItems`, `.DocumentRevisions-V100`, `Thumbs.db`, `desktop.ini`, `$RECYCLE.BIN`, `System Volume Information`, `pagefile.sys`, `hiberfil.sys`, `swapfile.sys`, `~$*`, `AppData/Local/Temp`, `AppData/Local/Microsoft/Windows/INetCache`, `.cache`, `.dropbox.cache`, `*.partial`, `*.crdownload`.

On macOS, `backup add` probes each folder as the service and refuses one the system guards (Documents, Desktop, Downloads) until the agent has Full Disk Access; it names the setting to change. A folder that becomes unreadable later shows the same line in `backup list` and on the local page.

## Schedule

Each set runs daily, the first time two minutes after the agent starts. `redundanet backup run [NAME]` starts a run now; `backup list` follows it, with how far it is and the time left. The interval is `every` in `backup.yaml` ([configuration.md](configuration.md)). One run at a time.

## Settings

The local page has a Settings card, and every setting has a command:

```
redundanet backup schedule --every 24h --verify-every 168h --verify-for 10m --cleanup-every 168h
redundanet backup retention --days 7 --daily 30 --weekly 12 --monthly 12
redundanet backup exclude NAME --exclude "*.iso,cache/"
redundanet backup limit --upload 2000 --download 0
redundanet update channel stable
```

Backups run at most hourly, restore tests and cleanups at most daily; a changed schedule takes effect at once. `--verify-for` is how long one restore test goes on reading ([Restore tests](#restore-tests)). Retention keeps everything for the first days, then one snapshot a day, a week, a month. Excludes are base-name globs or relative prefixes beside the defaults, per set. The channel choice is kept on the device and wins over the way the service was installed.

## Your allocation

Before every run the agent asks the storage servers what they hold for you and compares it, as the data it stands for, with the allocation the manifest gives you. The local page and `backup list` show "allocation: X of Y GB used". When the allocation is used up a run is refused and says so: prune snapshots with a shorter retention, or ask the operator for a larger allocation. The servers enforce a bound with headroom as well; this is the exact budget on your side. A server's answer counts for at most what the manifest lets that server hold for you, so one server that reports too much cannot use up your allocation by itself, unless it is a large part of the whole network's storage.

## Bandwidth

The agent can cap what the device sends and receives over the mesh, in kilobytes per second, so a backup never takes more than its share of a home connection:

```
redundanet backup limit --upload 2000 --download 0
```

The caps are the device's, for everything it carries, the shares it stores and repairs for other members included. On a storage node that holds no key they are set with `sudo redundanet3 backup limit` and kept in the same two lines of `backup.yaml`; that node's page has no form for them.

Caps apply at once, survive restarts, and show in `backup list` and on the local page; 0 means no cap. A short burst after idle time is allowed, one second's worth. Restores, restore tests and repair traffic are paced too, since the cap is on the device's mesh streams, not on the backup job.

## What a run does

The agent walks the folders, honouring the excludes. A file it has seen (same path, size, modification time, change time and file id) costs nothing; a changed or new file is hashed, and content the member already stored on any device costs no upload. Whether it is stored is not taken on a server's word: a server must produce the object's descriptor, signed by one of the member's devices, and each server is believed for no more shares than placement gives one server; where that does not add up to enough shares, the file is uploaded. Each run also re-hashes a rolling share of unchanged files, so a file that defeats every timestamp is still caught. And each run asks the storage servers again about the unchanged files of its set that they have not answered for in two weeks, a fourteenth of the files the set's last snapshot holds in each run and never more than 20,000, eight questions at a time: a file whose object has fewer shares left than a restore needs is hashed and uploaded again. That is concluded with a storage server away, as long as no more are away than the encoding spares shares (one on a 2-of-3 network, two on a 2-of-4 network with four servers or more); with more away, nothing is concluded and the file is asked about in the next run. A storage server that has been out of reach for a while is counted as away without being waited for, in these questions and in an upload, and is asked again as soon as it is connected. The agent's log says at the end of each run how many objects it asked the servers about and how long the run took (`asked` and `took` on the line `backup published`). Every object is encrypted on the device, erasure coded and sent as shares to storage servers across members. The run ends by publishing a signed root that names the new snapshot. It starts by reading the device's current root, and it does not start on an unsure reading: when too few storage servers answer to be certain of the newest root, or when they return an older root than the device itself last confirmed, the run stops with that reason and the next one tries again. Building on an older root would publish a snapshot list without the snapshots made since. The weekly cleanup applies the same rule.

A run deals with several files at the same time: up to eight, and no more than 32 MiB of them together, so many small files go to the storage servers side by side and a file larger than that goes alone. The folders are still walked one at a time and in their order, a file the last snapshot holds still costs nothing, and the snapshot a run publishes is the one it would publish with one file after the other. Files with the same content met side by side are stored once, and a folder's listing is stored as soon as everything in the folder is done with.

A run that is interrupted still publishes what it had as a partial snapshot, marked as such, and continues next time. The files it was sending when it was stopped are listed in that snapshot as interrupted, with the ones it had not reached.

A run reads the list of this device's snapshots from the storage servers when it begins, and adds its snapshot at the end to the list as it is then, so what was published meanwhile stays ([Encoding changes](#encoding-changes)). It stores nothing and says why, and the next run tries again, when too few storage servers answered to be sure of the list, when they returned an older one than this device last confirmed, and when this device's root on the servers is there and does not open.

A folder is stored as a listing of what is directly in it, and a listing has room for 16 million items. The run reads each listing back before it stores it, and lists a folder whose listing does not read back as skipped, so a snapshot does not name a folder that a restore could not open. The listing is one object, so a change to one file in such a folder sends the whole listing again, about 200 bytes for each item in it; subfolders keep that small.

A hub can ask a device for a signed statement of each run of a backup set. The hub says so when the device connects, and only then does the device sign one after each run and send it: when the run began and ended, how many files and bytes its snapshot holds, how many bytes the run had to send and how many files it skipped, and how it ended: well, part way with a partial snapshot, or in an error. A run that ended in an error is signed too, and its statement says nothing of a snapshot. Each statement also says how many backup sets the device has and since when every one of them has a backup that ended well, or nothing of that while one of them has none. It carries no path, no file or folder name and no reason a file was skipped, and it does not name its set: a device with several sets signs one statement for each run, and they are not told apart. The time the run began is the time its snapshot is listed under, which is also what the statement of a restore test gives for the snapshot it read from. The statement is signed, kept and sent as the one of a restore test is ([Restore tests](#restore-tests)). The community's hub does not ask, and a device nobody asked signs nothing.

## Progress of a run

Before it stores anything, a run counts: it walks the set once, reading names, sizes and its own record of the files it has seen, and no file's contents. The page says `Counting files` meanwhile. The count takes seconds on most folders and a few minutes on a very large one. A count that takes more than ten minutes, as on a folder that sits on a slow network share, is given up and the run goes on without it.

After the count, the local page and `redundanet backup list` say how far the run is:

- the percentage, which on the page is also the bar;
- the bytes dealt with, of the bytes of the new and changed files, when there are any;
- the files checked, of the files in the set, which run a few ahead of the files stored while several are being sent;
- the time left, once the run has been at work for half a minute.

The percentage follows the work of the run and not the bytes on disk, because a daily run over a large folder would otherwise show 99% at once and stay there for as long as its one new file takes. Everything a run does is weighed by about the time it takes: looking at an unchanged file weighs next to nothing, asking the storage servers about a file whose turn it is weighs more, reading a file again in the rolling re-hash weighs a small part of its bytes, and a new or changed file weighs its bytes and a fixed part for every object it is stored as, so that a thousand small files do not pass as nothing beside one large file. The bar moves while a large file is being sent, megabyte by megabyte, and not only once it is stored. It never goes back, and it stays under 100% until the root is published. Content that is stored already is dealt with at once, so the bar can jump forward.

The time left is an estimate from the pace of the last part of the run (its last quarter, at least two minutes and at most thirty). It is worded to the minute under an hour and to five minutes above, and it is not shown while nothing moves.

The count is taken before the run, and folders change while a run goes on. A file that has to be stored after all, because the storage servers lost its object, is added to the bytes shown when the run finds it. A run whose count was given up or interrupted shows the files checked and the bytes sent, and a bar that only says the run is going. Progress is not reported to the hub, and the status page does not show it.

## Skipped files

A file that cannot be read (locked, permission denied, vanished mid-read) is skipped, counted, listed with the reason and retried next run; it never fails the snapshot. Cloud placeholders are skipped and counted, never pulled down: OneDrive online-only files on Windows and evicted iCloud Drive files on macOS are listed as "not on this computer". Devices, sockets and FIFOs are skipped too. Symlinks are stored as their target text and never followed. `backup list` counts skipped files by reason, the local page shows the same, and `restore browse` shows each one's reason.

## Snapshots and retention

Every complete run is a snapshot of the set. Retention keeps everything for 7 days, one per day for 30 days, one per week for 12 weeks and one per month for 12 months. A partial snapshot is kept like any other until a complete one of the same set and day exists. The policy is set on the Settings card of the local page or with `redundanet backup retention`, and kept in `backup.yaml` under `retention`. Pruning drops a snapshot from the index; the objects only it referenced go with the next cleanup.

## Restores

From any device of the member, including a fresh one certified from the phrase:

```bash
redundanet restore list                                   # every device's snapshots, from the servers' roots
redundanet restore browse DEVICE SNAPSHOT [PATH]          # a directory listing, fetching only what is asked
redundanet restore start DEVICE SNAPSHOT [PATH] --to DIR [--overwrite]
redundanet restore status
```

A restore runs in the background. Files are written under temporary names and renamed when complete, with modification time and permission bits set after the data; ownership and the set-user-ID, set-group-ID and sticky bits are not restored. The temporary name is the file's own with `.rn3-restoring` after it. A name with no room for that, which on most disks is one longer than 241 bytes, is written under a short name of its own in the same folder (`.rn3-`, 24 hexadecimal digits made from the name, then `.rn3-restoring`) and given its own name when it is whole.

A restore reads several files at the same time, as a backup run sends them: up to eight, and no more than 32 MiB of them together, so a folder of small files comes back side by side and a file larger than that is read alone. The folders of a snapshot's top, which are the folders of the backup set, are restored one after the other, each with its files side by side. What is written is what one file after the other gave: the same files under the same names, a folder's modification time set after everything in it is written, and the exceptions listed in the order of the snapshot. Two files of a folder whose names are one name to the target's disk, as two that differ only in how an accent is written are on a Mac, are both restored: the one that comes second to the name is written beside the other with `.restored` added to its name, listed as an exception. An agent that stops in the middle of a restore leaves the files it was writing under their temporary names, up to eight of them where it left one; a restore of the same files to the same folder writes over those.

Nothing is written outside the folder given: an entry whose name would lead out of it (a `..`, or a separator in a name below the top) is not restored and is listed as an exception, and a symlink in the restored tree is recreated as a link but never written through. Without `--overwrite`, a file that exists is left alone and the restored copy is written beside it with `.restored` added to its name, listed as an exception. A name with no room for `.restored` after it cannot be written beside the file that is there: that entry is an exception that says the name is too long, and the file that is there stays as it is. A file that came to a name while the restore was writing the entry for it is not written over, with or without `--overwrite`: the entry is written beside it in the same way. Names the target cannot hold (invalid UTF-8 on Windows, reserved names, forbidden characters) are mapped to an escaped form and each one is reported; a restore ends "complete with exceptions" when something could not be restored as it was, and `restore status` lists each exception. Restores read any k shares of each object and verify them before writing. A storage server that is off does not hold a restore, a listing or a backup up: a device that has had no connection to a server for 45 seconds gives each request to it two seconds, then goes on with the others, and the list says how many servers answered. A server it was connected to until a moment ago, as after the laptop wakes, still gets the full wait of 30 seconds. The shares a file is decoded from are asked for side by side, each in one request. A server that takes such a request and then sends nothing for 30 seconds is given up for that file and another server's share is read in its place. A read whose servers stopped answering part way, as when the connection drops for a moment, asks once more from where it was before it fails.

A restore and a restore test then wait for the servers. A file whose read failed because servers gave no answer, or were not asked for being out of reach, is read again from its beginning after 30 seconds, then after 2 minutes, then after 5, and so is a folder's listing: a laptop that slept in the middle of a restore, or a network that went away for some minutes, costs the restore that time and no file. Once one read has used all three waits, the restore waits for nothing more: each file after it that the servers give no answer for is an exception at its first failure, so servers that stay away do not stretch a restore by hours. A read that the servers did answer, to say the object is not there, is not tried again. A listing opened from the local page or by `restore browse` is read once.

Every request to a storage server has a bound. A question, a root, a delete and the opening of a store are given up after 30 seconds without an answer, and the listing of a member's objects after five minutes. A store is given up when the server has taken none of its bytes for two minutes, or has said nothing for two minutes once the share was sent whole: the bound is on a server that takes nothing, not on the time a share needs, so a slow link is not cut.

A server that had a request's whole time and gave no answer is remembered for a minute. While the device still has a connection to it, each request to it gets two seconds in place of 30, and a backup offers it no share; its first answer ends that. Without a connection the wait is the one described above.

## Restore tests

Every week the agent reads files back from the storage servers into a scratch location, verifies each against its capability, and compares what it read with sources that have not changed since. `redundanet backup verify` asks for a test now. `backup list` shows the last verified restore, every test kept, and how many weeks in a row have passed; the status page shows the streak per member. The test never asks for the phrase.

A device that has buckets of the S3 interface reads those back in the same test, in a pass of its own on a quarter of the test's time ([s3.md](s3.md), "Allocation, restore tests, cleanup"). The objects it read are counted with the files in the test's figures, in `backup list`, on the local page and in a statement a hub asked for; one that did not come back is listed by its bucket and key, on the device only. A device with buckets and no backup set is tested by that pass alone.

The test walks through the data: each one reads the files that no test read back for longest, from the newest snapshot of every backup set, and the device notes each file it read, with the time the test began. So test after test goes through everything the sets hold, and then begins again. One test reads at least 20 files, and goes on until it has read its part of a walk through everything in 90 days (about a thirteenth of the data when tests are weekly) or until its time is up, 10 minutes unless `backup schedule --verify-for` says otherwise, from one minute to a day. A test reads several files at the same time, as a restore does: up to eight, and no more than 32 MiB of them together. The time is looked at before a file is begun, so the files being read when it is up are read to their end and none is begun after it, and no file is begun beyond the test's part of the walk while the files being read may still make it. On a fast connection a test reads its whole part; on a slow one it reads what ten minutes allow, and the walk takes longer than 90 days. `backup list` and the local page say how far the walk is: how many of the files were read back since it began.

A file is reached through the snapshot's own directories as the servers hold them, so the test proves the way a restore on another machine would go: the device's root, its index, the directories, the file. What it walks through is the files stored as objects of their own. A file under 256 bytes is kept inside its directory and is read back whenever that directory is; it is not counted among the files of the walk. A file is read back whole, into the system's temporary directory, and removed again: one that would not fit there is passed over. With several files read at the same time the directory holds up to 32 MiB of them at once, or one larger file alone. A file that changed since the snapshot is read back when its turn comes like any other, and is not compared, since its source has moved on. A device whose local database was lost and not yet rebuilt by a backup has no record to walk by, and tests a sample of 20 files of its newest snapshot.

A file the test reads back may use an object that a storage server holds under a delete token, since your devices still read such an object within the 30-day window ([Cleanup and the 30-day window](#cleanup-and-the-30-day-window)). The newest snapshot uses it, so the token is wrong: the test asks the servers that hold it so to take it away, and passes on the file it read back. The read itself says where the object's shares are, so this costs no question more to the servers. `backup list` and the local page say how many objects a test brought back, and the log warns of it.

A hub can ask a device for a signed statement of each restore test. The hub says so when the device connects, and only then does the device sign one after each test and send it: when the test ran and which snapshot's time it read from, how many backup sets the device has and from how many the test read, the files and bytes the test walks through, and how many files it set out to read, read back, compared with an unchanged source, and failed, with the size of what it read back; and how far the walk is: since when, how many files and bytes were read back since then, and the 90 days a walk is meant to take. A walk begins when the test that begins it does, so its beginning is never later than the statement's own time. It carries no path, no file or folder name and no set's name; the paths of files that failed stay on the device, in the test's own record. The statement is signed with the device's key and travels with the device's certificate, so anyone who holds the network's manifest can check that a device of a listed member made it. The device keeps a statement until a hub says it has it, for at most 100 days and no more than the newest 512 of each kind, and sends what is waiting when its channel to the hub comes up. The community's hub does not ask, and a device nobody asked signs nothing.

## Cleanup and the 30-day window

Deleting a file from a folder does not delete it from the grid: the snapshots that hold it keep it, under retention. What nothing references any more is removed by the cleanup job, weekly on its own or by hand. The week is counted from the last cleanup that completed, and so is the restore test's from the last test: a restart of the agent, which every update is, does not start it again, and a job that did not complete is tried again a day later. A cleanup that stopped because servers did not answer, which is what a laptop asleep or off the network finds, is tried again an hour later; and while it runs, a read that fails that way is tried again three times over a few minutes before the run gives up, since nothing is deleted on a walk that is not whole.

```bash
redundanet backup cleanup [--dry-run] [--force]
```

Cleanup reads every root of the member, walks the snapshots on the grid to the set of reachable objects, lists what every server holds for the member, and sends a signed delete token for each object nothing references. A root can also carry a note beside its list of snapshots, and what a note names counts as referenced too, whichever device of yours wrote it; the S3 interface writes one, with the changes its buckets wait with. The walk reads several directories at the same time, up to eight and no more than 32 MiB of them together. It refuses to run when a root, a note or a directory cannot be read: after a directory that did not read no other is begun, and nothing is deleted. That is also what it does beside something a newer version wrote on another device of yours, and it names the device: nothing is deleted until this device has updated. It also refuses to delete more than half of what the grid holds, since that much garbage may mean the reachable set is wrong. Two things lift that refusal: `--force`, and a reachable set that is still at least nine tenths as large as at the last cleanup that completed on this device. The second is what lets the scheduled cleanup remove the old copies after a conversion, which are more than half of everything while the reachable set is the same size as before. A device with no completed cleanup on record has nothing to compare with and needs `--force` once.

The root of a device you revoked, every certificate of it, stops counting 30 days after the revocation: what only that device's backups name is then removed like anything else nothing references. A revocation of one certificate of a device changes nothing here, which is the case of a storage node that gave up your key: its backups count as before.

A server tombstones an object only when the owner has not touched it for 7 days on the server's own clock. Within the 30-day window after that the owner's devices still read the object and a new upload of the same content clears the tombstone. After the window the shares go and the record stays, so repair never fills a deleted object back in. So anything deleted stays recoverable for 30 days, from any device of the member.

On a network whose manifest sets a retention lock ([operators.md](operators.md#the-retention-lock)), the window is the lock's days in place of the 30, on every storage server, and what was deleted stays recoverable that long. It also counts against your allocation that long. The live network sets no lock.

A backup run references what it stores only when it publishes its snapshot, at the end. Until then a cleanup on another device of the member takes the run's objects for garbage, and the servers refuse its tokens only for the first 7 days. So a cleanup also looks the other way: an object the snapshots reference that a server holds under a delete token is brought back, by asking that server to take the token away, before anything is deleted and also when the deletion part refuses or is a dry run (which only counts). One the servers have purged since cannot come back. When every server answered and none holds an object the snapshots reference, the cleanup counts it as missing: the files made of it cannot be restored from the snapshots that use it, and the local page says so. And after a backup run that took 6 days or more, a day short of the servers' 7, the device runs its cleanup at once instead of at its weekly time, so whatever was deleted under the run comes back well within the window. `backup cleanup` and `backup list` give the counts, and the log warns of both.

## Encoding changes

When the manifest declares a k-of-n transition, each device converts the objects its own snapshots reference, on its own and on `redundanet backup rebalance`, and publishes the root after each snapshot. A backup run may end while a conversion is on its way, and a conversion goes on while backups run: each makes its change to the list of snapshots as it is at that moment, so neither drops what the other published. On its own means ten minutes after the agent starts, again fifteen minutes after a run that did not complete, and every six hours after one that did. A run that stops resumes where it stopped: a snapshot it finished is published, and inside the one it stopped in it does not read again an object it had stored already, only the directories. A read that fails, as every read does at the moment a laptop goes to sleep, is tried again three times over a few minutes before the run gives up. Until the deadline the old shares do not count against your allocation, so you convert without deleting first. The status page shows the conversion as a bar. Your device tells the hub how many of its snapshots it has converted, of how many, and keeps the last run's count across restarts, so an update does not set it back to none while the next run walks the snapshots again; so the page says of your objects under the old encoding whether they are still to convert or old copies awaiting deletion: once every device of yours has converted everything, what is left under the old encoding is copies, and they go with your next cleanup, seven days after they were last read.

## The local page

`redundanet open` opens the local page on `127.0.0.1:4470` in the browser through a one-time link that works for two minutes. It is never on the LAN; a headless node is reached over an SSH tunnel. It has seven views:

- **Overview**: one sentence on how the backup stands (protected, backing up, needs attention, first backup still to run, nothing backed up yet), with the bar and the time left while a backup runs, then what needs you, each with its button or link: a folder the system does not let the agent read, a failed backup, a failed restore test, objects your snapshots use that no storage server holds, a used-up allocation, no connection to a hub, a membership not signed yet, an update to install or one that failed. Below that, the last backup, the last restore test, your space against your allocation, how the network spreads a file (the manifest's k-of-n), and recent activity.
- **Backups**: one card per set with its folders, its last run and, while it runs, its bar ([Progress of a run](#progress-of-a-run)), `Back up now`, its exclusions, and `Remove this folder`; a form that adds a folder under a new name (the form never replaces a set, `redundanet backup add` does); the restore tests with `Run a test now`.
- **Restore**: the versions of each of your devices, newest first; a version opens as its folders, link by link down to the folder or the file you want; the form at the end takes the folder to put it in, as a full path, and an option to replace files that exist there. The folder or file keeps its name inside that folder. The view shows the restore running, then its outcome with every exception. It is `redundanet restore list`, `browse` and `start` behind links, and reads only the directory shown.
- **Devices and network**: the devices paired from this one, with how each is reached now, and the link to the join form for a paired storage node the manifest does not list yet; a form that pairs a new device from the code it shows and your twelve words, the same as `redundanet device pair` (the words must be this member's, certify the new device and are kept nowhere), with a box for a device that contributes disk, which is then a storage node that holds no key of yours, and under it a box for a node that keeps the key and backs up its own folders; this device's keys and roles, the member list's revision, the hubs, each with why its connection is down when it is and the hub or the agent can say, and the connections to other devices.
- **S3**, on a device that has the S3 interface: the interface on and off, its key pair when you ask for it, with the lines that set up restic and rclone, the buckets, each bucket's history with a copy and a set-back, with whom a bucket is shared, and the buckets another device of yours keeps ([s3.md](s3.md), "From the page").
- **Settings**: schedule, versions to keep, bandwidth caps, update channel, `Check now`.

- **Advanced**: the diagnostics bundle, the service, repair, cleanup, conversion, the data folder and the log.

The page of a storage node that holds no key says so at the top and under "This device" (Encryption key: not on this device), and has no Backups, Restore or S3 view in its menu and no form that pairs a device: those are on a computer of yours, whose page shows the node among your devices with the same line.

The page is in English, German, Spanish, French, Italian, Japanese, Korean, Portuguese, Russian and Chinese: it follows the browser's language until you choose another in its menu, which a cookie on `127.0.0.1` remembers. Reasons the agent gives for a failure are shown as the agent words them, in English. The parts that change (progress, status, the log) refresh by themselves every few seconds; with scripts off the page works the same and is refreshed by hand.

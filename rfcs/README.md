# RFCs

Design documents for changes too large for a pull request description. Each
one is numbered, added by a pull request, discussed in a GitHub Discussions
thread linked from the document, and carries one of three statuses:

- **Draft**: under discussion; nothing in the code depends on it.
- **Accepted**: the plan the maintainers intend to follow; milestones may
  reference it.
- **Implemented** or **Superseded**: kept for history, with a pointer to what
  replaced it.

`docs/` describes what the code does today; `rfcs/` describes what it should
do next. When the two disagree, `docs/` wins until the RFC is implemented.

A gate an RFC defines produces a record when it passes, kept beside the RFC
as `NNNN-<gate>-decision.md` with the measurements and the decisions taken;
the RFC's next version carries the consequences and links the record.

| Number | Title | Status |
| --- | --- | --- |
| [0001](0001-redundanet-3.md) | RedundaNet 3: one binary on Windows, macOS and Linux, with a native storage engine | Draft, version 4; [G0 passed](0001-g0-decision.md); [phase 2 plan](0001-phase-2-plan.md) |
| [0002](0002-maintainer-quorum.md) | A quorum of maintainers: two of three people sign the member list and the releases | Draft, version 1 |
| [0003](0003-s3-interface.md) | An S3 interface on the agent: a backup tool that speaks S3 stores into RedundaNet through the agent on the same machine | Closed on 22 December 2026: steps 1 to 4 built and released |
| [0004](0004-shared-buckets.md) | A bucket shared by a member's devices: one device keeps a bucket, the member's other devices write and read it through their own agents | Draft, version 2; steps 1 to 3 built, step 2 released in 3.0.78 |
| [0005](0005-devices-that-come-and-go.md) | Devices that come and go: a program that runs for an hour gets an agent beside it, an identity and its bucket, with nobody there | Draft, version 3; step 2 released in 3.0.82, its exit met; step 3 (the network knows a seat) released in 3.0.83, its exit met; no command makes a seat |
| [0006](0006-a-storage-node-without-the-key.md) | A storage node that holds no key: a member's node stores and repairs for the network, and its identity holds no secret of the member | Draft, version 3; steps 2 and 3 built (3.0.91: the network knows such a node; 3.0.92: pairing makes one and the agent runs on it); the exits with released binaries have not run; step 4 not built |

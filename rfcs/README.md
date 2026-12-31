# RFCs

Design documents for changes too large for a pull request description. Each
one is numbered, added by a pull request, discussed in a GitHub Discussions
thread linked from the document, and carries one of these statuses:

- **Draft**: under discussion; nothing in the code depends on it.
- **Accepted**: the plan the maintainers intend to follow; milestones may
  reference it, and parts of it may be built.
- **Implemented**: built and released. The document says what the program
  does, and names what it planned that is not built.
- **Superseded**: kept for history, with a pointer to what replaced it.
- **Closed**: the maintainer ended the work as it stands; the document says
  what was built and what was left.

A document is built in steps, and its status line says where each step is:
built, released in which version, its exit tried or not. A document that is
implemented for some of its steps names the ones that are not.

`docs/` describes what the program does today and is the reference. An RFC
says why it does so, what was tried on the way and what is not built. Every
document here was brought up to the released agent 3.0.92 on 26 December
2026; the date in a document's header says when it was last held against
the program. When the two disagree, `docs/` wins.

A gate an RFC defines produces a record when it passes, kept beside the RFC
as `NNNN-<gate>-decision.md` with the measurements and the decisions taken;
the RFC's next version carries the consequences and links the record.

| Number | Title | Status |
| --- | --- | --- |
| [0001](0001-redundanet-3.md) | RedundaNet 3: one binary on Windows, macOS and Linux, with a native storage engine | Implemented, version 5: it describes the program as of 3.0.92, with what the plan had and the program has not listed at its top; [G0 passed](0001-g0-decision.md) and [the phase 2 plan](0001-phase-2-plan.md) are records of their days |
| [0002](0002-maintainer-quorum.md) | A quorum of maintainers: two of three people sign the member list and the releases | Accepted, version 2; the program's part is built and released (3.0.62 and 3.0.63) and not set on the live network; the people and their keys are not started |
| [0003](0003-s3-interface.md) | An S3 interface on the agent: a backup tool that speaks S3 stores into RedundaNet through the agent on the same machine | Closed on 22 December 2026, version 4: steps 1 to 4 built and released (3.0.65 to 3.0.68); what later releases added is at its end |
| [0004](0004-shared-buckets.md) | A bucket shared by a member's devices: one device keeps a bucket, the member's other devices write and read it through their own agents | Implemented, version 3; steps 1 to 3 built and released (3.0.78 and 3.0.79); of step 4's later decisions, three are not built |
| [0005](0005-devices-that-come-and-go.md) | Devices that come and go: a program that runs for an hour gets an agent beside it, an identity and its bucket, with nobody there | Implemented for steps 1 to 6, version 4; released in 3.0.82 to 3.0.86, each exit met with released binaries on a test network or a test cluster; step 7 not started |
| [0006](0006-a-storage-node-without-the-key.md) | A storage node that holds no key: a member's node stores and repairs for the network, and its identity holds no secret of the member | Implemented, version 6; released in 3.0.91 (the network knows such a node), 3.0.92 (pairing makes one and the agent runs on it) and 3.0.93 (a node gives the key up in place, tried on a test network); the exits of steps 2 and 3 ran with released binaries on 26 December 2026, but for a node's signed statements and a Raspberry Pi |
| [0007](0007-seats-that-end.md) | Seats that end: an issuer the phrase appoints signs seats for a day, a pod asks for its own, and a second device takes a bucket when the first is away | Implemented, version 3; released in 3.0.96 on 30 December 2026: step 1 (the network knows a seat that ends), step 2 (a pod asks an issuer in its cluster) and step 3 (a second device stands by for a bucket and takes it); the exits of the three ran that day with released binaries, on a test network and a test cluster |
| [0008](0008-a-second-signature.md) | A second signature: a signer gains an ML-DSA key beside its Ed25519 key, and what it signs counts only with both | Draft, version 1; nothing is built. Steps 1 and 2 (the release index, the manifest) are designed, steps 3 to 5 outlined |

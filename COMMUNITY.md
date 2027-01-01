# How the RedundaNet network is run

RedundaNet is a network of people who give each other disk. The software enforces what it can: who is a member, what a device may write, how much. The rest rests on people, and this page says who decides what, in practice, for the live network. The design that asks for this page is [RFC 0001](rfcs/0001-redundanet-3.md), "The rules that rest on trust".

## The operator

The network has one operator, who is also the maintainer of the software: Alessandro De Filippo, [@adefilippo83](https://github.com/adefilippo83) on GitHub. The operator holds the operator key offline. There is one operator key today; a second operator is added through a manifest the current key signs. A manifest can also ask that every later revision be signed by several operators (`network.operator_quorum`, [docs/operators.md](docs/operators.md#more-than-one-operator-the-quorum)); the live network sets none, so its one key signs alone.

The operator key signs `manifests/manifest.yaml`: the list of operators, hubs, members and storage devices, the encoding, the reserve, the grace period, the minimum version. A manifest takes effect on a device only with that signature and a revision above the last one applied. The operator cannot read anyone's data, install a binary on anyone's device, or delete anything inside the grace period: those limits are in the software, not in a promise ([docs/security.md](docs/security.md)).

A second key, the release key, also held offline by the maintainer, signs the release index. The two keys are separate on purpose: a stolen operator key cannot ship a binary. The source can list several release keys and how many of them must sign; today it lists one.

## What members agree to

- A member stores only their own data, encrypted on their own devices, and answers for what they store. Storage hosts hold ciphertext they cannot read or check.
- A member stores nothing that breaks the law. A member who does is removed (below).
- A member who contributes disk keeps the node running and reachable; the status page shows when it is not, and shares on a server dead for 72 hours are repaired elsewhere at the network's cost.
- A member uses their allocation and no more; servers enforce it with headroom, and the status page shows usage.
- Member names and keys are public in the repository's history forever ([PRIVACY.md](PRIVACY.md)).

## Joining and leaving

A new member fills the form at <https://redundanet.com/join.html>, which opens a GitHub issue; a workflow validates it and opens a pull request; the operator reviews, signs and merges ([docs/join.md](docs/join.md)). A former RedundaNet 2 member files the same request, and retires the old stack on their nodes with [docs/migration.md](docs/migration.md). Who is admitted is the operator's decision, made in public on the pull request.

A member leaves by telling the operator. They are marked `leaving` in the manifest; servers keep their shares for the grace period, 30 days today, then drop them.

A member is removed against their will on one of three grounds: they store what breaks the law, they use the network to harm it or its members, or the operator is bound by an order to remove them. Anyone may tell the operator ([below](#legal-demands-and-notices)); the operator decides. The removal is a pull request like any other change of the manifest, which says that the member is removed and not why: the reason is told to the member. From that revision on, storage servers and hubs refuse the member's devices as soon as they have fetched it, which takes minutes, and servers drop the member's shares after the grace period.

A member whose devices have all gone silent: after how long they are marked `leaving` (to confirm; the RFC suggests 90 days without any device seen and no answer to the operator).

## Legal demands and notices

A storage host served a legal demand can hand over what it holds: ciphertext, the owner member keys of the shares, sizes and times. It holds nothing else, so it can hand over nothing else. The hub can hand over the same plus the IP addresses it has seen, which it logs. The repository is public.

Nobody but the member who stored it can say what a share is, so a notice about content can name a member and not a file. A notice that a member stores what breaks the law goes to the operator in private, at admin@redundanet.com, and not in a public issue. What the operator can do is remove the member, as above: nobody can open, search or single out what a member stored. A storage host that is told directly can drop a share it holds (`sudo redundanet3 storage drop`, [docs/operators.md](docs/operators.md)), and the hub has it rebuilt on another server, so a host that wants to hold nothing more of a member tells the operator.

Who is responsible for what under the GDPR, with the articles, is at <https://redundanet.com/gdpr.html>; what the operator holds about a member and how to ask for it is in [PRIVACY.md](PRIVACY.md#under-the-gdpr).

## Releases

A release is a tag `agent/vX.Y.Z` on `main`, built by the repository's workflow on GitHub's runners. The workflow checks it and opens a draft release, and does not touch `releases/index.yaml`; the maintainer checks it again, builds it again from the tag, and signs the next revision of the index offline with the release key, with `scripts/sign.sh`, which opens the pull request. Every agent installs only what the signed index names, after verifying hash and size, with probation and rollback. The policy and the steps are in [releases/README.md](releases/README.md); the code signing status is in [README.md](README.md). Every change, AI-assisted ones included, is reviewed by the maintainer before it reaches `main`.

## The hub

One hub, `hub-hetzner`, run by the maintainer on a rented server, holds no key but its own and no share. With it down there are no new connections, no repair scheduling and no status page; existing direct connections continue. Its runbook is [agent/deploy/hub/README.md](agent/deploy/hub/README.md).

## Running your own network

The released binary has this network's descriptor built in (`agent/internal/version`), and every `--network` flag defaults to it. A device joins another network when it is given that network's descriptor (`redundanet network join <descriptor>`), and a fork that builds its own binary puts its own descriptor and release key in that package. The RFC promises (F23) one guide that takes a new community from an empty repository to a running hub and a first member. This section is the stub of that guide; the full version is not written yet.

What a fork needs: a GitHub repository with Actions, a server for the hub, an operator key, and either this project's release chain or its own release key and build.

1. Make the operator key offline: `redundanet operator init --key operator.key`. Put its public half under `operators:` in your own `manifests/manifest.yaml`, with `schema: 3`, `revision: 1`, a `network.name` of your own and an `encoding`.
2. Run the hub on a server with a public UDP and TCP port, following [agent/deploy/hub/README.md](agent/deploy/hub/README.md): make its identity, list its device key and `relay` under `hubs:`, open the port.
3. Validate and sign: `redundanet validate --manifest manifests/manifest.yaml`, then `redundanet manifest sign --key operator.key --manifest manifests/manifest.yaml`. Commit the manifest and `manifest.sig` to your repository, and the same two files under the revision's number, `manifests/revisions/1/`: a device that missed a change of operators asks for the revisions in between there.
4. Print the descriptor your members join with: `redundanet network descriptor --manifest manifests/manifest.yaml --repository https://raw.githubusercontent.com/OWNER/REPO/main`.
5. Releases: either let your members' agents follow this project's signed index, which is what a plain build does, or make your own release key with `redundanet release keygen`, embed its public half in your builds and sign your own index ([releases/README.md](releases/README.md)).
6. Copy this page, fill in the parts that are yours, and keep it beside your manifest.

The join form, the workflow that turns an issue into a pull request, and the status page publishing are in this repository under `docs/`, `.github/` and `agent/deploy/hub/`; adapting them is part of the guide still to write (to confirm).

## Contact

The maintainer is reached through the repository's issues at <https://github.com/adefilippo83/redundanet/issues>. For a problem on your device, attach a `redundanet diagnostics` bundle; paths, URLs and addresses are replaced in it by pattern, so look through its `log.txt` before you send it. Questions about the privacy policy go the same way. A request about your own data, and a notice about content, go in private to admin@redundanet.com.

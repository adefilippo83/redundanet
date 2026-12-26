# Security

## Reporting a vulnerability

Report a vulnerability in private, with this repository's form: the **Security** tab, then **Report a vulnerability**, or <https://github.com/adefilippo83/redundanet/security/advisories/new>. Only you and the maintainer see the report. Please do not open a public issue for it.

What helps: the version (`redundanet version`), the platform, what you did, what happened, and what somebody could do with it. `redundanet diagnostics` writes a bundle in which paths, URLs and addresses are replaced by pattern; look through its `log.txt` before you attach it.

## What is covered

- The agent, the hub and the command line: the Go module in `agent/`.
- The installers, `docs/install.sh` and `docs/install.ps1`.
- The workflows under `.github/` that build releases and take join requests.
- The website at <https://redundanet.com>.

## Supported versions

The newest stable release. Devices update themselves from the signed release index, so a fix reaches them with the next release.

## The security model

[docs/security.md](docs/security.md) says what each part of the network can see and do, and what the design does not protect against. No independent security audit has been done yet.

// Package version holds what a build carries about the world it belongs
// to: the version, the release key that signs the release index, where the
// index is published, and the network the binary joins by default. Only
// the version is set when a release is built (scripts/build-agent.sh);
// everything a binary trusts is written here, in source that is reviewed
// and that the maintainer rebuilds before signing a release, so no setting
// of the build service can change it.
package version

// Version is "dev" in a plain build, which never updates itself.
var Version = "dev"

// ReleaseKeys are the base32 public halves of the keys that sign the
// release index, and ReleaseQuorum is how many of them must have signed an
// index for a build to install from it: what a device trusts for what it
// installs. A test pins them to the signers of releases/index.sig.
//
// Today it is one key and a quorum of one. A build with one key follows
// that key's rotation records in the index, each signed by the key it
// retires. A build with several has no such records: its keys change with
// a release whose source lists the new ones, signed by the quorum of the
// old, one key at a time. A fork sets its own, or empties the list to
// build a binary that never updates itself.
var ReleaseKeys = []string{"ullhlnovqlnxchcvfsdcdb6lrohxsucw5na6oevl7cedin227l4a"}

// ReleaseQuorum is from 1 to the number of ReleaseKeys.
var ReleaseQuorum = 1

// ReleaseIndexURL is where the signed release index is fetched from. A fork
// that builds its own binary sets its own.
var ReleaseIndexURL = "https://raw.githubusercontent.com/adefilippo83/redundanet/main/releases/index.yaml"

// Network is the descriptor of the network this binary belongs to, as
// `redundanet network descriptor` prints it: the name, the hubs, the
// operator keys that are the trust anchor, and where the signed manifest is
// served. It is the default of every --network flag, and a device that has
// not joined a network by hand joins this one. The operator keys in it are
// trusted the same way the release key above is: by trusting the binary,
// which the signed release index vouches for. A fork sets its own, or
// empties it to make --network and `network join <descriptor>` required.
var Network = "rn3:net:pGRodWJzgaJja2V5WCALOLHwmTWbWj-e7yw_Sp8-0D0_janLDwPqi3cCmLIqmmVyZWxheXdodWIucmVkdW5kYW5ldC5jb206ODQ0M2duZXR3b3JranJlZHVuZGFuZXRpb3BlcmF0b3JzgVggguSNgfODyf2-nGcD4B1gB0NpE05_2fOk2a3J8dzP-jVqcmVwb3NpdG9yeXg-aHR0cHM6Ly9yYXcuZ2l0aHVidXNlcmNvbnRlbnQuY29tL2FkZWZpbGlwcG84My9yZWR1bmRhbmV0L21haW4"

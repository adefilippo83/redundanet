// Package reset takes a device back to the state it had before it got an
// identity. An identity is never replaced in place: what belongs to it
// goes, and the device is set up again. The program and what the updater
// knows stay, so nothing has to be downloaded or installed again.
package reset

import (
	"os"
	"path/filepath"
	"sort"
	"time"
)

// kept is what a reset leaves in the data directory: the binary the
// service runs (and on macOS the launcher that starts it), the releases
// the updater downloaded and its record, which carries the channel, the
// descriptor of the network the device joined, which names no member, and
// the service's log with the part a trim kept, and the lock a container
// holds on its volume while its agent runs (`redundanet pod`), which is
// the volume's and no identity's. Everything else is an identity's: the identity
// itself and a pending device key, the pairing code, the manifest copy,
// the backup settings, the local database, the spool, the local API's
// address and token, the list of paired devices.
var kept = map[string]bool{
	"bin": true, "launcher": true, "versions": true, "updates": true,
	"network.yaml": true, "service.log": true, "service.log.1": true,
	"pod.lock": true,
}

// The share store is not an identity's either: it holds other members'
// shares, which the network counts on until the manifest stops listing the
// device. StoreRecord is the node's copy of the marker on the store's
// disk, and the store refuses to open with one and not the other, so the
// two stay or go together. StoreDir is where the store is when the device
// was given no storage path: in the data directory itself.
const (
	StoreRecord = "storage-id"
	StoreDir    = "redundanet3"
)

// Clear removes from the data directory everything a reset does not keep
// and returns the names it removed, sorted. The store's record, and a
// store in the data directory, go only with store set. The agent must not
// be running. A file a stopping process still holds, which Windows
// refuses to delete, is tried again for a few seconds.
func Clear(dir string, store bool) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var removed []string
	for _, e := range entries {
		if kept[e.Name()] || (!store && (e.Name() == StoreRecord || e.Name() == StoreDir)) {
			continue
		}
		if err := removeAll(filepath.Join(dir, e.Name())); err != nil {
			return removed, err
		}
		removed = append(removed, e.Name())
	}
	sort.Strings(removed)
	return removed, nil
}

// keptWithoutKey is what stays in the data directory of a storage node
// that held its member's key and goes on without it (RFC 0006, step 4),
// beside what a reset keeps: the identity, which was written again
// without the key before this is asked; the network's list as the device
// holds it, with its operators and the revocations it was told; the local
// API's address and token; what the device signed as a storage device
// and no hub has yet; the devices it paired and its member's word that
// it is a storage server. Everything else was a device's with the key and
// goes: the local database, which names the keys of what the node backed
// up, the spool, the backup settings and the records of its runs, the S3
// interface's key pair, settings and listings, and the book of seats. A
// new file in the data directory goes too, until this list names it.
var keptWithoutKey = map[string]bool{
	"identity":      true,
	"manifest.yaml": true, "manifest.sig": true, "operators.yaml": true, "anchor.yaml": true, "revocations.cbor": true, "seats-ended.cbor": true,
	"api.addr": true, "api.token": true,
	"statements.json": true,
	"devices.yaml":    true, "storage-server": true,
}

// ClearKey removes from the data directory of a storage node everything
// that a node without its member's key does not keep, and returns the
// names it removed, sorted. The store and its record stay always, and so
// does every name in keep: a store that the device was told to hold in
// its data directory under another name, and the note that this is to be
// done, which the caller removes last. The agent must not have opened
// anything in the directory yet.
func ClearKey(dir string, keep ...string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	also := map[string]bool{StoreRecord: true, StoreDir: true}
	for _, k := range keep {
		also[k] = true
	}
	var removed []string
	for _, e := range entries {
		if kept[e.Name()] || keptWithoutKey[e.Name()] || also[e.Name()] {
			continue
		}
		if err := removeAll(filepath.Join(dir, e.Name())); err != nil {
			return removed, err
		}
		removed = append(removed, e.Name())
	}
	sort.Strings(removed)
	return removed, nil
}

// Empty removes what a directory holds and keeps the directory, with its
// owner and mode: a store's directory is made by root for the service
// user, who could not make it again.
func Empty(dir string) (int, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	for i, e := range entries {
		if err := removeAll(filepath.Join(dir, e.Name())); err != nil {
			return i, err
		}
	}
	return len(entries), nil
}

func removeAll(path string) error {
	var err error
	for i := 0; i < 10; i++ {
		if err = os.RemoveAll(path); err == nil {
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return err
}

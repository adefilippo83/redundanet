// Package surplus is the rule a holder of a surplus share gives its copy
// up by, which the hub weighs its hints by too: in a package of its own,
// so that both the node's repair worker and the hub's collector use it.
package surplus

import (
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// Settled is how long a storage server must have been on the list, as
// whoever weighs its word has seen the list, before that word counts for
// a release. Releasable bounds what lying servers can cost an object by
// what placement trusts one server with, and that holds only while the
// servers on the list were put there to hold shares: whoever signs the
// list can add as many as the bound needs. So a server new to the list is
// believed for nothing for a week, and neither is one that left it and
// came back. A holder keeps the days by its own clock, and the hub by
// its own, so as not to hint a copy no holder would give up.
const (
	SettledDays = 7
	Settled     = SettledDays * 24 * time.Hour
)

// SettledFor is Settled on a network whose manifest sets a retention lock
// of lockDays (0 for none): the lock's days when they are more than the
// week, since under a lock a share is given up on the word of no server
// that has been listed for less. day is how long a day is taken to be: 24
// hours when zero, less on a hub started for a trial. A holder applies the
// same from its own store (store.ListedFor), which also knows a lock that
// was lowered and still waits; the hub goes by the manifest, and a hint
// it sends too early is one the holder refuses.
func SettledFor(lockDays int, day time.Duration) time.Duration {
	if day <= 0 {
		day = 24 * time.Hour
	}
	return time.Duration(max(SettledDays, lockDays)) * day
}

// Releasable decides whether a node may give up its copy of share number
// n of an object with total share numbers, on a network of servers
// storage servers. mine is what the node holds complete, others what each
// other holder says it holds. A node asks it of a hub's hint; the hub asks
// it of its own table before it sends one, so as not to hint a copy no
// holder would give up.
//
// Every share number must stay accounted for without this copy: by this
// node's other shares, or by another holder. Another holder's word counts
// for at most ceil(total / servers) share numbers, the most that placement
// gives one server, and each number is counted on one holder. So what a
// release can cost an object is bounded by what the lying servers were
// trusted to hold in the first place: with every honest holder following
// this rule, the honest servers together keep every share number that
// only they hold.
func Releasable(n uint8, total, servers int, mine []uint8, others map[identity.Key][]uint8) error {
	if total < 1 || servers < 1 || int(n) >= total {
		return errors.New("the hint does not fit the object")
	}
	kept := map[uint8]bool{}
	for _, s := range mine {
		if s != n {
			kept[s] = true
		}
	}
	var need []uint8 // the numbers another holder must account for; n first
	need = append(need, n)
	for s := 0; s < total; s++ {
		if uint8(s) != n && !kept[uint8(s)] {
			need = append(need, uint8(s))
		}
	}
	maxPer := (total + servers - 1) / servers
	devs := make([]identity.Key, 0, len(others))
	claims := map[identity.Key]map[uint8]bool{}
	for dev, shares := range others {
		devs = append(devs, dev)
		claims[dev] = map[uint8]bool{}
		for _, s := range shares {
			claims[dev][s] = true
		}
	}
	sort.Slice(devs, func(i, j int) bool { return devs[i].Less(devs[j]) })
	// A matching of share numbers to holders, each holder taking at most
	// maxPer: augmenting paths, which the few servers and at most 255
	// numbers make cheap.
	assigned := map[uint8]identity.Key{}
	load := map[identity.Key][]uint8{}
	var place func(s uint8, seen map[identity.Key]bool) bool
	place = func(s uint8, seen map[identity.Key]bool) bool {
		for _, dev := range devs {
			if !claims[dev][s] || seen[dev] {
				continue
			}
			seen[dev] = true
			if len(load[dev]) < maxPer {
				assigned[s] = dev
				load[dev] = append(load[dev], s)
				return true
			}
			for i, held := range load[dev] {
				if place(held, seen) {
					load[dev][i] = s
					assigned[s] = dev
					return true
				}
			}
		}
		return false
	}
	for i, s := range need {
		if !place(s, map[identity.Key]bool{}) {
			if i == 0 {
				return errors.New("no other server confirmed holding this share number")
			}
			return fmt.Errorf("only %d of %d share numbers would stay accounted for, each holder counted for at most %d", len(kept)+len(assigned), total, maxPer)
		}
	}
	return nil
}

package collector

import (
	"math/bits"
	"sort"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// What the page says of an object's safety is not how many shares of it
// there are but how many storage devices it can lose: four shares on four
// devices of a 2-of-4 object are two devices to lose, and the same four
// shares on three devices are one. The count is over the servers that are
// not dead, as an Object's holders are.

// Without is what would be left of the network's objects were every
// storage device of one member lost at once: the devices of a member are
// often in one home, behind one router and one power line.
type Without struct {
	Member  string `json:"member"`
	Devices int    `json:"devices"` // the member's storage devices in the manifest
	Objects int    `json:"objects"` // objects not deleted with a share on one of them
	// Of those objects: the ones that could still be read and could lose
	// no further device, and the ones that could not be read.
	NoSpare    int `json:"no_spare"`
	Unreadable int `json:"unreadable"`
}

// safetyCounts is the objects that are not deleted and not still arriving,
// sorted by the devices they can lose, what the loss of each member's storage devices would
// leave, and the bytes of shares that deleted objects still take. It is
// counted once for a computation and a list of storage devices (of), and
// kept with the computation: see Collector.safety.
type safetyCounts struct {
	of           string
	bySpare      map[int]int
	without      []Without
	deletedBytes int64
}

// canLose is how many of its holders an object can lose, whichever they
// are, and still have k distinct shares: -1 when it has fewer than k now.
func canLose(holders map[identity.Key][]uint8, k int) int {
	return canLoseWithout(holders, k, nil)
}

// canLoseWithout is canLose for the holders that are not in gone.
func canLoseWithout(holders map[identity.Key][]uint8, k int, gone map[identity.Key]bool) int {
	sets := make([][]uint8, 0, len(holders))
	for dev, ns := range holders {
		if !gone[dev] {
			sets = append(sets, ns)
		}
	}
	// The holders with the most shares first: the search finds a losing
	// choice sooner, and the result does not depend on the map's order.
	sort.SliceStable(sets, func(i, j int) bool { return len(sets[i]) > len(sets[j]) })
	held := map[uint8]int{}
	for _, ns := range sets {
		for _, n := range ns {
			held[n]++
		}
	}
	if len(held) < k {
		return -1
	}
	// The fewest holders whose loss leaves under k shares, less one. A
	// share on two holders is lost with both.
	for m := 1; m <= len(sets); m++ {
		if losing(sets, held, len(held), k, m, 0) {
			return m - 1
		}
	}
	return len(sets) // only where k is 0
}

// losing says whether some choice of up to m of the holders from index
// from on leaves fewer than k distinct shares. held counts, per share,
// the holders that still have it, and distinct is how many shares are
// held at all.
func losing(sets [][]uint8, held map[uint8]int, distinct, k, m, from int) bool {
	if distinct < k {
		return true
	}
	if m == 0 {
		return false
	}
	for i := from; i < len(sets); i++ {
		d := distinct
		for _, n := range sets[i] {
			held[n]--
			if held[n] == 0 {
				d--
			}
		}
		lost := losing(sets, held, d, k, m-1, i+1)
		for _, n := range sets[i] {
			held[n]++
		}
		if lost {
			return true
		}
	}
	return false
}

// plainKey is a plain object as far as its safety goes: its k and which
// servers hold a share of it, a bit each.
type plainKey struct {
	k    int
	mask uint64
}

// countSafety counts what safetyCounts holds. members names the member of
// every storage device the manifest lists; a device that is dead holds
// nothing here already.
//
// Nearly every object is plain: each of its holders has one share and no
// two the same, so a holder lost is a share lost, and all that matters of
// it is its k and which servers hold it. There are few such combinations
// however many objects there are, so the objects are sorted into them in
// one pass and the questions are asked of the combinations. The few that
// are not plain (a share held twice, two shares on one server) are tried
// one by one. Beyond sixty-four servers every object is.
func countSafety(objects []Object, members map[identity.Key]string) *safetyCounts {
	out := &safetyCounts{bySpare: map[int]int{}}
	devices := map[string]map[identity.Key]bool{}
	for dev, m := range members {
		if devices[m] == nil {
			devices[m] = map[identity.Key]bool{}
		}
		devices[m][dev] = true
	}
	sums := map[string]*Without{}
	for m, devs := range devices {
		sums[m] = &Without{Member: m, Devices: len(devs)}
	}
	whatIf := len(devices) >= 2 // with one member's devices there is no other to be left with
	index := map[identity.Key]int{}
	plain := map[plainKey]int{}
	var touched []string
	for i := range objects {
		o := &objects[i]
		if o.Tombstoned {
			for _, ns := range o.Holders {
				out.deletedBytes += o.Size * int64(len(ns))
			}
			continue
		}
		// What is still arriving has no safety to speak of yet: the
		// shares it will be read from are on their way.
		if o.Arriving {
			continue
		}
		key, isPlain := plainKey{k: o.K}, true
		var seen [4]uint64
		for dev, ns := range o.Holders {
			if len(ns) != 1 {
				isPlain = false
				break
			}
			w, b := ns[0]/64, uint64(1)<<(ns[0]%64)
			if seen[w]&b != 0 {
				isPlain = false
				break
			}
			seen[w] |= b
			at, ok := index[dev]
			if !ok {
				at = len(index)
				index[dev] = at
			}
			if at >= 64 {
				isPlain = false
				break
			}
			key.mask |= 1 << at
		}
		if isPlain {
			plain[key]++
			continue
		}
		if s := canLose(o.Holders, o.K); s >= 0 {
			out.bySpare[s]++
		}
		if !whatIf {
			continue
		}
		touched = touched[:0]
		for dev := range o.Holders {
			if m, ok := members[dev]; ok && !contains(touched, m) {
				touched = append(touched, m)
			}
		}
		for _, m := range touched {
			w := sums[m]
			w.Objects++
			switch canLoseWithout(o.Holders, o.K, devices[m]) {
			case -1:
				w.Unreadable++
			case 0:
				w.NoSpare++
			}
		}
	}
	masks := map[string]uint64{}
	for dev, at := range index {
		if m, ok := members[dev]; ok && at < 64 {
			masks[m] |= 1 << at
		}
	}
	for key, n := range plain {
		if s := bits.OnesCount64(key.mask) - key.k; s >= 0 {
			out.bySpare[s] += n
		}
		if !whatIf {
			continue
		}
		for m, mask := range masks {
			if key.mask&mask == 0 {
				continue
			}
			w := sums[m]
			w.Objects += n
			switch left := bits.OnesCount64(key.mask &^ mask); {
			case left < key.k:
				w.Unreadable += n
			case left == key.k:
				w.NoSpare += n
			}
		}
	}
	if whatIf {
		for _, w := range sums {
			out.without = append(out.without, *w)
		}
		sort.Slice(out.without, func(i, j int) bool { return out.without[i].Member < out.without[j].Member })
	}
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

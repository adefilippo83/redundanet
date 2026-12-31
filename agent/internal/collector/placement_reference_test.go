package collector

import (
	"fmt"
	"sort"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
)

// The computation of the placement as it was until agent 3.0.51, kept as
// it was: two queries over the whole table for every status, the shares
// sorted by the database. What replaced it reads the table once and keeps
// the result while nothing changed; the tests hold it to what this says,
// object for object, on tables made at random.

func (p *placement) computeReference(now time.Time, alive map[identity.Key]bool, servers int, enc manifest.Encoding, conv *manifest.Transition) ([]Object, *Grid, error) {
	rows, err := p.db.Query(`SELECT device, si, n, owner, size, k, nn, dhash FROM shares ORDER BY si, owner, n, device`)
	if err != nil {
		return nil, nil, err
	}
	type row struct {
		device identity.Key
		n      uint8
		size   int64
		k, nn  int
		dhash  [32]byte
		owner  identity.Key
	}
	bySI := map[objectKey][]row{}
	var order []objectKey
	for rows.Next() {
		var dev, si, owner, dhash []byte
		var r row
		var n int
		if err := rows.Scan(&dev, &si, &n, &owner, &r.size, &r.k, &r.nn, &dhash); err != nil {
			rows.Close()
			return nil, nil, err
		}
		copy(r.device[:], dev)
		copy(r.owner[:], owner)
		copy(r.dhash[:], dhash)
		r.n = uint8(n)
		if !alive[r.device] {
			continue
		}
		key := objectKey{Owner: r.owner}
		copy(key.StorageIndex[:], si)
		if _, ok := bySI[key]; !ok {
			order = append(order, key)
		}
		bySI[key] = append(bySI[key], r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	// A tombstone is one server's word, like every census row. Which
	// servers report one, for which owner and descriptor, is kept apart
	// until the object is known: see tombstoned.
	type tombRow struct {
		device identity.Key
		owner  identity.Key
		dhash  [32]byte
	}
	tomb := map[objectKey][]tombRow{}
	rows, err = p.db.Query(`SELECT device, si, owner, dhash FROM tombstones`)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var dev, si, owner, dhash []byte
		if err := rows.Scan(&dev, &si, &owner, &dhash); err != nil {
			rows.Close()
			return nil, nil, err
		}
		var t tombRow
		copy(t.device[:], dev)
		copy(t.owner[:], owner)
		copy(t.dhash[:], dhash)
		if !alive[t.device] {
			continue
		}
		key := objectKey{Owner: t.owner}
		copy(key.StorageIndex[:], si)
		tomb[key] = append(tomb[key], t)
	}
	rows.Close()
	history := map[objectKey]struct {
		lastChange int64
		reached    bool
	}{}
	rows, err = p.db.Query(`SELECT owner, si, last_change, reached FROM objects_owned`)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var owner, si []byte
		var h struct {
			lastChange int64
			reached    bool
		}
		if err := rows.Scan(&owner, &si, &h.lastChange, &h.reached); err != nil {
			rows.Close()
			return nil, nil, err
		}
		var key objectKey
		copy(key.Owner[:], owner)
		copy(key.StorageIndex[:], si)
		history[key] = h
	}
	rows.Close()

	g := &Grid{Servers: servers, Copies: map[string]int{}}
	if conv != nil {
		g.Conversion = &Conversion{From: encodingOf(conv.From.K, conv.From.N), To: encodingOf(conv.To.K, conv.To.N), Deadline: conv.Deadline}
		if d, err := conv.DeadlineTime(); err == nil && !now.Before(d) {
			g.Conversion.Counting = true
		}
	}
	var objects []Object
	var reachedNow []objectKey
	for _, key := range order {
		rs := bySI[key]
		si := key.StorageIndex
		// The descriptor the holders agree on: the one most servers
		// report. A server has one vote however many rows it sends, so one
		// server cannot outvote the others by reporting more shares.
		votes := map[[32]byte]map[identity.Key]bool{}
		for _, r := range rs {
			if votes[r.dhash] == nil {
				votes[r.dhash] = map[identity.Key]bool{}
			}
			votes[r.dhash][r.device] = true
		}
		var best [32]byte
		bestN := -1
		for h, devs := range votes {
			if n := len(devs); n > bestN || (n == bestN && string(h[:]) < string(best[:])) {
				best, bestN = h, n
			}
		}
		o := Object{StorageIndex: si, Owner: key.Owner, Hash: best, Holders: map[identity.Key][]uint8{}, Conflict: len(votes) > 1}
		// The k and the n: what most servers say, one vote a server, and
		// none for a server that says two. Written here the long way,
		// for every object, with no path for the ones whose rows agree.
		says := map[identity.Key]map[encoded]bool{}
		tally := map[encoded]int{}
		for _, r := range rs {
			if r.dhash != best {
				continue
			}
			if says[r.device] == nil {
				says[r.device] = map[encoded]bool{}
			}
			says[r.device][encoded{r.k, r.nn}] = true
			tally[encoded{r.k, r.nn}] += 0
		}
		for _, pairs := range says {
			if len(pairs) == 1 {
				for p := range pairs {
					tally[p]++
				}
			}
		}
		var pairs []encoded
		for p := range tally {
			pairs = append(pairs, p)
		}
		kind := func(p encoded) int {
			switch {
			case p.k == enc.K && p.n == enc.N:
				return 0
			case conv != nil && p.k == conv.From.K && p.n == conv.From.N:
				return 1
			case p.k >= 1 && p.n > p.k && p.n <= 255:
				return 2
			}
			return 3
		}
		sort.Slice(pairs, func(i, j int) bool {
			p, q := pairs[i], pairs[j]
			switch {
			case tally[p] != tally[q]:
				return tally[p] > tally[q]
			case kind(p) != kind(q):
				return kind(p) < kind(q)
			case p.n != q.n:
				return p.n > q.n
			}
			return p.k < q.k
		})
		o.K, o.N = pairs[0].k, pairs[0].n
		sure := 2*tally[pairs[0]] > len(says)
		distinct := map[uint8]bool{}
		total := 0
		largest := map[identity.Key]int64{}
		for _, r := range rs {
			if r.dhash != best {
				continue
			}
			if r.k != o.K || r.nn != o.N || int(r.n) >= o.N {
				o.Conflict = true
				continue
			}
			largest[r.device] = max(largest[r.device], r.size)
			o.Holders[r.device] = append(o.Holders[r.device], r.n)
			distinct[r.n] = true
			total++
			g.Bytes += r.size
		}
		// The size of a share: the middle one of each server's largest,
		// the lower of two.
		var sizes []int64
		for _, s := range largest {
			sizes = append(sizes, s)
		}
		sort.Slice(sizes, func(i, j int) bool { return sizes[i] < sizes[j] })
		if len(sizes) > 0 {
			o.Size = sizes[(len(sizes)-1)/2]
		}
		for n := range distinct {
			o.Shares = append(o.Shares, n)
		}
		sort.Slice(o.Shares, func(i, j int) bool { return o.Shares[i] < o.Shares[j] })
		for n := 0; n < o.N; n++ {
			if !distinct[uint8(n)] {
				o.Missing = append(o.Missing, uint8(n))
			}
		}
		// Deleted, for the hub, is what most of the servers concerned say:
		// those that hold a share of the object and those that report a
		// tombstone for this owner and this descriptor. One server's
		// tombstone does not take an object out of repair; a real deletion
		// that has reached only a minority shows as under-placed until the
		// owner's next cleanup has sent the token to the rest, and a repair
		// scheduled meanwhile is refused by the servers that have it.
		concerned := map[identity.Key]bool{}
		for dev := range o.Holders {
			concerned[dev] = true
		}
		reporting := map[identity.Key]bool{}
		for _, t := range tomb[key] {
			if t.owner == o.Owner && t.dhash == best {
				concerned[t.device] = true
				reporting[t.device] = true
			}
		}
		o.Tombstoned = 2*len(reporting) > len(concerned)
		o.Spread = len(o.Holders)
		o.Target = min(o.N, servers)
		o.Placed = sure && len(o.Shares) == o.N && o.Spread >= o.Target
		o.Readable = len(o.Shares) >= o.K
		if total > o.N {
			o.Surplus = total - o.N
		}
		h := history[key]
		o.Reached = h.reached
		o.LastChange = time.Unix(h.lastChange, 0)
		if o.Placed && !h.reached {
			o.Reached = true
			reachedNow = append(reachedNow, key)
		}
		switch {
		case o.Tombstoned, o.Placed:
		case o.Reached:
			o.Need = "repair" // it had every share: a server died or a share failed its check
		case now.Sub(o.LastChange) >= quiescence:
			o.Need = "repair"
		default:
			o.Need = "quiescing"
			o.Arriving = now.Sub(o.LastChange) < arriving
		}
		objects = append(objects, o)
		g.Objects++
		// A deleted object is neither placed nor under-placed: it counts
		// as tombstoned while a server still reports a share of it, and a
		// record kept after the purge is bookkeeping.
		if o.Tombstoned {
			g.Tombstoned++
			continue
		}
		if c := g.Conversion; c != nil {
			c.Objects++
			if o.K == enc.K && o.N == enc.N {
				c.Converted++
			} else {
				c.OldBytes += o.Size * int64(len(o.Shares))
			}
		}
		if o.Conflict {
			g.Conflicts++
		}
		if o.Arriving {
			g.Arriving++
			continue
		}
		g.Copies[fmt.Sprint(len(o.Shares))]++
		if o.Placed {
			g.Placed++
		} else {
			g.UnderPlaced++
		}
		if !o.Readable {
			g.Unreadable++
		}
		if o.Surplus > 0 {
			g.Surplus++
		}
		switch o.Need {
		case "quiescing":
			g.Quiescing++
		case "repair":
			if o.Readable {
				g.Repair++
			} else {
				g.BeyondRepair++
			}
		}
	}
	if len(reachedNow) > 0 {
		tx, err := p.db.Begin()
		if err != nil {
			return nil, nil, err
		}
		for _, key := range reachedNow {
			if _, err := tx.Exec(`UPDATE objects_owned SET reached = 1 WHERE owner = ? AND si = ?`, key.Owner[:], key.StorageIndex[:]); err != nil {
				_ = tx.Rollback()
				return nil, nil, err
			}
		}
		if err := tx.Commit(); err != nil {
			return nil, nil, err
		}
	}
	return objects, g, nil
}

func (p *placement) usageReference(old *manifest.Encoding, counting bool) (bytes, oldBytes map[identity.Key]int64, objects, oldObjects map[identity.Key]int, err error) {
	bytes, oldBytes, objects, oldObjects = map[identity.Key]int64{}, map[identity.Key]int64{}, map[identity.Key]int{}, map[identity.Key]int{}
	rows, err := p.db.Query(`SELECT owner, k, nn, SUM(size), COUNT(DISTINCT si) FROM shares GROUP BY owner, k, nn`)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var owner []byte
		var k, nn int
		var b int64
		var n int
		if err := rows.Scan(&owner, &k, &nn, &b, &n); err != nil {
			return nil, nil, nil, nil, err
		}
		var key identity.Key
		copy(key[:], owner)
		objects[key] += n
		if old != nil && k == old.K && nn == old.N {
			oldBytes[key] += b
			oldObjects[key] += n
			if !counting {
				continue
			}
		}
		bytes[key] += b
	}
	return bytes, oldBytes, objects, oldObjects, rows.Err()
}

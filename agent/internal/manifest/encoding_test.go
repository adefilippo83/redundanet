package manifest

import "testing"

func networkOf(k, n, servers int, from *Encoding) *Manifest {
	m := &Manifest{Network: Network{Name: "testnet", Encoding: Encoding{K: k, N: n}}, Storage: make([]StorageDevice, servers)}
	if from != nil {
		m.Network.EncodingTransition = &Transition{From: *from, To: m.Network.Encoding, Deadline: "2020-01-01"}
	}
	return m
}

// An owner's device stores under the network's encoding and under the
// one a transition retires, for as long as the manifest carries the
// transition, its deadline passed or not. Repair is for those and for an
// encoding that asks no more of the network than its own: no more share
// numbers, and no more bytes stored for each byte of the object.
func TestWhatANetworkStoresUnderAndRepairs(t *testing.T) {
	plain := networkOf(2, 4, 7, nil)
	changing := networkOf(2, 4, 7, &Encoding{K: 3, N: 10})
	for _, c := range []struct {
		m               *Manifest
		k, n            int
		stores, repairs bool
	}{
		{plain, 2, 4, true, true},
		{plain, 2, 3, false, true},   // fewer shares, less for each byte
		{plain, 1, 2, false, true},   // fewer shares, as much for each byte
		{plain, 3, 4, false, true},   // as many shares, less for each byte
		{plain, 1, 3, false, false},  // more for each byte
		{plain, 1, 4, false, false},  // more for each byte
		{plain, 3, 5, false, false},  // more shares
		{plain, 3, 10, false, false}, // an encoding no transition names
		{plain, 1, 255, false, false},
		{plain, 0, 4, false, false}, // no encoding at all
		{plain, 4, 4, false, false},
		{plain, 5, 4, false, false},
		{plain, -1, 2, false, false},
		{changing, 2, 4, true, true},
		{changing, 3, 10, true, true}, // the one the transition retires, past its deadline too
		{changing, 2, 3, false, true},
		{changing, 3, 9, false, false},
	} {
		if got := c.m.Stores(c.k, c.n); got != c.stores {
			t.Errorf("an owner stores under %d-of-%d: %v, want %v", c.k, c.n, got, c.stores)
		}
		if got := c.m.Repairs(c.k, c.n); got != c.repairs {
			t.Errorf("repair under %d-of-%d: %v, want %v", c.k, c.n, got, c.repairs)
		}
	}
}

// The most share numbers of an object that a repair leaves on one
// server is what placement gives a server when as many of the listed
// servers are gone as the encoding survives: one wherever the manifest
// lists 2n - k servers or more, and never more than ceil(n / k).
func TestTheShareNumbersARepairLeavesOnOneServer(t *testing.T) {
	for _, c := range []struct{ k, n, servers, want int }{
		{2, 4, 7, 1},
		{2, 4, 6, 1}, // 2n - k
		{2, 4, 5, 2}, // two gone leave three for four shares
		{2, 4, 4, 2}, // two gone leave two
		{2, 4, 3, 2}, // fewer listed than shares: never fewer than k servers
		{2, 4, 2, 2},
		{2, 4, 1, 2},
		{2, 4, 0, 2},
		{2, 3, 3, 2}, // one gone leaves two for three shares
		{2, 3, 4, 1},
		{2, 3, 7, 1}, // an earlier encoding on today's list
		{1, 2, 2, 2},
		{1, 2, 3, 1},
		{3, 10, 20, 1},
		{3, 10, 17, 1}, // 2n - k
		{3, 10, 16, 2},
		{3, 10, 10, 4}, // ceil(n / k)
		{3, 10, 4, 4},
	} {
		if got := networkOf(c.k, c.n, c.servers, nil).PerServer(c.k, c.n); got != c.want {
			t.Errorf("%d-of-%d on %d servers: %d share numbers on one server, want %d", c.k, c.n, c.servers, got, c.want)
		}
	}
}

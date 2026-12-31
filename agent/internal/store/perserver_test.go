package store

import (
	"errors"
	"sync"
	"testing"
)

// A repair leaves a store with no more share numbers of an object than
// it was told placement gives one server. The shares that count are the
// ones the store holds whole, whoever stored them: one that was begun
// and left stands in no repair's way. A share that is here is answered
// as before; the owner's own device is held to no such number; and with
// no number given there is none.
func TestARepairLeavesAStoreNoMoreOfAnObjectThanPlacementGives(t *testing.T) {
	s, _ := newStore(t)
	o := newOwner(t, 1)
	ob := encode(t, o, data(3*4096+10, 4))
	whole := func(n uint8, most int) error {
		p, err := s.BeginRepair(ob.sd, n, most)
		if err != nil {
			return err
		}
		for seg := p.Resume(); seg < p.Segments(); seg++ {
			if err := p.WriteBlock(seg, ob.blocks[n][seg]); err != nil {
				t.Fatal(err)
			}
		}
		return p.Complete()
	}
	if err := whole(0, 1); err != nil {
		t.Fatalf("the first share number of an object: %v", err)
	}
	if _, err := s.BeginRepair(ob.sd, 1, 1); !errors.Is(err, ErrPerServer) {
		t.Fatalf("a second share number where one is the most: %v", err)
	}
	if _, err := s.BeginRepair(ob.sd, 0, 1); !errors.Is(err, ErrAlreadyComplete) {
		t.Fatalf("the share number that is here: %v", err)
	}
	// A share that was begun and left does not count: another number
	// is stored beside it.
	p, err := s.BeginRepair(ob.sd, 1, 2)
	if err != nil {
		t.Fatalf("a second share number where two are the most: %v", err)
	}
	if err := p.WriteBlock(0, ob.blocks[1][0]); err != nil {
		t.Fatal(err)
	}
	p.Abort()
	if err := whole(2, 2); err != nil {
		t.Fatalf("a second share number beside one that was begun and left: %v", err)
	}
	// And the one that was left is not gone on with, now that the store
	// holds as many as the bound says.
	if _, err := s.BeginRepair(ob.sd, 1, 2); !errors.Is(err, ErrPerServer) {
		t.Fatalf("going on with a share that was left, where the store holds the most: %v", err)
	}
	if err := whole(2, 1); !errors.Is(err, ErrAlreadyComplete) {
		t.Fatalf("a share number that is here, where the store holds more than the most: %v", err)
	}
	// The owner's device, and a caller that gives no number.
	putAll(t, s, ob, 1)
	if err := whole(3, 0); err != nil {
		t.Fatalf("a share number with no bound given: %v", err)
	}
	pres, err := s.Has(o.member, ob.sd.Descriptor.StorageIndex)
	if err != nil || len(pres.Complete) != 4 {
		t.Fatalf("what the store holds: %+v %v", pres, err)
	}
	// Another object is counted by itself.
	second := encode(t, o, data(2*4096, 9))
	if p, err := s.BeginRepair(second.sd, 3, 1); err != nil {
		t.Fatalf("the first share number of another object: %v", err)
	} else {
		p.Abort()
	}
}

// The bound is held where a share is completed: of repairs that bring
// different share numbers of one object together, as many end as the
// bound says, and what the others wrote is taken away.
func TestRepairsThatComeTogetherDoNotBothEnd(t *testing.T) {
	s, _ := newStore(t)
	o := newOwner(t, 2)
	for round := 0; round < 20; round++ {
		ob := encode(t, o, data(4096+round, byte(round)))
		var wg sync.WaitGroup
		var mu sync.Mutex
		ended, refused := 0, 0
		start := make(chan struct{})
		for n := uint8(0); n < 4; n++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				err := func() error {
					p, err := s.BeginRepair(ob.sd, n, 1)
					if err != nil {
						return err
					}
					for seg := p.Resume(); seg < p.Segments(); seg++ {
						if err := p.WriteBlock(seg, ob.blocks[n][seg]); err != nil {
							p.Abort()
							return err
						}
					}
					return p.Complete()
				}()
				mu.Lock()
				defer mu.Unlock()
				switch {
				case err == nil:
					ended++
				case errors.Is(err, ErrPerServer):
					refused++
				default:
					t.Errorf("a repair beside others: %v", err)
				}
			}()
		}
		close(start)
		wg.Wait()
		if ended != 1 || refused != 3 {
			t.Fatalf("round %d: %d repairs ended and %d were refused, where one share number is the most", round, ended, refused)
		}
		pres, err := s.Has(o.member, ob.sd.Descriptor.StorageIndex)
		if err != nil || pres == nil || len(pres.Complete) != 1 || len(pres.Partial) != 0 {
			t.Fatalf("round %d: what the store holds after them: %+v %v", round, pres, err)
		}
	}
}

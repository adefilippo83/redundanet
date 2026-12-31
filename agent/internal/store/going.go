package store

import (
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/object"
)

// A server gives a surplus share up on the word of the others that hold
// its number. Two servers that hold the same number and ask each other at
// the same moment would each hear that the other has it, and both would
// remove their copy. So the rule is to write and then to read: a server
// marks the share as going before it asks, and from that moment tells
// every other device what it holds without that share. Of two servers
// that give up the same number together, at least one is asked after it
// marked, and the other keeps its copy on that answer.
//
// The mark is in memory and nowhere else. A release is one run of this
// process: when the process ends in the middle of one, the share was not
// removed and the mark is gone with the run that set it.

type goingKey struct {
	owner identity.Key
	si    object.StorageIndex
	n     uint8
}

// Going marks a share as one this server is about to give up, and returns
// what takes the mark away: called when the share was removed, and when
// it was kept after all. From the mark until then Answer leaves the share
// out. The share itself is not touched: it is read and served as before.
func (s *Store) Going(owner identity.Key, si object.StorageIndex, n uint8) (done func()) {
	k := goingKey{owner: owner, si: si, n: n}
	s.goingMu.Lock()
	if s.going == nil {
		s.going = map[goingKey]int{}
	}
	s.going[k]++
	s.goingMu.Unlock()
	return func() {
		s.goingMu.Lock()
		if s.going[k]--; s.going[k] <= 0 {
			delete(s.going, k)
		}
		s.goingMu.Unlock()
	}
}

// Answer is Has as another device is told it: what this server holds of
// an owner's object, without the shares it is about to give up. A mark is
// set or taken away at no moment in the middle of an answer.
func (s *Store) Answer(owner identity.Key, si object.StorageIndex) (*Presence, error) {
	s.goingMu.RLock()
	defer s.goingMu.RUnlock()
	p, err := s.Has(owner, si)
	if err != nil || p == nil || len(s.going) == 0 {
		return p, err
	}
	kept := p.Complete[:0:0]
	for _, n := range p.Complete {
		if s.going[goingKey{owner: owner, si: si, n: n}] == 0 {
			kept = append(kept, n)
		}
	}
	p.Complete = kept
	return p, nil
}

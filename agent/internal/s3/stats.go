package s3

import (
	"sync"
	"time"
)

// stats are the trial's counters, logged with each fold and on request.
type stats struct {
	mu sync.Mutex
	s  Stats
}

// Stats is a copy of the counters.
type Stats struct {
	Commits       int           // roots written for changes
	Records       int           // changes they carried
	CommitTime    time.Duration //
	CommitMax     time.Duration //
	DuringFold    int           // of them, written while a fold was at work
	DuringFoldMax time.Duration // the longest of those
	NoteMax       int           // the longest note a root carried
	NoteBytes     int64         // the notes of all those roots together
	Waits         int           // writes that waited for a fold at the tail's limit
	WaitTime      time.Duration //
	Folds         int           //
	Aborts        int           // folds given up because the buckets were read again
	FoldTime      time.Duration //
	FoldMax       time.Duration //
	Listings      int           // listings written
	ListingBytes  int64         //
	Kept          int           // pages a fold found stored and did not write again
	FromDisk      int           // listings read from the device's disk
	FromNetwork   int           // listings read from the network
	Evicted       int           // folders whose children were dropped from memory
}

func (s *stats) commit(records, note int, d time.Duration, folding bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.s.Commits++
	s.s.Records += records
	s.s.CommitTime += d
	s.s.NoteBytes += int64(note)
	if d > s.s.CommitMax {
		s.s.CommitMax = d
	}
	if note > s.s.NoteMax {
		s.s.NoteMax = note
	}
	if folding {
		s.s.DuringFold++
		if d > s.s.DuringFoldMax {
			s.s.DuringFoldMax = d
		}
	}
}

func (s *stats) wait(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.s.Waits++
	s.s.WaitTime += d
}

func (s *stats) listing(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.s.Listings++
	s.s.ListingBytes += int64(n)
}

func (s *stats) kept() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.s.Kept++
}

func (s *stats) read(disk bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if disk {
		s.s.FromDisk++
	} else {
		s.s.FromNetwork++
	}
}

func (s *stats) evict() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.s.Evicted++
}

func (s *stats) abort() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.s.Aborts++
}

func (s *stats) fold(_ int, d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.s.Folds++
	s.s.FoldTime += d
	if d > s.s.FoldMax {
		s.s.FoldMax = d
	}
}

// Stats reports the counters.
func (g *Gateway) Stats() Stats {
	g.stats.mu.Lock()
	defer g.stats.mu.Unlock()
	return g.stats.s
}

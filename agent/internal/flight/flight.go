// Package flight bounds what a job has with the storage servers at the
// same time. One file after the other, a job cost a few exchanges with
// the servers for each object and the connection stood idle between
// them; with no bound, a job would hold as many objects in memory and in
// its spool as a folder has files. A backup run, a restore, a restore
// test and the cleanup's walk all take their turn here: so many pieces of
// work at once, and no more than so many bytes of them together, so a
// large object goes alone, as every object did.
package flight

import (
	"context"
	"sync"
)

// AtOnce and Bytes are what a job has in flight unless it says otherwise:
// eight pieces of work, and 32 MiB of them together.
const (
	AtOnce       = 8
	Bytes  int64 = 32 << 20
)

// Room is how much is in flight now, and how much may be.
type Room struct {
	n     int
	bytes int64

	// turn is held by the one that waits for room: whoever comes after
	// waits behind it, so a large piece of work is not kept out for as
	// long as smaller ones keep coming.
	turn chan struct{}

	mu       sync.Mutex
	nowN     int
	nowBytes int64
	freed    chan struct{} // closed when something leaves
}

// NewRoom is room for n pieces of work at once and bytes of them
// together. A piece larger than bytes counts as bytes: it is let in when
// nothing else is in flight.
func NewRoom(n int, bytes int64) *Room {
	return &Room{n: max(n, 1), bytes: max(bytes, 1), turn: make(chan struct{}, 1), freed: make(chan struct{})}
}

// N is how many pieces of work the room lets in at once.
func (m *Room) N() int { return m.n }

// Enter waits for room for one more piece of work of the given size and
// takes it. It answers false when ctx has ended, room or not: a job that
// was stopped begins nothing more.
func (m *Room) Enter(ctx context.Context, size int64) bool {
	size = min(max(size, 0), m.bytes)
	select {
	case m.turn <- struct{}{}:
	case <-ctx.Done():
		return false
	}
	defer func() { <-m.turn }()
	for {
		if ctx.Err() != nil {
			return false
		}
		m.mu.Lock()
		if m.nowN < m.n && (m.nowN == 0 || m.nowBytes+size <= m.bytes) {
			m.nowN++
			m.nowBytes += size
			m.mu.Unlock()
			return true
		}
		freed := m.freed
		m.mu.Unlock()
		select {
		case <-freed:
		case <-ctx.Done():
			return false
		}
	}
}

// Leave gives back what Enter took for a piece of work of this size.
func (m *Room) Leave(size int64) {
	size = min(max(size, 0), m.bytes)
	m.mu.Lock()
	m.nowN--
	m.nowBytes -= size
	close(m.freed)
	m.freed = make(chan struct{})
	m.mu.Unlock()
}

// Run does the work it is given and whatever that work pushes, the last
// pushed first, as many pieces at once as the room lets in, each counted
// by its weight. It returns when nothing is left: nil then; the first
// error a piece of work returned, after which no other is begun; or ctx's
// error when ctx ended first. do may push from any goroutine while it
// runs, and not after it returned.
func Run[T any](outer context.Context, room *Room, weight func(T) int64, first []T, do func(ctx context.Context, item T, push func(...T)) error) error {
	ctx, cancel := context.WithCancel(outer)
	defer cancel()
	var (
		mu    sync.Mutex
		wake  = sync.NewCond(&mu)
		stack = append([]T(nil), first...)
		busy  int
		fault error
	)
	push := func(items ...T) {
		if len(items) == 0 {
			return
		}
		mu.Lock()
		stack = append(stack, items...)
		mu.Unlock()
		wake.Broadcast()
	}
	worker := func() {
		for {
			mu.Lock()
			// A worker waits only while another is at work, and that one
			// wakes it when it is done: also after a stop, which the
			// work is told of through its context.
			for len(stack) == 0 && busy > 0 && fault == nil && ctx.Err() == nil {
				wake.Wait()
			}
			if len(stack) == 0 || fault != nil || ctx.Err() != nil {
				mu.Unlock()
				wake.Broadcast()
				return
			}
			item := stack[len(stack)-1]
			var zero T
			stack[len(stack)-1] = zero
			stack = stack[:len(stack)-1]
			busy++
			mu.Unlock()

			var err error
			w := weight(item)
			if room.Enter(ctx, w) {
				err = do(ctx, item, push)
				room.Leave(w)
			}
			mu.Lock()
			busy--
			if err != nil && fault == nil {
				fault = err
				cancel()
			}
			mu.Unlock()
			wake.Broadcast()
		}
	}
	var workers sync.WaitGroup
	for i := 0; i < room.N(); i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			worker()
		}()
	}
	workers.Wait()
	mu.Lock()
	defer mu.Unlock()
	if fault != nil {
		return fault
	}
	return outer.Err()
}

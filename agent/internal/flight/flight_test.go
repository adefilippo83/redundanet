package flight

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// watch counts what is in a room: how many at once and how many bytes.
type watch struct {
	mu          sync.Mutex
	n, most     int
	bytes, peak int64 // peak: the most bytes while more than one was in
}

func (w *watch) in(size int64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.n++
	w.bytes += size
	w.most = max(w.most, w.n)
	if w.n > 1 {
		w.peak = max(w.peak, w.bytes)
	}
}

func (w *watch) out(size int64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.n--
	w.bytes -= size
}

// A room lets in as many as it has room for, and as many bytes: small
// pieces go together as far as they fit and a piece larger than the room
// goes alone.
func TestARoomBoundsHowManyAndHowMuch(t *testing.T) {
	const n, bytes = 4, 1000
	room := NewRoom(n, bytes)
	var w watch
	var alone atomic.Bool
	alone.Store(true)
	var wg sync.WaitGroup
	sizes := []int64{300, 300, 300, 300, 5000, 100, 100, 100, 100, 100, 100, 900, 200, 5000, 1, 1, 1, 1, 1, 1}
	for round := 0; round < 20; round++ {
		for _, size := range sizes {
			if !room.Enter(context.Background(), size) {
				t.Fatal("no room, and nothing ended")
			}
			w.in(size)
			if size > bytes {
				w.mu.Lock()
				if w.n != 1 {
					alone.Store(false)
				}
				w.mu.Unlock()
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				time.Sleep(200 * time.Microsecond)
				w.out(size)
				room.Leave(size)
			}()
		}
	}
	wg.Wait()
	if w.most != n {
		t.Fatalf("%d were in at once, the room is for %d", w.most, n)
	}
	// A piece larger than the room is in alone, so two or more are never
	// more than the room together.
	if w.peak > bytes || !alone.Load() {
		t.Fatalf("%d bytes were in together, the room is for %d; a large piece alone: %v", w.peak, bytes, alone.Load())
	}
}

// A job that was stopped is let in nowhere, with room or without, and one
// that waits for room when the stop comes does not wait on.
func TestAStoppedJobIsNotLetIn(t *testing.T) {
	room := NewRoom(1, 10)
	stopped, cancel := context.WithCancel(context.Background())
	cancel()
	// More than once: the room has more than one place where it may see
	// the stop, and must see it in each.
	for i := 0; i < 64; i++ {
		if room.Enter(stopped, 1) {
			t.Fatal("a stopped job was let in because there was room")
		}
	}
	if !room.Enter(context.Background(), 1) {
		t.Fatal("no room in an empty room")
	}
	ctx, cancel := context.WithCancel(context.Background())
	got := make(chan bool, 1)
	go func() { got <- room.Enter(ctx, 1) }()
	select {
	case in := <-got:
		t.Fatalf("let in (%v) to a full room", in)
	case <-time.After(50 * time.Millisecond):
	}
	cancel()
	select {
	case in := <-got:
		if in {
			t.Fatal("a job stopped while it waited was let in")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a job stopped while it waited for room waits on")
	}
	// The room it did not take is there for the next.
	room.Leave(1)
	if !room.Enter(context.Background(), 1) {
		t.Fatal("no room after the only one in left")
	}
}

// A large piece of work that waits for the room to empty is not passed by
// the smaller ones that come after it, for as long as they keep coming.
func TestALargePieceIsNotKeptOut(t *testing.T) {
	room := NewRoom(4, 100)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for i := 0; i < 2; i++ {
		if !room.Enter(ctx, 10) {
			t.Fatal("no room")
		}
	}
	large := make(chan struct{})
	go func() {
		if room.Enter(ctx, 1000) {
			close(large)
		}
	}()
	// It waits, with the turn; the small ones behind it wait with it.
	for i := 0; len(room.turn) == 0 && i < 2000; i++ {
		time.Sleep(time.Millisecond)
	}
	var passed atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if room.Enter(ctx, 10) {
				select {
				case <-large:
				default:
					passed.Add(1)
				}
				room.Leave(10)
			}
		}()
	}
	time.Sleep(50 * time.Millisecond)
	room.Leave(10)
	room.Leave(10)
	select {
	case <-large:
	case <-ctx.Done():
		t.Fatal("the large piece was never let in")
	}
	room.Leave(1000)
	wg.Wait()
	if n := passed.Load(); n != 0 {
		t.Fatalf("%d smaller pieces were let in before the large one that waited", n)
	}
}

// Run does everything it is given and everything that pushes, as many at
// once as the room lets in and no more.
func TestRunDoesWhatIsPushed(t *testing.T) {
	const n = 5
	room := NewRoom(n, 1<<20)
	var w watch
	var done atomic.Int64
	// The first pieces of work wait until the room is full, once.
	met := make(chan struct{})
	var once sync.Once
	// Trees: every piece of work of depth d pushes three of depth d-1.
	err := Run(context.Background(), room, func(int) int64 { return 1 }, []int{4, 4, 4, 4, 4}, func(ctx context.Context, depth int, push func(...int)) error {
		w.in(1)
		defer w.out(1)
		w.mu.Lock()
		full := w.n == n
		w.mu.Unlock()
		if full {
			once.Do(func() { close(met) })
		}
		select {
		case <-met:
		case <-time.After(20 * time.Second):
			t.Error("the room was never full: the work is not done side by side")
			once.Do(func() { close(met) }) // said once: the others do not wait
		}
		done.Add(1)
		if depth > 0 {
			push(depth-1, depth-1)
			push(depth - 1)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Five times 1 + 3 + 9 + 27 + 81.
	if done.Load() != 5*121 {
		t.Fatalf("%d pieces of work done of %d", done.Load(), 5*121)
	}
	if w.most != n {
		t.Fatalf("%d were at work at once, the room is for %d", w.most, n)
	}
	if err := Run(context.Background(), room, func(int) int64 { return 1 }, nil, func(context.Context, int, func(...int)) error {
		t.Error("work done when there was none")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// The first piece of work that fails ends the run with its error: what is
// at work is told through its context, and nothing more is begun.
func TestRunEndsAtTheFirstError(t *testing.T) {
	const n = 4
	room := NewRoom(n, 1<<20)
	fault := errors.New("this one does not read")
	var begun, atWork atomic.Int64
	items := make([]int, 200)
	for i := range items {
		items[i] = i
	}
	// The stack is taken from its end: 199 is the first. It fails when
	// the others of the room are at work, and they go on until they are
	// told.
	err := Run(context.Background(), room, func(int) int64 { return 1 }, items, func(ctx context.Context, i int, push func(...int)) error {
		begun.Add(1)
		if i == 199 {
			for atWork.Load() != n-1 {
				time.Sleep(time.Millisecond)
			}
			return fault
		}
		atWork.Add(1)
		select {
		case <-ctx.Done():
		case <-time.After(20 * time.Second):
			t.Error("the work in flight was not told that another failed")
		}
		return nil
	})
	if !errors.Is(err, fault) {
		t.Fatalf("the run ended with %v", err)
	}
	if begun.Load() != n {
		t.Fatalf("%d pieces of work were begun; %d were at work when one failed", begun.Load(), n)
	}
}

// A run that is stopped ends with the context's error, and returns when
// the work it had begun has returned.
func TestRunEndsWhenItIsStopped(t *testing.T) {
	room := NewRoom(3, 1<<20)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var atWork, done atomic.Int64
	ended := make(chan error, 1)
	go func() {
		ended <- Run(ctx, room, func(int) int64 { return 1 }, []int{1, 2, 3, 4, 5, 6, 7, 8, 9}, func(ctx context.Context, i int, push func(...int)) error {
			atWork.Add(1)
			defer atWork.Add(-1)
			<-ctx.Done()
			time.Sleep(20 * time.Millisecond)
			done.Add(1)
			return nil
		})
	}()
	for atWork.Load() != 3 {
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case err := <-ended:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("a stopped run ended with %v", err)
		}
		if atWork.Load() != 0 || done.Load() != 3 {
			t.Fatalf("the run returned with %d at work and %d of the 3 begun done", atWork.Load(), done.Load())
		}
	case <-time.After(20 * time.Second):
		t.Fatal("a stopped run did not end")
	}
	// Work that waits for more to be pushed is stopped too.
	ctx2, cancel2 := context.WithCancel(context.Background())
	hold := make(chan struct{})
	go func() {
		ended <- Run(ctx2, NewRoom(4, 1<<20), func(int) int64 { return 1 }, []int{1}, func(ctx context.Context, i int, push func(...int)) error {
			<-hold
			return nil
		})
	}()
	time.Sleep(20 * time.Millisecond)
	cancel2()
	close(hold)
	select {
	case err := <-ended:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("a stopped run ended with %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("a stopped run whose workers waited for work did not end")
	}
}

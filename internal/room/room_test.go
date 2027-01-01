package room

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

const mib = 1 << 20

// computer is one whose memory a test sets, and what the Gate said.
type computer struct {
	mu  sync.Mutex
	m   Memory
	err error
	log strings.Builder
}

func (c *computer) set(f func(*computer)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	f(c)
}

func gate(most int, free uint64) (*Gate, *computer) {
	c := &computer{m: Memory{Free: free, Total: 1000 * mib}} // so 512 MiB are for other programs
	g := NewGate(most, Read, func(f string, a ...any) { c.set(func(c *computer) { fmt.Fprintf(&c.log, f, a...) }) })
	g.read = func() (Memory, error) {
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.m, c.err
	}
	return g, c
}

// six are six bots of this many MiB each.
func six(names string, each uint64) (s []Seat) {
	for i := range 6 {
		s = append(s, Seat{Bot: fmt.Sprint(names, i), Memory: each * mib})
	}
	return s
}

func using(mibs ...uint64) (f []func() uint64) {
	for _, n := range mibs {
		f = append(f, func() uint64 { return n * mib })
	}
	return f
}

// starts is whether a table may start at once.
func starts(g *Gate, s []Seat) (*Place, bool) {
	p, _, _ := g.try(s)
	return p, p != nil
}

func TestThreads(t *testing.T) {
	for n, want := range map[int]int{1: 1, 2: 1, 3: 2, 7: 6, 8: 6, 9: 7, 32: 30} {
		if got := threads(n); got != want {
			t.Errorf("%d threads: %d tables, want %d", n, got, want)
		}
	}
}

// The first table needs its bots' memory, what it takes beside them, and
// room to start one of them again: to the byte, and nothing for others.
func TestTheFirstTable(t *testing.T) {
	const need = 6*100*mib + 6*perProcess + perTable + 100*mib + perProcess
	g, _ := gate(8, need)
	if _, ok := starts(g, six("a", 100)); !ok {
		t.Error("a table that just fits doesn't start")
	}
	g, _ = gate(8, need-1)
	_, _, err := g.try(six("a", 100))
	var no *NoRoom
	if !errors.As(err, &no) || *no != (NoRoom{need, need - 1}) {
		t.Errorf("a byte too little: %v", err)
	}
	// Copies of a bot share its process.
	one := []Seat{{Bot: "a", Memory: 100 * mib}, {Bot: "a", Memory: 100 * mib}}
	g, _ = gate(8, 2*100*mib+perProcess+perTable+100*mib+perProcess)
	if _, ok := starts(g, one); !ok {
		t.Error("two copies of a bot are charged for two processes")
	}
}

// A second table leaves the first the memory it may still come to use, and
// the computer's other programs theirs.
func TestTheNextTable(t *testing.T) {
	g, c := gate(8, 1<<40)
	p, _ := starts(g, six("a", 100))
	p.Loaded(using(40, 40, 40, 40, 40, 300)) // 5 x 60 may come; one is past its limit
	const need = 5*60*mib + 6*100*mib + perTable + 100*mib + 2*perProcess + 512*mib
	c.m.Free = need - 1
	if _, ok := starts(g, six("a", 100)); ok {
		t.Error("it starts, a byte short")
	}
	if want := "Playing 1 at a time for now: this computer is short of memory for more.\n"; c.log.String() != want {
		t.Errorf("said %q", c.log.String())
	}
	starts(g, six("a", 100))
	if n := strings.Count(c.log.String(), "\n"); n != 1 {
		t.Errorf("said it %d times", n)
	}
	c.m.Free = need
	if _, ok := starts(g, six("a", 100)); !ok {
		t.Error("it doesn't start though it fits")
	}
}

// While a table loads, all it may use is kept for it, its processes too.
func TestATableThatLoads(t *testing.T) {
	g, c := gate(8, 1<<40)
	starts(g, six("a", 100))
	c.m.Free = 2*(6*100*mib+perTable) + 6*perProcess + 100*mib + 2*perProcess + 512*mib
	if _, ok := starts(g, six("a", 100)); !ok {
		t.Error("it doesn't start though both fit")
	}
	g, _ = gate(8, 1<<40)
	starts(g, six("a", 100))
	g.read = func() (Memory, error) { return Memory{Free: c.m.Free - 1, Total: 1000 * mib}, nil }
	if _, ok := starts(g, six("a", 100)); ok {
		t.Error("it starts, a byte short")
	}
}

// Memory that a bot takes just as the computer is asked is not counted as
// free and as taken.
func TestABotGrowsMeanwhile(t *testing.T) {
	g, c := gate(8, 1<<40)
	p, _ := starts(g, six("a", 100))
	has := uint64(0)
	f := func() uint64 { return has }
	p.Loaded([]func() uint64{f, f, f, f, f, f})
	c.m.Free = 2*6*100*mib + perTable + 100*mib + 2*perProcess + 512*mib - 1
	read := g.read
	g.read = func() (Memory, error) { defer func() { has = 100 * mib }(); return read() }
	if _, ok := starts(g, six("a", 100)); ok {
		t.Error("it starts, a byte short")
	}
}

// The room to start a bot again is for the largest there is, wherever it
// sits.
func TestTheLargestStartsAgain(t *testing.T) {
	g, c := gate(8, 1<<40)
	p, _ := starts(g, six("a", 1024))
	p.Loaded(using(1024, 1024, 1024, 1024, 1024, 1024))
	c.m.Free = 6*10*mib + 6*perProcess + perTable + 1024*mib + 2*perProcess + 512*mib - 1
	if _, ok := starts(g, six("b", 10)); ok {
		t.Error("it starts with no room for the other table's bot")
	}
	c.m.Free++
	if _, ok := starts(g, six("b", 10)); !ok {
		t.Error("it doesn't start though it fits")
	}
}

// At most four bots, at different tables, are started again at one time.
func TestRoomToStartFourAgain(t *testing.T) {
	g, c := gate(9, 1<<40)
	for n := range 6 {
		c.m.Free = 6*100*mib + perTable + 100*mib + uint64(min(n+1, 4))*perProcess - 1
		if n == 0 {
			c.m.Free += 6 * perProcess
		} else {
			c.m.Free += 512 * mib
		}
		if _, ok := starts(g, six("a", 100)); ok {
			t.Errorf("beside %d tables, it starts a byte short", n)
		}
		c.m.Free++
		p, ok := starts(g, six("a", 100))
		if !ok {
			t.Fatalf("beside %d tables, it doesn't start though it fits", n)
		}
		p.Loaded(using(100, 100, 100, 100, 100, 100))
	}
}

// A bot of much compiled code needs twice that for its process and four times
// for a start; one of little needs no more than any.
func TestALargeBot(t *testing.T) {
	bots := func(names string, codes ...uint64) (s []Seat) {
		for i, n := range codes {
			s = append(s, Seat{Bot: fmt.Sprint(names, i), Memory: 100 * mib, Code: n})
		}
		return s
	}
	fits := func(g *Gate, c *computer, what string, s []Seat, need uint64) *Place {
		t.Helper()
		c.m.Free = need - 1
		if _, ok := starts(g, s); ok {
			t.Errorf("%s: starts, a byte short", what)
		}
		c.m.Free = need
		p, ok := starts(g, s)
		if !ok {
			t.Fatalf("%s: doesn't start though it fits", what)
		}
		return p
	}
	g, c := gate(8, 0)
	fits(g, c, "small ones", bots("a", 12*mib, 1, 0), 3*100*mib+3*perProcess+perTable+100*mib+perProcess)
	g, c = gate(8, 0)
	p := fits(g, c, "a large one", bots("a", 260*mib, 30*mib, 6*mib), 3*100*mib+(520+60)*mib+perProcess+perTable+100*mib+1040*mib)
	p.Loaded(using(100, 100, 100))
	// Its process is there, but it may be started again.
	fits(g, c, "beside it", bots("b", 6*mib), 100*mib+perProcess+perTable+100*mib+2*1040*mib+512*mib)
}

// A table that ends before its bots are loaded leaves no processes for the
// next.
func TestATableThatNeverLoaded(t *testing.T) {
	const need = 6*100*mib + 6*perProcess + perTable + 100*mib + perProcess
	g, c := gate(8, need)
	p, _ := starts(g, six("a", 100))
	p.Leave()
	c.m.Free = need - 1
	if _, ok := starts(g, six("a", 100)); ok {
		t.Error("the next starts, a byte short")
	}
	c.m.Free = need
	p, _ = starts(g, six("a", 100))
	p.Loaded(using(0, 0, 0, 0, 0, 0))
	p.Leave()
	c.m.Free = need - 6*perProcess
	if _, ok := starts(g, six("a", 100)); !ok {
		t.Error("the processes of one that loaded are charged again")
	}
}

// No sum of what bots may use overflows.
func TestMoreMemoryThanThereCanBe(t *testing.T) {
	g, _ := gate(8, 1<<40)
	if _, ok := starts(g, []Seat{{"a", 1<<64 - 1, 1<<64 - 1}, {"b", 1<<64 - 1, 1<<64 - 1}}); ok {
		t.Error("it starts")
	}
}

func TestPressure(t *testing.T) {
	g, c := gate(8, 1<<40)
	c.m.Pressed = true
	if _, ok := starts(g, six("a", 100)); !ok {
		t.Error("the first table doesn't start though it fits")
	}
	if _, ok := starts(g, six("a", 100)); ok {
		t.Error("a second table starts under pressure")
	}
	c.m.Pressed = false
	if _, ok := starts(g, six("a", 100)); !ok {
		t.Error("it doesn't start once the pressure is gone")
	}
}

// If the system doesn't say what is free, four at a time, or fewer.
func TestMemoryUnread(t *testing.T) {
	for most, want := range map[int]int{1: 1, 3: 3, 30: 4} {
		g, c := gate(most, 0)
		c.err = errors.New("no word")
		n := 0
		for i := range 10 {
			if i != 0 {
				c.err = errors.New("another reason")
			}
			if _, ok := starts(g, six("a", 1024)); ok {
				n++
			}
		}
		if n != want || strings.Count(c.log.String(), "\n") != 1 || c.log.String() != fmt.Sprintf("WARNING: botpoker can't tell how much memory is free on this computer (no word). It will play up to %d tables at a time. If your computer slows down, close other programs.\n", want) {
			t.Errorf("at most %d: %d start, and it said %q", most, n, c.log.String())
		}
	}
}

// A table that waits starts when another ends, or when other programs give
// back memory. It is an error only if none is under way, and stays so.
func TestEnterWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g, c := gate(2, 1<<40)
		ctx := t.Context()
		p, err := g.Enter(ctx, six("a", 100))
		if err != nil {
			t.Fatal(err)
		}
		second, _ := g.Enter(ctx, six("a", 100))
		at, begin := time.Duration(0), time.Now()
		go func() {
			time.Sleep(300 * time.Millisecond)
			p.Leave()
			p.Leave()
		}()
		third, err := g.Enter(ctx, six("a", 100)) // at most two
		if at = time.Since(begin); err != nil || at != 300*time.Millisecond {
			t.Errorf("the third table started after %v, %v", at, err)
		}
		third.Leave()

		c.set(func(c *computer) { c.m.Free = 0 })
		begin = time.Now()
		time.AfterFunc(20*time.Second, func() { c.set(func(c *computer) { c.m.Free = 1 << 40 }) })
		third, err = g.Enter(ctx, six("a", 100))
		if at = time.Since(begin); err != nil || at < 20*time.Second || at > 21*time.Second {
			t.Errorf("with memory given back after 20 s, it started after %v, %v", at, err)
		}
		third.Leave()
		second.Leave()

		c.set(func(c *computer) { c.m.Free = 7 * mib })
		begin = time.Now()
		_, err = g.Enter(ctx, six("a", 100))
		if at = time.Since(begin); !errors.As(err, new(*NoRoom)) || at != 4*time.Second {
			t.Errorf("no table under way and no room: %v after %v", err, at)
		}
		time.AfterFunc(2500*time.Millisecond, func() { c.set(func(c *computer) { c.m.Free = 1 << 40 }) })
		if p, err = g.Enter(ctx, six("a", 100)); err != nil {
			t.Errorf("memory that comes back a moment later: %v", err)
		}
		c.set(func(c *computer) { c.m.Free = 0 })
		ctx, cancel := context.WithCancel(ctx)
		begin = time.Now()
		time.AfterFunc(2500*time.Millisecond, cancel)
		if _, err = g.Enter(ctx, six("a", 100)); err != context.Canceled || time.Since(begin) != 2500*time.Millisecond {
			t.Errorf("cancelled as it waited: %v after %v", err, time.Since(begin))
		}
	})
}

// The looks that find too little for a first table are in a row: one that
// finds another table under way starts the count again.
func TestLooksInARow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g, c := gate(8, 3<<30)
		var at time.Duration
		var err error
		begin := time.Now()
		done := make(chan bool)
		go func() {
			_, err = g.Enter(t.Context(), six("big", 800))
			at = time.Since(begin)
			close(done)
		}()
		time.Sleep(3500 * time.Millisecond) // four looks
		p, ok := starts(g, six("small", 20))
		if !ok {
			t.Fatal("the small table doesn't start")
		}
		time.Sleep(time.Minute)
		p.Leave()
		time.AfterFunc(1500*time.Millisecond, func() { c.set(func(c *computer) { c.m.Free = 1 << 40 }) })
		if <-done; err != nil || at < 65*time.Second || at > 66*time.Second {
			t.Errorf("after %v: %v", at, err)
		}
	})
}

func TestNoRoomSays(t *testing.T) {
	const want = "the next table may need 7.1 GB of memory, and this computer has 3.0 GB free"
	if got := (&NoRoom{7_000_000_001, 3_099_999_999}).Error(); got != want {
		t.Errorf("%q", got)
	}
}

// Sessions of random bots on a computer of 8 GB where other programs come
// and go: all that the tables under way may use always fits, and every
// table gets its turn.
func TestItAlwaysFits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for seed := range uint64(30) {
			const total = 8 << 30
			r := rand.New(rand.NewPCG(seed, 1))
			var mu sync.Mutex
			var used, could, others int64
			most, now := 0, 0
			g, _ := gate(6, 0)
			g.read = func() (Memory, error) {
				mu.Lock()
				defer mu.Unlock()
				return Memory{Free: uint64(total - used - others), Total: total}, nil
			}
			var wg sync.WaitGroup
			for range 40 {
				seats := six(fmt.Sprint("b", r.IntN(3)), 32+r.Uint64N(300))
				p, err := g.Enter(t.Context(), seats)
				if err != nil {
					t.Fatalf("seed %d: %v", seed, err)
				}
				each := int64(seats[0].Memory)
				mu.Lock()
				could += 6 * each
				if now++; now > most {
					most = now
				}
				if could+others > total {
					t.Errorf("seed %d: %d MiB may be used of %d", seed, (could+others)>>20, total>>20)
				}
				others = r.Int64N(2 << 30)
				if could+others > total-1<<30 {
					others = 0
				}
				mu.Unlock()
				has := int64(0)
				grow := func(to int64) {
					mu.Lock()
					used += 6 * (to - has)
					has = to
					mu.Unlock()
				}
				grow(each / 4)
				var holds []func() uint64
				for range 6 {
					holds = append(holds, func() uint64 { mu.Lock(); defer mu.Unlock(); return uint64(has) })
				}
				p.Loaded(holds)
				long := time.Duration(1+r.IntN(60)) * time.Second
				wg.Go(func() {
					time.Sleep(long)
					grow(each)
					time.Sleep(long)
					mu.Lock()
					used -= 6 * has
					has = 0
					could -= 6 * each
					now--
					mu.Unlock()
					p.Leave()
				})
			}
			wg.Wait()
			if most < 2 {
				t.Errorf("seed %d: never more than %d at a time", seed, most)
			}
		}
	})
}

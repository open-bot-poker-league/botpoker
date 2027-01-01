package room

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"sync"
	"time"
)

// What a table takes beside its bots' own memory, measured on Linux.
const (
	perProcess = 48 << 20 // the least counted for a bot's process, or a start: with 12 MiB of compiled code or less, a table of one bot took up to 53 MiB in all and one of six up to 21 MiB a bot
	perTable   = 16 << 20 // of a table, in botpoker
)

// process is what the process of a bot new to the run takes, for a bot of
// this much compiled code: it is sent the code and loads it, and for a moment
// has it twice. Botpoker has its own copy already, from the bot's check.
func process(code uint64) uint64 { return max(perProcess, 2*code) }

// start is what starting a bot takes for a while: its process, and as much
// again in botpoker, which reads the code to send it. A table starts its bots
// one after another, so it needs this once.
func start(code uint64) uint64 { return max(perProcess, 4*code) }

// Restarts is the most bots that are started again at one time in all tables:
// package session keeps to it, and the Gate has room for that many
// processes. One table starts one at a time.
const Restarts = 4

// mostMemory is more than any seat's memory, and little enough for a sum.
const mostMemory = 1 << 40

// unread is the most tables at once if the system doesn't say what memory
// is free.
const unread = 4

// Threads is how many tables the computer's processor plays at once: one
// for each thread this program may use but one, or but two if there are
// eight or more, so that the computer stays usable and bots are not late.
func Threads() int { return threads(runtime.GOMAXPROCS(0)) }

func threads(n int) int {
	if n >= 8 {
		return n - 2
	}
	return max(1, n-1)
}

// Seat is a bot at a table that is to start.
type Seat struct {
	Bot    string // the same for copies that share a process
	Memory uint64 // the most the copy may use
	Code   uint64 // the size of its compiled code
}

// Gate lets tables start one after another, as there is room. A copy that
// is playing has its memory kept for it: a table starts only if there is
// enough for all that the tables under way may still come to use, for all
// that its own bots may, and for bots started again: the memory of one, the
// largest, and a process for each table, up to Restarts.
type Gate struct {
	most  int
	read  func() (Memory, error)
	logf  func(string, ...any)
	every time.Duration // between two looks at the memory

	mu           sync.Mutex
	places       map[*Place]bool
	bots         map[string]bool // that a table has loaded: their processes stay
	left         chan struct{}   // closed, and made anew, when a table ends
	said         string
	warnedUnread bool
}

// NewGate is a Gate for at most this many tables at once, which has the
// memory there is from read (Read, but for a test), and says on
// logf when memory is what holds tables back.
func NewGate(most int, read func() (Memory, error), logf func(string, ...any)) *Gate {
	return &Gate{most: max(1, most), read: read, logf: logf, every: time.Second,
		places: map[*Place]bool{}, bots: map[string]bool{}, left: make(chan struct{})}
}

// Place is a table that has started.
type Place struct {
	g     *Gate
	seats []Seat
	holds []func() uint64 // what each of its bots uses now; nil until they are loaded
}

// NoRoom is that not even one table fits in the memory that is free.
type NoRoom struct{ Need, Free uint64 }

func (e *NoRoom) Error() string {
	return fmt.Sprintf("the next table may need %s of memory, and this computer has %s free", gb(e.Need, true), gb(e.Free, false))
}

// gb is n in GB, a need rounded up and what is free rounded down, so that
// the one never reads as fitting in the other.
func gb(n uint64, up bool) string {
	const tenth = 1e8
	if up {
		n += tenth - 1
	}
	return fmt.Sprintf("%d.%d GB", n/tenth/10, n/tenth%10)
}

// patience is how many looks at the memory, one after another, find too
// little for a first table before that is an error: the memory of a table
// or a program that has just ended may take a moment to come back.
const patience = 5

// Enter waits until a table of these seats may start, and is its Place. The
// error is ctx's, or a *NoRoom: no table is under way and this one doesn't
// fit.
func (g *Gate) Enter(ctx context.Context, seats []Seat) (*Place, error) {
	for short := 0; ; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		p, left, err := g.try(seats)
		if p != nil {
			return p, nil
		}
		if err != nil {
			if short++; short == patience {
				return nil, err
			}
		} else {
			short = 0
		}
		look := time.NewTimer(g.every)
		select {
		case <-left:
		case <-look.C:
		case <-ctx.Done():
		}
		look.Stop()
	}
}

// try is a Place if the table may start now. If not, left is closed when a
// table ends, and the error is a *NoRoom if none is under way.
func (g *Gate) try(seats []Seat) (p *Place, left <-chan struct{}, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := len(g.places)
	if n >= g.most {
		return nil, g.left, nil
	}
	p = &Place{g: g, seats: slices.Clone(seats)}
	for i := range p.seats {
		p.seats[i].Memory = min(p.seats[i].Memory, mostMemory)
		p.seats[i].Code = min(p.seats[i].Code, mostMemory)
	}
	need := g.need(p) // before the memory is read: what a bot takes in between must not count as free and as taken
	m, err := g.read()
	if err != nil {
		if !g.warnedUnread {
			g.warnedUnread = true
			g.logf("WARNING: botpoker can't tell how much memory is free on this computer (%v). It will play up to %d tables at a time. If your computer slows down, close other programs.\n", err, min(unread, g.most))
		}
		if n >= unread {
			return nil, g.left, nil
		}
	} else if n == 0 {
		if need > m.Free {
			return nil, g.left, &NoRoom{need, m.Free}
		}
	} else if m.Pressed || need+spareFor(m.Total) > m.Free {
		g.say("Playing %d at a time for now: this computer is short of memory for more.\n", n)
		return nil, g.left, nil
	}
	g.places[p] = true
	return p, nil, nil
}

// need is the memory that p and the tables under way may still take: their
// bots' own, the processes of bots that no table has loaded yet, and what
// starting bots again takes. g.mu is held.
func (g *Gate) need(p *Place) uint64 {
	n, largest, again := uint64(0), uint64(0), uint64(0)
	started := map[string]bool{} // counted already
	add := func(q *Place) {
		n += q.toCome()
		for _, s := range q.seats {
			largest, again = max(largest, s.Memory), max(again, start(s.Code))
			if !g.bots[s.Bot] && !started[s.Bot] {
				started[s.Bot] = true
				n += process(s.Code)
			}
		}
	}
	add(p)
	for q := range g.places {
		add(q)
	}
	return n + largest + uint64(min(Restarts, len(g.places)+1))*again
}

// spareFor is what is left to the computer's other programs when a table is
// not the only one.
func spareFor(total uint64) uint64 { return max(512<<20, total/10) }

// say logs a line, but not the same one twice in a row. g.mu is held.
func (g *Gate) say(format string, a ...any) {
	if s := fmt.Sprintf(format, a...); s != g.said {
		g.said = s
		g.logf("%s", s)
	}
}

// toCome is what the table may still take beside its bots' processes: all
// that its bots may use, less what they use already, which is no longer
// free. g.mu is held.
func (p *Place) toCome() uint64 {
	n := uint64(0)
	if p.holds == nil {
		n = perTable
	}
	for i, s := range p.seats {
		has := uint64(0)
		if p.holds != nil {
			has = p.holds[i]()
		}
		n += s.Memory - min(has, s.Memory)
	}
	return n
}

// Loaded says that the table's bots are loaded, and what each, in the order
// of its seats, uses at the time it is asked. That is memory no longer
// free: what the bot has written to, not what it has only asked for, and 0
// once it has stopped, as it may be started again. Too low a figure only
// holds tables back; too high a one counts memory as taken and as free.
// They are called with the Gate locked, so they must not wait for a bot.
func (p *Place) Loaded(holds []func() uint64) {
	if len(holds) != len(p.seats) {
		panic(fmt.Sprintf("room: %d bots at %d seats", len(holds), len(p.seats)))
	}
	p.g.mu.Lock()
	defer p.g.mu.Unlock()
	p.holds = holds
	for _, s := range p.seats {
		p.g.bots[s.Bot] = true
	}
}

// Leave says that the table has ended and its bots are closed. A second
// time changes nothing.
func (p *Place) Leave() {
	p.g.mu.Lock()
	defer p.g.mu.Unlock()
	delete(p.g.places, p)
	close(p.g.left)
	p.g.left = make(chan struct{})
}

package main

import (
	"context"
	"errors"
	"math"
	"math/rand/v2"
	"sync"
	"sync/atomic"

	"github.com/open-bot-poker-league/botpoker/engine"
	"github.com/open-bot-poker-league/botpoker/sdk"
	"github.com/open-bot-poker-league/botpoker/starterbots/sturgeon/cfr6"
)

// Config is a training run's settings. A run's state file keeps them: a
// resumed run trains with them, whatever its flags say.
type Config struct {
	Seats    int     `json:"seats"` // 6
	SB       int     `json:"sb"`    // chips: 50/100
	BB       int     `json:"bb"`
	MinStack float64 `json:"min_stack"` // per-seat stack range in big blinds, drawn uniformly each hand
	MaxStack float64 `json:"max_stack"`
	Seed     uint64  `json:"seed"`
	// Linear CFR: every DiscountEvery iterations until LinearUntil, every
	// regret and sum is multiplied by t/(t+1) (t = discounts so far).
	DiscountEvery int64 `json:"discount_every"`
	LinearUntil   int64 `json:"linear_until"`
	// Pruning: after PruneAfter iterations, on PruneShare of the
	// traversals, the traverser skips actions whose regret is below
	// PruneFloor (big blinds).
	PruneAfter int64   `json:"prune_after"`
	PruneShare float64 `json:"prune_share"`
	PruneFloor float32 `json:"prune_floor"`
	// LimpProb is the chance that a seat able to limp (preflop, nobody has
	// raised) limps: a chance event, not a choice, so the strategy itself
	// never limps but learns to play the pots other players limp. Sturgeon
	// was trained at 0.3, well above how often the Starter Bots limp.
	LimpProb float64 `json:"limp_prob"`
}

// DefaultConfig is how Sturgeon was trained.
func DefaultConfig() Config {
	return Config{Seats: 6, SB: 50, BB: 100, MinStack: 40, MaxStack: 400, Seed: 1,
		DiscountEvery: 1_000_000, LinearUntil: 40_000_000,
		PruneAfter: 20_000_000, PruneShare: 0.95, PruneFloor: -300, LimpProb: 0.3}
}

// check is whether c is a config the trainer can run.
func (c Config) check() error {
	switch {
	case c.Seats < 2 || c.Seats > 6:
		return errors.New("seats must be 2 to 6")
	case c.SB < 1 || c.BB <= c.SB:
		return errors.New("blinds must be 0 < sb < bb")
	case !(c.MinStack >= 1 && c.MaxStack >= c.MinStack && c.MaxStack <= 1e6):
		return errors.New("stacks must be 1 <= min_stack <= max_stack")
	case c.DiscountEvery < 0 || c.LinearUntil < 0 || c.PruneAfter < 0:
		return errors.New("discount_every, linear_until and prune_after must be at least 0")
	case !(c.PruneShare >= 0 && c.PruneShare <= 1):
		return errors.New("prune_share must be 0 to 1")
	case !(c.PruneFloor <= 0):
		return errors.New("prune_floor must be at most 0")
	case !(c.LimpProb >= 0 && c.LimpProb < 1):
		return errors.New("limp_prob must be 0 or more and under 1")
	}
	return nil
}

// DefaultCapacity is the table's slots by default: room for about 23
// million infosets, more than a run of 250 million iterations touches.
const DefaultCapacity = 1 << 25

// maxSavedCapacity is the most slots a state file alone can ask for: room
// for 188 million infosets, in a table of 11 GiB. A larger table takes
// --capacity, so that a small file from somebody else can't use up the
// memory.
const maxSavedCapacity = 1 << 28

// Table is the trainer's store: open addressing on the infoset key, three
// regrets and three strategy sums per infoset. Workers share it without
// locks; every read and write of a shared value is atomic, so concurrent
// updates are never lost. A worker may still read an infoset's regrets
// while another worker is updating them (Hogwild-style), which changes the
// result only within the noise of sampling.
type Table struct {
	keys   []uint64
	regret floats
	sum    floats
	visits []atomic.Uint32
	mask   uint64
	used   atomic.Int64
	full   atomic.Int64 // inserts refused
}

// NewTable is an empty table of capacity slots, a power of two.
func NewTable(capacity int) *Table {
	if capacity < 1 || capacity&(capacity-1) != 0 {
		panic("train: capacity must be a power of two")
	}
	return &Table{keys: make([]uint64, capacity), regret: make(floats, capacity*cfr6.NumActions),
		sum: make(floats, capacity*cfr6.NumActions), visits: make([]atomic.Uint32, capacity), mask: uint64(capacity - 1)}
}

// Slot finds key's slot, inserting it; -1 when the table is too full: over 70%
// of its slots are taken. A search goes on to key or a free slot, at most once
// around: a tiny table can fill up before that share stops it.
func (t *Table) Slot(key uint64) int {
	i := key & t.mask
	for range t.keys {
		k := atomic.LoadUint64(&t.keys[i])
		if k == key {
			return int(i)
		}
		if k == 0 {
			if t.used.Load() > int64(t.mask)*7/10 {
				t.full.Add(1)
				return -1
			}
			if atomic.CompareAndSwapUint64(&t.keys[i], 0, key) {
				t.used.Add(1)
				return int(i)
			}
			if atomic.LoadUint64(&t.keys[i]) == key {
				return int(i)
			}
		}
		i = (i + 1) & t.mask
	}
	t.full.Add(1)
	return -1
}

// Used is the number of infosets stored.
func (t *Table) Used() int64 { return t.used.Load() }

// Refused counts inserts the table turned away.
func (t *Table) Refused() int64 { return t.full.Load() }

// Bytes is the table's memory.
func (t *Table) Bytes() int64 { return int64(len(t.keys)) * slotBytes }

// slotBytes is what a slot takes: its key, visits, regrets and sums.
const slotBytes = 8 + 4 + 8*cfr6.NumActions

// floats holds float32 values as their bits, read and written atomically.
type floats []atomic.Uint32

func (f floats) load(i int) float32 { return math.Float32frombits(f[i].Load()) }

func (f floats) add(i int, d float32) {
	for {
		old := f[i].Load()
		if f[i].CompareAndSwap(old, math.Float32bits(math.Float32frombits(old)+d)) {
			return
		}
	}
}

// row reads one infoset's values.
func (f floats) row(slot int) (r [cfr6.NumActions]float32) {
	for a := range r {
		r[a] = f.load(slot*cfr6.NumActions + a)
	}
	return
}

// current is regret matching over the allowed actions.
func current(r [cfr6.NumActions]float32, allowed [cfr6.NumActions]bool) (p [cfr6.NumActions]float64) {
	total, n := 0.0, 0
	for a := range p {
		if allowed[a] {
			n++
			if r[a] > 0 {
				total += float64(r[a])
			}
		}
	}
	for a := range p {
		if !allowed[a] {
			continue
		}
		if total > 0 {
			p[a] = math.Max(float64(r[a]), 0) / total
		} else {
			p[a] = 1 / float64(n)
		}
	}
	return
}

// Trainer runs iterations.
type Trainer struct {
	Cfg     Config
	Workers int
	T       *Table
	iters   atomic.Int64
	disc    int64
}

// New is a trainer at iteration 0 with an empty table of capacity slots.
func New(cfg Config, capacity, workers int) *Trainer {
	return &Trainer{Cfg: cfg, Workers: workers, T: NewTable(capacity)}
}

// ErrFull is a run stopped by its table: an infoset found no slot. The
// iterations under way when it happened are incomplete, so the trainer's
// state is no longer one a run can continue from.
var ErrFull = errors.New("the table is full")

// Iterations done.
func (tr *Trainer) Iterations() int64 { return tr.iters.Load() }

// Run does n more iterations on tr.Workers goroutines, stopping between
// batches for the linear-CFR discount. It returns early with ctx's error
// or ErrFull; either way the iterations under way were cut short, and the
// trainer must not be saved or run again.
func (tr *Trainer) Run(ctx context.Context, n int64) error {
	end := tr.iters.Load() + n
	for tr.iters.Load() < end {
		batch := end - tr.iters.Load()
		if tr.Cfg.DiscountEvery > 0 && tr.iters.Load() < tr.Cfg.LinearUntil {
			next := (tr.iters.Load()/tr.Cfg.DiscountEvery + 1) * tr.Cfg.DiscountEvery
			batch = min(batch, next-tr.iters.Load())
		}
		if err := tr.batch(ctx, batch); err != nil {
			return err
		}
		if tr.Cfg.DiscountEvery > 0 && tr.iters.Load() <= tr.Cfg.LinearUntil && tr.iters.Load()%tr.Cfg.DiscountEvery == 0 {
			tr.disc++
			tr.scale(float32(tr.disc) / float32(tr.disc+1))
		}
	}
	return nil
}

func (tr *Trainer) scale(f float32) {
	parallel(tr.Workers, len(tr.T.regret), func(lo, hi int) {
		for i := lo; i < hi; i++ {
			// No worker runs during a discount; the atomics keep the race
			// detector's view of the table consistent.
			tr.T.regret[i].Store(math.Float32bits(tr.T.regret.load(i) * f))
			tr.T.sum[i].Store(math.Float32bits(tr.T.sum.load(i) * f))
		}
	})
}

func parallel(workers, n int, f func(lo, hi int)) {
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		lo, hi := n*w/workers, n*(w+1)/workers
		wg.Add(1)
		go func() { defer wg.Done(); f(lo, hi) }()
	}
	wg.Wait()
}

func (tr *Trainer) batch(ctx context.Context, n int64) error {
	var next atomic.Int64
	next.Store(tr.iters.Load())
	end := next.Load() + n
	var wg sync.WaitGroup
	for w := 0; w < tr.Workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				if ctx.Err() != nil || tr.T.Refused() > 0 {
					return
				}
				it := next.Add(1) - 1
				if it >= end {
					return
				}
				wk := worker{tr: tr, rng: rand.New(rand.NewPCG(tr.Cfg.Seed, uint64(it)))}
				wk.iteration(it)
			}
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	if tr.T.Refused() > 0 {
		return ErrFull
	}
	tr.iters.Store(end)
	return nil
}

type worker struct {
	tr     *Trainer
	rng    *rand.Rand
	boards [6]*cfr6.Board // by board length: one per street of this deal
	board  [5]sdk.Card
	prune  bool
}

// iteration deals one hand and traverses it for one traverser.
func (w *worker) iteration(it int64) {
	cfg := &w.tr.Cfg
	n := cfg.Seats
	deck := w.rng.Perm(52)
	cards := make([]engine.Card, engine.RingCards(n))
	for i := range cards {
		cards[i] = engine.Card(deck[i])
	}
	copy(w.board[:], cards[2*n:])
	w.boards = [6]*cfr6.Board{}
	stacks := make([]int, n)
	for i := range stacks {
		bb := cfg.MinStack + w.rng.Float64()*(cfg.MaxStack-cfg.MinStack)
		stacks[i] = int(bb * float64(cfg.BB))
	}
	h, err := engine.NewRingHand(stacks, w.rng.IntN(n), cfg.SB, cfg.BB, cards)
	if err != nil {
		panic(err)
	}
	w.prune = it >= cfg.PruneAfter && w.rng.Float64() < cfg.PruneShare
	w.walk(h, int(it%int64(n)))
}

func (w *worker) hs(hole [2]sdk.Card, board []sdk.Card) float64 {
	b := w.boards[len(board)]
	if b == nil {
		b = cfr6.NewBoard(board)
		w.boards[len(board)] = b
	}
	return b.HS(hole)
}

// walk returns the traverser p's result from h on, in big blinds.
func (w *worker) walk(h *engine.RingHand, p int) float64 {
	cfg := &w.tr.Cfg
	if h.Over() {
		return float64(h.Won()[p]-h.Seats[p].Put) / float64(cfg.BB)
	}
	seat := h.ToAct()
	s := sdk.RingState(h, 1, seat, cfg.BB, nil)
	in := cfr6.Abstract(&s, w.hs)
	if cfg.LimpProb > 0 && in.LimpSpot(&s) && w.rng.Float64() < cfg.LimpProb {
		if err := sdk.PlayRing(h, sdk.Action{Kind: sdk.Call}); err != nil {
			panic(err)
		}
		return w.walk(h, p)
	}
	allowed := in.Allowed(&s)
	slot := w.tr.T.Slot(in.Key())
	if slot < 0 {
		return 0 // the table is full: Run stops and reports it
	}
	T := w.tr.T
	r := T.regret.row(slot)
	sigma := current(r, allowed)
	if seat != p {
		for a := range sigma {
			if sigma[a] != 0 {
				T.sum.add(slot*cfr6.NumActions+a, float32(sigma[a]))
			}
		}
		a := sample(sigma, w.rng.Float64())
		if err := sdk.PlayRing(h, cfr6.Move(&s, &in, a)); err != nil {
			panic(err)
		}
		return w.walk(h, p)
	}
	T.visits[slot].Add(1)
	var v [cfr6.NumActions]float64
	explored := allowed
	if w.prune {
		for a := range explored {
			if explored[a] && r[a] < cfg.PruneFloor {
				explored[a] = false
			}
		}
	}
	util := 0.0
	for a := range v {
		if !explored[a] {
			continue
		}
		h2 := h.Clone()
		if err := sdk.PlayRing(h2, cfr6.Move(&s, &in, a)); err != nil {
			panic(err)
		}
		v[a] = w.walk(h2, p)
		util += sigma[a] * v[a]
	}
	for a := range v {
		if explored[a] {
			T.regret.add(slot*cfr6.NumActions+a, float32(v[a]-util))
		}
	}
	return util
}

func sample(p [cfr6.NumActions]float64, u float64) int {
	last := 0
	for a, x := range p {
		if x > 0 {
			last = a
			if u < x {
				return a
			}
			u -= x
		}
	}
	return last
}

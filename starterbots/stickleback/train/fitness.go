package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/botlabel"
	"github.com/open-bot-poker-league/botpoker/internal/session"
	"github.com/open-bot-poker-league/botpoker/sdk"
	"github.com/open-bot-poker-league/botpoker/starterbots/stickleback/strategy"
)

const chairs = 6

// Score is one genome's fitness and what it came from.
type Score struct {
	Fitness float64
	Means   []float64   // bb/100 against each opponent, over its tables
	Rates   [][]float64 // bb/100 at each table, per opponent
	Seconds float64     // the tables' play time, added up
}

// fitness is 0.75 times the mean of means plus 0.25 times the worst: a
// genome is rewarded for beating every opponent, not only the weakest.
func fitness(means []float64) float64 {
	var sum float64
	worst := means[0]
	for _, m := range means {
		sum += m
		worst = min(worst, m)
	}
	return 0.75*sum/float64(len(means)) + 0.25*worst
}

// opponent is one Starter Bot: seat makes a fresh copy of it.
type opponent struct {
	name string
	seat func() (sdk.Bot, error)
}

// evaluator plays genomes against the opponents: each genome, at each
// table, sits in one chair of a table whose five other chairs are all one
// opponent ("homogeneous fields", as in the search that made the shipped
// genome). Every genome of one call plays the same deals.
type evaluator struct {
	genes     []Gene
	opponents []opponent
	hands     int // per table
	parallel  int // tables played at once
}

// tableSeed is the deal seed of opponent o's table t under seed: the same
// for every genome, so genomes are compared on the same cards.
func tableSeed(seed uint64, o, t int) uint64 { return mix(seed, uint64(o), uint64(t)) }

// mix is a 64-bit hash of xs (splitmix64 steps).
func mix(xs ...uint64) uint64 {
	h := uint64(0x9e3779b97f4a7c15)
	for _, x := range xs {
		h ^= x
		h += 0x9e3779b97f4a7c15
		z := h
		z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
		z = (z ^ (z >> 27)) * 0x94d049bb133111eb
		h = z ^ (z >> 31)
	}
	return h
}

// maxResults is the most tables whose results one call of score keeps, 8
// bytes each: 1 GiB. No run gets near it, so a file that asks for more is not
// a run's.
const maxResults = 1 << 27

// canKeep is whether score can keep the results of so many genomes, each at
// tables tables against each opponent.
func canKeep(genomes, opponents, tables int) error {
	if tables > maxResults/genomes/opponents {
		return fmt.Errorf("%d tables against each of %d opponents, for %d genomes: a run keeps the results of %d tables at most", tables, opponents, genomes, maxResults)
	}
	return nil
}

// score plays every genome in gs at tables tables against each opponent,
// on the deals of seed. The first error, or ctx's end, stops it.
func (e *evaluator) score(ctx context.Context, gs []genome, seed uint64, tables int) ([]Score, error) {
	if err := canKeep(len(gs), len(e.opponents), tables); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	out := make([]Score, len(gs))
	for i := range out {
		out[i].Rates = make([][]float64, len(e.opponents))
		for o := range e.opponents {
			out[i].Rates[o] = make([]float64, tables)
		}
	}
	type job struct{ g, o, t int }
	jobs := make(chan job)
	var mu sync.Mutex
	var first error
	var wg sync.WaitGroup
	for range max(1, e.parallel) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				start := time.Now()
				rate, err := e.table(ctx, policy(e.genes, gs[j.g]), e.opponents[j.o], tableSeed(seed, j.o, j.t))
				mu.Lock()
				if err != nil && first == nil {
					first = fmt.Errorf("%s table %d: %w", botlabel.Show(e.opponents[j.o].name), j.t+1, err)
					cancel()
				}
				out[j.g].Rates[j.o][j.t] = rate
				out[j.g].Seconds += time.Since(start).Seconds()
				mu.Unlock()
			}
		}()
	}
feed:
	for g := range gs {
		for o := range e.opponents {
			for t := range tables {
				select {
				case jobs <- job{g, o, t}:
				case <-ctx.Done():
					break feed
				}
			}
		}
	}
	close(jobs)
	wg.Wait()
	if first != nil {
		return nil, first
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Means = make([]float64, len(e.opponents))
		for o, rs := range out[i].Rates {
			var s float64
			for _, r := range rs {
				s += r
			}
			out[i].Means[o] = s / float64(len(rs))
		}
		out[i].Fitness = fitness(out[i].Means)
	}
	return out, nil
}

// table plays one table: g in the chair the seed picks, five copies of
// opp in the others. It is the genome's bb/100, or an error if the table
// did not play every hand cleanly: an opponent that faults, forfeits,
// errs or moves illegally fails it, as do chips that don't add up.
func (e *evaluator) table(ctx context.Context, g strategy.Genome, opp opponent, seed uint64) (float64, error) {
	var seated []sdk.Bot
	closed := map[sdk.Bot]bool{}
	closeBot := func(b sdk.Bot) {
		if c, ok := b.(io.Closer); ok && !closed[b] {
			closed[b] = true
			c.Close()
		}
	}
	defer func() {
		for _, b := range seated {
			closeBot(b)
		}
	}()
	seat := func() (sdk.Bot, error) {
		b, err := opp.seat()
		if err == nil {
			seated = append(seated, b)
		}
		return b, err
	}
	ch := int(seed % chairs)
	players := make([]sdk.Bot, chairs)
	for c := range players {
		if c == ch {
			players[c] = strategy.New(g)
			continue
		}
		b, err := seat()
		if err != nil {
			return 0, err
		}
		players[c] = b
	}
	net, played := 0, 0
	res, err := session.Play(session.Config{
		Seed: seed, Players: players, Challenger: ch, HandCap: e.hands,
		Replace: func(int) (sdk.Bot, error) { return seat() },
		Retire:  closeBot,
		Stop:    func(int) bool { return ctx.Err() != nil },
		OnHand: func(h session.HandRecord) {
			played++
			net += h.Net[ch]
		},
	})
	if err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if res.Hands != e.hands || played != e.hands {
		return 0, fmt.Errorf("played %d of %d hands (%s)", res.Hands, e.hands, res.Stopped)
	}
	for _, en := range res.Entries {
		if en.Fault != nil {
			return 0, fmt.Errorf("%s faulted: %v", botlabel.Show(opp.name), en.Fault)
		}
		if b, ok := en.Player.(*arena.Bot); ok {
			if r := b.Report(); r.Forfeited() != 0 || r.Illegal != 0 || r.Errors != 0 {
				return 0, fmt.Errorf("%s: %d forfeited, %d illegal, %d errors", botlabel.Show(opp.name), r.Forfeited(), r.Illegal, r.Errors)
			}
		}
	}
	i := slices.IndexFunc(res.Entries, func(en session.Entry) bool { return en.Challenger })
	if i < 0 {
		return 0, errors.New("the genome's chair is missing")
	}
	if c := res.Entries[i]; net != c.Net || c.Net != c.Stack+c.Off-c.Bought {
		return 0, fmt.Errorf("chips don't add up: hands %d, net %d, stack %d + off %d - bought %d", net, c.Net, c.Stack, c.Off, c.Bought)
	}
	return float64(net) * 100 / float64(e.hands*session.BigBlind), nil
}

package main

import (
	"context"
	"errors"
	"math"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/open-bot-poker-league/botpoker/sdk"
	"github.com/open-bot-poker-league/botpoker/starterbots/stickleback/strategy"
)

// nativeOpponent seats copies of a Stickleback genome natively: a stand-in
// for a published bot that needs no module.
func nativeOpponent(name string, g strategy.Genome) opponent {
	return opponent{name, func() (sdk.Bot, error) { return strategy.New(g), nil }}
}

// Every genome plays the same deals: a genome scored twice in one call
// gets the same rates, and the chips add up at every table.
func TestScoreSharesDeals(t *testing.T) {
	genes := testGenes(t)
	ship, mid := shipped(t, genes), neutral(genes)
	e := &evaluator{genes: genes, hands: 40, parallel: 3, opponents: []opponent{
		nativeOpponent("Neutral", policy(genes, mid)), nativeOpponent("Shipped", policy(genes, ship)),
	}}
	scores, err := e.score(context.Background(), []genome{ship, mid, ship}, 11, 2)
	if err != nil {
		t.Fatal(err)
	}
	if !equalScores(scores[0], scores[2]) {
		t.Fatalf("one genome, two scores: %+v %+v", scores[0], scores[2])
	}
	if equalScores(scores[0], scores[1]) {
		t.Fatal("two genomes, one score: the genome never reached the table")
	}
	again, err := e.score(context.Background(), []genome{ship}, 11, 2)
	if err != nil || !equalScores(again[0], scores[0]) {
		t.Fatalf("not repeatable: %+v %v", again, err)
	}
	other, err := e.score(context.Background(), []genome{ship}, 12, 2)
	if err != nil || equalScores(other[0], scores[0]) {
		t.Fatalf("another seed, the same deals: %v", err)
	}
	s := scores[0]
	if len(s.Means) != 2 || len(s.Rates[1]) != 2 || s.Fitness != fitness(s.Means) {
		t.Fatalf("shape %+v", s)
	}
	if fitness([]float64{10, -20}) != 0.75*(-5)+0.25*(-20) {
		t.Fatal("fitness formula")
	}
}

func equalScores(a, b Score) bool {
	if a.Fitness != b.Fitness {
		return false
	}
	for o := range a.Rates {
		for t := range a.Rates[o] {
			if a.Rates[o][t] != b.Rates[o][t] {
				return false
			}
		}
	}
	return true
}

// More results than can be kept are refused before memory is asked for.
func TestScoreRefusesWhatItCannotKeep(t *testing.T) {
	if err := canKeep(8, 5, 100_000); err != nil {
		t.Fatal(err)
	}
	if err := canKeep(1, 1, maxResults); err != nil {
		t.Fatal(err)
	}
	genes := testGenes(t)
	e := &evaluator{genes: genes, hands: 1, parallel: 1, opponents: []opponent{nativeOpponent("Neutral", policy(genes, neutral(genes)))}}
	stopped, stop := context.WithCancel(context.Background())
	stop() // so that no table is played if it isn't refused
	for _, n := range []int{maxResults/2 + 1, math.MaxInt} {
		if _, err := e.score(stopped, []genome{neutral(genes), neutral(genes)}, 1, n); err == nil || !strings.Contains(err.Error(), "at most") {
			t.Errorf("%d tables: %v", n, err)
		}
	}
}

// An opponent that can't be seated fails the call, naming it.
func TestScoreFailsOnAnOpponent(t *testing.T) {
	genes := testGenes(t)
	e := &evaluator{genes: genes, hands: 10, parallel: 2, opponents: []opponent{
		nativeOpponent("Fine", policy(genes, neutral(genes))),
		{"Broken\x1b[2J", func() (sdk.Bot, error) { return nil, errors.New("no module") }},
	}}
	_, err := e.score(context.Background(), []genome{neutral(genes)}, 1, 2)
	if err == nil || !strings.Contains(err.Error(), `Broken\x1b[2J table`) || !strings.Contains(err.Error(), "no module") {
		t.Fatalf("%v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	e.opponents = e.opponents[:1]
	if _, err := e.score(ctx, []genome{neutral(genes)}, 1, 2); !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled call: %v", err)
	}
}

// countingBot is a stand-in opponent that counts its decisions and calls
// stop at the nth.
type countingBot struct {
	sdk.Bot
	n    *atomic.Int64
	at   int64
	stop func()
}

func (b countingBot) Act(s sdk.State) sdk.Action {
	if b.n.Add(1) == b.at {
		b.stop()
	}
	return b.Bot.Act(s)
}

// Ctrl-C stops a table between hands, not at its end.
func TestScoreStopsMidTable(t *testing.T) {
	genes := testGenes(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var n atomic.Int64
	g := policy(genes, neutral(genes))
	e := &evaluator{genes: genes, hands: 5000, parallel: 1, opponents: []opponent{{"Counting", func() (sdk.Bot, error) {
		return countingBot{strategy.New(g), &n, 50, cancel}, nil
	}}}}
	if _, err := e.score(ctx, []genome{neutral(genes)}, 1, 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
	if got := n.Load(); got > 200 {
		t.Fatalf("%d decisions after a stop at the 50th: the table played on", got)
	}
}

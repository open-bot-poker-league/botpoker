package session

import (
	"bytes"
	"slices"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/wasmtime"
	"github.com/open-bot-poker-league/botpoker/sdk"
)

// randCaller plays the same actions regardless of its draws, so the
// comparison isolates use of Rand from changes in the bot's play.
type randCaller struct {
	draws, calls int
	samples      [][4]uint64
}

func (b *randCaller) Act(s sdk.State) sdk.Action {
	var sample [4]uint64
	for i := range b.draws {
		x := s.Rand.Uint64()
		if i < len(sample) {
			sample[i] = x
		}
	}
	if b.draws >= len(sample) {
		b.samples = append(b.samples, sample)
	}
	b.calls++
	return s.CheckOrCall()
}

func TestBotRandDoesNotChangeDeals(t *testing.T) {
	const hands = 12
	type deal struct {
		hole  [6][2]sdk.Card
		board [5]sdk.Card
	}
	run := func(seed uint64, draws int) []deal {
		bot := &randCaller{draws: draws}
		players := six(Caller{})
		players[0] = bot
		var deals []deal
		res, err := Play(Config{Seed: seed, Players: players, HandCap: hands, OnHand: func(h HandRecord) {
			if len(h.Ring.Board()) != 5 {
				t.Fatalf("hand %d did not reach a full board", h.Hand)
			}
			var d deal
			copy(d.board[:], h.Ring.Board())
			for i, seat := range h.Ring.Seats {
				d.hole[i] = seat.Hole
			}
			deals = append(deals, d)
		}})
		if err != nil || res.Hands != hands || len(deals) != hands || bot.calls < hands {
			t.Fatalf("hands %d, recorded %d, bot calls %d: %v", res.Hands, len(deals), bot.calls, err)
		}
		return deals
	}
	a, b := run(42, 0), run(42, 4096)
	for i := range a {
		if a[i] != b[i] {
			t.Fatalf("bot Rand draws changed the deal at hand %d", i+1)
		}
	}
	if slices.Equal(a, run(43, 0)) {
		t.Fatal("changing the table seed did not change any deal")
	}
}

func TestEachBotHasItsOwnRand(t *testing.T) {
	const chairs, hands, sampleSize = 6, 2, 4
	run := func(extraChair int) [chairs][][sampleSize]uint64 {
		players := make([]sdk.Bot, chairs)
		var bots [chairs]randCaller
		for chair := range bots {
			bots[chair].draws = sampleSize
			if chair == extraChair {
				bots[chair].draws = 4096
			}
			players[chair] = &bots[chair]
		}
		res, err := Play(Config{Seed: 42, Players: players, HandCap: hands})
		if err != nil || res.Hands != hands {
			t.Fatalf("extra draws at chair %d: played %d hands, want %d: %v", extraChair, res.Hands, hands, err)
		}
		var traces [chairs][][sampleSize]uint64
		for chair := range bots {
			traces[chair] = bots[chair].samples
			if len(traces[chair]) < hands {
				t.Fatalf("chair %d: recorded only %d decisions", chair, len(traces[chair]))
			}
		}
		return traces
	}
	baseline := run(-1)
	for chair, trace := range baseline {
		for other := range chair {
			if trace[0] == baseline[other][0] {
				t.Fatalf("chairs %d and %d started with identical Rand draws", other, chair)
			}
		}
	}
	// The callers' actions ignore Rand. Give each chair extra draws in
	// turn and compare the full trace of every other chair.
	for extra := range baseline {
		for chair, trace := range run(extra) {
			if chair == extra {
				// Extra draws advance this bot's own stream after its first sample.
				if trace[0] != baseline[chair][0] {
					t.Fatalf("extra draws changed chair %d's first sample", chair)
				}
			} else if !slices.Equal(trace, baseline[chair]) {
				t.Fatalf("extra draws at chair %d changed chair %d's Rand trace", extra, chair)
			}
		}
	}
}

func TestWASIRandomGetDoesNotDependOnTableSeed(t *testing.T) {
	// Each decision writes the actual bytes produced by WASI to stdout.
	// Trap on a failed import or short write rather than compare stale memory.
	wasm, err := wasmtime.Wat2Wasm(`(module
  (import "wasi_snapshot_preview1" "random_get" (func $random (param i32 i32) (result i32)))
  (import "wasi_snapshot_preview1" "fd_write" (func $write (param i32 i32 i32 i32) (result i32)))
  (memory (export "memory") 2)
  (func (export "_initialize"))
  (func (export "bot_abi") (result i32) (i32.const 2))
  (func (export "bot_buffer") (result i32) (i32.const 0))
  (func (export "bot_start") (result i64) (i64.const 0))
  (func (export "bot_act") (param i32) (result i64)
   (if (call $random (i32.const 65552) (i32.const 32)) (then unreachable))
   (i32.store (i32.const 65536) (i32.const 65552))
   (i32.store (i32.const 65540) (i32.const 32))
   (if (call $write (i32.const 1) (i32.const 65536) (i32.const 1) (i32.const 65544)) (then unreachable))
   (if (i32.ne (i32.load (i32.const 65544)) (i32.const 32)) (then unreachable))
   (if (result i64) (i32.load (i32.const 52))
    (then (i64.const 0x100000000)) (else (i64.const 0x200000000)))))`)
	if err != nil {
		t.Fatal(err)
	}
	p, err := arena.Compile(wasm)
	if err != nil {
		t.Fatal(err)
	}
	run := func(seed uint64) []byte {
		var out bytes.Buffer
		bot, err := p.Start(arena.Config{Limits: Limits(), Output: &out})
		if err != nil {
			t.Fatal(err)
		}
		defer bot.Close()
		players := six(Caller{})
		players[0] = bot
		res, err := Play(Config{Seed: seed, Players: players, HandCap: 2})
		r := bot.Report()
		if err != nil || res.Hands != 2 || r.Fault != nil || r.Played != r.Decisions || r.Played < 2 || out.Len() != 32*r.Played {
			t.Fatalf("seed %d: hands %d, played %d/%d, bytes %d, fault %v: %v", seed, res.Hands, r.Played, r.Decisions, out.Len(), r.Fault, err)
		}
		return out.Bytes()
	}
	a, b := run(42), run(43)
	if bytes.Equal(a[:32], a[32:64]) {
		t.Fatal("random_get did not advance between calls")
	}
	if !bytes.Equal(a, b) {
		t.Fatal("random_get changed with the table seed")
	}
}

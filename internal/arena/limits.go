package arena

import (
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/limits"
)

// Limits are what a bot may use. The zero value of a field means its
// DefaultLimits value.
type Limits struct {
	// MemoryBytes caps the bot's linear memory.
	MemoryBytes uint64
	// StartFuel and StartTimeout bound the load: instantiating the module
	// and running the bot's constructor, data reads included.
	StartFuel    uint64
	StartTimeout time.Duration
	// The match budget starts at DecisionFuel and FuelPerDecision is added
	// to it at each decision; a decision may spend up to
	// min(budget, DecisionFuel). Over n decisions a bot may so spend
	// DecisionFuel + n*FuelPerDecision.
	FuelPerDecision uint64
	DecisionFuel    uint64
	// DecisionTimeout is the wall-clock deadline of one decision: a
	// backstop for work that fuel does not see, such as bulk memory copies.
	DecisionTimeout time.Duration
	// CallFuel is charged for each WASI call, and ByteFuel for each byte
	// one moves (reads, writes, directory listings, random draws).
	CallFuel uint64
	ByteFuel uint64
	// OutputBytes is how much of the bot's standard output and error is
	// kept for its Report.
	OutputBytes int
}

// DefaultLimits are the arena's base limits: a field a caller leaves zero
// takes its value here. A table's seat (session.Limits) sets its own load
// fuel and timeout and takes the rest from here: 1 GiB of memory (which a
// seat shares with its data: session.SeatWithin), a match budget that
// starts at a billion and gains 100 million at each decision, with no cap
// (fuel a bot does not spend carries over to later decisions), a ceiling
// of a billion for any one decision, and 5 s of wall clock for it.
//
// Fuel is wasmtime's: about one unit per wasm instruction, and one per
// byte that a bulk memory instruction (memory.copy, memory.fill) moves.
// Go's runtime clears and copies memory with those, so a Go bot can burn
// 1 to 30 fuel a nanosecond.
func DefaultLimits() Limits {
	return Limits{
		MemoryBytes:     limits.MemoryBytes,
		StartFuel:       200_000_000_000, // about 40 times what the slowest Starter Bot's load takes (Piranha's, 4.9e9)
		StartTimeout:    60 * time.Second,
		FuelPerDecision: 100_000_000,
		DecisionFuel:    1_000_000_000,
		DecisionTimeout: 5 * time.Second,
		CallFuel:        1_000,
		ByteFuel:        1,
		OutputBytes:     64 << 10,
	}
}

// Filled is l with its zero fields set to the defaults: the limits a bot
// started with l runs under.
func (l Limits) Filled() Limits {
	d := DefaultLimits()
	set := func(v *uint64, def uint64) {
		if *v == 0 {
			*v = def
		}
	}
	set(&l.MemoryBytes, d.MemoryBytes)
	set(&l.StartFuel, d.StartFuel)
	set(&l.FuelPerDecision, d.FuelPerDecision)
	set(&l.DecisionFuel, d.DecisionFuel)
	set(&l.CallFuel, d.CallFuel)
	set(&l.ByteFuel, d.ByteFuel)
	if l.StartTimeout == 0 {
		l.StartTimeout = d.StartTimeout
	}
	if l.DecisionTimeout == 0 {
		l.DecisionTimeout = d.DecisionTimeout
	}
	if l.OutputBytes == 0 {
		l.OutputBytes = d.OutputBytes
	}
	return l
}

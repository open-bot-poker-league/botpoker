package limits

import "fmt"

// LeastMemoryBudget is the smallest memory budget (MemoryBudget).
const LeastMemoryBudget = 32 << 20

// MemoryBudget is the memory a bot is allowed at a table, and the memory
// to count for it when tables are scheduled, by its peak: the most wasm
// memory it held when it was measured (session.Measure). It is a fifth
// more than the peak, at least LeastMemoryBudget and at most MemoryBytes.
// A peak of 0 is a bot that was not measured, and it is allowed all of
// MemoryBytes.
//
// Neither the peak nor the budget counts the bot's data files. The host
// reads those from disk as the bot asks, so they take none of the
// process's memory until the bot copies them into its own, which the peak
// counts. They do lower what a bot may hold: session.SeatWithin, given
// the budget, allows the bot that or MemoryBytes less its data files,
// whichever is less.
func MemoryBudget(peak int64) uint64 {
	if peak <= 0 || peak >= MemoryBytes {
		return MemoryBytes
	}
	return uint64(min(max(peak+(peak+4)/5, LeastMemoryBudget), MemoryBytes))
}

// MemoryLimit is what a bot's wasm memory is held to at a league table:
// MemoryBudget of its peak, or what its data bytes of data files leave of
// MemoryBytes, whichever is less.
func MemoryLimit(peak, data int64) uint64 {
	return min(MemoryBudget(peak), uint64(max(MemoryBytes-data, 0)))
}

// wasmPage is what a wasm memory grows by.
const wasmPage = 64 << 10

// CheckMemoryPeak is nil if a bot with data bytes of data files can have
// had the peak: some whole number of wasm pages, no more than its data
// leaves it. It can't tell whether the bot did.
func CheckMemoryPeak(peak, data int64) error {
	if peak <= 0 || peak%wasmPage != 0 || peak > MemoryBytes-data {
		return fmt.Errorf("a memory peak of %d bytes is not one a bot with %d bytes of data can have: it is a multiple of %d, and with the data at most %d", peak, data, wasmPage, MemoryBytes)
	}
	return nil
}

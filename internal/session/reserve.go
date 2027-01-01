package session

// SeatMemory is what a seat holds, its bot's wasm memory and its data
// together, one budget: a bot's data counts against its seat's memory.
func SeatMemory() uint64 { return Limits().Filled().MemoryBytes }

// MemoryFor is the wasm memory a seat leaves a bot with data bytes of
// data: SeatMemory less its data, 0 if the data fills the seat.
func MemoryFor(data uint64) uint64 {
	if data >= SeatMemory() {
		return 0
	}
	return SeatMemory() - data
}

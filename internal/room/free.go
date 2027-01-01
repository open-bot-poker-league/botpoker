// Package room decides whether another table may start now: whether the
// computer has the memory its bots may come to use, and the threads to play
// it. It says nothing of a table under way, which is never stopped to save
// memory.
package room

// Memory is what the computer has for this program and those it starts.
type Memory struct {
	// Free is what they could take now, in bytes, without the system
	// writing other programs' memory to disk. The system estimates it, and
	// other programs may take it first.
	Free uint64
	// Total is all there is, free or not.
	Total uint64
	// Pressed is whether the system says it is short of memory. Only macOS
	// is asked: what is free says little there.
	Pressed bool
}

// Read is the memory there is now, or an error if the system doesn't say.
func Read() (Memory, error) { return read() }

package arena

import "sync"

var spareMu sync.Mutex

// Spare is whether this computer would give this process n more bytes of
// memory now. It asks for them, as a bot's growing memory does, and gives
// them back at once, unused. One check runs at a time, so that checks do
// not take the memory from each other.
//
// A yes is only as good as the system's word: Linux, as it is usually set
// up, promises memory it may not have, and later kills a process instead.
func Spare(n uint64) bool {
	if n == 0 {
		return true
	}
	spareMu.Lock()
	defer spareMu.Unlock()
	return spare(uintptr(n))
}

package session

import (
	"fmt"
	"io/fs"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
)

// A wasm bot's load runs under fuel, so that whether it loads does not
// depend on the machine, with the wall clock as a looser backstop.
const (
	// StartFuel is about 10 s of a Go bot's work at 12 fuel a nanosecond.
	// The slowest Starter Bot's load, Piranha's, takes 4.9e9.
	StartFuel = 120_000_000_000
	// StartTimeout is the wall-clock backstop for the load.
	StartTimeout = 30 * time.Second
)

// Limits are a seat's arena limits: the arena's defaults
// (arena.DefaultLimits) but for the load.
func Limits() arena.Limits {
	return arena.Limits{StartFuel: StartFuel, StartTimeout: StartTimeout}
}

// Seat loads p, with its data (nil for none), as a bot for a ring table:
// a module that fails to load is a bot with a Fault, which stands up
// before it plays a hand. Close it when the table is done.
func Seat(p *arena.Program, data fs.FS) (*arena.Bot, error) { return SeatWithin(p, data, 0) }

// SeatWithin is Seat with the bot's wasm memory limited to memory bytes
// (0: all a seat holds). A seat holds a bot's memory and its data together
// (SeatMemory), so the limit is never more than the seat less the size of
// the data it is given (MemoryFor): the data as staged, whatever a plan
// said of it. Data that fills the seat is an error (*DataTooLarge).
func SeatWithin(p *arena.Program, data fs.FS, memory uint64) (*arena.Bot, error) {
	return seatWithin(p, data, memory, arena.Config{})
}

// seatWithin takes only the timeouts of cfg's Limits: the rest are a seat's.
func seatWithin(p *arena.Program, data fs.FS, memory uint64, cfg arena.Config) (*arena.Bot, error) {
	size, err := DataBytes(data)
	if err != nil {
		return nil, err
	}
	most, err := allowed(memory, size)
	if err != nil {
		return nil, err
	}
	l := Limits()
	if cfg.Limits.StartTimeout != 0 {
		l.StartTimeout = cfg.Limits.StartTimeout
	}
	l.DecisionTimeout = cfg.Limits.DecisionTimeout
	l.MemoryBytes = most
	cfg.Data, cfg.Limits = data, l
	return p.Start(cfg)
}

// allowed is the memory a bot with data bytes of data may use at a seat
// that gives it memory bytes (Module.Allowed).
func allowed(memory, data uint64) (uint64, error) {
	most := MemoryFor(data)
	if most == 0 {
		return 0, &DataTooLarge{Bytes: data}
	}
	if memory != 0 {
		most = min(memory, most)
	}
	return most, nil
}

// DataBytes is the size of every file in data (nil: none), in bytes.
func DataBytes(data fs.FS) (uint64, error) {
	if data == nil {
		return 0, nil
	}
	var n uint64
	err := fs.WalkDir(data, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := fs.Stat(data, name) // a file's own size, through a link
		if err != nil {
			return err
		}
		n += uint64(info.Size())
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("session: the size of a bot's data: %w", err)
	}
	return n, nil
}

// DataTooLarge is a bot whose data leaves its seat no memory: Bytes of
// data, the seat holds SeatMemory in all.
type DataTooLarge struct{ Bytes uint64 }

func (e *DataTooLarge) Error() string {
	return fmt.Sprintf("its data, %d bytes, fills the %d MiB a seat holds for its memory and data together", e.Bytes, SeatMemory()>>20)
}

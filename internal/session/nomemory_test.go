package session

import (
	"errors"
	"fmt"
	"io/fs"
	"syscall"
	"testing"
	"testing/fstest"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/sdk"
)

// Tries.NoMemory is of this table's own stops alone: a process that said it
// was given no memory, at the first stop or as it was started again, or a bot
// that the computer can't give what it may use. No other stop sets it.
func TestNoMemoryIsNoted(t *testing.T) {
	noPauses(t)
	m := counting(t, 1)
	lost, refused := &arena.Fault{Kind: arena.FaultLost, Decision: 5}, &arena.Fault{Kind: arena.FaultLost, Decision: 5, NoMemory: true}
	for name, c := range map[string]struct {
		stops  []*arena.Fault // of each start in turn, the last for the rest
		memory uint64         // what a bot started may use, 0 for little
		want   bool
	}{
		"killed":             {[]*arena.Fault{lost}, 0, false},
		"refused":            {[]*arena.Fault{refused, lost}, 0, true},
		"refused once again": {[]*arena.Fault{lost, refused, lost}, 0, true},
		"no room":            {[]*arena.Fault{lost}, 1 << 62, true},
	} {
		n := 0
		start := func() sdk.Bot {
			b, err := m.StartSeat(true, nil, nil, arena.Limits{})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { b.Close() })
			f := c.stops[min(n, len(c.stops)-1)]
			n++
			return needs{scripted{Name(b, ""), f, new(int)}, c.memory}
		}
		tries := &Tries{}
		_, err := Play(Config{Seed: 7, Players: []sdk.Bot{folder{}, folder{}, start(), folder{}, folder{}, folder{}}, Challenger: NoChallenger, HandCap: 60, Context: t.Context(),
			Replace: func(int) (sdk.Bot, error) { return folder{}, nil },
			Again:   func(int) (Repeater, error) { return start().(Repeater), nil },
			Tries:   tries})
		if err == nil || tries.NoMemory != c.want {
			t.Errorf("%s: %t after %d starts, %v", name, tries.NoMemory, n, err)
		}
	}
}

// A start that is dropped as this computer has no room for the bot is noted at
// that refusal, whatever it answers a moment later.
func TestNoRoomIsNotedAtOnce(t *testing.T) {
	noPauses(t)
	m := counting(t, 1)
	for name, c := range map[string]struct {
		no   int // which answer is no, from 1; 0 for none
		want bool
	}{"never": {0, false}, "the first": {1, true}, "the second": {2, true}} {
		asked := 0
		start := func() Repeater {
			b, err := m.StartSeat(true, nil, nil, arena.Limits{})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { b.Close() })
			return answers{scripted{Name(b, ""), &arena.Fault{Kind: arena.FaultLost, Decision: 5}, new(int)}, func() bool { asked++; return asked != c.no }}
		}
		tries := &Tries{}
		_, err := Play(Config{Seed: 7, Players: []sdk.Bot{folder{}, folder{}, start(), folder{}, folder{}, folder{}}, Challenger: NoChallenger, HandCap: 60, Context: t.Context(),
			Replace: func(int) (sdk.Bot, error) { return folder{}, nil },
			Again:   func(int) (Repeater, error) { return start(), nil },
			Tries:   tries})
		if !errors.Is(err, ErrNoTries) || asked < 2 || tries.NoMemory != c.want {
			t.Errorf("%s: %t after %d answers, %v", name, tries.NoMemory, asked, err)
		}
	}
}

// A process that this computer refuses to start is noted too: a bot's first,
// and one to start it again. A file that is missing is not, nor is the same
// error from a file of its data.
func TestARefusedStartIsNoted(t *testing.T) {
	noPauses(t)
	m := counting(t, 1)
	bot := func() Repeater {
		b, err := m.StartSeat(true, nil, nil, arena.Limits{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { b.Close() })
		return scripted{Name(b, ""), &arena.Fault{Kind: arena.FaultLost}, new(int)}
	}
	stat := counting(t, 1)
	stat.data = noStat{fstest.MapFS{"book": {Data: []byte("x")}}}
	_, unread := stat.Allowed(0)
	if !errors.Is(unread, syscall.EAGAIN) {
		t.Fatal(unread)
	}
	refusal := arena.StartError(&fs.PathError{Op: "fork/exec", Path: "x", Err: syscall.EAGAIN})
	for err, want := range map[error]bool{
		refusal: true,
		arena.StartError(&fs.PathError{Op: "fork/exec", Path: "x", Err: syscall.ENOENT}): false,
		unread: false,
	} {
		why := fmt.Errorf("start: %w", err)
		for at := range 2 {
			starts, tries := 0, &Tries{}
			_, got := Settle(t.Context(), tries, 0, func(bool) (Repeater, error) {
				if starts++; starts > at {
					return nil, why
				}
				return bot(), nil
			})
			if !errors.Is(got, err) || starts != at+1 || tries.NoMemory != want {
				t.Errorf("%v at start %d: %t, %v", err, starts, tries.NoMemory, got)
			}
		}
		tries := &Tries{}
		first := bot().(scripted)
		first.f = &arena.Fault{Kind: arena.FaultLost, Decision: 5}
		_, got := Play(Config{Seed: 7, Players: []sdk.Bot{folder{}, folder{}, first, folder{}, folder{}, folder{}}, Challenger: NoChallenger, HandCap: 60, Context: t.Context(),
			Replace: func(int) (sdk.Bot, error) { return folder{}, nil },
			Again:   func(int) (Repeater, error) { return nil, &Undecided{Fault: first.f, Err: why} },
			Tries:   tries})
		if !errors.As(got, new(*Undecided)) || tries.NoMemory != want {
			t.Errorf("%v in play: %t, %v", err, tries.NoMemory, got)
		}
	}
}

// noStat is files whose sizes the system won't tell for now.
type noStat struct{ fstest.MapFS }

func (noStat) Stat(name string) (fs.FileInfo, error) {
	return nil, &fs.PathError{Op: "stat", Path: name, Err: syscall.EAGAIN}
}

// answers is a bot for which room says whether this computer has the memory.
type answers struct {
	scripted
	room func() bool
}

func (a answers) Spare() bool { return a.room() }

// needs is a bot that may use memory bytes, if that isn't 0.
type needs struct {
	scripted
	memory uint64
}

func (n needs) Memory() uint64 {
	if n.memory == 0 {
		return n.scripted.Memory()
	}
	return n.memory
}

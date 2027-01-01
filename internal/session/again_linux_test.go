package session

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
)

// limitData lets this process take room bytes of memory more than it holds,
// and no more, until the func it returns is called. The system then
// refuses more, as a computer short of memory does.
func limitData(t *testing.T, room uint64) (lift func()) {
	t.Helper()
	status, err := os.ReadFile("/proc/self/status")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, _ := strings.Cut(string(status), "VmData:")
	kb, err := strconv.ParseUint(strings.Fields(rest)[0], 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	var old syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_DATA, &old); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Setrlimit(syscall.RLIMIT_DATA, &syscall.Rlimit{Cur: kb<<10 + room, Max: old.Max}); err != nil {
		t.Fatal(err)
	}
	return func() { syscall.Setrlimit(syscall.RLIMIT_DATA, &old) }
}

// The system itself refuses a bot memory its seat allows. While it does,
// no bot is at fault and the table ends; once it has the memory again, the
// table plays on as if it always had.
func TestTheSystemRefusesABotMemory(t *testing.T) {
	if testtier.Apart(t) { // it limits its process's memory
		return
	}
	m := counting(t, 8000) // 500 MiB of a seat's 1 GiB
	noPauses(t)
	want := playClean(t, m)

	lift := limitData(t, 200<<20)
	res, _, repeats, err := playAgain(t, m, nil, nil, nil)
	var u *Undecided
	if !errors.As(err, &u) || u.Why != shortOfMemory || u.Fault.Kind != arena.FaultTrap || repeats != maxStarts {
		t.Fatalf("while refused: %d repeats, %v", repeats, err)
	}
	for i, e := range res.Entries {
		if e.Fault != nil {
			t.Errorf("entry %d is at fault: %v", i, e.Fault)
		}
	}

	// It is refused in play, and again as it is started again. Only then is
	// there memory, and the second start plays on.
	res, got, repeats, err := playAgain(t, m, nil, nil, lift)
	if err != nil || repeats != 2 || res.Stopped != "cap" || len(res.Entries) != 6 {
		t.Fatalf("once given: %d repeats, %d entries, %v", repeats, len(res.Entries), err)
	}
	sameHands(t, want, got)
}

func playClean(t *testing.T, m *Module) []HandRecord {
	t.Helper()
	_, hands, repeats, err := playAgain(t, m, nil, nil, nil)
	if err != nil || repeats != 0 {
		t.Fatalf("%d repeats, %v", repeats, err)
	}
	return hands
}

// Memory that goes away while a bot is asked again proves nothing against
// it, though it stops twice in the same way.
func TestTheSystemRefusesItTwice(t *testing.T) {
	if testtier.Apart(t) { // it limits its process's memory
		return
	}
	noPauses(t)
	m := counting(t, 8000)
	playClean(t, m)
	lift := limitData(t, 200<<20)
	// The first start finds no memory; the second does, and loses it.
	lost := false
	res, _, repeats, err := playAgain(t, m, nil, sync.OnceFunc(func() { limitData(t, 200<<20); lost = true }), sync.OnceFunc(lift))
	var u *Undecided
	if !errors.As(err, &u) || u.Why != shortOfMemory || repeats != maxStarts || !lost {
		t.Fatalf("%d repeats, memory lost in one: %v, %v", repeats, lost, err)
	}
	for i, e := range res.Entries {
		if e.Fault != nil {
			t.Errorf("entry %d is at fault: %v", i, e.Fault)
		}
	}
}

// The same for a bot's load: refused, it did not start and is not at
// fault; more than a seat holds, it is.
func TestTheSystemRefusesALoadMemory(t *testing.T) {
	if testtier.Apart(t) { // it limits its process's memory
		return
	}
	noPauses(t)
	fits, tooBig := &Module{prog: grower(t, 8000)}, &Module{prog: grower(t, 20000)}
	if b, err := settled(t, tooBig); err != nil || b.Fault() == nil {
		t.Fatalf("too big: %v", err)
	}
	lift := limitData(t, 200<<20)
	var u *Undecided
	if _, err := settled(t, fits); !errors.As(err, &u) {
		t.Fatalf("refused: %v", err)
	}
	lift()
	b, err := settled(t, fits)
	if err != nil || b.Fault() != nil {
		t.Fatalf("given: %v", err)
	}
	b.Close()
}

// crashes is a bot whose process crashes as it loads.
type crashes struct {
	folder
	memory uint64 // the most it may use
}

func (crashes) Fault() *arena.Fault {
	return &arena.Fault{Kind: arena.FaultCrash, Cause: arena.Cause{Kind: arena.FaultCrash, Code: 11}}
}
func (crashes) Answered() arena.Answer           { return arena.Answer{} }
func (crashes) Spare() bool                      { return true }
func (c crashes) Memory() uint64                 { return c.memory }
func (crashes) SetDecisionTimeout(time.Duration) {}
func (crashes) Close() error                     { return nil }

// A bot whose process crashes twice as it loads is at fault only if the
// computer had the memory for it.
func TestACrashWithoutMemoryForTheBot(t *testing.T) {
	if testtier.Apart(t) { // it limits its process's memory
		return
	}
	noPauses(t)
	start := func(bool) (crashes, error) { return crashes{memory: SeatMemory()}, nil }
	if _, err := Settle(t.Context(), new(Tries), 0, start); err != nil {
		t.Errorf("with the memory: %v", err)
	}
	limitData(t, 200<<20)
	var u *Undecided
	if _, err := Settle(t.Context(), new(Tries), 0, start); !errors.As(err, &u) || u.Why != shortOfMemory {
		t.Errorf("without: %v", err)
	}
	start = func(bool) (crashes, error) { return crashes{memory: 32 << 20}, nil }
	if _, err := Settle(t.Context(), new(Tries), 0, start); err != nil {
		t.Errorf("without that much, but with all this bot may use: %v", err)
	}
}

// Ctrl-C ends the wait for a turn to start a bot again.
func TestAWaitForATurnEndsWithTheRun(t *testing.T) {
	noPauses(t)
	for range cap(atOnce) {
		atOnce <- struct{}{}
		defer func() { <-atOnce }()
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	ended := make(chan error, 1)
	go func() {
		_, err := Settle(ctx, new(Tries), 0, func(bool) (crashes, error) { return crashes{}, nil })
		ended <- err
	}()
	select {
	case err := <-ended:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Error("it still waits")
	}
}

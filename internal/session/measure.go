package session

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/health"
	"github.com/open-bot-poker-league/botpoker/sdk"
)

// How a bot's memory is measured before it is published: it plays
// MeasureHands hands at a table of its own against copies of itself, each
// with all the memory a table gives it (a seat less its data: MemoryFor),
// and the most wasm memory it or any copy used is its peak. A bot that
// stops near that limit saying it ran out of memory, or whose module starts
// with more memory than its data leaves, is refused.
const (
	MeasureHands = 200
	measureSeed  = 1
	measureSeats = 6
)

// Measure plays the bot p, with its data in dataDir ("" for none), at
// chair 0 of a table of MeasureHands hands, with copies of it in the other
// chairs (each started afresh; one that faults or busts is replaced by
// another, and closed as it stands up), under a seat's limits. Each chair's
// State names its bot as a run's would: chair 0 by fingerprint ("" for
// none), each copy by one of its own (copyFingerprint), so that a bot which
// keeps notes on every opponent it meets keeps as many here.
// It returns the bot's Measurement, or, as why, the reason it has
// none: it stopped (a trap, a deadline, ...), which leaves its peak a
// lower bound; the Measurement then holds only what it and its copies did.
// A bot that cannot play is a *Refused error, its Reason
// saying why: its constructor returned an error (with its data there) or
// it stopped as it loaded,
// or it caught a failed allocation and returned it as one; it stopped
// near its memory limit saying it ran out (OutOfMemory; a stop there that
// says nothing is not a refusal); its module starts with more memory than
// its data leaves (TooLittleMemory); or its data leaves it none. Any other
// err is the measurement's own failure: the data or a copy that would not
// load. Once ctx is done Measure returns its
// error: before the table deals, with no hand played; during the table,
// before its next hand (one started is played out).
func Measure(ctx context.Context, p *arena.Program, fingerprint, dataDir string) (m Measurement, why string, err error) {
	if err := ctx.Err(); err != nil {
		return m, "", err
	}
	var data arena.Files
	if dataDir != "" {
		if data, err = dataFiles(dataDir); err != nil {
			return m, "", fmt.Errorf("session: the data to measure with: %w", err)
		}
	}
	size, err := DataBytes(data)
	if err != nil {
		return m, "", err
	}
	if err := Fits(p, size); err != nil {
		return m, "", err
	}
	bot, err := SeatWithin(p, data, 0)
	var big *DataTooLarge
	if errors.As(err, &big) {
		return m, "", &Refused{Reason: big.Error()}
	}
	if err != nil {
		return m, "", err
	}
	m.Said = string(bot.Report().Output)
	if f := bot.Report().Fault; f != nil && f.Kind == arena.FaultStart {
		bot.Close()
		return m, "", &Refused{Reason: "it would not start: " + f.Detail}
	}
	if refused := refusal(bot.Fault(), size); refused != nil { // its copies would load the same way
		bot.Close()
		return m, "", refused
	}
	copies := tally{sat: []*arena.Bot{bot}}
	players := []sdk.Bot{watched{Name(bot, fingerprint), &copies}}
	// Every bot started is closed: a copy as it stands up (Retire),
	// so the replaced ones hold no memory; the rest when the table ends.
	open := map[*arena.Bot]bool{bot: true}
	defer func() {
		for b := range open {
			b.Close()
		}
	}()
	retire := func(p sdk.Bot) {
		if w, ok := p.(watched); ok && w.Bot != bot && open[w.Bot] {
			w.Close()
			delete(open, w.Bot)
		}
	}
	another := func() (sdk.Bot, error) {
		b, err := SeatWithin(p, data, 0)
		if err != nil {
			return nil, err
		}
		open[b] = true
		n := Name(b, copyFingerprint(len(copies.sat)))
		copies.sat = append(copies.sat, b)
		copies.stop("", b.Fault()) // it stopped as it loaded, before it had a chair
		return watched{n, &copies}, nil
	}
	for len(players) < measureSeats {
		b, err := another()
		if err != nil {
			return m, "", fmt.Errorf("session: a copy to measure against: %w", err)
		}
		players = append(players, b)
	}
	if err := ctx.Err(); err != nil { // Play asks Stop only from hand 2
		return m, "", err
	}
	_, err = Play(Config{Seed: measureSeed, Players: players, Challenger: 0, HandCap: MeasureHands,
		ReplaceBusted: true, Replace: func(int) (sdk.Bot, error) { return another() }, Retire: retire,
		Stop: func(int) bool { return ctx.Err() != nil || copies.fatal != nil }})
	if err != nil {
		return m, "", fmt.Errorf("session: the table to measure at: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return m, "", err
	}
	r := bot.Report()
	for _, fault := range []*arena.Fault{r.Fault, copies.fatal} {
		if refused := refusal(fault, size); refused != nil {
			return m, "", refused
		}
	}
	copies.count(&m)
	if r.Fault != nil {
		return m, fmt.Sprintf("it stopped in the check (%s: %s)", r.Fault.Kind, r.Fault.Detail), nil
	}
	if m.Stops == 0 { // else one of them might have gone on to hold more
		for _, b := range copies.sat { // the bot itself is the first
			m.Peak = max(m.Peak, b.Report().MemoryBytes)
		}
	}
	if r.Decisions > 0 {
		m.Decision = r.DecisionTime / time.Duration(r.Decisions)
	}
	return m, "", nil
}

// copyFingerprint is the fingerprint Measure shows for the nth copy, from
// 1. It is no bot's, and the same in every check, so that a check of the
// same bot repeats.
func copyFingerprint(n int) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "copy %d in the check", n))
	return hex.EncodeToString(sum[:])
}

// Measurement is what Measure saw of a bot: its peak wasm memory, the most
// it or any copy of it held (0, not known, if any of them stopped), and the
// wall time it took a decision on average, from which a session predicts
// how fast its tables play (the slowest seats set a table's pace). The
// time is this machine's, not the one the session runs on.
type Measurement struct {
	Peak     uint64
	Decision time.Duration
	// Said is what the bot wrote to standard output and error while it
	// loaded (a rules bot's warnings about its book, say), whatever came
	// of the measurement after.
	Said string
	// What the bot did in every chair: at chair 0 and as each copy, those
	// that were replaced too. Of Decisions, Errors
	// came back as errors (its code panicked, say) and Illegal were moves
	// that were not legal; FirstError is the first of either. Stops is how
	// many of them stopped; Stopped and FirstStop are the first's kind and
	// its reason, in brackets. Both firsts end with the chair. TimedOut is
	// whether any of them, first or not, was stopped by a wall-clock limit.
	// They count however the measurement ended.
	Decisions, Errors, Illegal, Stops int
	FirstError, FirstStop             string
	Stopped                           arena.FaultKind
	TimedOut                          bool
}

// tally is the bot measured and its copies at the table, and the first
// thing that went wrong with any of them.
type tally struct {
	sat                   []*arena.Bot
	firstError, firstStop string
	stopped               arena.FaultKind
	fatal                 *arena.Fault // the first that refuses the bot (refusal)
}

// refusal is why f, how the bot or a copy of it stopped, refuses the bot
// with size bytes of data, or nil if it does not: it said it ran out of
// memory, or it never played.
func refusal(f *arena.Fault, size uint64) *Refused {
	switch {
	case f == nil:
		return nil
	case f.Kind == arena.FaultMemory && strings.Contains(f.Detail, saidOutOfMemory):
		return &Refused{Reason: OutOfMemory(size)}
	case f.Decision == 0:
		reason := "it would not start: " + f.String()
		if note := health.Note(string(f.Kind)); note != "" {
			reason += ". " + note
		}
		return &Refused{Reason: reason}
	}
	return nil
}

// stop notes f, if it is a fault and the first; at is where the copy sat,
// "" for one that never took its chair.
func (t *tally) stop(at string, f *arena.Fault) {
	if t.fatal == nil && refusal(f, 0) != nil {
		t.fatal = f
	}
	if f != nil && t.stopped == "" {
		t.stopped, t.firstStop = f.Kind, fmt.Sprintf("(%s: %s)%s", f.Kind, f.Detail, at)
	}
}

// count puts the tally in m. A closed bot's Report stays readable.
func (t *tally) count(m *Measurement) {
	for _, b := range t.sat {
		r := b.Report()
		m.Decisions, m.Errors, m.Illegal = m.Decisions+r.Decisions, m.Errors+r.Errors, m.Illegal+r.Illegal
		if r.Fault != nil {
			m.Stops++
			m.TimedOut = m.TimedOut || r.Fault.Kind == arena.FaultDeadline
		}
	}
	m.FirstError, m.FirstStop, m.Stopped = t.firstError, t.firstStop, t.stopped
}

// watched is a copy of the bot measured: each decision of it is looked at
// for the tally, so that the first failure is the table's first, and says
// the chair.
type watched struct {
	Named
	tally *tally
}

func (w watched) Act(s sdk.State) sdk.Action {
	a := w.Named.Act(s)
	at := fmt.Sprintf(" in chair %d of 0 to %d", s.Seat, measureSeats-1)
	if w.tally.firstError == "" {
		if first := w.Report().FirstError; first != "" {
			w.tally.firstError = first + at
		}
	}
	w.tally.stop(at, w.Fault())
	return a
}

// Refused is Measure's answer for a bot that cannot play, Reason saying
// why in a sentence a coach can act on.
type Refused struct{ Reason string }

func (r *Refused) Error() string { return r.Reason }

// saidOutOfMemory is what a Go bot's runtime writes as it aborts when it
// cannot grow its memory; the arena keeps a bot's last such line in its
// fault's detail. A memory fault is the arena's inference from where the
// bot stopped (within its slack of the cap); that alone refuses no bot. A
// stop there with this line, which the bot itself wrote, does: guest-
// reported, at a host-observed place, not verified.
const saidOutOfMemory = "the bot said: fatal error: out of memory"

// OutOfMemory is why a bot with data bytes of data is refused when it
// stopped near its memory limit in the check, saying it ran out.
func OutOfMemory(data uint64) string {
	const said = "it stopped near its memory limit in the check, saying it ran out of memory"
	if data == 0 {
		return fmt.Sprintf("%s: it has the %d MiB a table gives a bot's memory and data together", said, SeatMemory()>>20)
	}
	return fmt.Sprintf("%s: its %d MiB of data leave it %d MiB of memory, of the %d MiB a table gives a bot's memory and data together",
		said, mib(data), MemoryFor(data)>>20, SeatMemory()>>20)
}

// Fits is nil if the module p can start beside data bytes of data: the
// memory its module starts with is no more than what the data leaves
// (MemoryFor). If not, a *Refused saying so (TooLittleMemory). It runs
// nothing, so it also checks a bot whose data a check does not stage.
func Fits(p *arena.Program, data uint64) error {
	if least := p.MemoryMinimum(); least > MemoryFor(data) {
		return &Refused{Reason: TooLittleMemory(data, least)}
	}
	return nil
}

// TooLittleMemory is why a bot with data bytes of data is refused when
// its module starts with least bytes of memory, more than its data leaves.
func TooLittleMemory(data, least uint64) string {
	return fmt.Sprintf("its module starts with %d MiB of memory, and its %d MiB of data leave it %d MiB, of the %d MiB a table gives "+
		"a bot's memory and data together: it could start at no table", mib(least), mib(data), MemoryFor(data)>>20, SeatMemory()>>20)
}

// mib is n bytes in MiB, rounded up: never "0 MiB" of something it has.
func mib(n uint64) uint64 { return (n + 1<<20 - 1) >> 20 }

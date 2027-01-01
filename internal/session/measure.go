package session

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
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
// It returns the bot's Measurement and, as why, how the bot stopped if it or a
// copy did, "" if none did. Whether a stop was this computer's doing, and
// whether the Measurement then has a Peak, is the tally's to say (stop).
// A bot that cannot play is a *Refused error, its Reason
// saying why: its constructor returned an error (with its data there) or
// it stopped as it loaded,
// or it caught a failed allocation and returned it as one; it stopped
// near its memory limit saying it ran out (OutOfMemory; a stop there that
// says nothing is not a refusal); its module starts with more memory than
// its data leaves (TooLittleMemory); or its data leaves it none. One that this
// computer had no memory for is a *NoMemory error, and says nothing of the bot. Any other
// err is the measurement's own failure: the data or a copy that would not
// load. Once ctx is done Measure returns its
// error: before the table deals, with no hand played; during the table,
// before its next hand (one started is played out).
func Measure(ctx context.Context, p *arena.Program, fingerprint, dataDir string) (m Measurement, why string, err error) {
	return measure(ctx, p, fingerprint, dataDir, (*arena.Bot).Spare)
}

// measure is Measure, with spare to say whether this computer would give a bot
// all that it may still use.
func measure(ctx context.Context, p *arena.Program, fingerprint, dataDir string, spare func(*arena.Bot) bool) (m Measurement, why string, err error) {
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
	copies := tally{size: size, spare: spare, said: map[*arena.Bot]*words{}}
	// seat starts the bot once more; end is then copies.end.
	seat := func() (b *arena.Bot, end, err error) {
		said := &words{}
		if b, err = seatWithin(p, data, 0, arena.Config{Output: said}); err != nil {
			return nil, nil, err
		}
		copies.sat, copies.said[b] = append(copies.sat, b), said
		copies.stop("", b) // if it stopped as it loaded, before it had a chair
		return b, copies.end, nil
	}
	bot, end, err := seat()
	var big *DataTooLarge
	if errors.As(err, &big) {
		return m, "", &Refused{Reason: big.Error()}
	}
	if err != nil {
		return m, "", err
	}
	m.Said = string(bot.Report().Output)
	if end != nil { // its copies would load the same way
		bot.Close()
		return m, "", end
	}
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
		b, end, err := seat()
		if err != nil {
			return nil, err
		}
		open[b] = true
		if end != nil {
			return nil, end
		}
		return watched{Name(b, copyFingerprint(len(copies.sat)-1)), &copies}, nil
	}
	for len(players) < measureSeats {
		b, err := another()
		if copies.end != nil {
			return m, "", copies.end
		}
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
		Stop: func(int) bool { return ctx.Err() != nil || copies.end != nil }})
	if err := ctx.Err(); err != nil {
		return m, "", err
	}
	if copies.end != nil { // also as a replacement was started, which ends Play with an error
		return m, "", copies.end
	}
	if err != nil {
		return m, "", fmt.Errorf("session: the table to measure at: %w", err)
	}
	copies.count(&m)
	if !copies.unmeasured {
		for _, b := range copies.sat { // the bot itself is the first
			m.Peak = max(m.Peak, b.Report().MemoryBytes)
		}
	}
	r := bot.Report()
	switch {
	case r.Fault != nil:
		return m, fmt.Sprintf("it stopped in the check (%s: %s)", r.Fault.Kind, r.Fault.Detail), nil
	case m.Stops > 0:
		why = "it stopped in the check " + m.FirstStop
	}
	if r.Decisions > 0 {
		m.Decision = r.DecisionTime / time.Duration(r.Decisions)
	}
	return m, why, nil
}

// copyFingerprint is the fingerprint Measure shows for the nth copy, from
// 1. It is no bot's, and the same in every check, so that a check of the
// same bot repeats.
func copyFingerprint(n int) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "copy %d in the check", n))
	return hex.EncodeToString(sum[:])
}

// Measurement is what Measure saw of a bot: its peak wasm memory, the most
// it or any copy of it held, and the
// wall time it took a decision on average, from which a session predicts
// how fast its tables play (the slowest seats set a table's pace). The
// time is this machine's, not the one the session runs on.
type Measurement struct {
	// Peak is 0, not known, if a stop was for want of memory or this computer
	// was short of it. After any other stop it is the most held until then: a
	// bot might have gone on to hold more.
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
	// They count to the end of the table, whatever came of it. A check that
	// ended early, with a *Refused or a *NoMemory error, leaves them at 0.
	Decisions, Errors, Illegal, Stops int
	FirstError, FirstStop             string
	Stopped                           arena.FaultKind
	TimedOut                          bool
	// Short is whether this computer, as one of them stopped, hadn't the memory
	// that it might still have used, though it didn't say that it lacked any.
	Short bool
}

// tally is the bot measured and its copies at the table, and the first
// thing that went wrong with any of them.
type tally struct {
	size                  uint64 // of the bot's data
	spare                 func(*arena.Bot) bool
	sat                   []*arena.Bot
	said                  map[*arena.Bot]*words // what each one wrote in its last call
	firstError, firstStop string
	stopped               arena.FaultKind
	counted               map[*arena.Bot]bool // those whose stop was looked at
	short                 bool                // Measurement.Short
	unmeasured            bool                // there is no peak
	end                   error               // what ends the check: the first *Refused or *NoMemory
}

// refusal is why f, how the bot or a copy of it stopped, refuses the bot
// with size bytes of data, or nil if it does not: Go's runtime wrote, in the
// call it stopped in (fatal), that it ran out of memory, or it never played.
func refusal(f *arena.Fault, fatal bool, size uint64) *Refused {
	switch {
	case f == nil:
		return nil
	case f.Kind == arena.FaultMemory && fatal && strings.Contains(f.Detail, saidOutOfMemory):
		return &Refused{Reason: OutOfMemory(size)}
	case f.Kind == arena.FaultStart:
		return &Refused{Reason: "it would not start: " + f.Detail}
	case f.Decision == 0:
		reason := "it would not start: " + f.String()
		if note := health.Note(string(f.Kind)); note != "" {
			reason += ". " + note
		}
		return &Refused{Reason: reason}
	}
	return nil
}

// memoryWords is how a bot's runtime says that it got no memory, in Go, Python
// and Rust.
var memoryWords = regexp.MustCompile(`out of memory|cannot allocate memory|\bMemoryError\b|memory allocation of \d+ bytes failed`)

// stop looks at b as it stops, the first time it is called with it stopped; at
// is where it sat, "" for one that never took its chair. What the stop means
// depends on whether it looks like one for want of memory, and on whether this
// computer would now give b all the memory it may use:
//
//	it wouldn't, and the stop looks so: this computer's doing (NoMemory)
//	it wouldn't, and it doesn't:        the bot's, perhaps (Short), and no peak
//	it would, and it looks so:          the bot's (refusal), and no peak
//	it would, and it doesn't:           the bot's (refusal), and a peak
//
// A bot's own words count here, unlike at a league's table: it is its coach's.
// Only those of the call it stopped in: it may have got over an earlier want.
func (t *tally) stop(at string, b *arena.Bot) {
	f := b.Fault()
	if f == nil || t.counted[b] {
		return
	}
	if t.counted == nil {
		t.counted = map[*arena.Bot]bool{}
	}
	t.counted[b] = true
	said := t.said[b]
	lacked := lacksMemory(f, said.lacks())
	room := !f.NoMemory && t.spare(b)
	how := fmt.Sprintf("(%s: %s)%s", f.Kind, f.Detail, at)
	if lacked && !room {
		t.noMemory("it stopped in the check " + how)
	} else if refused := refusal(f, said.fatal, t.size); refused != nil && t.end == nil {
		if !room && MemoryMayBeWhy(f.Kind) {
			refused.Reason += ". " + shortToo
		}
		t.end = refused
	}
	t.short = t.short || !room && !lacked
	t.unmeasured = t.unmeasured || !room || lacked
	if t.stopped == "" {
		t.stopped, t.firstStop = f.Kind, how
	}
}

// failed looks at a decision of b's that failed: a bot may catch it that it got
// no memory, as Python does, and play on.
func (t *tally) failed(at string, b *arena.Bot) {
	if e := b.LastError(); memoryWords.MatchString(e) && !t.spare(b) {
		t.noMemory("a decision failed in the check (" + e + ")" + at)
	}
}

// noMemory ends the check, as this computer had no memory for what.
func (t *tally) noMemory(what string) {
	if t.end != nil {
		return
	}
	before := ""
	switch {
	case t.firstStop != "":
		before = "it stopped " + t.firstStop
	case t.firstError != "":
		before = "a decision failed: " + t.firstError
	}
	t.end = &NoMemory{What: what, Before: before}
}

// lacksMemory is whether the bot got no memory, by f itself or by what it said in
// the call it stopped in (said). The bot's words in f may be of an earlier call.
func lacksMemory(f *arena.Fault, said bool) bool {
	detail, _, _ := strings.Cut(f.Detail, "; the bot said: ")
	return said || f.NoMemory || f.Kind == arena.FaultMemory || memoryWords.MatchString(detail)
}

// MemoryMayBeWhy is whether a stop of kind, which doesn't say that memory was
// short, may have come of it. The fuel a bot uses doesn't depend on that, nor
// does how it is built.
func MemoryMayBeWhy(kind arena.FaultKind) bool {
	switch kind {
	case arena.FaultStartFuel, arena.FaultDecisionFuel, arena.FaultMatchFuel, arena.FaultABI:
		return false
	}
	return true
}

const shortToo = "This computer was short of memory too, which may be why. Close other programs and try again"

// NoMemory is that this computer had no memory for a bot in its check, which
// then says nothing of the bot.
type NoMemory struct {
	What   string // what happened, "" if the check's own process ended
	Before string // what had gone wrong before that, if anything had
}

func (e *NoMemory) Error() string {
	if e.What == "" {
		return "this computer doesn't have the memory for the bot's check, so the bot isn't blamed. " + sixCopies
	}
	text := e.What + ", but this computer doesn't have the memory it may use, so it isn't blamed. "
	if e.Before != "" {
		text += "Something else had gone wrong before that: " + e.Before + ". "
	}
	return text + sixCopies
}

const sixCopies = "The check keeps six copies of the bot in memory at once"

// CheckABI is p.CheckABI's fault under a seat's limits; if that is for want of
// memory that this computer doesn't have, it is a *NoMemory error instead.
func CheckABI(p *arena.Program) (*arena.Fault, error) {
	return checkABI(p, arena.Spare)
}

func checkABI(p *arena.Program, spare func(uint64) bool) (*arena.Fault, error) {
	said := &words{}
	_, f, err := p.CheckABI(Limits(), said)
	return abiFault(f, err, said.lacks(), spare)
}

func abiFault(f *arena.Fault, err error, said bool, spare func(uint64) bool) (*arena.Fault, error) {
	if f == nil || err != nil || !f.NoMemory && spare(SeatMemory()) {
		return f, err
	}
	if lacksMemory(f, said) {
		return nil, &NoMemory{What: "it stopped as it was loaded (" + f.Detail + ")"}
	}
	if MemoryMayBeWhy(f.Kind) {
		g := *f
		g.Detail += ". " + shortToo
		f = &g
	}
	return f, nil
}

// words reads what a bot writes, line by line, for whether it says that it got
// no memory. Of a long line it reads the end.
type words struct {
	line  []byte // the one not ended yet
	said  bool   // a line before it says so
	fatal bool   // a line before it is Go's own (fatalOutOfMemory)
}

func (w *words) Write(p []byte) (int, error) {
	n := len(p)
	for {
		piece, rest, ended := bytes.Cut(p, []byte("\n"))
		const most = 4 << 10
		w.line = append(w.line, piece[max(0, len(piece)-most):]...)
		w.line = slices.Delete(w.line, 0, max(0, len(w.line)-most))
		if !ended {
			return n, nil
		}
		w.fatal = w.fatal || bytes.HasPrefix(w.line, []byte(fatalOutOfMemory))
		w.said, w.line, p = w.lacks(), w.line[:0], rest
	}
}

func (w *words) lacks() bool { return w.said || memoryWords.Match(w.line) }

// forget is for the next call, which has said nothing yet.
func (w *words) forget() { w.said, w.fatal, w.line = false, false, w.line[:0] }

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
	m.FirstError, m.FirstStop, m.Stopped, m.Short = t.firstError, t.firstStop, t.stopped, t.short
}

// watched is a copy of the bot measured: each decision of it is looked at
// for the tally, so that the first failure is the table's first, and says
// the chair.
type watched struct {
	Named
	tally *tally
}

func (w watched) Act(s sdk.State) sdk.Action {
	w.tally.said[w.Bot].forget()
	a := w.Named.Act(s)
	at := fmt.Sprintf(" in chair %d of 0 to %d", s.Seat, measureSeats-1)
	w.tally.failed(at, w.Bot)
	if w.tally.firstError == "" {
		if first := w.Report().FirstError; first != "" {
			w.tally.firstError = first + at
		}
	}
	w.tally.stop(at, w.Bot)
	return a
}

// Refused is Measure's answer for a bot that cannot play, Reason saying
// why in a sentence a coach can act on.
type Refused struct{ Reason string }

func (r *Refused) Error() string { return r.Reason }

// fatalOutOfMemory is what a Go bot's runtime writes as it aborts when it
// cannot grow its memory; the arena keeps a bot's last such line in its
// fault's detail. A memory fault is the arena's inference from where the
// bot stopped (within its slack of the cap); that alone refuses no bot. A
// stop there with this line, which the bot itself wrote, does: guest-
// reported, at a host-observed place, not verified.
const (
	fatalOutOfMemory = "fatal error: out of memory"
	saidOutOfMemory  = "the bot said: " + fatalOutOfMemory
)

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

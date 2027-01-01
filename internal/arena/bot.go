package arena

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/open-bot-poker-league/botpoker/internal/botlabel"
	"github.com/open-bot-poker-league/botpoker/internal/wasmtime"
	"github.com/open-bot-poker-league/botpoker/sdk"
	"github.com/open-bot-poker-league/botpoker/sdk/wasmbot/abi"
)

// Config is how a bot is started.
type Config struct {
	// Data is the bot's data, mounted read-only at /data; nil mounts an
	// empty folder there. Its files must implement io.ReaderAt (those of
	// os.DirFS, os.Root.FS and Files do).
	Data fs.FS
	// Limits; zero fields take DefaultLimits.
	Limits           Limits
	Output           io.Writer    // optional combined stdout/stderr sink; the caller owns it
	DecisionFuelUsed func(uint64) // optional observer of actual guest calls, including traps
	HideGuestOutput  bool         // do not quote guest output or error replies in diagnostics
}

// FaultKind is what stopped a bot.
type FaultKind string

const (
	FaultDecisionFuel FaultKind = "decision fuel" // a decision used more than Limits.DecisionFuel
	FaultMatchFuel    FaultKind = "match fuel"    // the match budget ran out
	FaultStartFuel    FaultKind = "start fuel"    // the load used more than Limits.StartFuel
	FaultDeadline     FaultKind = "deadline"      // a decision or the load passed its wall-clock deadline
	FaultMemory       FaultKind = "memory"        // the bot aborted at the memory cap
	FaultExit         FaultKind = "exit"          // the bot exited (a Go runtime abort exits with 2)
	FaultTrap         FaultKind = "trap"          // a wasm trap: unreachable, out-of-bounds access, stack overflow, ...
	FaultABI          FaultKind = "abi"           // the module broke the ABI: wrong version, bad buffer, bad reply
	FaultStart        FaultKind = "start"         // the bot's constructor returned an error
	FaultHost         FaultKind = "host"          // the host failed; a bug here, not the bot's
	FaultCrash        FaultKind = "crash"         // the process the bot ran in crashed under it (package bothelper)
	FaultLost         FaultKind = "lost"          // something else ended that process, or it gave no answer: never the bot's, and never a table's result
)

// Fault is what stopped a bot, and when.
type Fault struct {
	Kind     FaultKind
	Decision int // the decision it stopped in, from 1; 0 for the load
	Hand     int // the State.Hand of that decision
	Detail   string
	Cause    Cause
	// Unread is a FaultHost that is this computer's: a file of the bot's
	// data could not be read. The bot is stopped there, as what it would
	// do without the file is not its own doing.
	Unread bool
	// Stalled is whether this process stood still for a while during the
	// call: a FaultDeadline then says nothing about the bot.
	Stalled bool
	// Unasked is a FaultLost, or a FaultHost, of a bot that had not begun on
	// that decision, or the load, when its process ended: it used none of the
	// call's time.
	Unasked bool
	// NoMemory is whether this computer gave the bot no memory to load in, or
	// its process no memory or thread, which then crashed, saying so.
	NoMemory bool
}

// Cause is what stopped a bot, whatever Kind names it: a trap or an exit
// near the memory limit is a FaultMemory, and its Cause still says which.
type Cause struct {
	Kind FaultKind
	Code int // a trap's code, or an exit's; -1 for a trap that has none
}

func (f *Fault) String() string {
	at := "loading"
	if f.Decision > 0 {
		at = fmt.Sprintf("decision %d (hand %d)", f.Decision, f.Hand)
	}
	return fmt.Sprintf("%s at %s: %s", f.Kind, at, f.Detail)
}

// Report is how a bot's match went for the sandbox.
type Report struct {
	Decisions int // decisions asked of it
	Played    int // decisions where its own move was played
	Illegal   int // its move was illegal: checked or folded for it
	Errors    int // it replied with an error (wasmbot: Act panicked): checked or folded for it
	// FirstError is the first error or illegal move, for the bot's owner.
	FirstError string
	// Fault is what stopped the bot, if anything did: every decision
	// from Fault.Decision on was checked or folded for it.
	Fault *Fault

	StartFuel       uint64 // fuel the load used
	Fuel            uint64 // fuel the decisions used
	MaxDecisionFuel uint64
	StartTime       time.Duration
	DecisionTime    time.Duration // wall time inside the bot's decisions
	ReadCalls       int64         // reads from /data, the load's included
	ReadBytes       int64
	ReadTime        time.Duration // wall time the host spent in those reads
	MemoryBytes     uint64        // linear memory at the end: its peak, as it never shrinks
	OutputBytes     int64         // written to standard output and error
	Output          []byte        // the first Limits.OutputBytes of it
	BeforeLast      int64         // OutputBytes as the last call began
}

// Forfeited is the decisions checked or folded for the bot.
func (r Report) Forfeited() int { return r.Decisions - r.Played }

// Bot is a started bot module: an sdk.Bot. It is not safe for concurrent
// use (a table asks one decision at a time); start one Bot per seat.
type Bot struct {
	lim   Limits
	store *wasmtime.Store
	box   *sandbox
	act   *wasmtime.Func
	buf   uint32
	abi   int32 // the module's ABI version
	// layout is the State layout the module is sent (abi.Layout of its
	// bot_state_layout; abi.BaseLayout without one).
	layout int
	state  []byte
	bank   uint64 // the match budget
	// The State.Rand of the last decision, and its generation (abi.EncodeState).
	rand             *rand.Rand
	randGen          uint32
	rep              Report
	called           time.Time // when the call under way, or the last, began
	dead             bool
	decisionFuelUsed func(uint64)
	answer           Answer
	lastError        string // LastError
}

// Answer is what a call cost a bot and how it ended, beside the move
// played for it: with the move, what a repeat of the call must match. The
// load is a call too.
type Answer struct {
	Fuel    uint64
	Illegal bool // its move was illegal
	Error   bool // it replied with an error
}

// Answered is the Answer of the last call: the load, before any decision.
func (b *Bot) Answered() Answer { return b.answer }

// SetDecisionTimeout changes Limits.DecisionTimeout for the decisions to
// come: a bot asked again what it has answered before may be given longer.
func (b *Bot) SetDecisionTimeout(d time.Duration) { b.lim.DecisionTimeout = d }

// Spare is whether this computer would now give the bot all the memory it
// may still ask for: its limit, less what it holds.
func (b *Bot) Spare() bool {
	return Spare(b.lim.MemoryBytes - min(b.memoryBytes(), b.lim.MemoryBytes))
}

// Memory is the most memory the bot may use, in bytes.
func (b *Bot) Memory() uint64 { return b.lim.MemoryBytes }

// Start loads the bot: it instantiates the module and runs the bot's
// constructor under the Limits' start fuel and deadline. Whatever the bot
// does is in its Report, not an error: a bot that fails to load has a
// Fault and checks or folds every decision. Close it when done.
func (p *Program) Start(cfg Config) (*Bot, error) {
	rt, err := shared()
	if err != nil {
		return nil, err
	}
	lim := cfg.Limits.Filled()
	box := newSandbox(cfg.Data, lim)
	box.output, box.hideGuestOutput = cfg.Output, cfg.HideGuestOutput
	store := wasmtime.NewStoreWithData(rt.engine, box)
	box.store = store
	store.Limiter(int64(lim.MemoryBytes), 1<<20, 1, 1, 1)
	// The match budget opens with one decision's ceiling, so that a bot may
	// spend it on its first decision, and grows FuelPerDecision a decision.
	b := &Bot{lim: lim, store: store, box: box, state: make([]byte, abi.BufferSize), bank: lim.DecisionFuel, decisionFuelUsed: cfg.DecisionFuelUsed}
	t := time.Now()
	b.start(rt, p, false)
	b.rep.StartTime = time.Since(t)
	b.rep.StartFuel = box.spent
	b.answer = Answer{Fuel: box.spent}
	return b, nil
}

// CheckABI loads the module as Start does, but only as far as the ABI asks
// before the bot is built: it instantiates the module, runs _initialize,
// and reads bot_abi, bot_buffer and bot_state_layout if it has one,
// under lim's start limits and no data, with what it writes to output too, if
// that isn't nil. Its answer is the module's ABI version (0 if it was not read)
// and the fault Start would stop the bot with there (a version this host
// does not load, a buffer outside memory, a trap), or nil. It does not call bot_start, so a bot that needs its
// data to build passes without it.
func (p *Program) CheckABI(lim Limits, output io.Writer) (int32, *Fault, error) {
	rt, err := shared()
	if err != nil {
		return 0, nil, err
	}
	lim = lim.Filled()
	box := newSandbox(nil, lim)
	box.output = output
	store := wasmtime.NewStoreWithData(rt.engine, box)
	box.store = store
	store.Limiter(int64(lim.MemoryBytes), 1<<20, 1, 1, 1)
	b := &Bot{lim: lim, store: store, box: box}
	defer b.Close()
	b.start(rt, p, true)
	return b.abi, b.rep.Fault, nil
}

// stopAfter sets the deadline of the call that began at b.called.
func (b *Bot) stopAfter(d time.Duration) {
	from := b.called.Sub(epochStart)
	b.box.until = deadlineTicks(from, d, 0)
	b.store.SetEpochDeadline(deadlineTicks(from, d, epochSeen.Load()))
}

// start loads the bot; abiOnly stops it once the ABI's version, buffer
// and State layout are read, before the bot is built (CheckABI).
func (b *Bot) start(rt *runtime, p *Program, abiOnly bool) {
	defer func() {
		if p := recover(); p != nil {
			b.die(0, 0, FaultHost, hostPanic{p}.Error())
		}
	}()
	box := b.box
	box.given = b.lim.StartFuel
	if err := b.store.SetFuel(box.given); err != nil {
		b.die(0, 0, FaultHost, err.Error())
		return
	}
	b.called = time.Now()
	b.stopAfter(b.lim.StartTimeout)
	defer func() { box.spent = box.fuelSpent() }()
	inst, err := rt.linker.Instantiate(b.store, p.module)
	if err != nil {
		b.fail(0, 0, err)
		return
	}
	if box.mem = inst.GetExport(b.store, "memory").Memory(); box.mem == nil {
		b.die(0, 0, FaultABI, "no memory export")
		return
	}
	call := func(name string, args ...any) (any, bool) {
		r, err := inst.GetFunc(b.store, name).Call(b.store, args...)
		if err != nil {
			b.fail(0, 0, err)
			return nil, false
		}
		return r, true
	}
	if _, ok := call("_initialize"); !ok {
		return
	}
	v, ok := call(abi.ExportABI)
	if !ok {
		return
	}
	if b.abi = v.(int32); b.abi != abi.Version {
		b.die(0, 0, FaultABI, fmt.Sprintf("ABI version %d; this host speaks %d (rebuild the bot with this SDK)", b.abi, abi.Version))
		return
	}
	if v, ok = call(abi.ExportBuffer); !ok {
		return
	}
	b.buf = uint32(v.(int32))
	if uint64(b.buf)+abi.BufferSize > uint64(box.mem.DataSize(b.store)) {
		b.die(0, 0, FaultABI, fmt.Sprintf("the buffer at %#x is not inside memory", b.buf))
		return
	}
	b.layout = abi.BaseLayout
	if inst.GetExport(b.store, abi.ExportStateLayout) != nil {
		if v, ok = call(abi.ExportStateLayout); !ok {
			return
		}
		b.layout = abi.Layout(v.(int32))
	}
	if abiOnly {
		return
	}
	if v, ok = call(abi.ExportStart); !ok {
		return
	}
	if r := uint64(v.(int64)); r&abi.ErrBit != 0 {
		msg, ok := b.message(r, 0)
		if !ok {
			return
		}
		b.die(0, 0, FaultStart, msg)
		return
	}
	b.act = inst.GetFunc(b.store, abi.ExportAct)
}

// Act asks the bot for its move. A bot that has stopped, or that makes an
// illegal move or replies with an error, gets s.CheckOrFold played for it.
func (b *Bot) Act(s sdk.State) sdk.Action {
	b.rep.Decisions++
	b.lastError = ""
	if b.dead {
		return s.CheckOrFold()
	}
	a, err := b.ask(s)
	switch {
	case b.dead:
	case err != nil:
		b.rep.Errors++
		b.answer.Error = true
		b.lastError = oneLine(err.Error())
		b.firstError(fmt.Sprintf("decision %d (hand %d): %v", b.rep.Decisions, s.Hand, err))
	case !s.Legal.Allows(a):
		b.rep.Illegal++
		b.answer.Illegal = true
		b.firstError(fmt.Sprintf("decision %d (hand %d): %v is not legal (%+v)", b.rep.Decisions, s.Hand, a, s.Legal))
	default:
		b.rep.Played++
		return a
	}
	return s.CheckOrFold()
}

// ask runs one decision in the guest. An error is the bot's own error
// reply; a fault kills the bot (b.dead) instead.
func (b *Bot) ask(s sdk.State) (a sdk.Action, err error) {
	b.answer = Answer{}
	if s.Rand != b.rand {
		b.rand, b.randGen = s.Rand, b.randGen+1
	}
	box := b.box
	b.bank += b.lim.FuelPerDecision
	box.given = min(b.bank, b.lim.DecisionFuel)
	s.Fuel = sdk.Fuel{Bank: int64(b.bank), Decision: int64(box.given)}
	n, err := abi.EncodeState(b.state, s, b.randGen, b.layout)
	if err != nil {
		b.die(b.rep.Decisions, s.Hand, FaultHost, err.Error())
		return a, nil
	}
	copy(box.mem.UnsafeData(b.store)[b.buf:], b.state[:n]) // the buffer was checked at start; memory only grows
	if err := b.store.SetFuel(box.given); err != nil {
		b.die(b.rep.Decisions, s.Hand, FaultHost, err.Error())
		return a, nil
	}
	b.rep.BeforeLast = box.outBytes
	t := time.Now()
	b.called = t
	b.stopAfter(b.lim.DecisionTimeout)
	box.rand = s.Rand
	r, callErr := b.call(int32(n))
	box.rand = nil
	b.rep.DecisionTime += time.Since(t)
	used := box.fuelSpent() - box.spent
	box.spent += used
	b.bank -= min(used, b.bank)
	b.rep.Fuel += used
	b.answer.Fuel = used
	b.rep.MaxDecisionFuel = max(b.rep.MaxDecisionFuel, used)
	if b.decisionFuelUsed != nil {
		b.decisionFuelUsed(used)
	}
	if callErr != nil {
		b.fail(b.rep.Decisions, s.Hand, callErr)
		return a, nil
	}
	if r&abi.ErrBit != 0 {
		msg, ok := b.message(r, s.Hand)
		if !ok {
			return a, nil
		}
		return a, errors.New(msg)
	}
	return abi.UnpackAction(r), nil
}

// call is the act export, with a panic in the host's own code (a host
// function's bug) turned into an error.
func (b *Bot) call(n int32) (r uint64, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = hostPanic{p}
		}
	}()
	v, err := b.act.Call(b.store, n)
	if err != nil {
		return 0, err
	}
	return uint64(v.(int64)), nil
}

type hostPanic struct{ p any }

func (h hostPanic) Error() string { return fmt.Sprintf("host panic: %v", h.p) }

// message is an error reply's message, or false (and the bot dead) if
// the reply breaks the ABI.
func (b *Bot) message(r uint64, hand int) (string, bool) {
	n := abi.ErrorLen(r)
	if n > abi.BufferSize {
		b.die(b.rep.Decisions, hand, FaultABI, fmt.Sprintf("an error reply of %d bytes", n))
		return "", false
	}
	if b.box.hideGuestOutput {
		return "bot returned an error", true
	}
	return string(b.box.mem.UnsafeData(b.store)[b.buf : b.buf+uint32(n)]), true
}

// fail kills the bot for a failed call, saying why.
func (b *Bot) fail(decision, hand int, err error) {
	box := b.box
	var trap *wasmtime.Trap
	coded := errors.As(err, &trap) && trap.Code() != nil
	kind, detail := FaultTrap, trapLine(err, coded)
	if !coded && box.hideGuestOutput && (box.mem != nil || box.fuelSpent() > 0) {
		detail = "it stopped, and the runtime gives no code for why" // its text may hold names of the bot's choice
	}
	var hp hostPanic
	refused := false // by this computer, memory
	switch {
	case box.unread != nil:
		// The error names a file of the bot's, maybe with its whole path:
		// another coach's text.
		b.die(decision, hand, FaultHost, fmt.Sprintf("its data could not be read: %+q", box.unread.Error()))
		b.rep.Fault.Unread = true
		return
	case errors.As(err, &hp):
		kind = FaultHost
	case box.mem == nil && box.fuelSpent() == 0 && !errors.As(err, &trap) && strings.Contains(err.Error(), systemError):
		// Address space for its memory, say. None of the bot ran, not even a
		// start section: once it has, the error may hold names of its choice.
		kind, refused = FaultHost, noMemory(err)
	case box.outOfFuel || errors.As(err, &trap) && trap.Code() != nil && *trap.Code() == wasmtime.OutOfFuel:
		switch {
		case decision == 0:
			kind = FaultStartFuel
		case box.given == b.lim.DecisionFuel:
			kind = FaultDecisionFuel
		default:
			kind = FaultMatchFuel
		}
		detail = fmt.Sprintf("%d fuel given", box.given)
	case box.late || errors.As(err, &trap) && trap.Code() != nil && *trap.Code() == wasmtime.Interrupt:
		kind, detail = FaultDeadline, "past the deadline"
	case box.exited != nil:
		kind, detail = FaultExit, fmt.Sprintf("exit code %d", *box.exited)
	}
	cause := Cause{Kind: kind}
	switch kind {
	case FaultTrap:
		cause.Code = -1
		if trap != nil && trap.Code() != nil {
			cause.Code = int(*trap.Code())
		}
	case FaultExit:
		cause.Code = int(*box.exited)
	}
	if kind == FaultTrap || kind == FaultExit {
		// A runtime that cannot grow its memory aborts (Go traps, after
		// printing "fatal error: out of memory"): stopping at the cap is the
		// cap's doing.
		if mem := b.memoryBytes(); mem+capSlack(b.lim.MemoryBytes) >= b.lim.MemoryBytes {
			kind = FaultMemory
			detail += fmt.Sprintf(", at %d MiB of memory", mem>>20)
		}
		if !box.hideGuestOutput && box.lastWords != "" {
			detail += "; the bot said: " + box.lastWords
		}
	}
	b.die(decision, hand, kind, detail)
	if refused {
		b.rep.Fault.Detail = "this computer has too little free memory to start the bot"
	}
	b.rep.Fault.Cause, b.rep.Fault.NoMemory = cause, refused
	b.rep.Fault.Stalled = kind == FaultDeadline && stalledSince(b.called)
}

// systemError is in the text of the runtime's error, on every system, when
// it is the computer that refused it something.
const systemError = "(os error "

// trapLine is the line of a wasmtime error that says what trapped: for a trap
// with a code, the last that names one, which is the runtime's. The lines before
// it are a backtrace, with the module's own names for its functions. An error
// without a code has no such line of the runtime's.
func trapLine(err error, coded bool) string {
	lines := strings.Split(err.Error(), "\n")
	for i := len(lines) - 1; coded && i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); strings.Contains(l, "wasm trap:") {
			return l[strings.Index(l, "wasm trap:"):]
		}
	}
	return strings.TrimSpace(lines[0])
}

// How long a bot's text may be, in bytes: one line of it, and the message of
// its constructor, which may be a list (of what is wrong in its book, say).
const (
	maxText = 1 << 10
	maxList = 4 << 10
)

// oneLine is s, a text that a bot may have had a hand in, as a Report and an
// error hold it: one line of printable characters, at most maxText bytes.
func oneLine(s string) string {
	return cut(botlabel.Escape(strings.Join(strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == '\r' || r == '\t' }), " ")), maxText)
}

// lines is s so, but with its lines kept, and at most maxList bytes.
func lines(s string) string {
	ls := strings.Split(cut(s, maxList), "\n")
	for i, l := range ls {
		ls[i] = botlabel.Escape(strings.TrimRight(l, "\r"))
	}
	return cut(strings.Join(ls, "\n"), maxList)
}

// cut is s, or its start and an ellipsis, in at most n bytes.
func cut(s string, n int) string {
	const more = "…"
	if len(s) <= n {
		return s
	}
	n -= len(more)
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + more
}

// capSlack is how close to a memory cap an exit counts as the cap's: more
// than the Go runtime asks for in one growth (4 MiB, but for a large
// value), and under a small cap no more than a quarter of it, or any crash
// there would be the cap's.
func capSlack(limit uint64) uint64 { return min(64<<20, limit/4) }

// die stops the bot. Every Fault's Detail is made printable here.
func (b *Bot) die(decision, hand int, kind FaultKind, detail string) {
	b.dead = true
	if kind == FaultStart {
		detail = lines(detail)
	} else {
		detail = oneLine(detail)
	}
	b.rep.Fault = &Fault{Kind: kind, Decision: decision, Hand: hand, Detail: detail, Cause: Cause{Kind: kind}}
}

func (b *Bot) firstError(msg string) {
	if b.rep.FirstError == "" {
		b.rep.FirstError = oneLine(msg)
	}
}

func (b *Bot) memoryBytes() uint64 {
	if b.box.mem == nil || b.store == nil {
		return 0
	}
	return uint64(b.box.mem.DataSize(b.store))
}

// Fault is what stopped the bot, or nil while it plays: Report().Fault,
// without the copies a Report makes.
func (b *Bot) Fault() *Fault { return b.rep.Fault }

// LastError is the error the bot answered its last decision with, "" if it
// answered with a move or stopped.
func (b *Bot) LastError() string { return b.lastError }

// StateLayout is the State layout the bot is sent at each decision
// (abi.Layout); 0 for a bot whose load stopped before the host read it.
func (b *Bot) StateLayout() int { return b.layout }

// OutputError is the first failure writing to the optional host sink.
func (b *Bot) OutputError() error { return b.box.outputErr }

// Report is how the bot's match has gone so far.
func (b *Bot) Report() Report {
	r := b.rep
	box := b.box
	if b.store != nil {
		r.MemoryBytes = b.memoryBytes()
	}
	r.ReadCalls, r.ReadBytes, r.ReadTime = box.readCalls, box.readB, box.readTime
	r.OutputBytes, r.Output = box.outBytes, append([]byte(nil), box.out...)
	return r
}

// Close releases the instance and its files. The Report stays readable;
// a closed bot checks or folds.
func (b *Bot) Close() error {
	if b.store == nil {
		return nil
	}
	b.rep.MemoryBytes = b.memoryBytes()
	b.box.close()
	b.store.Close()
	b.store, b.dead = nil, true
	return nil
}

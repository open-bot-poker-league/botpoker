// Package bothelper runs bots in processes of their own, so that a crash
// under a bot (of the runtime, or of this program's own code) ends that
// process and not the run.
//
// A helper is this program, run again. It holds one bot, by its module and
// data, and any number of its copies, one for each table it sits at. A Bot
// is one copy, played through its helper as if it were here: the same
// limits, moves and fuel.
//
// When a helper dies, every call it had not answered in full ends in a
// fault: FaultCrash if the process crashed as the bot was asked; FaultLost
// if something else ended it, it had not yet turned to the call, or it gave
// no answer until this package stopped it; FaultHost if it had not yet
// loaded the bot's module, or if what it answered, or was sent, made no
// sense. None says whose doing it was, as copies at other tables were in
// that process too. The caller finds out by starting each copy alone
// (session.Config.Again).
//
// The helper trusts this program and the other way round: this is for
// crashes, not for keeping secrets.
//
// A Check is a process of the same kind for the checks before a bot is
// published.
//
// The program's main must call Serve first (as must a test binary's
// TestMain, for tests that play bots).
package bothelper

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"os/exec"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/credentials"
	"github.com/open-bot-poker-league/botpoker/internal/session"
	"github.com/open-bot-poker-league/botpoker/sdk"
	"github.com/open-bot-poker-league/botpoker/sdk/wasmbot/abi"
)

// env marks a helper.
const env = "OBPL_BOT_HELPER"

// hangGrace is how much longer than its deadline a call may take before
// its helper is stopped as hung. A bot past its deadline is stopped inside
// the helper within milliseconds; a helper that doesn't answer for this
// long after is stuck.
var hangGrace = time.Minute // a var for the tests

// watchTick is the watchdog's step. It counts steps, not the clock, so a
// computer that slept, or a run that was frozen, is not taken for a hang.
const watchTick = time.Second

// maxFrame is the most bytes of a frame: a compiled module is the largest.
const maxFrame = 1 << 30

// The frames. Each is an op, a copy's number, a length and that many bytes.
// The helper answers load, act, spare and shut in the same op. A copy has
// one call under way at a time, so an answer, or an opBegun, is of that.
const (
	opModule = 'M' // to: the bot's data (JSON) and compiled module, first of all
	opLoad   = 'L' // to: a loadAsk; back: a status
	opAct    = 'A' // to: the deadline and an encoded State; back: a status
	opSpare  = 'S' // back: one byte, 1 if the computer has the memory the copy may ask for
	opShut   = 'C' // back: nothing
	opReady  = 'R' // back, once: the module is loaded; the helper's build
	opBegun  = 'B' // back, before a load or an act: the bot is asked now, so what happens next may be its doing
	opOutput = 'O' // back, before an answer: what an Own bot wrote
)

func writeFrame(w io.Writer, op byte, id uint32, p []byte) error {
	return writeLongFrame(w, op, id, p, nil)
}

// writeLongFrame writes the frame of p and long, in two writes: long, which
// may be hundreds of MiB, is not copied.
func writeLongFrame(w io.Writer, op byte, id uint32, p, long []byte) error {
	b := make([]byte, 9+len(p))
	b[0] = op
	binary.LittleEndian.PutUint32(b[1:], id)
	binary.LittleEndian.PutUint32(b[5:], uint32(len(p)+len(long)))
	copy(b[9:], p)
	_, err := w.Write(b)
	if err == nil && len(long) != 0 {
		_, err = w.Write(long)
	}
	return err
}

func readFrame(r io.Reader) (op byte, id uint32, p []byte, err error) {
	var h [9]byte
	if _, err = io.ReadFull(r, h[:]); err != nil {
		return
	}
	n := binary.LittleEndian.Uint32(h[5:])
	if n > maxFrame {
		return 0, 0, nil, fmt.Errorf("bothelper: a frame of %d bytes", n)
	}
	p = make([]byte, n)
	_, err = io.ReadFull(r, p)
	return h[0], binary.LittleEndian.Uint32(h[1:]), p, err
}

// loadAsk is how a copy is started.
type loadAsk struct {
	Own    bool
	Output bool         // send what it writes
	Limits arena.Limits // its timeouts and memory
	Seed   uint64       // the table's, for the copy's Rand
	Entry  int          // its entry there
}

// status is a copy after its load or a decision: the action played for it,
// and what the caller may ask of it.
type status struct {
	Action sdk.Action
	Answer arena.Answer
	Report arena.Report // its Output left out: it is sent as it is written
}

// ---- in the helper

// build tells one build of this program from another: a helper is whatever
// is at this program's path as it starts, a newer one after an upgrade.
var build = func() string {
	s := sdk.Version
	if i, ok := debug.ReadBuildInfo(); ok {
		s += "\n" + i.String()
	}
	return s
}()

// served is whether main called Serve. A helper is this program run again:
// one that got past where Serve should be would start a helper of its own,
// and that another, without end.
var served atomic.Bool

var errNotServed = errors.New("this program's main does not call bothelper.Serve first")

// Serve, in a helper or a Check's process, runs its bot until the program that
// started it closes its input or dies, and exits; elsewhere it returns at once.
func Serve() {
	run := serve
	switch os.Getenv(env) {
	case "":
		served.Store(true)
		return
	case checks:
		run = serveCheck
	}
	if err := run(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "bothelper:", err)
		os.Exit(exitProtocol)
	}
	os.Exit(0)
}

// exitProtocol is a helper's exit code when what it was sent makes no
// sense or can't be read: a failure of botpoker's own.
const exitProtocol = 7

type out struct {
	mu sync.Mutex
	w  io.Writer
}

func (o *out) send(op byte, id uint32, p []byte) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if err := writeFrame(o.w, op, id, p); err != nil {
		os.Exit(0) // the program that started it is gone
	}
}

type ask struct {
	op byte
	p  []byte
}

func serve(in io.Reader, w io.Writer) error {
	r, o := bufio.NewReaderSize(in, 1<<16), &out{w: w}
	op, _, p, err := readFrame(r)
	if err != nil {
		return err
	}
	if op != opModule {
		return fmt.Errorf("first came %q", op)
	}
	m, err := readModule(p)
	if err != nil {
		return err
	}
	debug.FreeOSMemory() // p, the compiled module as it came, is a second copy of all its code
	o.send(opReady, 0, []byte(build))
	copies := map[uint32]chan ask{}
	for {
		op, id, p, err := readFrame(r)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		ch := copies[id]
		if ch == nil {
			ch = make(chan ask, 1)
			copies[id] = ch
			go serveCopy(m, id, ch, o)
		}
		ch <- ask{op, p}
		if op == opShut {
			delete(copies, id)
		}
	}
}

// serveCopy answers one copy's calls, in turn.
func serveCopy(m *session.Module, id uint32, asks <-chan ask, o *out) {
	fail := func(err error) {
		fmt.Fprintln(os.Stderr, "bothelper:", err)
		os.Exit(exitProtocol)
	}
	var b *arena.Bot // nil if it could not be started
	var rnd *rand.Rand
	tell := func(op byte, a sdk.Action) {
		rep := b.Report()
		rep.Output = nil
		p, err := json.Marshal(status{Action: a, Answer: b.Answered(), Report: rep})
		if err != nil {
			fail(err)
		}
		o.send(op, id, p)
	}
	for q := range asks {
		switch q.op {
		case opLoad:
			var l loadAsk
			if err := json.Unmarshal(q.p, &l); err != nil {
				fail(err)
			}
			var output io.Writer
			if l.Output {
				output = outputTo{o, id}
			}
			o.send(opBegun, id, nil)
			var err error
			if b, err = m.StartSeat(l.Own, output, nil, l.Limits); err != nil {
				// A file of its data is gone, say: this copy's trouble, and
				// not that of the others here.
				b = nil
				f := &arena.Fault{Kind: arena.FaultHost, Detail: err.Error(), Unread: errors.As(err, new(*fs.PathError)), Cause: arena.Cause{Kind: arena.FaultHost}}
				p, err := json.Marshal(status{Report: arena.Report{Fault: f}})
				if err != nil {
					fail(err)
				}
				o.send(opLoad, id, p)
				continue
			}
			rnd = session.EntryRand(l.Seed, l.Entry)
			tell(opLoad, sdk.Action{})
		case opAct:
			s, _, err := abi.DecodeState(q.p[8:])
			if err != nil {
				fail(err)
			}
			s.Rand = rnd
			b.SetDecisionTimeout(time.Duration(binary.LittleEndian.Uint64(q.p)))
			o.send(opBegun, id, nil)
			tell(opAct, b.Act(s))
		case opSpare:
			yes := byte(0)
			if b == nil || b.Spare() {
				yes = 1
			}
			o.send(opSpare, id, []byte{yes})
		case opShut:
			if b != nil {
				b.Close()
			}
			o.send(opShut, id, nil)
			return
		default:
			fail(fmt.Errorf("a call %q", q.op))
		}
	}
}

type outputTo struct {
	o  *out
	id uint32
}

func (w outputTo) Write(p []byte) (int, error) {
	w.o.send(opOutput, w.id, p)
	return len(p), nil
}

// writeModule is m as an opModule frame carries it: head, which is the length
// of its data files' list, that list and its sha256, and then the compiled
// module.
func writeModule(m *session.Module) (head, code []byte, err error) {
	sha, code, files, err := m.Parts()
	if err != nil {
		return nil, nil, err
	}
	list, err := json.Marshal(files)
	if err != nil {
		return nil, nil, err
	}
	head = binary.LittleEndian.AppendUint32(nil, uint32(len(list)))
	return append(append(head, list...), sha...), code, nil
}

func readModule(p []byte) (*session.Module, error) {
	const shaLen = 64
	if len(p) < 4 || uint64(len(p)) < 4+uint64(binary.LittleEndian.Uint32(p))+shaLen {
		return nil, errors.New("a short module")
	}
	n := binary.LittleEndian.Uint32(p)
	list, rest := p[4:4+n], p[4+n:]
	var files arena.Files
	if err := json.Unmarshal(list, &files); err != nil {
		return nil, err
	}
	return session.FromParts(string(rest[:shaLen]), rest[shaLen:], files)
}

// ---- in the program

// Helpers are a run's helpers: one for each bot, by its module, shared by
// the copies at every table. The zero value is ready; Close it at the
// end.
type Helpers struct {
	// Log, if set, is given what a helper that failed wrote to standard
	// error. It may name this computer's folders: no Fault carries it.
	Log func(string)

	mu   sync.Mutex
	by   map[*session.Module]*helper
	all  map[*helper]bool
	over bool
}

// Options are how a copy is started.
type Options struct {
	Own              bool         // the coach's own bot: its output and errors are shown
	Output           io.Writer    // where an Own bot's output goes, nil for nowhere
	DecisionFuelUsed func(uint64) // as arena.Config's
	Seed             uint64       // the table's
	Entry            int          // its entry at the table: with Seed, its Rand
	// Alone starts it in a new helper of its own.
	Alone bool
	// Past, of a bot started again, is the last start's.
	Past Past
	// Timeouts are its StartTimeout and DecisionTimeout; zero for a
	// seat's.
	Timeouts arena.Limits
	// Memory is the most memory it may use, in bytes; zero for all a seat
	// holds. What its data leaves of the seat may be less
	// (session.Module.Allowed).
	Memory uint64
}

// Past is how far a bot and its earlier starts got. What it wrote in the
// call that stopped it may come again.
type Past struct {
	Metered int   // decisions given to DecisionFuelUsed
	Output  int64 // bytes written, up to the last call
}

// StartError is a helper that this computer couldn't start: an
// *fs.PathError.
type StartError struct{ err error }

func (e *StartError) Error() string { return e.err.Error() }
func (e *StartError) Unwrap() error { return e.err }

// Start starts a copy of m. The error is m.Allowed's, or a *StartError.
// Whatever the copy does is in its Report.
func (hs *Helpers) Start(m *session.Module, o Options) (*Bot, error) {
	memory, err := m.Allowed(o.Memory)
	if err != nil {
		return nil, err
	}
	h, err := hs.get(m, o.Alone)
	if err != nil {
		return nil, &StartError{&os.PathError{Op: "start", Path: "a process for a bot", Err: err}}
	}
	b := &Bot{h: h, alone: o.Alone, reply: make(chan []byte, 1), used: o.DecisionFuelUsed, past: o.Past, skipOutput: o.Past.Output,
		memory: memory, decision: o.Timeouts.DecisionTimeout}
	if o.Own {
		b.output, b.keep = o.Output, arena.DefaultLimits().OutputBytes
	}
	if b.decision == 0 {
		b.decision = session.Limits().Filled().DecisionTimeout
	}
	load := o.Timeouts.StartTimeout
	if load == 0 {
		load = session.Limits().StartTimeout
	}
	h.mu.Lock()
	h.last++
	b.id = h.last
	h.bots[b.id] = b
	h.mu.Unlock()
	o.Timeouts.MemoryBytes = memory
	p, err := json.Marshal(loadAsk{Own: o.Own, Output: o.Own, Limits: o.Timeouts, Seed: o.Seed, Entry: o.Entry})
	if err != nil {
		return nil, err
	}
	b.ask(opLoad, p, load, 0)
	return b, nil
}

// get is m's shared helper, started if there is none or it has died, or a
// new one of its own.
func (hs *Helpers) get(m *session.Module, alone bool) (*helper, error) {
	hs.mu.Lock()
	defer hs.mu.Unlock()
	if hs.over {
		return nil, errors.New("the run is over")
	}
	if h := hs.by[m]; h != nil && !alone && h.up() {
		return h, nil
	}
	if hs.by == nil {
		hs.by, hs.all = map[*session.Module]*helper{}, map[*helper]bool{}
	}
	h, err := start(m, func(h *helper) {
		if s := h.stderr.first(); s != "" && hs.Log != nil {
			hs.Log(h.how + ": " + s)
		}
		hs.mu.Lock()
		defer hs.mu.Unlock()
		delete(hs.all, h)
	})
	if err != nil {
		return nil, err
	}
	hs.all[h] = true
	if !alone {
		hs.by[m] = h
	}
	return h, nil
}

// Close ends every helper and waits for it. No Bot can be started after.
func (hs *Helpers) Close() {
	hs.mu.Lock()
	hs.over = true
	var all []*helper
	for h := range hs.all {
		all = append(all, h)
	}
	hs.mu.Unlock()
	for _, h := range all {
		h.close()
	}
}

// helper is one process.
type helper struct {
	cmd    *exec.Cmd
	stderr said
	gone   func(*helper)

	wmu sync.Mutex // guards in
	in  io.WriteCloser

	mu   sync.Mutex // guards the rest
	last uint32
	bots map[uint32]*Bot
	hung string // why the watchdog stopped it

	ready atomic.Bool // it has loaded the module: before that, its end is botpoker's own failure

	dead  chan struct{} // closed once it has ended and all it sent is delivered
	cause arena.Cause
	how   string
	done  chan struct{} // closed after that, once gone has returned
}

// startProcess starts a helper's process; a test sets another.
var startProcess = (*exec.Cmd).Start

// start is a new helper for m. gone is called once it is dead. It doesn't
// wait for the helper to take the module: one that never does is stopped by
// the watchdog, in the load that waits for it.
func start(m *session.Module, gone func(*helper)) (*helper, error) {
	if !served.Load() {
		return nil, errNotServed
	}
	head, code, err := writeModule(m)
	if err != nil {
		return nil, err
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	h := &helper{gone: gone, bots: map[uint32]*Bot{}, dead: make(chan struct{}), done: make(chan struct{})}
	h.cmd = exec.Command(self)
	h.cmd.Env = append(credentials.ChildEnv(), env+"=1")
	h.cmd.SysProcAttr = apart()
	h.cmd.Stderr = &h.stderr
	h.cmd.WaitDelay = time.Second
	if h.in, err = h.cmd.StdinPipe(); err != nil {
		return nil, arena.StartError(err)
	}
	o, err := h.cmd.StdoutPipe()
	if err != nil {
		return nil, arena.StartError(err)
	}
	if err := startProcess(h.cmd); err != nil {
		return nil, arena.StartError(err)
	}
	tie(h.cmd.Process)
	go h.read(o)
	go h.watch()
	h.wmu.Lock() // the module goes first
	go func() {
		defer h.wmu.Unlock()
		writeLongFrame(h.in, opModule, 0, head, code) // if it fails the helper has died, and says so
	}()
	return h, nil
}

func (h *helper) write(op byte, id uint32, p []byte) {
	h.wmu.Lock()
	defer h.wmu.Unlock()
	writeFrame(h.in, op, id, p)
}

func (h *helper) up() bool {
	select {
	case <-h.dead:
		return false
	default:
		return true
	}
}

// read delivers what the helper sends, until it ends.
func (h *helper) read(o io.Reader) {
	r := bufio.NewReaderSize(o, 1<<16)
	garbled, other := false, false
	for {
		op, id, p, err := readFrame(r)
		if err != nil {
			garbled = !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, os.ErrClosed)
			break // it ended; a part of an answer is none
		}
		if op == opReady {
			if other = string(p) != build; !other {
				h.ready.Store(true)
				continue
			}
			break
		}
		h.mu.Lock()
		b := h.bots[id]
		h.mu.Unlock()
		switch {
		case b == nil:
		case op == opBegun:
			b.begun.Store(true)
		case op == opOutput:
			b.wrote(p)
		default:
			b.reply <- p
		}
	}
	if garbled || other {
		h.cmd.Process.Kill()
	}
	late := time.AfterFunc(5*time.Second, func() { h.cmd.Process.Kill() }) // it closed its output and still runs
	h.cmd.Wait()
	late.Stop()
	h.mu.Lock()
	h.cause, h.how = ended(h.cmd.ProcessState, h.stderr.String())
	switch {
	case h.hung != "":
		h.cause, h.how = arena.Cause{Kind: arena.FaultLost}, h.hung
	case garbled:
		h.cause, h.how = arena.Cause{Kind: arena.FaultHost}, "a helper's answer made no sense"
	case other:
		h.how = "botpoker was replaced by another version as it ran"
	}
	if !h.ready.Load() {
		h.cause = arena.Cause{Kind: arena.FaultHost}
	}
	h.mu.Unlock()
	close(h.dead) // before gone, which may wait: a call made from now on is of a dead helper
	h.gone(h)
	close(h.done)
}

// watch stops the helper if a call has gone unanswered for too long.
func (h *helper) watch() {
	t := time.NewTicker(watchTick)
	defer t.Stop()
	for {
		select {
		case <-h.dead:
			return
		case <-t.C:
		}
		h.mu.Lock()
		for _, b := range h.bots {
			if b.left > 0 {
				if b.left--; b.left == 0 && h.hung == "" {
					h.hung = fmt.Sprintf("no answer for %s past the time limit", hangGrace)
					h.cmd.Process.Kill()
				}
			}
		}
		h.mu.Unlock()
	}
}

func (h *helper) close() {
	go func() { // a helper that hangs may leave a write waiting
		h.wmu.Lock()
		defer h.wmu.Unlock()
		h.in.Close()
	}()
	select {
	case <-h.done:
	case <-time.After(5 * time.Second):
		h.cmd.Process.Kill()
		<-h.done
	}
}

// Bot is one copy of a bot in a helper: an sdk.Bot, as an arena.Bot is. It
// is not safe for concurrent use.
type Bot struct {
	h     *helper
	id    uint32
	alone bool
	reply chan []byte
	left  int         // guarded by h.mu: the watchdog's steps left to the call under way
	begun atomic.Bool // the call under way, a load or a decision, has reached the bot

	memory   uint64        // the most it may use
	size     atomic.Uint64 // of its wasm memory after its last call; 0 once it has stopped or is closed
	decision time.Duration
	used     func(uint64)
	past     Past
	answered int // decisions
	state    []byte

	output     io.Writer
	skipOutput int64
	keep       int // how much output the Report keeps

	omu       sync.Mutex // guards what is written while a call is under way
	kept      []byte
	came      int64 // all of it, in bytes
	outputErr error

	last   status // Report.Decisions and Fault are kept up here
	closed bool
}

// call asks the helper op and waits, limit being the call's own deadline.
// It is false once the helper has died, and the copy then has a Fault.
func (b *Bot) call(op byte, p []byte, limit time.Duration, hand int) ([]byte, bool) {
	h := b.h
	if !h.up() {
		b.lost(hand)
		return nil, false
	}
	b.begun.Store(false)
	h.mu.Lock()
	b.left = int((limit + hangGrace) / watchTick)
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		b.left = 0
		h.mu.Unlock()
	}()
	h.write(op, b.id, p) // if it fails, the helper has died
	select {
	case r := <-b.reply:
		return r, true
	case <-h.dead:
	}
	select {
	case r := <-b.reply: // answered in full before it died
		return r, true
	default:
	}
	if h.cause.Kind != arena.FaultHost && !b.begun.Load() {
		b.lost(hand)
	} else {
		b.stop(h.cause, hand, h.how)
		b.last.Report.Fault.Unasked = !b.begun.Load()
		b.last.Report.Fault.NoMemory = h.how == unfed
	}
	return nil, false
}

// lost is the end of a copy whose helper died before the bot was asked.
func (b *Bot) lost(hand int) {
	if b.h.ready.Load() {
		b.stop(arena.Cause{Kind: arena.FaultLost}, hand, "before the bot was asked, "+b.h.how)
	} else {
		b.stop(b.h.cause, hand, b.h.how)
	}
	b.last.Report.Fault.Unasked = true
	b.last.Report.Fault.NoMemory = b.h.how == unfed
}

// ask is a load or a decision: a call answered with a status.
func (b *Bot) ask(op byte, p []byte, limit time.Duration, hand int) bool {
	from := time.Now()
	r, ok := b.call(op, p, limit, hand)
	if !ok {
		return false
	}
	still := arena.StoodStillSince(from)
	var s status
	if err := json.Unmarshal(r, &s); err != nil {
		b.stop(arena.Cause{Kind: arena.FaultHost}, hand, "a helper's answer: "+err.Error())
		return false
	}
	// The helper's clock runs on while this process alone stands still (a
	// Ctrl-Z), and a bot that writes a lot waits for it.
	if f := s.Report.Fault; f != nil && f.Kind == arena.FaultDeadline && still {
		f.Stalled = true
	}
	b.last = s
	if s.Report.Fault == nil {
		b.size.Store(s.Report.MemoryBytes)
	} else {
		b.size.Store(0)
	}
	return true
}

// stop is the end of the copy, but for a fault its own sandbox reported.
func (b *Bot) stop(cause arena.Cause, hand int, detail string) {
	b.size.Store(0)
	b.last.Answer = arena.Answer{}
	b.last.Report.BeforeLast = b.last.Report.OutputBytes // as of the last answer
	b.last.Report.Fault = &arena.Fault{Kind: cause.Kind, Decision: b.last.Report.Decisions, Hand: hand, Detail: detail, Cause: cause}
}

// Act asks the bot for its move, as arena.Bot.Act does.
func (b *Bot) Act(s sdk.State) sdk.Action {
	b.last.Report.Decisions++
	if b.last.Report.Fault != nil || b.closed {
		return s.CheckOrFold()
	}
	if b.state == nil {
		// More than a guest's buffer: the helper's copy decides, in the
		// layout its guest reads, what of the ended hands fits there.
		b.state = make([]byte, 8+abi.BufferSize+1024)
	}
	binary.LittleEndian.PutUint64(b.state, uint64(b.decision))
	n, err := abi.EncodeState(b.state[8:], s, 1, abi.StateLayout)
	if err != nil {
		b.stop(arena.Cause{Kind: arena.FaultHost}, s.Hand, err.Error())
		return s.CheckOrFold()
	}
	if !b.ask(opAct, b.state[:8+n], b.decision, s.Hand) {
		return s.CheckOrFold()
	}
	if b.answered++; b.answered > b.past.Metered && b.used != nil {
		b.used(b.last.Answer.Fuel)
	}
	return b.last.Action
}

// Past is for the Options of the bot's next start.
func (b *Bot) Past() Past {
	return Past{Metered: max(b.past.Metered, b.answered), Output: max(b.past.Output, b.last.Report.BeforeLast)}
}

// wrote takes what the bot wrote. It comes in order, before the answer to
// the call it was written in.
func (b *Bot) wrote(p []byte) {
	b.omu.Lock()
	defer b.omu.Unlock()
	b.came += int64(len(p))
	b.kept = append(b.kept, p[:min(len(p), max(0, b.keep-len(b.kept)))]...)
	cut := min(b.skipOutput, int64(len(p)))
	b.skipOutput -= cut
	if p = p[cut:]; b.output != nil && len(p) > 0 && b.outputErr == nil {
		_, b.outputErr = b.output.Write(p)
	}
}

// Fault, Answered, Report and OutputError are as arena.Bot's.
func (b *Bot) Fault() *arena.Fault { return b.last.Report.Fault }

func (b *Bot) Answered() arena.Answer { return b.last.Answer }

func (b *Bot) Report() arena.Report {
	r := b.last.Report
	b.omu.Lock()
	defer b.omu.Unlock()
	r.Output = append([]byte(nil), b.kept...)
	r.OutputBytes = max(r.OutputBytes, b.came) // with what came from a call it never answered
	return r
}

func (b *Bot) OutputError() error {
	b.omu.Lock()
	defer b.omu.Unlock()
	return b.outputErr
}

// SetDecisionTimeout is arena.Bot's.
func (b *Bot) SetDecisionTimeout(d time.Duration) { b.decision = d }

// Spare is whether the computer would give the bot, where it runs, all the
// memory it may still ask for; of a bot whose helper has died, all of its
// limit.
func (b *Bot) Spare() bool {
	if b.h.up() {
		fault, answer := b.last.Report.Fault, b.last.Answer
		r, ok := b.call(opSpare, nil, 0, 0)
		if ok {
			return len(r) == 1 && r[0] == 1
		}
		b.last.Report.Fault, b.last.Answer = fault, answer // it wasn't asked to play
	}
	return arena.Spare(b.memory)
}

// Memory is the most memory the bot may use, in bytes.
func (b *Bot) Memory() uint64 { return b.memory }

// Uses is the memory that is no longer free because of the bot: 0 once it
// has stopped or is closed, or if the system doesn't say. It is the size of
// its wasm memory as of its last answer, but no more than its share of what
// its helper has written to, as a bot may ask for memory and not use it.
// The copies in a helper never sum to more than it holds. Unlike the rest,
// it may be asked at any time, and it doesn't wait for the bot.
func (b *Bot) Uses() uint64 {
	size := b.size.Load()
	if size == 0 || !b.h.up() {
		return 0
	}
	b.h.mu.Lock()
	copies := uint64(len(b.h.bots))
	b.h.mu.Unlock()
	return min(size, held(b.h.cmd.Process.Pid)/max(copies, 1))
}

// Close gives back the copy's memory. Its Fault, Answered and Report stay;
// a closed bot checks or folds.
func (b *Bot) Close() error {
	h := b.h
	h.mu.Lock()
	open := h.bots[b.id] == b
	h.mu.Unlock()
	if !open {
		return nil
	}
	fault, answer := b.last.Report.Fault, b.last.Answer
	if h.up() && !b.alone {
		b.call(opShut, nil, 0, 0)
	}
	b.last.Report.Fault, b.last.Answer = fault, answer
	h.mu.Lock()
	delete(h.bots, b.id)
	h.mu.Unlock()
	b.size.Store(0)
	if b.alone {
		h.close()
	}
	b.closed = true
	return nil
}

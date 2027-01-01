//go:build unix

package bothelper

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/credentials"
	"github.com/open-bot-poker-league/botpoker/internal/session"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
	"github.com/open-bot-poker-league/botpoker/internal/wasmtime"
	"github.com/open-bot-poker-league/botpoker/sdk"
)

func TestMain(m *testing.M) {
	if os.Getenv(env) != "" { // a helper
		fmt.Fprint(os.Stderr, os.Getenv(childSays))
		if file := os.Getenv(childTells); file != "" {
			tells(file, childTells)
		}
		if os.Getenv(childFreezes) != "" {
			time.Sleep(time.Minute)
		}
		if s := os.Getenv(childBuild); s != "" {
			build = s
		}
	}
	Serve()
	if wasm := os.Getenv(parentChild); wasm != "" {
		parent(wasm)
	}
	os.Exit(testtier.Main(m))
}

// Set, these make a helper started by the test binary write their text to
// standard error, or read nothing.
const (
	childSays    = "BOTHELPER_TEST_SAYS"
	childFreezes = "BOTHELPER_TEST_FREEZES"
	childBuild   = "BOTHELPER_TEST_BUILD" // and this, take itself for another build
	childTells   = "BOTHELPER_TEST_TELLS" // and this, a file's path, write there what tells says
)

// tells writes to file, for a test, which of two facts hold of this process's
// environment: that it names the token, and that it has mark.
func tells(file, mark string) {
	var found []string
	for _, kv := range os.Environ() {
		name, value, _ := strings.Cut(kv, "=")
		if strings.EqualFold(name, credentials.TokenEnv) {
			found = append(found, "token")
		}
		if name == mark && value == file {
			found = append(found, "marker")
		}
	}
	os.WriteFile(file, []byte(strings.Join(found, " ")), 0o600)
}

// parentChild, set to a module's path, makes the test binary a program that
// starts a helper for it, says the helper's process id and waits.
const parentChild = "BOTHELPER_TEST_PARENT"

func parent(wasm string) {
	m, err := session.Load(context.Background(), "bot", wasm, "")
	if err == nil {
		var hs Helpers
		var b *Bot
		if b, err = hs.Start(m, Options{}); err == nil {
			fmt.Println(b.h.cmd.Process.Pid)
			if os.Getenv(childWrites) != "" {
				writes(&hs, m)
			}
			time.Sleep(time.Minute)
		}
	}
	fmt.Println(err)
	os.Exit(1)
}

// childWrites, set too, makes that program play the bot up to its long
// decision, which gets that time, say when it is there, read on once its
// standard input ends, and then say the bot's fault.
const childWrites = "BOTHELPER_TEST_WRITES"

// long is what a bot does at decision at to wait there: it writes more than a
// pipe holds, so it can't go on before its output is read. A cue sees that.
var long = `(i32.store (i32.const 80024) (i32.const 0)) (i32.store (i32.const 80028) (i32.const 60000))` +
	strings.Repeat(`(drop (call $write (i32.const 1) (i32.const 80024) (i32.const 1) (i32.const 80016)))`, 6)

// cue is where a bot's output goes: the first long write calls do, if given,
// and the bot's helper waits in that decision until do is done. out gets the
// rest, without the long writes.
type cue struct {
	do  func()
	out io.Writer
}

func (c *cue) Write(p []byte) (int, error) {
	if len(p) <= 1000 {
		return c.out.Write(p)
	}
	if do := c.do; do != nil {
		c.do = nil
		do()
	}
	return len(p), nil
}

func writes(hs *Helpers, m *session.Module) {
	b, err := hs.Start(m, Options{Own: true, Output: &cue{out: io.Discard, do: func() {
		fmt.Println("writing")
		io.Copy(io.Discard, os.Stdin)
	}}})
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	for i := 1; i <= at; i++ {
		if d, err := time.ParseDuration(os.Getenv(childWrites)); err == nil && i == at {
			b.SetDecisionTimeout(d)
		}
		b.Act(state(i))
	}
	if f := b.Fault(); f != nil {
		fmt.Println(f.Kind, f.Stalled)
	} else {
		fmt.Println("none", false)
	}
	os.Exit(0)
}

// A program that alone is stopped for a while (a Ctrl-Z), as a bot of it
// writes more than the pipe holds, doesn't blame the bot for the time.
func TestAProgramThatStoodStillIsNotATimeout(t *testing.T) {
	t.Parallel()
	path := modulePath(t, long)
	endless := modulePath(t, `(i32.store (i32.const 80024) (i32.const 0)) (i32.store (i32.const 80028) (i32.const 60000))
		(drop (call $write (i32.const 1) (i32.const 80024) (i32.const 1) (i32.const 80016))) (loop $l (br $l))`)
	for _, c := range []struct {
		path        string
		limit, stop time.Duration
		stalled     bool // a timeout is one of a program that stood still
	}{
		{path, time.Minute, 0, false}, // time enough on a slow computer too
		{path, 2 * time.Second, 1500 * time.Millisecond, true}, {path, 2 * time.Second, 1900 * time.Millisecond, true}, {path, 2 * time.Second, 2 * time.Second, true},
		{path, 2 * time.Second, 2100 * time.Millisecond, true}, {path, 2 * time.Second, 4 * time.Second, true},
		{endless, 100 * time.Millisecond, 0, false}, // its own timeout, long before it is out of fuel
	} {
		t.Run(fmt.Sprintf("%v of %v", c.stop, c.limit), func(t *testing.T) {
			t.Parallel() // each case is a program of its own
			cmd := exec.Command(os.Args[0])
			cmd.Env = append(os.Environ(), parentChild+"="+c.path, childWrites+"="+c.limit.String())
			// If this test is killed while the program is stopped, apart has it end,
			// and its helper with it. Only Linux does so too if the program stops
			// in the very moment of the kill: elsewhere both stay then.
			cmd.SysProcAttr = apart()
			in, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer cmd.Process.Kill()
			var pid int
			var word, kind, stalled string
			if _, err := fmt.Fscan(out, &pid, &word); err != nil || word != "writing" {
				t.Fatal(word, err)
			}
			if c.stop > 0 {
				cmd.Process.Signal(syscall.SIGSTOP)
				time.Sleep(c.stop)
				cmd.Process.Signal(syscall.SIGCONT)
			}
			in.Close() // now it reads on, so the whole stop was in that decision
			_, err = fmt.Fscan(out, &kind, &stalled)
			late := kind == string(arena.FaultDeadline) && stalled == fmt.Sprint(c.stalled)
			mayEnd, mayBeLate := c.path == path && c.stop < c.limit, c.path == endless || c.stop > 0
			if err != nil || !(kind == "none" && mayEnd) && !(late && mayBeLate) {
				t.Errorf("stopped for %v of %v: %s %s, %v", c.stop, c.limit, kind, stalled, err)
			}
			cmd.Wait()
		})
	}
}

// A helper that is killed before it has loaded the module never asked its
// bot anything: starting the bot again uses no try.
func TestAHelperKilledBeforeItIsReady(t *testing.T) {
	m := module(t, "")
	t.Setenv(childFreezes, "1")
	var hs Helpers
	defer hs.Close()
	var first *arena.Fault
	tries := &session.Tries{Count: func(int, bool) error { t.Error("a try is used"); return nil }}
	b, err := session.Settle(t.Context(), tries, 0, func(again bool) (*Bot, error) {
		if again {
			os.Unsetenv(childFreezes)
			return hs.Start(m, Options{Alone: true})
		}
		go func() {
			for killed := false; !killed; time.Sleep(time.Millisecond) {
				hs.mu.Lock()
				for h := range hs.all {
					h.cmd.Process.Kill()
					killed = true
				}
				hs.mu.Unlock()
			}
		}()
		b, err := hs.Start(m, Options{})
		if err == nil {
			first = b.Fault()
		}
		return b, err
	})
	if err != nil || b.Fault() != nil {
		t.Fatal(err, b.Fault())
	}
	if first == nil || first.Kind != arena.FaultHost || !first.Unasked {
		t.Errorf("at first: %+v", first)
	}
}

// A helper doesn't get the coach's token, and gets the rest of the
// environment.
func TestAHelperGetsNoToken(t *testing.T) {
	m := module(t, "")
	file := filepath.Join(t.TempDir(), "found")
	t.Setenv(childTells, file)
	t.Setenv(credentials.TokenEnv, "a token")
	var hs Helpers
	defer hs.Close()
	b, err := hs.Start(m, Options{})
	if err != nil || b.Fault() != nil {
		t.Fatal(err, b.Fault())
	}
	got, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "marker" {
		t.Errorf("the helper's environment has %q, want only the marker", got)
	}
}

// A helper of another build than what started it, as the program was
// replaced on disk, plays nothing, and no bot is blamed.
func TestAHelperOfAnotherBuild(t *testing.T) {
	m := module(t, "")
	t.Setenv(childBuild, "another")
	var hs Helpers
	defer hs.Close()
	b, err := hs.Start(m, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if f := b.Fault(); f == nil || f.Kind != arena.FaultHost || !strings.Contains(f.Detail, "replaced") {
		t.Errorf("%v", f)
	}
}

// A helper ends with the program that started it, however that ends, also if
// the helper is stopped then, and a Ctrl-C at the terminal doesn't reach it.
func TestAHelperEndsWithItsProgram(t *testing.T) {
	t.Parallel()
	path := modulePath(t, "")
	for name, stopped := range map[string]bool{"running": false, "stopped": true} {
		t.Run(name, func(t *testing.T) { endsWithItsProgram(t, path, stopped) })
	}
}

func endsWithItsProgram(t *testing.T, path string, stopped bool) {
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), parentChild+"="+path)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	var pid int
	if _, err := fmt.Fscan(out, &pid); err != nil {
		t.Fatal(err)
	}
	if g, err := syscall.Getpgid(pid); err != nil || g != pid {
		t.Errorf("the helper is in process group %d (%v), not its own", g, err)
	}
	if stopped {
		defer syscall.Kill(pid, syscall.SIGKILL)
		if err := syscall.Kill(pid, syscall.SIGSTOP); err != nil {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond) // it is stopped soon after, not at once
	}
	cmd.Process.Kill()
	cmd.Wait()
	for range 500 {
		if syscall.Kill(pid, 0) != nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("the helper still runs 5 s after its program was killed")
}

// at is the decision the test bots work long in, so that a signal finds
// them there.
const at = 20

// module is a bot that folds or calls on what it draws, writes a line at
// each decision, and at decision at does what and then works a while.
func module(t *testing.T, what string) *session.Module {
	t.Helper()
	m, err := session.Load(t.Context(), "bot", modulePath(t, what), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Forget)
	return m
}

func modulePath(t *testing.T, what string) string {
	t.Helper()
	wasm, err := wasmtime.Wat2Wasm(`(module
		(import "bot" "rand" (func $rand (param i32 i32) (result i32)))
		(import "wasi_snapshot_preview1" "fd_write" (func $write (param i32 i32 i32 i32) (result i32)))
		(memory (export "memory") 2) (global $n (mut i32) (i32.const 0)) (global $x (mut i32) (i32.const 0))
		(data (i32.const 80000) "\88\38\01\00\02\00\00\00a\0a") ;; an iovec, and its line
		(func (export "_initialize"))
		(func (export "bot_abi") (result i32) (i32.const 2))
		(func (export "bot_buffer") (result i32) (i32.const 0))
		(func (export "bot_start") (result i64) (i64.const 0))
		(func (export "bot_act") (param i32) (result i64) (local $i i32)
			(global.set $n (i32.add (global.get $n) (i32.const 1)))
			(i32.store8 (i32.const 80008) (i32.add (i32.const 97) (i32.rem_u (global.get $n) (i32.const 26))))
			(drop (call $write (i32.const 1) (i32.const 80000) (i32.const 1) (i32.const 80016)))
			(drop (call $rand (i32.const 70000) (i32.const 1)))
			(global.set $x (i32.add (global.get $x) (i32.and (i32.load (i32.const 70000)) (i32.const 1023))))
			(if (i32.eq (global.get $n) (i32.const 20)) (then ` + what + `
				(loop $l (local.set $i (i32.add (local.get $i) (i32.const 1)))
					(br_if $l (i32.lt_u (local.get $i) (i32.const 100000000))))))
			(i64.shl (i64.extend_i32_u (i32.and (global.get $x) (i32.const 1))) (i64.const 33))))`)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "bot.wasm")
	if err := os.WriteFile(p, wasm, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// played is how a table of a bot under test and five others went.
type played struct {
	res    session.Result
	hands  []session.HandRecord
	err    error
	output string
	fuel   []uint64
	starts int   // of the bot, after its first
	stops  []int // the decisions it was started again at
}

// trouble is sent to the helper of table n's bot, start being 0 for the
// first start of it: at decision d, or never for 0.
type trouble func(n, start int) (sig syscall.Signal, d int)

// struck is a bot that has trouble.
type struck struct {
	*Bot
	sig  syscall.Signal
	d    int
	thaw time.Duration
}

// strike sends the trouble while the bot is asked: its output's cue calls it.
func (b struck) strike(p *os.Process) {
	p.Signal(b.sig)
	if b.thaw > 0 {
		time.AfterFunc(b.thaw, func() { p.Signal(syscall.SIGCONT) })
	}
}

func (b struck) Act(s sdk.State) sdk.Action {
	if b.d != at && b.d == b.last.Report.Decisions+1 { // before it is asked
		b.h.cmd.Process.Signal(b.sig)
		for b.sig != syscall.SIGSTOP && b.h.up() {
			time.Sleep(time.Millisecond)
		}
	}
	return b.Bot.Act(s)
}

type folds struct{}

func (folds) Act(s sdk.State) sdk.Action { return s.CheckOrFold() }

// tables plays three tables at once, m's bot in chair 2 of each, in one
// helper until there is trouble. A helper stopped by a signal goes on after
// thaw, if given.
func tables(t *testing.T, m *session.Module, tr trouble, thaw ...time.Duration) []played {
	t.Helper()
	var hs Helpers
	defer hs.Close()
	out := make([]played, 3)
	// No table plays until every bot has loaded: a load that another table's
	// trouble hits is Settle's to start again, which these tables do without.
	var wg, loads sync.WaitGroup
	loads.Add(len(out))
	for n := range out {
		wg.Go(func() {
			p := &out[n]
			var output bytes.Buffer
			o := Options{Own: true, Seed: uint64(n + 1), Entry: 2,
				DecisionFuelUsed: func(f uint64) { p.fuel = append(p.fuel, f) }}
			start := func() (s struck, err error) {
				if thaw != nil {
					s.thaw = thaw[0]
				}
				if tr != nil {
					s.sig, s.d = tr(n, p.starts)
				}
				// The long decision can take seconds on a busy computer, and a
				// timeout there would be the bot's. Only one that is to be
				// frozen past its limit gets a short one.
				o.Timeouts.DecisionTimeout = time.Minute
				if s.sig == syscall.SIGSTOP {
					o.Timeouts.DecisionTimeout = 2 * time.Second
				}
				to := &cue{out: &output}
				if s.d == at {
					to.do = func() { s.strike(s.Bot.h.cmd.Process) }
				}
				o.Output = to
				s.Bot, err = hs.Start(m, o)
				return s, err
			}
			last, err := start()
			loads.Done()
			loads.Wait()
			if err != nil {
				p.err = err
				return
			}
			ps := []sdk.Bot{sdk.Random{}, sdk.Random{}, last, sdk.Random{}, sdk.Random{}, sdk.Random{}}
			p.res, p.err = session.Play(session.Config{Seed: o.Seed, Players: ps, Challenger: session.NoChallenger, HandCap: 80, Context: t.Context(),
				Replace: func(int) (sdk.Bot, error) { return folds{}, nil },
				OnHand:  func(h session.HandRecord) { p.hands = append(p.hands, h) },
				Again: func(int) (session.Repeater, error) {
					p.starts++
					o.Alone = true
					old := last.Report()
					p.stops = append(p.stops, old.Decisions)
					o.Past = last.Past()
					last, err = start()
					return last, err
				}})
			p.output = output.String()
		})
	}
	wg.Wait()
	return out
}

// sameTable fails t unless a table went as it did without trouble.
func sameTable(t *testing.T, n int, got, want played) {
	t.Helper()
	if got.err != nil || got.res.Stopped != "cap" || len(got.res.Entries) != 6 || got.res.Entries[2].Fault != nil {
		t.Errorf("table %d: stopped %q, %d entries, %v", n, got.res.Stopped, len(got.res.Entries), got.err)
		return
	}
	if !reflect.DeepEqual(got.hands, want.hands) {
		t.Errorf("table %d: the hands differ", n)
	}
	// The line of a call that stopped may come twice (2 bytes a line), at
	// that call only.
	rest := got.output
	for _, d := range slices.Backward(got.stops) {
		if len(rest) > len(want.output) && len(rest) >= 2*d+2 && rest[2*d-2:2*d] == rest[2*d:2*d+2] {
			rest = rest[:2*d] + rest[2*d+2:]
		}
	}
	if rest != want.output {
		t.Errorf("table %d: it wrote %d bytes, not %d the same, stopped at %v", n, len(got.output), len(want.output), got.stops)
	}
}

// A bot plays in a helper as it does here: its moves, its fuel, what it
// writes and its Report.
func TestAHelperPlaysTheSame(t *testing.T) {
	t.Parallel()
	m := module(t, "")
	got := tables(t, m, nil)
	for n, p := range got {
		if p.starts != 0 || p.err != nil {
			t.Fatalf("table %d: %d starts again, %v", n, p.starts, p.err)
		}
		var output bytes.Buffer
		var fuel []uint64
		b, err := m.StartSeat(true, &output, func(f uint64) { fuel = append(fuel, f) }, arena.Limits{})
		if err != nil {
			t.Fatal(err)
		}
		var hands []session.HandRecord
		if _, err := session.Play(session.Config{Seed: uint64(n + 1), Players: []sdk.Bot{sdk.Random{}, sdk.Random{}, b, sdk.Random{}, sdk.Random{}, sdk.Random{}},
			Challenger: session.NoChallenger, HandCap: 80, OnHand: func(h session.HandRecord) { hands = append(hands, h) }}); err != nil {
			t.Fatal(err)
		}
		sameTable(t, n, p, played{hands: hands, output: output.String()})
		if !reflect.DeepEqual(fuel, p.fuel) || len(fuel) <= at {
			t.Errorf("table %d: fuel of %d decisions, not the same as of %d", n, len(p.fuel), len(fuel))
		}
		here, there := b.Report(), p.res.Entries[2].Player.(struck).Report()
		for _, r := range []*arena.Report{&here, &there} { // the clock's, and how the output was cut
			r.StartTime, r.DecisionTime, r.ReadTime = 0, 0, 0
		}
		if !reflect.DeepEqual(here, there) {
			t.Errorf("table %d: report\n%+v, want\n%+v", n, there, here)
		}
		b.Close()
	}
}

// A helper that is killed or crashes once, whether its bots are being
// asked or not, changes nothing at any table.
func TestAOneOffDeathChangesNothing(t *testing.T) {
	t.Parallel()
	m := module(t, long)
	want := tables(t, m, nil)
	for name, c := range map[string]struct {
		sig syscall.Signal
		d   int
	}{"killed while asked": {syscall.SIGKILL, at}, "crashed while asked": {syscall.SIGABRT, at}, "killed before": {syscall.SIGKILL, 11}, "crashed before": {syscall.SIGABRT, 11}} {
		got := tables(t, m, func(n, start int) (syscall.Signal, int) {
			if n == 0 && start == 0 {
				return c.sig, c.d
			}
			return 0, 0
		})
		starts := 0
		for n := range got {
			sameTable(t, n, got[n], want[n])
			if !slices.Equal(got[n].fuel, want[n].fuel) {
				t.Errorf("%s: table %d: fuel of %d decisions, not the same as of %d", name, n, len(got[n].fuel), len(want[n].fuel))
			}
			starts += got[n].starts
		}
		if starts == 0 {
			t.Errorf("%s: no bot was started again", name)
		}
	}
}

// A crash that comes again at the same decision with the bot alone is the
// bot's: a stand-in plays on at that table only.
func TestACrashThatRepeatsIsAtFaultAtItsTable(t *testing.T) {
	t.Parallel()
	m := module(t, long)
	want := tables(t, m, nil)
	got := tables(t, m, func(n, start int) (syscall.Signal, int) {
		if n == 0 {
			return syscall.SIGSEGV, at
		}
		return 0, 0
	})
	p := got[0]
	if p.err != nil || p.res.Stopped != "cap" || len(p.res.Entries) != 7 || p.starts != 1 {
		t.Fatalf("stopped %q, %d entries, %d starts, %v", p.res.Stopped, len(p.res.Entries), p.starts, p.err)
	}
	if f := p.res.Entries[2].Fault; f == nil || f.Kind != arena.FaultCrash || f.Decision != at {
		t.Errorf("%v", f)
	}
	for n := 1; n < 3; n++ {
		sameTable(t, n, got[n], want[n])
	}
}

// A bot that never answers is stopped inside its helper, by its fuel or its
// time limit, and that is its fault. Only a helper that gives no answer at
// all is lost, which is nobody's.
func TestABotWithoutEndIsNotALostHelper(t *testing.T) {
	testtier.Push(t) // it waits for a watchdog
	defer func(d time.Duration) { hangGrace = d }(hangGrace)
	hangGrace = 5 * time.Second
	var hs Helpers
	defer hs.Close()
	endless, fine := module(t, `(loop $x (br $x))`), module(t, long)
	for _, c := range []struct {
		m      *session.Module
		limit  time.Duration
		freeze bool
		want   arena.FaultKind
	}{
		{endless, time.Minute, false, arena.FaultDecisionFuel},
		{endless, 20 * time.Millisecond, false, arena.FaultDeadline},
		{fine, time.Second, true, arena.FaultLost},
	} {
		var b *Bot
		o := Options{Own: true, Output: io.Discard}
		if c.freeze { // as the bot is asked
			o.Output = &cue{out: io.Discard, do: func() { b.h.cmd.Process.Signal(syscall.SIGSTOP) }}
		}
		b, err := hs.Start(c.m, o)
		if err != nil || b.Fault() != nil {
			t.Fatal(err, b.Fault())
		}
		for i := 1; i < at; i++ {
			b.Act(state(i))
		}
		b.SetDecisionTimeout(c.limit)
		answered := make(chan struct{})
		go func() { b.Act(state(at)); close(answered) }()
		select {
		case <-answered:
		case <-time.After(2 * time.Minute):
			t.Fatalf("want %s: still waiting for the helper, which was not stopped", c.want)
		}
		if f := b.Fault(); f == nil || f.Kind != c.want || f.Decision != at || f.Unasked {
			t.Errorf("want %s: %+v", c.want, f)
		}
		b.Close()
	}
}

// A bot whose helper was frozen past its time limit is asked again, and
// plays on.
func TestAFrozenHelperIsNotATimeout(t *testing.T) {
	t.Parallel()
	m := module(t, long)
	want := tables(t, m, nil)
	got := tables(t, m, func(n, start int) (syscall.Signal, int) {
		if n == 0 && start == 0 {
			return syscall.SIGSTOP, at
		}
		return 0, 0
	}, 3*time.Second)
	for n := range got {
		sameTable(t, n, got[n], want[n])
	}
	if got[0].starts != 1 {
		t.Errorf("%d starts again", got[0].starts)
	}
}

// A helper that gives no answer while its bot is asked is lost: that is no
// crash, and not the bot's.
func TestAHangIsNobodys(t *testing.T) {
	if testtier.Apart(t) { // it sets hangGrace
		return
	}
	defer func(d time.Duration) { hangGrace = d }(hangGrace)
	hangGrace = time.Second
	var hs Helpers
	defer hs.Close()
	var b *Bot
	b, err := hs.Start(module(t, long), Options{Own: true, Output: &cue{out: io.Discard, do: func() { b.h.cmd.Process.Signal(syscall.SIGSTOP) }}})
	if err != nil || b.Fault() != nil {
		t.Fatal(err, b.Fault())
	}
	for i := 1; i < at; i++ {
		b.Act(state(i))
	}
	b.SetDecisionTimeout(time.Second)
	b.Act(state(at))
	if f := b.Fault(); f == nil || f.Kind != arena.FaultLost || f.Decision != at || f.Unasked {
		t.Errorf("%+v", f)
	}
}

// Deaths that don't repeat at one decision, or that something outside
// caused, are nobody's fault, and the table ends once it has used its
// tries.
// (The waits before each try take 65 s, so this is the push tier's.)
func TestDeathsThatProveNothing(t *testing.T) {
	testtier.Push(t)
	was := hangGrace
	t.Cleanup(func() { hangGrace = was })
	hangGrace = time.Second
	m := module(t, long)
	for name, c := range map[string]struct {
		tr     func(start int) (syscall.Signal, int)
		starts int
	}{
		"killed each time":                     {func(int) (syscall.Signal, int) { return syscall.SIGKILL, at }, session.TableTries - 1},
		"no answer each time":                  {func(int) (syscall.Signal, int) { return syscall.SIGSTOP, at }, session.TableTries - 1},
		"crashed at other decisions":           {func(start int) (syscall.Signal, int) { return syscall.SIGABRT, at - start }, 1 + session.TableTries},
		"killed each time before it was asked": {func(start int) (syscall.Signal, int) { return syscall.SIGKILL, 11 }, 1 + session.TableTries},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := tables(t, m, func(n, start int) (syscall.Signal, int) {
				if n == 0 {
					return c.tr(start)
				}
				return 0, 0
			})
			p := got[0]
			var u *session.Undecided
			if !errors.As(p.err, &u) || u.Entry != 2 || p.res.Entries[2].Fault != nil || p.starts != c.starts {
				t.Errorf("%d starts, fault %v, %v", p.starts, p.res.Entries[2].Fault, p.err)
			}
		})
	}
}

// A bot past its own memory limit is at fault, in a helper as here.
func TestItsOwnLimitIsItsFault(t *testing.T) {
	t.Parallel()
	m := module(t, `(if (i32.eq (memory.grow (i32.const 16383)) (i32.const -1)) (then unreachable))`) // with its 2, one page too many
	for n, p := range tables(t, m, nil) {
		f := p.res.Entries[2].Fault
		if p.err != nil || p.starts != 1 || f == nil || f.Kind != arena.FaultTrap || f.Decision != at {
			t.Errorf("table %d: %d starts, %v, %v", n, p.starts, f, p.err)
		}
	}
}

// A bot given less memory than a seat holds gets that and no more, each
// time it is started, and what it uses can be read.
func TestABotsOwnMemory(t *testing.T) {
	t.Parallel()
	const page = 64 << 10
	var hs Helpers
	defer hs.Close()
	for _, c := range []struct {
		grow int // from 2 pages
		ok   bool
	}{{510, true}, {511, false}} { // 512 pages are 32 MiB
		m := module(t, fmt.Sprintf(`(if (i32.eq (memory.grow (i32.const %d)) (i32.const -1)) (then unreachable))
			(memory.fill (i32.const 131072) (i32.const 1) (i32.const %d))`, c.grow, c.grow*page))
		for _, alone := range []bool{false, true} {
			b, err := hs.Start(m, Options{Memory: 32 << 20, Alone: alone})
			if err != nil || b.Fault() != nil {
				t.Fatal(err, b.Fault())
			}
			if n := b.Uses(); n != 2*page && toldHeld {
				t.Errorf("loaded, it uses %d bytes", n)
			}
			for range at {
				b.Act(state(1))
			}
			want := uint64(0) // stopped
			if c.ok {
				want = uint64(2+c.grow) * page
			}
			if f := b.Fault(); (f == nil) != c.ok || b.Uses() != want && toldHeld {
				t.Errorf("%d more pages, alone %v: %v, using %d bytes", c.grow, alone, f, b.Uses())
			}
			b.Close()
			if n := b.Uses(); n != 0 {
				t.Errorf("closed, it uses %d bytes", n)
			}
		}
	}
}

// Only a crash near its own limit is the limit's doing, however low that
// is.
func TestACrashFarFromALowLimit(t *testing.T) {
	t.Parallel()
	var hs Helpers
	defer hs.Close()
	for pages, kind := range map[int]arena.FaultKind{300: arena.FaultTrap, 400: arena.FaultMemory} { // 19 and 25 MiB
		b, err := hs.Start(module(t, fmt.Sprintf(`(drop (memory.grow (i32.const %d))) (unreachable)`, pages)), Options{Memory: 32 << 20})
		if err != nil {
			t.Fatal(err)
		}
		for range at {
			b.Act(state(1))
		}
		if f := b.Fault(); f == nil || f.Kind != kind || f.Cause.Kind != arena.FaultTrap {
			t.Errorf("%d pages: %+v", pages, f)
		}
		b.Close()
	}
}

// toldHeld is whether held says anything on this system.
var toldHeld = held(os.Getpid()) > 0

// Memory a bot has asked for and not written to is still free, and two
// copies don't count the same memory.
func TestMemoryNotWrittenToIsNotUsed(t *testing.T) {
	t.Parallel()
	if !toldHeld {
		t.Skip("this system doesn't say what a process holds")
	}
	const size = 128 << 20
	grow := `(drop (memory.grow (i32.const 2046)))`
	hollow, full := module(t, grow), module(t, grow+`(memory.fill (i32.const 131072) (i32.const 1) (i32.const 134086656))`)
	var hs Helpers
	defer hs.Close()
	play := func(m *session.Module) *Bot {
		b, err := hs.Start(m, Options{})
		if err != nil {
			t.Fatal(err)
		}
		for range at {
			b.Act(state(1))
		}
		if b.Fault() != nil || b.Report().MemoryBytes != size {
			t.Fatalf("%v, %d bytes", b.Fault(), b.Report().MemoryBytes)
		}
		return b
	}
	one, other := play(hollow), play(hollow)
	if one.h != other.h {
		t.Fatal("two helpers")
	}
	if a, b := one.Uses(), other.Uses(); a == 0 || b == 0 || a+b > held(one.h.cmd.Process.Pid) || a+b > 64<<20 {
		t.Errorf("two copies, each with 128 MiB not written to, use %d and %d", a, b)
	}
	if n := play(full).Uses(); n != size {
		t.Errorf("128 MiB written to: it uses %d", n)
	}
}

// A bot whose helper has died uses none.
func TestADeadHelpersBotUsesNothing(t *testing.T) {
	t.Parallel()
	var hs Helpers
	defer hs.Close()
	b, err := hs.Start(module(t, ""), Options{})
	if err != nil || toldHeld && b.Uses() == 0 {
		t.Fatal(err, b.Uses())
	}
	b.h.cmd.Process.Kill()
	<-b.h.dead
	if n := b.Uses(); n != 0 {
		t.Errorf("it uses %d bytes", n)
	}
}

// Nor does it once the system has given the helper's process id to another.
func TestADeadHelpersIDUsedAgain(t *testing.T) {
	if !toldHeld {
		t.Skip("this system doesn't say what a process holds")
	}
	var hs Helpers
	defer hs.Close()
	m := module(t, "")
	b, other := must(hs.Start(m, Options{})), must(hs.Start(m, Options{Alone: true}))
	b.h.cmd.Process.Kill()
	<-b.h.done
	defer func(c *exec.Cmd) { b.h.cmd = c }(b.h.cmd)
	b.h.cmd = &exec.Cmd{Process: other.h.cmd.Process}
	if n := b.Uses(); n != 0 {
		t.Errorf("it uses %d bytes of another process", n)
	}
}

// A bot that stopped uses none, though its helper runs on.
func TestAStoppedBotUsesNothing(t *testing.T) {
	t.Parallel()
	var hs Helpers
	defer hs.Close()
	b := must(hs.Start(module(t, ""), Options{}))
	if toldHeld && b.Uses() == 0 {
		t.Fatal("it uses nothing before it stops")
	}
	s := state(1)
	s.Seats[0].Fingerprint = "none" // a State that can't be sent
	b.Act(s)
	if b.Fault() == nil || !b.h.up() {
		t.Fatalf("%v, helper up: %t", b.Fault(), b.h.up())
	}
	if n := b.Uses(); n != 0 {
		t.Errorf("it uses %d bytes", n)
	}
}

// A program whose main doesn't call Serve starts no helper: that would run
// the program again, which would start another, without end.
func TestNoHelperWithoutServe(t *testing.T) {
	m := module(t, "")
	served.Store(false)
	defer served.Store(true)
	var hs Helpers
	defer hs.Close()
	if _, err := hs.Start(m, Options{}); err == nil || !strings.Contains(err.Error(), "bothelper.Serve") {
		t.Fatalf("%v", err)
	}
}

// A crash of another kind is not the same again.
func TestAnotherKindOfDeathIsNotTheSame(t *testing.T) {
	t.Parallel()
	crashesThen(t, syscall.SIGABRT)
}

// Nor is a hang after a crash.
// (Until it is called one, and the wait before the next try, take 11 s, so this
// is the push tier's.)
func TestAHangAfterACrashIsNotTheSame(t *testing.T) {
	testtier.Push(t)
	defer func(d time.Duration) { hangGrace = d }(hangGrace)
	hangGrace = time.Second
	crashesThen(t, syscall.SIGSTOP)
}

// crashesThen has the process of one table's bot crash, and that of its next
// start get second at the same decision: the third plays on.
func crashesThen(t *testing.T, second syscall.Signal) {
	m := module(t, long)
	want := tables(t, m, nil)
	got := tables(t, m, func(n, start int) (syscall.Signal, int) {
		if n == 0 && start < 2 {
			return []syscall.Signal{syscall.SIGSEGV, second}[start], at
		}
		return 0, 0
	})
	if got[0].starts != 2 {
		t.Errorf("%d starts again", got[0].starts)
	}
	for n := range got {
		sameTable(t, n, got[n], want[n])
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func state(hand int) sdk.State {
	return sdk.State{Hand: hand, Legal: sdk.Legal{Check: true}, Seats: []sdk.SeatState{{Stack: 100}, {Stack: 100}}}
}

// unread is a pipe that takes a decision's call and never delivers it.
type unread struct {
	io.WriteCloser
	then func()
}

func (u unread) Write(p []byte) (int, error) {
	if p[0] == opAct {
		u.then()
		return len(p), nil
	}
	return u.WriteCloser.Write(p)
}

// A helper that dies with a call sent but not begun, or before the call was
// made, says nothing of the bot.
func TestADeathBeforeTheBotIsAskedIsLost(t *testing.T) {
	if testtier.Apart(t) {
		return
	}
	defer func(d time.Duration) { hangGrace = d }(hangGrace)
	hangGrace = time.Second
	m := module(t, "")
	for name, then := range map[string]func(*helper){
		"crashed": func(h *helper) { h.cmd.Process.Signal(syscall.SIGSEGV) },
		"killed":  func(h *helper) { h.cmd.Process.Kill() },
		"hung":    func(*helper) {},
		"refused memory": func(h *helper) {
			h.stderr.Write([]byte("fatal error: runtime: cannot allocate memory\n"))
			h.cmd.Process.Signal(syscall.SIGSEGV)
		},
	} {
		var hs Helpers
		defer hs.Close()
		b, err := hs.Start(m, Options{})
		if err != nil || b.Fault() != nil {
			t.Fatal(err, b.Fault())
		}
		if b.Act(state(1)); b.Fault() != nil {
			t.Fatal(b.Fault())
		}
		b.h.wmu.Lock()
		b.h.in = unread{b.h.in, func() { then(b.h) }}
		b.h.wmu.Unlock()
		b.SetDecisionTimeout(time.Second)
		if b.Act(state(2)); b.Fault() == nil || b.Fault().Kind != arena.FaultLost || !b.Fault().Unasked {
			t.Errorf("%s with the call unread: %v", name, b.Fault())
		} else if b.Fault().NoMemory != (name == "refused memory") {
			t.Errorf("%s with the call unread: no memory %t", name, b.Fault().NoMemory)
		}
	}

	var hs Helpers
	defer hs.Close()
	b, err := hs.Start(m, Options{})
	if err != nil || b.Fault() != nil {
		t.Fatal(err, b.Fault())
	}
	hs.mu.Lock() // as another bot's start holds it
	b.h.cmd.Process.Signal(syscall.SIGSEGV)
	select {
	case <-b.h.dead:
	case <-time.After(10 * time.Second):
		t.Error("the death waits for another bot's start")
	}
	hs.mu.Unlock()
	if b.Act(state(1)); b.Fault() == nil || b.Fault().Kind != arena.FaultLost || !b.Fault().Unasked {
		t.Errorf("dead before the call: %v", b.Fault())
	}
}

// running waits until hs has n helpers.
func running(t *testing.T, hs *Helpers, n int) {
	t.Helper()
	for range 10000 {
		if hs.mu.TryLock() {
			got := len(hs.all)
			hs.mu.Unlock()
			if got == n {
				return
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("not %d helpers within 10 s: a start waits, and all others with it", n)
}

// A helper that never reads its module is stopped, and meanwhile holds up
// neither another bot nor Close.
func TestAHelperFrozenAtItsStart(t *testing.T) {
	testtier.Push(t) // it waits for a watchdog
	defer func(d time.Duration) { hangGrace = d }(hangGrace)
	hangGrace = 4 * time.Second
	first, second := module(t, strings.Repeat("(global.set $x (i32.mul (global.get $x) (i32.const 3)))", 9000)), module(t, "")
	if _, mod, err := writeModule(first); err != nil || len(mod) <= 64<<10 {
		t.Fatalf("a module of %d bytes would fit in the pipe, %v", len(mod), err)
	}
	var hs Helpers
	t.Setenv(childFreezes, "1")
	frozen := make(chan *Bot, 1)
	go func() {
		b, _ := hs.Start(first, Options{Timeouts: arena.Limits{StartTimeout: time.Second}})
		frozen <- b
	}()
	running(t, &hs, 1)
	os.Unsetenv(childFreezes)
	b, err := hs.Start(second, Options{})
	if err != nil || b.Fault() != nil {
		t.Fatal(err, b.Fault())
	}
	if len(frozen) > 0 {
		t.Error("the other bot's start waited for the frozen one")
	}
	select {
	case b := <-frozen:
		if b == nil || b.Fault() == nil || b.Fault().Kind != arena.FaultHost {
			t.Errorf("the frozen one: %+v", b)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the frozen one was not stopped")
	}
	t.Setenv(childFreezes, "1")
	go hs.Start(first, Options{})
	running(t, &hs, 2)
	closed := make(chan struct{})
	go func() { hs.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(30 * time.Second):
		t.Fatal("Close waits for a frozen helper")
	}
}

// What a helper writes to standard error goes to Log and in no Fault.
func TestWhatAHelperSaysStaysHere(t *testing.T) {
	const marker = "/home/someone/private"
	t.Setenv(childSays, marker+"\n")
	m := module(t, "")
	var log []string
	hs := Helpers{Log: func(s string) { log = append(log, s) }}
	b, err := hs.Start(m, Options{})
	if err != nil || b.Fault() != nil {
		t.Fatal(err, b.Fault())
	}
	time.AfterFunc(20*time.Millisecond, func() { b.h.cmd.Process.Signal(syscall.SIGSEGV) })
	for i := 1; b.Fault() == nil; i++ {
		b.Act(state(i))
	}
	hs.Close()
	if f := b.Fault().String(); strings.Contains(f, marker) || !strings.Contains(f, "SIGSEGV") && b.Fault().Kind == arena.FaultCrash {
		t.Errorf("the fault: %s", f)
	}
	if len(log) != 1 || !strings.Contains(log[0], marker) {
		t.Errorf("the log: %q", log)
	}
}

// A process that a signal ended as it told of its crash crashed as it told,
// not by that signal.
func TestACrashWhileACrashIsTold(t *testing.T) {
	t.Parallel()
	crash := func(s syscall.Signal) arena.Cause { return arena.Cause{Kind: arena.FaultCrash, Code: int(s)} }
	lost := arena.Cause{Kind: arena.FaultLost}
	for _, c := range []struct {
		end  syscall.Signal
		text string
		want arena.Cause
	}{
		{syscall.SIGSEGV, "SIGABRT: abort\nPC=0x1 m=0 sigcode=0\n\nfatal error: unsafe.Slice: len out of range\npanic during panic\n", crash(syscall.SIGABRT)},
		{syscall.SIGTRAP, "SIGSEGV: segmentation violation\nPC=0x1", crash(syscall.SIGSEGV)},
		{syscall.SIGSEGV, "fatal error: all goroutines are asleep", arena.Cause{Kind: arena.FaultCrash, Code: goFatal}},
		{syscall.SIGSEGV, "fatal error: odd\n\ngoroutine 1:\nSIGBUS: bus error\n", arena.Cause{Kind: arena.FaultCrash, Code: goFatal}},
		{syscall.SIGSEGV, "SIGQUIT: quit\nPC=0x1", lost},
		{syscall.SIGSEGV, "", crash(syscall.SIGSEGV)},
		{syscall.SIGABRT, "free(): invalid pointer\n", crash(syscall.SIGABRT)},
		{syscall.SIGABRT, "memory allocation of 65536 bytes failed\n", lost},
		{syscall.SIGSEGV, "runtime/cgo: pthread_create failed: Resource temporarily unavailable\nSIGABRT: abort", lost},
		{syscall.SIGKILL, "SIGSEGV: segmentation violation\nPC=0x1", lost}, // from outside, or short of memory
	} {
		p := exec.Command("sh", "-c", fmt.Sprintf("ulimit -c 0; kill -%d $$", c.end))
		p.Run()
		if ws := p.ProcessState.Sys().(syscall.WaitStatus); !ws.Signaled() || ws.Signal() != c.end {
			t.Fatalf("it ended with %s, not %s", p.ProcessState, c.end)
		}
		if got, how := ended(p.ProcessState, c.text); got != c.want || how == "" {
			t.Errorf("%s, %q: %+v (%s), want %+v", c.end, c.text, got, how, c.want)
		}
	}
}

// A helper that had no memory to load the bot ended so, and is botpoker's own
// failure as any other that gave up is.
func TestAHelperWithNoMemoryToLoadTheBot(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]string{"bothelper: " + arena.ErrNoMemory.Error(): unfed, "bothelper: odd": "the process running it failed"} {
		if cause, how := endedCode(exitProtocol, text); cause != (arena.Cause{Kind: arena.FaultHost}) || how != want {
			t.Errorf("%q: %+v, %q", text, cause, how)
		}
	}
}

// How a helper that crashed ended, by what the runtimes say.
func TestHowACrashIsTold(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]arena.Cause{
		"SIGSEGV: segmentation violation\nPC=0x0 m=0 sigcode=0":                      {Kind: arena.FaultCrash, Code: int(syscall.SIGSEGV)},
		"panic: runtime error: x\n[signal SIGSEGV: segmentation violation code=0x1]": {Kind: arena.FaultCrash, Code: int(syscall.SIGSEGV)},
		"thread panicked at x.rs\nSIGABRT: abort":                                    {Kind: arena.FaultCrash, Code: int(syscall.SIGABRT)},
		"Exception 0xc0000005 0x0 0x0 0x7ff6\nPC=0x7ff6":                             {Kind: arena.FaultCrash, Code: 0xc0000005},
		"panic: runtime error: x\n[signal 0xc0000005 code=0x0 addr=0x0 pc=0x1]":      {Kind: arena.FaultCrash, Code: 0xc0000005},
		"panic: odd":                             {Kind: arena.FaultCrash, Code: panicked},
		"fatal error: all goroutines are asleep": {Kind: arena.FaultCrash, Code: goFatal},
		"runtime/cgo: pthread_create failed: Resource temporarily unavailable\nSIGABRT: abort":       {Kind: arena.FaultLost},
		"runtime: failed to create new OS thread (have 5 already; errno=11)\nfatal error: newosproc": {Kind: arena.FaultLost},
		"memory allocation of 65536 bytes failed\nSIGABRT: abort":                                    {Kind: arena.FaultLost},
		"thread '<unnamed>' (7) panicked at signals.rs:562:14:\nmprotect to configure memory for sigaltstack failed: Os { code: 12, kind: OutOfMemory, message: \"Cannot allocate memory\" }\nSIGABRT: abort": {Kind: arena.FaultLost},
		"fatal error: runtime: out of memory": {Kind: arena.FaultLost},
		"":                                    {Kind: arena.FaultLost},
		// One crash, then another as it was told.
		"fatal error: all goroutines are asleep\n\ngoroutine 1:\nSIGSEGV: segmentation violation\nPC=0x0":                               {Kind: arena.FaultCrash, Code: goFatal},
		"fatal error: odd\n\ngoroutine 1:\nfatal error: unexpected signal during runtime execution\n[signal SIGSEGV: x code=0x1]":       {Kind: arena.FaultCrash, Code: goFatal},
		"fatal error: unexpected signal during runtime execution\n[signal SIGBUS: bus error code=0x1]\nSIGSEGV: segmentation violation": {Kind: arena.FaultCrash, Code: int(syscall.SIGBUS)},
		"panic: odd\n\ngoroutine 1:\nSIGSEGV: segmentation violation\nPC=0x0":                                                           {Kind: arena.FaultCrash, Code: panicked},
		"panic: odd\n\tpanic: runtime error: x\n[signal SIGSEGV: segmentation violation code=0x1]":                                      {Kind: arena.FaultCrash, Code: int(syscall.SIGSEGV)},
		"SIGABRT: abort\nPC=0x0\nException 0xc0000005 0x0 0x0 0x7ff6":                                                                   {Kind: arena.FaultCrash, Code: int(syscall.SIGABRT)},
		"fatal error: odd\n\ngoroutine 1:\nException 0xc0000005 0x0 0x0 0x7ff6":                                                         {Kind: arena.FaultCrash, Code: goFatal},
		"Exception 0xc0000005 0x0 0x0 0x7ff6\nfatal error: odd\nSIGABRT: abort":                                                         {Kind: arena.FaultCrash, Code: 0xc0000005},
		// Nothing that can be shown to be the same.
		"SIGQUIT: quit\nPC=0x0\nSIGSEGV: segmentation violation":                    {Kind: arena.FaultLost},
		"Exception 0x80000003 0x0 0x0 0x7ff6\nSIGSEGV: segmentation violation":      {Kind: arena.FaultLost},
		"goroutine 1:\nmain.f(SIGSEGV, 0xc0000005)\n0xc0000005 \nno fatal error: x": {Kind: arena.FaultLost},
	} {
		for _, code := range []int{crashed, 4, 5, 134} { // the others if it crashed again as it told
			if got, how := endedCode(code, text); got != want || how == "" {
				t.Errorf("exit code %d, %q: %+v (%s), want %+v", code, text, got, how, want)
			}
		}
	}
}

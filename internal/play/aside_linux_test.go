package play

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/session"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
	"github.com/open-bot-poker-league/botpoker/internal/wasmtime"
)

// helperRoom, set, is how many MiB of memory each helper started by the test
// binary may take beyond what it holds as it starts: the system refuses it
// more, as a computer short of memory does.
const helperRoom = "OBPL_TEST_HELPER_ROOM"

func init() {
	limitFiles = func(n uint64) error {
		return syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: n, Max: n})
	}
}

func init() { // of a helper: a test sets it later than its own process's
	mb, err := strconv.ParseUint(os.Getenv(helperRoom), 10, 32)
	if err != nil {
		return
	}
	status, _ := os.ReadFile("/proc/self/status")
	_, rest, _ := strings.Cut(string(status), "VmData:")
	kb, err := strconv.ParseUint(strings.Fields(rest + " none")[0], 10, 64)
	if err == nil {
		n := kb<<10 + mb<<20
		err = syscall.Setrlimit(syscall.RLIMIT_DATA, &syscall.Rlimit{Cur: n, Max: n})
	}
	if err != nil {
		panic(err)
	}
}

// A computer without the memory one table's bot may use gives up that
// table alone, with no bot at fault, and never reports it as finished.
// (The waits for memory take over 2 minutes, so this is the push tier's.)
func TestATableSetAside(t *testing.T) {
	testtier.Push(t)
	// One asks for 750 MiB at its third decision, the other as it loads.
	const grow = `(if (i32.eq (memory.grow (i32.const 12000)) (i32.const -1)) (then unreachable))`
	hungry, load := bot(t, "", grow), bot(t, grow, "")
	dir := t.TempDir()
	first, second := perches(t, ""), perches(t, "")
	first[3] = Seat{Label: "hungry", Fingerprint: fp("hungry"), WasmPath: hungry}
	loads := Seat{Label: "loads", Fingerprint: fp("loads"), WasmPath: load}
	t.Setenv(helperRoom, "500")

	// The check before a run says it is this computer too: an opponent that
	// it called the bot's error would sit out every table as one that
	// doesn't load.
	checked := make(chan error, 1)
	go func() { checked <- Check(t.Context(), loads) }()

	var log bytes.Buffer
	var done doneTables
	specs := []Spec{{Seed: 5, Hands: 30, Seats: first}, {Seed: 6, Hands: 30, Seats: second}}
	res, err := tablesAt(t, filepath.Join(dir, "hands.sqlite"), t.Context(), specs, TablesOptions{Log: &log}, done.add, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := done.got[2]; !ok || len(done.got) != 1 {
		t.Errorf("finished: %+v", done.got)
	}
	if a := res.Tables[0].Why; !strings.Contains(a, "hungry") || !strings.Contains(a, "isn't blamed") || res.Tables[1].Why != "" || res.Tables[1].Hands != 30 {
		t.Errorf("aside %q, then %q after %d hands", a, res.Tables[1].Why, res.Tables[1].Hands)
	}
	for _, s := range append(res.Seats, res.Tables[0].Seats...) {
		if s.Fault != "" {
			t.Errorf("%s is at fault: %s", s.Label, s.Fault)
		}
	}
	if !strings.Contains(log.String(), "Another run can finish it.") {
		t.Errorf("log:\n%s", log.String())
	}

	var u *session.Undecided
	if err := <-checked; !errors.Is(err, ErrLocal) || errors.Is(err, ErrBot) || !errors.As(err, &u) {
		t.Errorf("Check: %v", err)
	}

	// A run of the coach's own ends instead, and says it is this computer.
	_, err = playAt(t, filepath.Join(dir, "own.sqlite"), t.Context(), [][]Seat{first}, Options{Hands: 30, Seed: 5}, nil)
	u = nil
	if !errors.Is(err, ErrLocal) || !errors.As(err, &u) {
		t.Errorf("Play: %v", err)
	}
}

// bot is a module that does start as it loads and third at its third
// decision, and always folds.
func bot(t *testing.T, start, third string) string {
	t.Helper()
	mod, err := wasmtime.Wat2Wasm(`(module
		(import "wasi_snapshot_preview1" "path_open" (func $open (param i32 i32 i32 i32 i32 i64 i64 i32 i32) (result i32)))
		(import "wasi_snapshot_preview1" "fd_write" (func $write (param i32 i32 i32 i32) (result i32)))
		(global $i (mut i32) (i32.const 0))
		(data (i32.const 131000) "f") (memory (export "memory") 2) (global $n (mut i32) (i32.const 0))
		(func (export "_initialize"))
		(func (export "bot_abi") (result i32) (i32.const 2))
		(func (export "bot_buffer") (result i32) (i32.const 0))
		(func (export "bot_start") (result i64) ` + start + ` (i64.const 0))
		(func (export "bot_act") (param i32) (result i64)
			(global.set $n (i32.add (global.get $n) (i32.const 1)))
			(if (i32.eq (global.get $n) (i32.const 3)) (then ` + third + `))
			(i64.const 0)))`)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "bot.wasm")
	if err := os.WriteFile(p, mod, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// A file of a bot's data that can't be read any more, as it loads or as it
// plays, is never the bot's fault, nor its to cope with: that table is given
// up and the others play on. A file that was never there is the bot's own
// affair.
func TestDataThatCannotBeRead(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("root reads any file")
	}
	for name, c := range map[string]struct {
		load, copes, never bool
	}{
		"at load": {load: true}, "at load, and it copes": {load: true, copes: true},
		"in play": {}, "in play, and it copes": {copes: true},
		"never there, at load": {load: true, never: true}, "never there, in play": {never: true},
		"never there, and it copes": {never: true, copes: true},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			file := filepath.Join(dir, "f")
			if c.never {
				file += "2"
			}
			if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			// open is the errno of opening "f" in /data.
			open := `(call $open (i32.const 3) (i32.const 0) (i32.const 131000) (i32.const 1) (i32.const 0) (i64.const 2) (i64.const 0) (i32.const 0) (i32.const 131008))`
			do := `(if ` + open + ` (then unreachable))`
			if c.copes {
				do = `(drop ` + open + `)`
			}
			start, third := "", do
			if c.load {
				start, third = do, ""
			}
			reads := Seat{Label: "reads", Fingerprint: fp("reads"), WasmPath: bot(t, start, third), DataDir: dir}
			if err := os.Chmod(file, 0); err != nil {
				t.Fatal(err)
			}
			if err := Check(t.Context(), reads); c.load && !c.never && !errors.Is(err, ErrLocal) {
				t.Errorf("the check says %v", err)
			}
			first, second := perches(t, ""), perches(t, "")
			first[3] = reads
			var done doneTables
			r, err := tablesAt(t, filepath.Join(t.TempDir(), "hands.sqlite"), t.Context(), []Spec{{Seed: 5, Hands: 30, Seats: first}, {Seed: 6, Hands: 30, Seats: second}}, TablesOptions{Log: io.Discard}, done.add, nil)
			if err != nil {
				t.Fatal(err)
			}
			if r.Tables[1].Hands != 30 || r.Tables[1].Why != "" {
				t.Errorf("the other table %+v", r.Tables[1])
			}
			if !c.never || c.load && !c.copes { // the last never started, so it would not have passed the check
				if a := r.Tables[0].Why; len(done.got) != 1 || !strings.Contains(a, "reads") || !c.never && !strings.Contains(a, "data could not be read") && !strings.Contains(a, "could not read its data") {
					t.Errorf("aside %q, finished %+v", a, done.got)
				}
				return
			}
			want := string(arena.FaultTrap)
			if c.copes {
				want = ""
			}
			if len(done.got) != 2 || done.got[1].Seats[3].FaultKind != want {
				t.Errorf("finished %+v, want fault %q", done.got, want)
			}
		})
	}
}

// A bot whose files are not as they were when it was checked is not played,
// and the reason names the file. One that has been added is no matter.
func TestFilesThatChangedGiveUpTheTable(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		spoil func(dir string) error
		aside string // why the table is given up, "" if it isn't
	}{
		"same":    {func(string) error { return nil }, ""},
		"added":   {func(dir string) error { return os.WriteFile(filepath.Join(dir, ".DS_Store"), []byte("x"), 0o644) }, ""},
		"deleted": {func(dir string) error { return os.Remove(filepath.Join(dir, "f")) }, `its data file "f" is gone`},
		"shorter": {func(dir string) error { return os.Truncate(filepath.Join(dir, "f"), 1) }, `its data file "f" has changed`},
		"a folder now": {func(dir string) error {
			return errors.Join(os.Remove(filepath.Join(dir, "f")), os.Mkdir(filepath.Join(dir, "f"), 0o755))
		}, `its data file "f" has changed`},
		"all moved": {func(dir string) error { return os.Rename(dir, dir+"x") }, `its data file "f" is gone`},
	} {
		dir := filepath.Join(t.TempDir(), "data")
		if err := errors.Join(os.Mkdir(dir, 0o755), os.WriteFile(filepath.Join(dir, "f"), []byte("abc"), 0o644)); err != nil {
			t.Fatal(err)
		}
		seats := perches(t, "")
		seats[2].DataDir = dir
		var err error
		if seats[2].Listing, err = session.List(seats[2].WasmPath, dir); err != nil {
			t.Fatal(err)
		}
		if err := c.spoil(dir); err != nil {
			t.Fatal(err)
		}
		var done doneTables
		r, err := tablesAt(t, filepath.Join(t.TempDir(), "h.sqlite"), t.Context(), []Spec{{Seed: 5, Hands: 30, Seats: seats}}, TablesOptions{Log: io.Discard}, done.add, nil)
		if err != nil {
			t.Fatal(err)
		}
		if a := r.Tables[0].Why; c.aside == "" != (a == "") || !strings.Contains(a, c.aside) {
			t.Errorf("%s: aside %q", name, a)
		}
	}
}

// spoilAt is a bot's output file that spoils the bot's data as the bot says
// it is about to read it.
type spoilAt struct{ spoil func() }

func (o *spoilAt) Write(b []byte) (int, error) {
	if o.spoil != nil && strings.Contains(string(b), "reading") {
		o.spoil()
		o.spoil = nil
	}
	return len(b), nil
}

func (o *spoilAt) Close() error { return nil }

// A bot that stops once its files have changed, at a table that is under
// way, is not blamed, as it can't be asked again with the files it had.
// Only its table is given up.
func TestFilesThatChangeInPlay(t *testing.T) {
	testtier.Push(t)
	t.Parallel()
	gone := os.Remove
	emptied := func(f string) error { return os.Truncate(f, 0) }
	for name, c := range map[string]struct {
		spoil    func(file string) error
		unlisted bool
		aside    string // why its table is given up, "" if it isn't
	}{
		"same":                {spoil: func(string) error { return nil }},
		"a file added":        {spoil: func(f string) error { return os.WriteFile(f+"2", []byte("x"), 0o644) }},
		"deleted":             {spoil: gone, aside: `its data file "name.txt" is gone since it was checked`},
		"emptied":             {spoil: emptied, aside: `its data file "name.txt" has changed since it was checked`},
		"deleted, not listed": {spoil: gone, unlisted: true, aside: "could not be started again"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			file := filepath.Join(dir, "name.txt")
			if err := os.WriteFile(file, []byte("late"), 0o644); err != nil {
				t.Fatal(err)
			}
			late := Seat{Label: "late", Fingerprint: fp("late"), WasmPath: wasm(t, "../../cmd/botpoker/testdata/latedata"), DataDir: dir, Own: true}
			if !c.unlisted {
				var err error
				if late.Listing, err = session.List(late.WasmPath, dir); err != nil {
					t.Fatal(err)
				}
			}
			first, second := perches(t, ""), perches(t, "")
			first[3] = late
			out := &spoilAt{func() {
				if err := c.spoil(file); err != nil {
					t.Error(err)
				}
			}}
			var log bytes.Buffer
			var done doneTables
			r, err := tablesAt(t, filepath.Join(t.TempDir(), "h.sqlite"), t.Context(), []Spec{{Seed: 5, Hands: 30, Seats: first}, {Seed: 6, Hands: 30, Seats: second}}, TablesOptions{Log: &log, OutputDir: t.TempDir()}, done.add, func(string) (io.WriteCloser, error) { return out, nil })
			if err != nil {
				t.Fatalf("%v\n%s", err, &log)
			}
			if out.spoil != nil {
				t.Fatalf("it never read:\n%s", &log)
			}
			if a := r.Tables[0].Why; c.aside == "" != (a == "") || !strings.Contains(a, c.aside) {
				t.Errorf("aside %q", a)
			}
			want := 2
			if c.aside != "" {
				want = 1
			}
			if len(done.got) != want || r.Tables[1].Hands != 30 || r.Tables[1].Why != "" {
				t.Errorf("finished %+v", done.got)
			}
			for _, s := range append(r.Seats, r.Tables[0].Seats...) {
				if s.Fault != "" {
					t.Errorf("%s is at fault: %s", s.Label, s.Fault)
				}
			}
		})
	}
}

// A computer that can't start a process for a bot: the table waits, whether a
// bot isn't up yet or its process dies in play. The run goes on.
func TestAHelperThatCannotBeStarted(t *testing.T) {
	testtier.Push(t)
	const child = "OBPL_TEST_NO_HELPER"
	how := os.Getenv(child)
	if how == "" {
		t.Parallel()
		var wg sync.WaitGroup
		for _, how := range []string{"at a load", "in play"} {
			exe := filepath.Join(t.TempDir(), "copy.test")
			wg.Go(func() {
				// Written by a process of its own: were it open here to be written
				// as another test starts a process, it might not start.
				if out, err := exec.Command("cp", os.Args[0], exe).CombinedOutput(); err != nil {
					t.Errorf("%s: %v\n%s", how, err, out)
					return
				}
				cmd := exec.Command(exe, "-test.run=^TestAHelperThatCannotBeStarted$", "-test.count=1", "-test.timeout=60s")
				cmd.Env = append(os.Environ(), child+"="+how)
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Errorf("%s: %v\n%s", how, err, out)
				}
			})
		}
		wg.Wait()
		return
	}

	seats := perches(t, "")
	for _, s := range seats { // compiled while there is a program to start
		if _, err := session.Load(t.Context(), s.Label, s.WasmPath, s.DataDir); err != nil {
			t.Fatal(err)
		}
	}
	gone := func() {
		if err := os.Remove(os.Args[0]); err != nil { // a helper is this program, started again
			t.Error(err)
		}
	}
	hands := 30
	var log io.Writer = io.Discard
	if how != "in play" {
		gone()
	} else {
		hands = 3 * progressEvery
		var once sync.Once
		log = writer(func(p []byte) (int, error) {
			if strings.Contains(string(p), commas(progressEvery)+" hands") { // under way
				once.Do(func() {
					gone()
					ended := 0
					for _, pid := range children(t) {
						if syscall.Kill(pid, syscall.SIGKILL) == nil {
							ended++
						}
					}
					if ended == 0 {
						t.Error("no helper to end")
					}
				})
			}
			return len(p), nil
		})
	}
	var done doneTables
	r, err := tablesAt(t, filepath.Join(t.TempDir(), "h.sqlite"), t.Context(), []Spec{{Seed: 5, Hands: hands, Seats: seats}}, TablesOptions{Log: log}, done.add, nil)
	if err != nil {
		t.Fatal(err)
	}
	if how == "in play" {
		if a := r.Tables[0].Why; len(done.got) != 0 || !strings.Contains(a, "could not be started again: start a process") || !strings.Contains(a, "isn't blamed") {
			t.Errorf("aside %q, finished %+v", a, done.got)
		}
		return
	}
	// It waits: no opponent pays for that with a stand-in.
	if w := r.Tables[0].Why; len(done.got) != 0 || !strings.HasPrefix(w, "perch-a loaded when it was checked, but not now: start a process") {
		t.Errorf("waits for %q, finished %+v", w, done.got)
	}
}

// children are the processes this one started that still run, the first
// started first. Their pids don't tell: after the highest, the system goes on
// from low ones. Of two started in the same clock tick, a hundredth of a second,
// the lower pid is taken for the first, which is wrong only if the system began
// again from low ones between them.
func children(t *testing.T) []int {
	t.Helper()
	lists, err := filepath.Glob("/proc/self/task/*/children")
	if err != nil || len(lists) == 0 {
		t.Skip("this kernel lists no children")
	}
	type process struct{ start, pid int }
	var all []process
	for _, l := range lists {
		b, _ := os.ReadFile(l) // a thread may have ended
		for _, f := range strings.Fields(string(b)) {
			pid, err := strconv.Atoi(f)
			if err != nil {
				t.Fatal(err)
			}
			stat, _ := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
			_, rest, _ := strings.Cut(string(stat), ") ")
			if f := strings.Fields(rest); len(f) > 19 { // else it has ended
				start, err := strconv.Atoi(f[19])
				if err != nil {
					t.Fatal(err)
				}
				all = append(all, process{start, pid})
			}
		}
	}
	slices.SortFunc(all, func(a, b process) int { return cmp.Or(a.start-b.start, a.pid-b.pid) })
	var pids []int
	for _, p := range all {
		pids = append(pids, p.pid)
	}
	return pids
}

// What a bot's process says as it crashes is in the run log, for whoever
// must find out why; the table plays on.
func TestACrashedProcessIsInTheRunLog(t *testing.T) {
	if testtier.Apart(t) {
		return
	}
	seats := perches(t, "")
	for i := range seats {
		seats[i].WasmPath = bot(t, "", "") // each in a process of its own
	}
	stop, struck := make(chan struct{}), make(chan bool, 1)
	go func() { struck <- crashOne(stop) }()
	var log bytes.Buffer
	r, err := tablesAt(t, filepath.Join(t.TempDir(), "hands.sqlite"), t.Context(), []Spec{{Seed: 5, Hands: 600, Seats: seats}}, TablesOptions{Log: &log}, func(TableResult) {}, nil)
	close(stop)
	if !<-struck {
		t.Fatal("no process was found to crash")
	}
	if err != nil || r.Tables[0].Hands != 600 || r.Tables[0].Why != "" {
		t.Errorf("%+v, %v", r.Tables, err)
	}
	if !strings.Contains(log.String(), "a bot's process: the process running it crashed (SIGSEGV): SIGSEGV: ") {
		t.Errorf("the log: %s", log.String())
	}
}

// catches is whether process pid is a bot's and catches a SIGSEGV yet: one
// that has only just begun dies of it without a word. Before it runs its own
// program it is a copy of this process, and seems to catch what this one does;
// it has a bot's environment only after that.
func catches(pid int) bool {
	vars, _ := os.ReadFile(fmt.Sprintf("/proc/%d/environ", pid))
	if !strings.Contains("\x00"+string(vars), "\x00OBPL_BOT_HELPER=") {
		return false
	}
	b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	_, after, _ := strings.Cut(string(b), "SigCgt:")
	line, _, _ := strings.Cut(after, "\n")
	mask, _ := strconv.ParseUint(strings.TrimSpace(line), 16, 64)
	return mask&(1<<(syscall.SIGSEGV-1)) != 0
}

// crashOne crashes one of this process's children, once there are six.
func crashOne(stop <-chan struct{}) bool {
	for {
		select {
		case <-stop:
			return false
		default:
		}
		var pids []int
		ts, _ := filepath.Glob("/proc/self/task/*/children")
		for _, f := range ts {
			b, _ := os.ReadFile(f)
			for _, w := range strings.Fields(string(b)) {
				if pid, err := strconv.Atoi(w); err == nil {
					pids = append(pids, pid)
				}
			}
		}
		if len(pids) >= Seats {
			for _, pid := range pids {
				if catches(pid) {
					return syscall.Kill(pid, syscall.SIGSEGV) == nil
				}
			}
		}
		time.Sleep(time.Millisecond)
	}
}

// A table's bots draw on one count of tries, as they load and as they play:
// two processes killed at loads leave none for one killed in play.
func TestLoadsAndPlayShareTheTries(t *testing.T) {
	if testtier.Apart(t) {
		return
	}
	seats := perches(t, "")
	seats[0] = Seat{Label: "a", Fingerprint: fp("a"), WasmPath: bot(t, says+waits, says+waits), Own: true}
	seats[1] = Seat{Label: "b", Fingerprint: fp("b"), WasmPath: bot(t, says+waits+"(nop)", ""), Own: true}
	for _, kills := range []int{1, 2} { // at loads
		var mu sync.Mutex
		wrote, opened := map[int]int{}, 0
		kill := func() {
			pids := children(t)
			if len(pids) == 0 {
				t.Error("no process to kill")
				return
			}
			syscall.Kill(pids[len(pids)-1], syscall.SIGKILL) // the one that loads
		}
		pid := 0
		out := func(string) (io.WriteCloser, error) {
			seat := opened
			opened++
			return closer{writer(func(p []byte) (int, error) {
				mu.Lock()
				defer mu.Unlock()
				if len(p) > 1 { // waits
					return len(p), nil
				}
				wrote[seat]++
				switch n := wrote[seat]; {
				case n == 1 && seat < kills:
					kill()
				case n == 2 && seat == 0:
					pids := children(t)
					pid = pids[len(pids)-1]
				case n == 3 && seat == 0:
					syscall.Kill(pid, syscall.SIGKILL)
				}
				return len(p), nil
			})}, nil
		}
		var done doneTables
		r, err := tablesAt(t, filepath.Join(t.TempDir(), "h.sqlite"), t.Context(), []Spec{{Seed: 5, Hands: 30, Seats: seats}}, TablesOptions{OutputDir: t.TempDir()}, done.add, out)
		if err != nil {
			t.Fatal(err)
		}
		if wrote[0] < 3 {
			t.Fatalf("%d kills at loads: a wrote %d times", kills, wrote[0])
		}
		a := r.Tables[0].Why
		if kills == 1 && (a != "" || len(done.got) != 1) || kills == 2 && (len(done.got) != 0 || !strings.HasPrefix(a, "it has no tries left.")) {
			t.Errorf("%d kills at loads: aside %q, finished %+v", kills, a, done.got)
		}
		for _, s := range r.Seats {
			if s.Fault != "" {
				t.Errorf("%d kills at loads: %s is at fault: %s", kills, s.Label, s.Fault)
			}
		}
	}
}

type closer struct{ io.Writer }

func (closer) Close() error { return nil }

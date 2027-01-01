package bothelper

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/session"
	"github.com/open-bot-poker-league/botpoker/internal/wasmtime"
)

// childSpace, set, is the MiB of address space a helper started by the test
// binary gets.
const childSpace = "BOTHELPER_TEST_SPACE"

// childData, set, is the MiB of memory it gets.
const childData = "BOTHELPER_TEST_DATA"

// childMaps, set, has it hold its whole program file in memory: how much of
// that is there otherwise depends on the computer.
const childMaps = "BOTHELPER_TEST_MAPS"

func init() {
	if mb, err := strconv.ParseUint(os.Getenv(childSpace), 10, 32); err == nil && os.Getenv(env) != "" {
		syscall.Setrlimit(syscall.RLIMIT_AS, &syscall.Rlimit{Cur: mb << 20, Max: mb << 20})
	}
	if mb, err := strconv.ParseUint(os.Getenv(childData), 10, 32); err == nil && os.Getenv(env) != "" {
		syscall.Setrlimit(syscall.RLIMIT_DATA, &syscall.Rlimit{Cur: mb << 20, Max: mb << 20})
	}
	if os.Getenv(childMaps) != "" && os.Getenv(env) != "" {
		f := must(os.Open("/proc/self/exe"))
		must(syscall.Mmap(int(f.Fd()), 0, int(must(f.Stat()).Size()), syscall.PROT_READ, syscall.MAP_SHARED|syscall.MAP_POPULATE))
		f.Close()
	}
}

// A computer without the address space for a bot's memory is at fault, not
// the bot, though it stops twice in the same way.
func TestNoAddressSpaceIsNotTheBots(t *testing.T) {
	m := module(t, "")
	t.Setenv(childSpace, "4000")
	var hs Helpers
	defer hs.Close()
	var how *arena.Fault
	b, err := session.Settle(t.Context(), new(session.Tries), 0, func(again bool) (*Bot, error) {
		b, err := hs.Start(m, Options{Alone: again})
		if err == nil {
			how = b.Fault()
		}
		return b, err
	})
	if how == nil || how.Detail != "this computer has too little free memory to start the bot" {
		t.Fatalf("it stopped by %v, %v", how, err)
	}
	if !how.NoMemory {
		t.Errorf("not told as memory refused: %v", how)
	}
	if err == nil && b.Fault().Kind != arena.FaultHost {
		t.Errorf("the bot is blamed: %v", b.Fault())
	}
}

// outOfMemory is what the race detector writes in a process that has no memory
// left for it. The file stays empty if the process exits just before.
var outOfMemory = regexp.MustCompile(`\A(==\d+==ERROR: ThreadSanitizer: out of memory: failed to allocate 0x[0-9a-f]+ \(\d+\) bytes of \w+ \(error code: 12\)\n` +
	`(ThreadSanitizer: CHECK failed: sanitizer_common\.cpp:\d+ "\(\(0 && "unable to mmap"\)\) != \(0\)" \(0x[0-9a-f]+, 0x[0-9a-f]+\) \(tid=\d+\)\n)?)?\z`)

// Nor is a helper that dies for want of memory before it has loaded the bot.
func TestNoMemoryForAHelperIsNotTheBots(t *testing.T) {
	m := module(t, "")
	// Built with -race, these helpers' race detectors run out of memory too.
	dir := t.TempDir()
	t.Setenv("GORACE", os.Getenv("GORACE")+" log_path="+filepath.Join(dir, "race"))
	defer func() {
		for _, f := range must(os.ReadDir(dir)) {
			if text := must(os.ReadFile(filepath.Join(dir, f.Name()))); !outOfMemory.Match(text) {
				t.Errorf("%s:\n%s", f.Name(), text)
			}
		}
	}()
	for _, mb := range []string{"20", "40", "60"} {
		t.Setenv(childData, mb)
		var hs Helpers
		b, err := hs.Start(m, Options{})
		if err != nil {
			t.Fatal(err)
		}
		if f := b.Fault(); f != nil && f.Kind != arena.FaultHost && f.Kind != arena.FaultLost || f == nil && mb != "60" {
			t.Errorf("%s MiB: %v", mb, f)
		}
		if f := b.Fault(); f != nil && f.NoMemory != strings.Contains(f.Detail, unfed) {
			t.Errorf("%s MiB: %+v", mb, f)
		}
		hs.Close()
	}
}

// A copy that can't be started, as a file of its data is gone, stops alone:
// the others in its helper play on.
func TestACopyThatCannotStartStopsAlone(t *testing.T) {
	const fd = 500
	if _, err := os.Stat("/proc/self/fd"); err != nil {
		t.Skip("no /proc")
	}
	dir := t.TempDir()
	file, link := filepath.Join(dir, "f"), filepath.Join(dir, "link")
	if err := errors.Join(os.WriteFile(file, []byte("x"), 0o600), os.Symlink(file, link)); err != nil {
		t.Fatal(err)
	}
	sha, code, _, err := module(t, "").Parts()
	if err != nil {
		t.Fatal(err)
	}
	m, err := session.FromParts(sha, code, arena.Files{"f": link})
	if err != nil {
		t.Fatal(err)
	}
	var hs Helpers
	defer hs.Close()
	good, err := hs.Start(m, Options{})
	if err != nil || good.Fault() != nil {
		t.Fatal(err, good.Fault())
	}
	// The link now leads to a file this process has open, and no other has.
	if err := syscall.Dup3(int(must(os.Open(file)).Fd()), fd, syscall.O_CLOEXEC); err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fd)
	if err := errors.Join(os.Remove(link), os.Symlink(fmt.Sprintf("/proc/self/fd/%d", fd), link)); err != nil {
		t.Fatal(err)
	}
	bad, err := hs.Start(m, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if f := bad.Fault(); f == nil || f.Kind != arena.FaultHost || !f.Unread {
		t.Errorf("the one that can't: %+v", f)
	}
	bad.Spare() // asked of any that stopped
	bad.Close()
	if bad.h != good.h || !good.h.up() || good.Fault() != nil {
		t.Errorf("the other: up %v, %v", good.h.up(), good.Fault())
	}
	if good.Spare(); good.Fault() != nil {
		t.Errorf("the other, asked: %v", good.Fault())
	}
}

// Of a bot whose helper has died, Spare asks for the memory that bot may
// use, not a whole seat's.
func TestSpareForADeadHelpersBot(t *testing.T) {
	var hs Helpers
	defer hs.Close()
	m := module(t, "")
	small, big := must(hs.Start(m, Options{Memory: 32 << 20})), must(hs.Start(m, Options{}))
	small.h.cmd.Process.Kill()
	<-small.h.dead
	var pages uint64 // this process's address space
	fmt.Sscan(string(must(os.ReadFile("/proc/self/statm"))), &pages)
	var was syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_AS, &was); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Setrlimit(syscall.RLIMIT_AS, &syscall.Rlimit{Cur: pages*uint64(os.Getpagesize()) + 512<<20, Max: was.Max}); err != nil {
		t.Fatal(err)
	}
	defer syscall.Setrlimit(syscall.RLIMIT_AS, &was)
	if s, b := small.Spare(), big.Spare(); !s || b {
		t.Errorf("with 512 MiB to be had: %v for 32 MiB, %v for a whole seat", s, b)
	}
}

// What a process holds is what it has written to, without the files it has
// mapped, its own program among them.
func TestHeldLeavesOutFiles(t *testing.T) {
	t.Setenv(childMaps, "1")
	var hs Helpers
	defer hs.Close()
	pid := must(hs.Start(module(t, ""), Options{})).h.cmd.Process.Pid
	status := func(name string) uint64 {
		for l := range strings.Lines(string(must(os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))))) {
			if v, ok := strings.CutPrefix(l, name+":"); ok {
				return must(strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(v), " kB"), 10, 64)) << 10
			}
		}
		t.Fatalf("no %s", name)
		return 0
	}
	const near = 4 << 20                            // it runs on between the two looks
	files := status("RssFile") + status("RssShmem") // the second, if they are in a file system in memory
	if files < 2*near {                             // else what it holds would be near with them counted too
		t.Fatalf("its files take only %d bytes", files)
	}
	if n, want := held(pid), status("RssAnon"); n == 0 || n+near < want || n > want+near {
		t.Errorf("it holds %d bytes, not %d; its files take %d", n, want, files)
	}
}

// A process keeps a bot's compiled code once, not also as it came, and
// botpoker sends it without another copy: package room counts on both.
func TestTheCodeIsHeldOnce(t *testing.T) {
	const size = 24 << 20
	wasm := must(wasmtime.Wat2Wasm(`(module (memory (export "memory") 2) (func (export "_initialize"))
		(func (export "bot_abi") (result i32) (i32.const 2)) (func (export "bot_buffer") (result i32) (i32.const 0))
		(func (export "bot_start") (result i64) (i64.const 0)) (func (export "bot_act") (param i32) (result i64) (i64.const 0))
		(data "` + strings.Repeat("x", size) + `"))`))
	path := filepath.Join(t.TempDir(), "bot.wasm")
	if err := os.WriteFile(path, wasm, 0o600); err != nil {
		t.Fatal(err)
	}
	large := must(session.Load(t.Context(), "large", path, ""))
	defer large.Forget()
	if n := must(large.CodeBytes()); n < size || n > size+4<<20 {
		t.Fatalf("its code is %d bytes", n)
	}
	var hs Helpers
	defer hs.Close()
	holds := func(m *session.Module) uint64 {
		b := must(hs.Start(m, Options{}))
		if f := b.Fault(); f != nil {
			t.Fatal(f)
		}
		return held(b.h.cmd.Process.Pid)
	}
	small, n := holds(module(t, "")), holds(large)
	want := small + size
	if raceBuilt {
		want += 2 * size // the race detector's own, for each byte that was read
	}
	if small == 0 || n < want-size/2 || n > want+size/2 {
		t.Errorf("it holds %d MiB for %d MiB of code, a small bot's %d", n>>20, size>>20, small>>20)
	}
	var w written
	code := []byte("the code")
	if err := writeLongFrame(&w, opModule, 7, []byte("head"), code); err != nil || len(w) != 2 || &w[1][0] != &code[0] {
		t.Errorf("%d writes, the code copied, or %v", len(w), err)
	}
	op, id, p, err := readFrame(bytes.NewReader(slices.Concat(w...)))
	if op != opModule || id != 7 || string(p) != "headthe code" || err != nil {
		t.Errorf("it reads as %d, %d, %q, %v", op, id, p, err)
	}
}

// written is what was written, each time as it was given.
type written [][]byte

func (w *written) Write(p []byte) (int, error) { *w = append(*w, p); return len(p), nil }

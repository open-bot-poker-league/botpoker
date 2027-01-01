//go:build unix

package compilechild

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/limits"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
)

// fakeChild makes the child a shell script, for what the parent does with
// a child that misbehaves.
func fakeChild(t *testing.T, script string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "child")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := executable
	executable = func() (string, error) { return path, nil }
	t.Cleanup(func() { executable = old })
}

// The caller's ctx stops a compile under way: the child is killed and
// waited for at once, and the error is ctx's, not a refusal. The time is
// taken from the cancelling, as a busy computer is slow to start a child.
func TestCancellingStopsTheChild(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	fakeChild(t, "cat >/dev/null; echo $$ >'"+pidFile+"'; exec sleep 60")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cancelled := make(chan time.Time, 1)
	go func() {
		for ctx.Err() == nil {
			if b, _ := os.ReadFile(pidFile); strings.HasSuffix(string(b), "\n") {
				cancelled <- time.Now()
				cancel()
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	l := Default
	l.Time = 20 * time.Second
	_, err := CompileWithin(ctx, example(t), l)
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if took := time.Since(<-cancelled); took > 5*time.Second {
		t.Fatalf("the child was stopped %v after the cancelling", took)
	}
	b, _ := os.ReadFile(pidFile)
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatalf("the child's pid: %q", b)
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("the child %d is still there: %v", pid, err)
	}
}

// A child whose answer does not load is this computer's failure (the
// child is botpoker), not the module's.
func TestAnAnswerThatDoesNotLoadIsThisComputers(t *testing.T) {
	fakeChild(t, "cat >/dev/null; echo not a compiled module")
	_, err := Compile(context.Background(), example(t))
	var pe *fs.PathError
	if !errors.As(err, &pe) || !strings.Contains(err.Error(), "does not load") {
		t.Fatalf("%T %v", err, err)
	}
}

// Of an answer past the limit, the parent keeps the limit, and refuses
// the module naming it.
func TestAnAnswerPastTheLimitIsRefused(t *testing.T) {
	fakeChild(t, "cat >/dev/null; head -c 3000000 /dev/zero")
	l := Default
	l.Compiled = 1 << 20
	_, err := CompileWithin(context.Background(), example(t), l)
	var pe *fs.PathError
	if err == nil || errors.As(err, &pe) || !strings.Contains(err.Error(), "the module compiled to more than 1 MiB, the limit") {
		t.Fatalf("%T %v", err, err)
	}
}

// A child that leaves a process of its own holding its output, past its
// time limit: the parent returns while that process still runs, not when it
// ends. How soon is not asked, as a busy computer is slow at all of this.
func TestAChildsLeftoverProcessDoesNotHoldTheParent(t *testing.T) {
	const life = time.Minute // the leftover process's
	pidFile := filepath.Join(t.TempDir(), "pid")
	fakeChild(t, fmt.Sprintf("cat >/dev/null; sleep %[1]d & echo $! >'%[2]s'; exec sleep %[1]d", life/time.Second, pidFile))
	l := Default
	for l.Time = 500 * time.Millisecond; ; l.Time *= 2 {
		began := time.Now()
		_, err := CompileWithin(context.Background(), example(t), l)
		took := time.Since(began)
		if err == nil || !strings.Contains(err.Error(), "took longer than "+seconds(l.Time)) {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(pidFile)
		if !strings.HasSuffix(string(b), "\n") && l.Time < life/4 {
			continue // stopped before it had left anything
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
		if err != nil {
			t.Fatalf("the leftover process's pid: %q", b)
		}
		if took >= life { // no signal: it has ended, and its pid may be another's by now
			t.Fatalf("the parent returned after %v, when the leftover process had ended", took)
		}
		if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
			t.Fatalf("the parent returned after %v, the leftover process's end: %v", took, err)
		}
		return
	}
}

// The child is asked to compile on Limits.Threads threads: its
// environment has RAYON_NUM_THREADS, which the compiler's thread pool
// reads. This shows that botpoker asks, not that the compiler obeys.
func TestTheChildIsAskedForItsThreads(t *testing.T) {
	fakeChild(t, `cat >/dev/null; printf %s "$RAYON_NUM_THREADS" >&2; exit 3`)
	l := Default
	l.Threads = 3
	if _, err := CompileWithin(context.Background(), example(t), l); err == nil || err.Error() != "3" {
		t.Fatalf("the child's RAYON_NUM_THREADS: %v", err)
	}
}

// A child stops itself once the time it was given has passed, whether
// or not a parent is there to stop it.
func TestTheChildStopsItself(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self)
	cmd.Env = append(os.Environ(), env+"="+strconv.FormatUint(Default.Memory, 10), stopEnv+"=300ms")
	stdin, err := cmd.StdinPipe() // never written: the child waits reading it
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	var errw strings.Builder
	cmd.Stderr = &errw
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
		if !strings.Contains(errw.String(), "still compiling after 300ms: stopping") {
			t.Fatalf("the child said %q", errw.String())
		}
	case <-time.After(5 * time.Second):
		cmd.Process.Kill()
		<-done
		t.Fatal("the child was still there after 5 s")
	}
}

// With this computer out of open files, whatever the child's start is short
// of, the failure is this computer's. With enough of them it is the module's
// again.
func TestNoOpenFilesIsThisComputers(t *testing.T) {
	var old syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &old); err != nil {
		t.Fatal(err)
	}
	few := old
	few.Cur = 128
	if err := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &few); err != nil {
		t.Fatal(err)
	}
	defer syscall.Setrlimit(syscall.RLIMIT_NOFILE, &old)
	var open []*os.File
	defer func() {
		for _, f := range open {
			f.Close()
		}
	}()
	for {
		f, err := os.Open(os.DevNull)
		if errors.Is(err, syscall.EMFILE) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		open = append(open, f)
	}
	short := 0
	for free := 0; free < 20; free++ {
		_, err := Compile(context.Background(), []byte("\x00asm\x01\x00\x00\x00")) // valid, but no bot
		var pe *fs.PathError
		switch {
		case errors.Is(err, syscall.EMFILE):
			short++
			if !errors.As(err, &pe) {
				t.Errorf("%d open files left: %T %v", free, err, err)
			}
		case err == nil || errors.As(err, &pe) || !strings.Contains(err.Error(), "does not export"):
			t.Errorf("%d open files left: %T %v", free, err, err)
		}
		open[len(open)-1].Close()
		open = open[:len(open)-1]
	}
	if short == 0 || short == 20 {
		t.Errorf("short of open files in %d of 20 compiles", short)
	}
}

// A child that fails at its own work, or that something else kills, says
// nothing about the module. One that crashes as it compiles, or refuses the
// module, does.
func TestWhoseAChildsEndIs(t *testing.T) {
	for script, local := range map[string]bool{
		"echo compilechild: reading the module: no >&2; exit 1": true,
		"kill -KILL $$":              true,
		"kill -TERM $$":              true,
		"kill -SEGV $$":              false,
		"kill -ABRT $$":              false,
		"echo panic: oh >&2; exit 2": false,
		"echo memory allocation of 9 bytes >&2; exit 2": false,
		"echo not a bot >&2; exit 3":                    false,
	} {
		fakeChild(t, "cat >/dev/null; "+script)
		_, err := Compile(context.Background(), []byte("\x00asm\x01\x00\x00\x00"))
		var pe *fs.PathError
		if err == nil || errors.As(err, &pe) != local {
			t.Errorf("%s: this computer's %v, want %v: %v", script, !local, local, err)
		}
	}
}

// A child that says it got no memory or no thread says nothing about the
// module if this computer hasn't the memory a compile may use. If it has, the
// child came to its own limit, or can't be told from one that did: that stays
// the module's, as does any end that says neither.
func TestACompileThisComputerHasNoRoomFor(t *testing.T) {
	// Not parallel: it changes spare.
	defer func(was func(uint64) bool) { spare = was }(spare)
	for _, room := range []bool{true, false} {
		spare = func(uint64) bool { return room }
		fakeChild(t, "cat >/dev/null; exit "+strconv.Itoa(starved))
		_, err := Compile(t.Context(), []byte("\x00asm\x01\x00\x00\x00"))
		if err == nil || errors.As(err, new(*fs.PathError)) == room || strings.Contains(err.Error(), "needed more than 2 GiB of memory") != room {
			t.Errorf("starved, room %t: %v", room, err)
		}
	}
	for _, code := range []int{2, 4, 5} { // Go's runtime ends a program with these, for any reason
		for _, room := range []bool{true, false} {
			spare = func(uint64) bool { return room }
			fakeChild(t, "cat >/dev/null; exit "+strconv.Itoa(code))
			_, err := Compile(t.Context(), []byte("\x00asm\x01\x00\x00\x00"))
			if err == nil || !strings.Contains(err.Error(), "the compile stopped after ") {
				t.Errorf("exit %d, room %t: %v", code, room, err)
			}
		}
	}
	for says, lacks := range map[string]bool{
		"memory allocation of 9 bytes failed":                                      true,
		"fatal error: runtime: out of memory":                                      true,
		"fatal error: runtime: cannot allocate memory":                             true,
		"runtime/cgo: pthread_create failed: Resource temporarily unavailable":     true,
		"runtime: failed to create new OS thread (have 5 already; errno=11)":       true,
		"The global thread pool has not been initialized.: ThreadPoolBuildError {": true,
		"panic: oh": false,
	} {
		for _, room := range []bool{true, false} {
			asked := uint64(0)
			spare = func(n uint64) bool { asked = n; return room }
			fakeChild(t, "cat >/dev/null; echo '"+says+"' >&2; echo more >&2; exit 2")
			_, err := Compile(t.Context(), []byte("\x00asm\x01\x00\x00\x00"))
			want := lacks && !room
			if err == nil || errors.As(err, new(*fs.PathError)) != want || strings.Contains(err.Error(), "the 2 GiB of free memory that it may use. No bot is to blame") != want {
				t.Errorf("%s, room %t: %v", says, room, err)
			}
			if lacks && asked != Default.Memory {
				t.Errorf("%s: asked for %d bytes", says, asked)
			}
		}
	}
}

// On Linux, a real child short of memory, wherever that stops it: what it says
// is known for that, so without room on this computer the module isn't blamed.
// There is one exception: now and then a child short of memory crashes with
// SIGSEGV, in Go's garbage collector, and says nothing of memory. That can't be
// told from a crash over the module, and stays the module's.
func TestARealChildWithoutRoom(t *testing.T) {
	testtier.Push(t)
	if runtime.GOOS != "linux" || raceBuilt { // see TestACostlyModuleIsStoppedAtItsMemory
		t.Skip("needs the memory limit, and a child without -race")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// The child runs as it always does, but what it says is kept too.
	said := filepath.Join(t.TempDir(), "said")
	fakeChild(t, fmt.Sprintf("'%s' 2>'%s'; rc=$?; cat '%[2]s' >&2; [ $rc -gt 128 ] && kill -$((rc-128)) $$; exit $rc", self, said))
	defer func(was func(uint64) bool) { spare = was }(spare)
	room := false
	spare = func(uint64) bool { return room }
	wasm := example(t)
	cleared := 0
	for mb := uint64(40); mb <= 240; mb += 20 {
		for _, room = range []bool{false, true} {
			_, err := CompileWithin(t.Context(), wasm, Limits{Time: time.Minute, Memory: mb << 20, Threads: limits.CompileThreads, Compiled: limits.CompiledBytes})
			if err == nil {
				continue
			}
			text, readErr := os.ReadFile(said)
			if readErr != nil {
				t.Fatal(readErr)
			}
			isLocal := errors.As(err, new(*fs.PathError))
			crashed := strings.Contains(string(text), "SIGSEGV") || strings.Contains(err.Error(), "signal: segmentation fault")
			switch {
			case strings.Contains(err.Error(), "not a valid") || isLocal && room:
				t.Errorf("%d MiB, room %t: %v", mb, room, err)
			case isLocal:
				cleared++
			case !room && !(crashed && strings.Contains(err.Error(), "the compile stopped after ")):
				t.Errorf("%d MiB, without room, blamed: %v\n%s", mb, err, text)
			case !room:
				t.Logf("%d MiB: a crash that says nothing of memory: %v", mb, err)
			}
		}
	}
	if cleared < 2 {
		t.Errorf("cleared at %d limits", cleared)
	}
}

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
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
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

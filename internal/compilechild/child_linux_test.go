package compilechild

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A child dumps no core when it aborts, as a compile stopped at the memory
// limit does: where cores go to a program, the kernel would send it all.
// The child here, before it reads the module, is aborted from outside.
func TestTheChildDumpsNoCore(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self)
	cmd.Env = append(os.Environ(), env+"="+strconv.FormatUint(Default.Memory, 10), "GOTRACEBACK=crash")
	stdin, err := cmd.StdinPipe() // never written: the child waits reading it
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// A process that is not dumpable has the files in its /proc directory
	// owned by root: then it has made itself so. Give it 2 s.
	status := "/proc/" + strconv.Itoa(cmd.Process.Pid) + "/status"
	for began := time.Now(); time.Since(began) < 2*time.Second; time.Sleep(10 * time.Millisecond) {
		if info, err := os.Stat(status); err == nil && info.Sys().(*syscall.Stat_t).Uid == 0 {
			break
		}
	}
	cmd.Process.Signal(syscall.SIGABRT)
	cmd.Wait()
	ws := cmd.ProcessState.Sys().(syscall.WaitStatus)
	if !ws.Signaled() || ws.CoreDump() {
		t.Fatalf("the child ended %v, core dumped: %v", cmd.ProcessState, ws.CoreDump())
	}
}

// A parent killed outright takes its compile with it: the child is
// killed too, not left compiling.
func TestTheChildDiesWithItsParent(t *testing.T) {
	dir := t.TempDir()
	pidFile, child := filepath.Join(dir, "pid"), filepath.Join(dir, "child")
	if err := os.WriteFile(child, []byte("#!/bin/sh\necho $$ >'"+pidFile+"'\nexec sleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	parent := exec.Command(self)
	parent.Env = append(os.Environ(), parentEnv+"="+child)
	if err := parent.Start(); err != nil {
		t.Fatal(err)
	}
	pid := 0
	for began := time.Now(); pid == 0 && time.Since(began) < 10*time.Second; time.Sleep(10 * time.Millisecond) {
		if b, _ := os.ReadFile(pidFile); strings.HasSuffix(string(b), "\n") {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		}
	}
	if pid == 0 {
		parent.Process.Kill()
		parent.Wait()
		t.Fatal("the child never started")
	}
	parent.Process.Kill()
	parent.Wait()
	for began := time.Now(); time.Since(began) < 3*time.Second; time.Sleep(10 * time.Millisecond) {
		stat, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		_, rest, _ := strings.Cut(string(stat), ") ")
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) || strings.HasPrefix(rest, "Z") {
			return // gone, or dead and not yet reaped by whoever took it in
		}
	}
	syscall.Kill(pid, syscall.SIGKILL)
	t.Fatalf("the child %d outlived its killed parent", pid)
}

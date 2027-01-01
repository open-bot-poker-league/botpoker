package state

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/cachework"
	"github.com/open-bot-poker-league/botpoker/internal/sessiondb"
)

func TestRunLockSurvivesUntilProcessDeath(t *testing.T) {
	const childHome = "BOTPOKER_LOCK_TEST_CHILD_HOME"
	if home := os.Getenv(childHome); home != "" {
		if _, err := LockRun(home, false); err != nil {
			t.Fatal(err)
		}
		work, err := cachework.New(filepath.Join(home, "bots"))
		if err != nil {
			t.Fatal(err)
		}
		fmt.Println(work)
		// Do not release or clean up: the parent kills this process.
		_, _ = os.Stdin.Read(make([]byte, 1))
		return
	}
	home := t.TempDir()
	st, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	run, err := st.NewSession("fixture", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(home, "bots", ".fetch-123")
	if err := os.Mkdir(legacy, 0o700); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-72 * time.Hour)
	if err := os.Chtimes(legacy, old, old); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestRunLockSurvivesUntilProcessDeath$")
	cmd.Env = append(os.Environ(), childHome+"="+home)
	cmd.Stderr = os.Stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cmd.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waited := false
	t.Cleanup(func() {
		if !waited {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	ready := bufio.NewScanner(stdout)
	if !ready.Scan() || filepath.Dir(ready.Text()) != filepath.Join(home, "bots") {
		t.Fatalf("child did not report its work folder: %q, %v", ready.Text(), ready.Err())
	}
	work := ready.Text()
	if sessiondb.LeagueLocked(home) {
		t.Fatal("non-league work appeared to be league play")
	}
	if unlock, err := LockRun(home, true); !errors.Is(err, sessiondb.ErrLocked) {
		if unlock != nil {
			_ = unlock()
		}
		t.Fatalf("another process got the same home: %v", err)
	}
	if _, err := os.Stat(work); err != nil {
		t.Fatalf("live work touched: %v", err)
	}
	other, err := LockRun(t.TempDir(), false)
	if err != nil {
		t.Fatalf("different home blocked: %v", err)
	}
	if err := other(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	waited = true
	if err := cmd.Wait(); err == nil {
		t.Fatal("child exited normally")
	}
	unlock, err := LockRun(home, true)
	if err != nil {
		t.Fatalf("lock survived its process: %v", err)
	}
	defer unlock()
	if !sessiondb.LeagueLocked(home) {
		t.Fatal("league ownership not visible to status")
	}
	if _, err := os.Stat(work); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("fresh abandoned work not recovered: %v", err)
	}
	for _, dir := range []string{legacy, run.Dir} {
		if _, err := os.Stat(dir); err != nil {
			t.Fatalf("unowned folder touched: %v", err)
		}
	}
}

func TestRunLockRetriesFailedRemoval(t *testing.T) {
	home := t.TempDir()
	if _, err := Open(home); err != nil {
		t.Fatal(err)
	}
	claim := func(t *testing.T) {
		t.Helper()
		unlock, err := LockRun(home, false)
		if err != nil {
			t.Fatal(err)
		}
		if err := unlock(); err != nil {
			t.Fatal(err)
		}
	}
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires Unix permissions")
	}
	blocked, err := cachework.New(filepath.Join(home, "bots"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blocked, "partial"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(blocked, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(blocked, 0o700) })
	claim(t)
	if _, err := os.Stat(blocked); err != nil {
		t.Fatalf("fixture did not prevent removal: %v", err)
	}
	if err := os.Chmod(blocked, 0o700); err != nil {
		t.Fatal(err)
	}
	claim(t)
	if _, err := os.Stat(blocked); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("next run did not retry cleanup: %v", err)
	}
}

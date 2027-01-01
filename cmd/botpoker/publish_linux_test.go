package main

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/wasmgen"
)

// Ctrl-C while the bot compiles: the compile stops then, its process
// gone (it does not run to its end), and publish exits 130 without calling
// the bot broken or publishing it.
func TestPublishInterruptedCompiling(t *testing.T) {
	inChildren(t)
	p, _, env := setup(t)
	path := filepath.Join(t.TempDir(), "slow.wasm")
	os.WriteFile(path, wasmgen.SlowToCompile(), 0o644)
	done := make(chan struct{})
	defer close(done)
	children, sent := make(chan []int, 1), make(chan time.Time, 1)
	go func() {
		for {
			select {
			case <-done:
				return
			case <-time.After(20 * time.Millisecond):
			}
			if pids := compileChildren(); len(pids) > 0 {
				children <- pids
				sent <- time.Now()
				pressCtrlC()
				return
			}
		}
	}()
	code, out, errw := env.botpoker("publish", path, "--name", "Slow", "--version", "1.0.0")
	var took time.Duration // from the Ctrl-C to publish's end
	select {
	case at := <-sent:
		took = time.Since(at)
	default:
	}
	if code != exitInterrupted || errw != "botpoker publish: stopped by Ctrl-C\n" || p.posts != 0 || took > 10*time.Second {
		t.Fatalf("exit %d after %v, %d posts: %s%s", code, took, p.posts, out, errw)
	}
	select {
	case pids := <-children:
		for _, pid := range pids {
			if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
				t.Errorf("the compile's process %d is still there: %v", pid, err)
			}
		}
	default:
		t.Fatal("no compile was seen under way")
	}
}

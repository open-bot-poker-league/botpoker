package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/state"
	"github.com/open-bot-poker-league/botpoker/internal/testsqlite"
)

func TestRunLockCoversWorkingCommandsButNotHelp(t *testing.T) {
	home := t.TempDir()
	env := testEnv{state.HomeEnv: home}
	unlock, err := state.LockRun(home, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unlock() })
	for _, args := range [][]string{
		{"starter", "fixture.wasm"}, {"beginner", "fixture.wasm"}, {"table", "fixture.wasm"},
		{"league", "fixture.wasm", "--json"}, {"resume", "--json"}, {"abandon"},
		{"publish", "fixture.wasm", "--name", "Fixture", "--version", "1", "--json"},
	} {
		t.Run(args[0], func(t *testing.T) {
			t.Parallel()
			const busy = "another run is using this botpoker home"
			if code, out, stderr := env.botpoker(args...); code != exitUsage || !strings.Contains(stderr, busy) ||
				(args[len(args)-1] == "--json" && !strings.Contains(out, busy)) {
				t.Fatalf("exit %d, stdout %q, stderr %q", code, out, stderr)
			}
			if code, _, stderr := env.botpoker(args[0], "--help"); code != exitOK || strings.Contains(stderr, busy) {
				t.Fatalf("help: exit %d, stderr %q", code, stderr)
			}
		})
	}
	if code, _, stderr := env.botpoker("version"); code != exitOK || stderr != "" {
		t.Fatalf("version: exit %d, stderr %q", code, stderr)
	}
	if code, _, stderr := env.botpoker("status"); code != exitNetwork || !strings.Contains(stderr, "could not start a sign-in") {
		t.Fatalf("status: exit %d, stderr %q", code, stderr)
	}
	t.Cleanup(func() {
		if _, err := os.Stat(filepath.Join(home, "runs")); !os.IsNotExist(err) {
			t.Errorf("working command opened run state: %v", err)
		}
	})
}

// A command keeps others out of its home folder from its first word to its
// last, and no longer.
func TestRunLockIsHeldToTheEnd(t *testing.T) {
	t.Parallel()
	six := bots(t)["six"]
	_, starterHome, starterEnv := starterOf(t, six, 6)
	_, mine, tableHome, tableEnv := leagueOf(t, must(smallBot()))
	_, publishHome, publishEnv := setup(t)
	for _, c := range []struct {
		home string
		env  testEnv
		args []string
	}{
		{starterHome, starterEnv, []string{"starter", six, "--hands", "12"}},
		{tableHome, tableEnv, []string{"table", mine.wasm, "--data", mine.data, "--hands", "10"}},
		{publishHome, publishEnv, []string{"publish", six, "--name", "Six", "--version", "1.0.0"}},
	} {
		t.Run(c.args[0], func(t *testing.T) {
			t.Parallel()
			var mu sync.Mutex
			var said strings.Builder
			free := ""
			writes := 0
			w := writeFunc(func(b []byte) {
				mu.Lock()
				defer mu.Unlock()
				writes++
				said.Write(b)
				if free == "" && !testsqlite.Locked(t, c.home) {
					free = string(b)
				}
			})
			if code := run(c.env.getenv, c.args, w, w); code != exitOK || writes < 3 {
				t.Fatalf("exit %d, %d writes: %s", code, writes, said.String())
			}
			if free != "" {
				t.Errorf("another command could have run when it said %q", free)
			}
			if testsqlite.Locked(t, c.home) {
				t.Error("the home folder isn't given back")
			}
		})
	}
}

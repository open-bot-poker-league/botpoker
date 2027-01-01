package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/state"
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

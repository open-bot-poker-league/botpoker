package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/client"
	"github.com/open-bot-poker-league/botpoker/internal/compilechild"
	"github.com/open-bot-poker-league/botpoker/internal/config"
	"github.com/open-bot-poker-league/botpoker/internal/room"
	"github.com/open-bot-poker-league/botpoker/internal/session"
	"github.com/open-bot-poker-league/botpoker/internal/state"
	"github.com/open-bot-poker-league/botpoker/internal/testsqlite"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
)

// testDir is this process's folder for what its tests share: TestMain makes it
// and removes it.
var testDir string

// testHome is the botpoker folder every test gets unless it sets its own:
// a test that forgets to set BOTPOKER_HOME writes here, never into the
// coach's real ~/.botpoker.
var testHome string

func TestMain(m *testing.M) {
	clearBotpokerEnv()
	testsqlite.Unflushed()
	compileInChildren() // the children are this test binary, run again
	compileHere()
	client.MostTables, client.MostHands = 1000, 10_000_000 // some tests need a longer session than the league's
	dir, err := os.MkdirTemp("", "botpoker-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "no temporary folder for BOTPOKER_HOME:", err)
		os.Exit(1)
	}
	testDir, testHome = dir, filepath.Join(dir, "home")
	os.Setenv(state.HomeEnv, testHome)
	// Tests without their own server must not reach the league's own server.
	os.Setenv(config.ServerEnv, "http://127.0.0.1:0")
	retryAfter, uploadWaits = 10*time.Millisecond, nil // a test of these waits sets its own
	// The bots here use little, but may use 1 GiB each: the tables must not
	// wait for a computer with that much free. A test of the memory sets its own.
	freeMemory = func() (room.Memory, error) { return room.Memory{Free: 1 << 40, Total: 1 << 40}, nil }
	readDisk = testDisk
	code := testtier.Main(m)
	os.RemoveAll(dir)
	os.Exit(code)
}

// compileHere makes the tests compile each bot in this process, once across
// test processes and runs. A test about the compile child calls inChildren.
func compileHere() {
	arena.CacheCompiles(testtier.CompileCache())
	session.CompileWith(func(ctx context.Context, wasm []byte) (*arena.Program, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return arena.Compile(wasm)
	})
}

// inChildren makes botpoker compile bots as it does for a coach until t
// ends. t can't be parallel: every test shares this.
func inChildren(t *testing.T) {
	compileInChildren()
	t.Cleanup(compileHere)
}

// botpoker compiles a bot in a child process, within the child's limits.
func TestBotsCompileInAChild(t *testing.T) {
	wasm, err := os.ReadFile(bots(t)["six"])
	if err != nil {
		t.Fatal(err)
	}
	inChildren(t)
	if _, err := session.Compile(t.Context(), wasm); err != nil {
		t.Fatal(err)
	}
	inChildren(t) // forgets the bot
	defer func(d compilechild.Limits) { compilechild.Default = d }(compilechild.Default)
	compilechild.Default.Time = time.Millisecond
	if _, err := session.Compile(t.Context(), wasm); err == nil || !strings.Contains(err.Error(), "took longer than 0.001 s") {
		t.Errorf("with 1 ms to compile in: %v", err)
	}
}

// clearBotpokerEnv unsets every BOTPOKER_ variable the tests were started
// with: the coach's shell may set them (a token, a home, a server), and
// botpoker run in a test, or as a child of one, would take them over the
// test's own. A test that wants one sets it in its testEnv.
func clearBotpokerEnv() {
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); strings.HasPrefix(k, "BOTPOKER_") {
			os.Unsetenv(k)
		}
	}
}

// No BOTPOKER_ variable of the shell the tests ran in reaches them, but
// TestMain's home and loopback server.
func TestNoBotpokerVariableOfTheShell(t *testing.T) {
	for _, kv := range os.Environ() {
		k, v, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "BOTPOKER_") && !(k == state.HomeEnv && v == testHome) && !(k == config.ServerEnv && v == "http://127.0.0.1:0") {
			t.Errorf("%s is set", k)
		}
	}
}

func TestATestThatSetsNoHomeWritesToTheTestHome(t *testing.T) {
	if code, out, errw := botpoker("config", "set", "server", "http://127.0.0.1:0"); code != 0 {
		t.Fatalf("config set: %d %q %q", code, out, errw)
	}
	if _, err := os.Stat(config.Path(testHome)); err != nil {
		t.Fatalf("config not in the test home %s: %v", testHome, err)
	}
	os.Remove(config.Path(testHome))
	if code, out, errw := (testEnv{}).botpoker("config", "set", "server", "http://127.0.0.1:0"); code != 0 {
		t.Fatalf("config set with a testEnv: %d %q %q", code, out, errw)
	}
	if _, err := os.Stat(config.Path(testHome)); err != nil {
		t.Fatalf("a testEnv without a home: config not in the test home %s: %v", testHome, err)
	}
	if _, out, _ := (testEnv{}).botpoker("config"); !strings.Contains(out, "server  http://127.0.0.1:0  (env BOTPOKER_SERVER)") {
		t.Fatalf("a testEnv without a server is not on TestMain's loopback:\n%s", out)
	}
}

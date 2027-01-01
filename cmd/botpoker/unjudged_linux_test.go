package main

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/config"
	"github.com/open-bot-poker-league/botpoker/internal/state"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
	"github.com/open-bot-poker-league/botpoker/internal/wasmtime"
)

// helperRoom, set, is how many MiB of memory each bot's process may take
// beyond what it holds as it starts.
const helperRoom = "BOTPOKER_TEST_HELPER_ROOM"

func init() {
	mb, err := strconv.ParseUint(os.Getenv(helperRoom), 10, 32)
	if err != nil || os.Getenv("OBPL_BOT_HELPER") == "" {
		return
	}
	status, err := os.ReadFile("/proc/self/status")
	if err != nil {
		panic(err)
	}
	_, rest, _ := strings.Cut(string(status), "VmData:")
	kb, err := strconv.ParseUint(strings.Fields(rest + " none")[0], 10, 64)
	if err != nil {
		panic(err)
	}
	n := kb<<10 + mb<<20
	if err := syscall.Setrlimit(syscall.RLIMIT_DATA, &syscall.Rlimit{Cur: n, Max: n}); err != nil {
		panic(err)
	}
}

// A bot that this computer lacks the memory for, as it is checked before
// play, is named once, and isn't blamed: one of the coach's own at a table or
// in a league session, and one drawn from the pool.
// (The waits before each try take over 30 s, so this is the push tier's.)
func TestABotThatCannotBeJudgedIsNamed(t *testing.T) {
	testtier.Push(t)
	mod, err := wasmtime.Wat2Wasm(`(module (memory (export "memory") 2)
		(func (export "_initialize"))
		(func (export "bot_abi") (result i32) (i32.const 2))
		(func (export "bot_buffer") (result i32) (i32.const 0))
		(func (export "bot_start") (result i64)
			(if (i32.eq (memory.grow (i32.const 12000)) (i32.const -1)) (then unreachable)) (i64.const 0))
		(func (export "bot_act") (param i32) (result i64) (i64.const 0)))`)
	if err != nil {
		t.Fatal(err)
	}
	hungry := filepath.Join(t.TempDir(), "hungry.wasm")
	if err := os.WriteFile(hungry, mod, 0o600); err != nil {
		t.Fatal(err)
	}
	good := versions(t, 1)

	league, _, _, inLeague := leagueSetup(t)
	mine := league.addAs(t, "c", "hungry", hungry)
	five := &leagueServer{bots: map[string]leagueBot{}, acc: newAccounts()}
	srv := httptest.NewServer(five)
	t.Cleanup(srv.Close)
	five.acc.base = srv.URL
	five.add(t, "hungry", hungry)
	for _, name := range []string{"a", "b", "c", "d"} {
		five.add(t, name, bots(t)["six"])
	}
	home := func() string { return filepath.Join(t.TempDir(), "home") }

	t.Setenv(helperRoom, "500")
	var wg sync.WaitGroup
	for _, c := range []struct {
		name string
		env  testEnv
		args []string
		bot  string
	}{
		{"your bot at a table", testEnv{state.HomeEnv: home()}, append([]string{"table", hungry}, good...), "hungry ("},
		{"your bot in the league", inLeague, []string{"league", mine.wasm, "--data", mine.data}, "hungry 1.0.0 ("},
		{"a drawn bot", testEnv{state.HomeEnv: home(), config.ServerEnv: srv.URL}, append([]string{"table"}, good...), "hungry 1.0.0 ("},
	} {
		wg.Go(func() {
			code, _, errw := c.env.botpoker(c.args...)
			before, _, found := strings.Cut(errw, ": it stopped, but this computer doesn't have the memory the bot may use")
			line := before[strings.LastIndex(before, "\n")+1:]
			if code != exitLocal || !found || !strings.HasPrefix(line, "botpoker "+c.args[0]+": "+c.bot) || strings.Count(line, "hungry") != 1 {
				t.Errorf("%s: exit %d: %s", c.name, code, errw)
			}
		})
	}
	wg.Wait()
	if league.issued != 0 {
		t.Errorf("%d sessions asked for", league.issued)
	}
}

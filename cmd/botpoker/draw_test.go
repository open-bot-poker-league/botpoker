package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/client"
	"github.com/open-bot-poker-league/botpoker/internal/limits"
	"github.com/open-bot-poker-league/botpoker/internal/pooldraw"
	"github.com/open-bot-poker-league/botpoker/internal/report"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
)

// leaveFor is what a table never draws for challenger (see
// pooldraw.Leave).
func leaveFor(pool []client.Entry, challenger client.Entry) map[string]bool {
	return pooldraw.Leave(drawn(pool), drawBot(challenger))
}

// junkBots puts n bots on the server whose wasm is not a module: published
// bots that would not load here.
func (s *leagueServer) junkBots(t *testing.T, n int) []leagueBot {
	t.Helper()
	junk := filepath.Join(t.TempDir(), "junk.wasm")
	os.WriteFile(junk, []byte("not a module"), 0o644)
	var out []leagueBot
	for i := range n {
		out = append(out, s.add(t, fmt.Sprint("junk", i+1), junk))
	}
	return out
}

// unsafe is text that moves a terminal: an OSC 52 clipboard write, a
// line erase, a carriage return and a right-to-left override.
const unsafe = "\x1b]52;c;aGk=\a\x1b[2K\r\u202e"

// unsafeJunkBots is junkBots for pool bots published before labels were
// checked: name, version and coach hold unsafe, and so do the module's
// import names, which the loader's refusal quotes.
func (s *leagueServer) unsafeJunkBots(t *testing.T, n int) []leagueBot {
	t.Helper()
	wasm := filepath.Join(t.TempDir(), "unsafe.wasm")
	os.WriteFile(wasm, importing(unsafe), 0o644)
	var out []leagueBot
	for i := range n {
		b := s.addBy(t, fmt.Sprint("junk", i+1, unsafe), fmt.Sprint("coach", i+1, unsafe), wasm, false)
		b.entry.Version = "1" + unsafe
		s.mu.Lock()
		s.bots[b.entry.Fingerprint] = b
		s.mu.Unlock()
		out = append(out, b)
	}
	return out
}

// importing is a WebAssembly module that imports one function, named name
// in module name.
func importing(name string) []byte {
	uleb := func(n int) (b []byte) {
		for ; n >= 0x80; n >>= 7 {
			b = append(b, byte(n)|0x80)
		}
		return append(b, byte(n))
	}
	str := func(s string) []byte { return append(uleb(len(s)), s...) }
	section := func(id byte, body []byte) []byte { return append(append([]byte{id}, uleb(len(body))...), body...) }
	imports := append(append(append([]byte{1}, str(name)...), str(name)...), 0x00, 0x00) // one: a function of type 0
	m := []byte("\x00asm\x01\x00\x00\x00")
	m = append(m, section(1, []byte{1, 0x60, 0, 0})...) // type 0: () -> ()
	return append(m, section(2, imports)...)
}

// A pool bot that would not load here is named, and why, wherever botpoker
// says so: a table's skip, a league table's sit-out and the error when too
// few load. Its label and the loader's reason are printed escaped, never
// raw; results.json keeps the labels as the server has them.
func TestUnloadableBotsAreNamedEscaped(t *testing.T) {
	testtier.Push(t)
	t.Parallel()
	clean := func(t *testing.T, what, s string, reason bool) {
		t.Helper()
		for _, raw := range []string{"\x1b", "\a", "\r", "\u202e"} {
			if strings.Contains(s, raw) {
				t.Errorf("%s holds %q raw:\n%q", what, raw, s)
			}
		}
		if !strings.Contains(s, `junk1\x1b]52`) || reason && !strings.Contains(s, `the module imports \x1b]52;c;aGk=\x07\x1b[2K`) {
			t.Errorf("%s does not name the bot, or why, escaped:\n%s", what, s)
		}
	}
	t.Run("table skips it", func(t *testing.T) {
		t.Parallel()
		s, mine, _, env := leagueSetup(t)
		bad := s.unsafeJunkBots(t, 1)[0]
		code, out, errw := env.botpoker("table", mine.wasm, "--data", mine.data, "--hands", "50", "--json", "--seed", fmt.Sprint(s.offering(mine, bad)))
		var r report.Results
		if err := json.Unmarshal([]byte(out), &r); code != exitOK || err != nil || len(r.Skipped) != 1 {
			t.Fatalf("exit %d, %v: %s", code, err, errw)
		}
		if k := r.Skipped[0]; k.Name != bad.entry.Name || k.Version != bad.entry.Version || k.Coach != bad.entry.Coach {
			t.Errorf("results.json changed the labels: %+v", k)
		}
		runLog, _ := os.ReadFile(r.LogPath)
		clean(t, "run.log", string(runLog), true)
		clean(t, "stderr", errw+string(runLog), true)
	})
	t.Run("league sits it out", func(t *testing.T) {
		t.Parallel()
		s, mine, _, env := leagueSetup(t)
		s.tables = 1
		bad := s.unsafeJunkBots(t, 1)[0]
		s.defenders = []string{bad.entry.Fingerprint}
		for fp := range s.bots {
			if len(s.defenders) < 5 && fp != bad.entry.Fingerprint && fp != mine.entry.Fingerprint {
				s.defenders = append(s.defenders, fp)
			}
		}
		code, _, errw := leagueRun(t, env, mine.wasm, "--data", mine.data)
		if code != exitOK || !strings.Contains(errw, ": sits out: it would not load here: ") {
			t.Fatalf("exit %d: %s", code, errw)
		}
		clean(t, "the run log", errw, true)
	})
	t.Run("too few load", func(t *testing.T) {
		t.Parallel()
		s, mine, _, env := leagueSetup(t)
		for fp := range s.bots { // leave the coach's bot and four Perches
			if fp != mine.entry.Fingerprint && len(s.bots) > 5 {
				delete(s.bots, fp)
			}
		}
		s.unsafeJunkBots(t, 3)
		code, _, errw := env.botpoker("table", mine.wasm, "--data", mine.data, "--hands", "50")
		if code != exitNetwork || !strings.Contains(errw, "3 bots would not load here") {
			t.Fatalf("exit %d: %s", code, errw)
		}
		clean(t, "the error", errw, false) // the error lists the bots; their reasons are in the run log
	})
}

// draw is the five bots pickDefenders seats from pool when every bot loads.
func draw(pool []client.Entry, challenger client.Entry, seed uint64) ([]client.Entry, error) {
	var got []client.Entry
	_, err := pickDefenders(context.Background(), pool, leaveFor(pool, challenger), limits.TableDefenders, seed, "a league table", func(e client.Entry) (string, error) {
		got = append(got, e)
		return "", nil
	})
	return got, err
}

func poolOf(n int) []client.Entry {
	var pool []client.Entry
	for i := 0; i < n; i++ {
		pool = append(pool, client.Entry{Fingerprint: fmt.Sprintf("%064x", i), Name: fmt.Sprint("bot", i), Coach: fmt.Sprint("coach", i)})
	}
	return pool
}

func TestPickDefendersNeverPicksTheChallengerOrOneBotTwice(t *testing.T) {
	pool := poolOf(7)
	for seed := uint64(0); seed < 200; seed++ {
		got, err := draw(pool, pool[3], seed)
		if err != nil || len(got) != limits.TableDefenders {
			t.Fatalf("seed %d: %d bots, %v", seed, len(got), err)
		}
		seen := map[string]bool{}
		for _, e := range got {
			if e.Fingerprint == pool[3].Fingerprint || seen[e.Fingerprint] {
				t.Fatalf("seed %d: picked %v", seed, got)
			}
			seen[e.Fingerprint] = true
		}
	}
}

func TestPickDefendersIsTheSameForASeedAndVariesAcrossSeeds(t *testing.T) {
	pool := poolOf(20)
	a, _ := draw(pool, pool[0], 42)
	b, _ := draw(pool, pool[0], 42)
	if fmt.Sprint(a) != fmt.Sprint(b) {
		t.Fatal("one seed drew two tables")
	}
	differ := false
	for seed := uint64(1); seed < 20 && !differ; seed++ {
		c, _ := draw(pool, pool[0], seed)
		differ = fmt.Sprint(a) != fmt.Sprint(c)
	}
	if !differ {
		t.Fatal("twenty seeds drew one table")
	}
	if pool[1].Name != "bot1" {
		t.Fatal("picking reordered the pool")
	}
}

func TestPickDefendersNeedsFiveOtherBots(t *testing.T) {
	pool := poolOf(5)
	if _, err := draw(pool, pool[0], 1); err == nil {
		t.Fatal("seated a table from four other bots")
	}
	if got, err := draw(pool, client.Entry{}, 1); err != nil || len(got) != 5 {
		t.Fatalf("%v, %v", got, err)
	}
}

func TestPickDefendersIgnoresThePoolsOrder(t *testing.T) {
	pool := poolOf(9)
	var reversed []client.Entry
	for i := len(pool) - 1; i >= 0; i-- {
		reversed = append(reversed, pool[i])
	}
	a, _ := draw(pool, pool[0], 7)
	b, _ := draw(reversed, pool[0], 7)
	for i := range a {
		if a[i].Fingerprint != b[i].Fingerprint {
			t.Fatalf("listing order changed the draw: %v vs %v", a, b)
		}
	}
}

// Bots that would not seat are passed over, in the draw's order, and the
// draw goes on to the next; the same seed passes over the same bots.
func TestPickDefendersSkipsBotsThatDoNotSeat(t *testing.T) {
	pool := poolOf(9)
	bad := map[string]bool{pool[2].Fingerprint: true, pool[5].Fingerprint: true}
	pick := func(seed uint64) ([]string, []report.Skip, error) {
		var seated []string
		skipped, err := pickDefenders(context.Background(), pool, leaveFor(pool, pool[0]), limits.TableDefenders, seed, "a league table", func(e client.Entry) (string, error) {
			if bad[e.Fingerprint] {
				return "broken", nil
			}
			seated = append(seated, e.Fingerprint)
			return "", nil
		})
		return seated, skipped, err
	}
	for seed := uint64(1); seed < 50; seed++ {
		seated, skipped, err := pick(seed)
		if err != nil || len(seated) != limits.TableDefenders {
			t.Fatalf("seed %d: %d seated, %v", seed, len(seated), err)
		}
		for _, fp := range seated {
			if bad[fp] {
				t.Fatalf("seed %d seated a bot that does not seat", seed)
			}
		}
		for _, s := range skipped {
			if !bad[s.Fingerprint] || s.Reason != "broken" {
				t.Fatalf("seed %d: skipped %+v", seed, skipped)
			}
		}
		again, skippedAgain, _ := pick(seed)
		if fmt.Sprint(again, skippedAgain) != fmt.Sprint(seated, skipped) {
			t.Fatalf("seed %d drew two ways", seed)
		}
	}
	// Four that seat are too few: an error, after offering every bot.
	bad[pool[1].Fingerprint], bad[pool[3].Fingerprint] = true, true
	if _, skipped, err := pick(1); err == nil || len(skipped) != 4 || !strings.Contains(err.Error(), "4 bots would not load here") {
		t.Fatalf("%d skipped, %v", len(skipped), err)
	}
	// Ctrl-C while the last bot that could fill the table fails its check:
	// the draw stops with ctx's error, not "too few load".
	ctx, cancel := context.WithCancel(context.Background())
	offered := 0
	_, err := pickDefenders(ctx, pool, leaveFor(pool, pool[0]), limits.TableDefenders, 1, "a league table", func(e client.Entry) (string, error) {
		if offered++; offered == len(pool)-1 {
			cancel()
		}
		if bad[e.Fingerprint] {
			return "broken", nil
		}
		return "", nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled on the last check: %v", err)
	}
	// Cancelled before the draw: no bot is offered.
	_, err = pickDefenders(ctx, pool, leaveFor(pool, pool[0]), limits.TableDefenders, 1, "a league table", func(client.Entry) (string, error) {
		t.Fatal("offered a bot after Ctrl-C")
		return "", nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled before the draw: %v", err)
	}
	// An error from seat stops the draw.
	stop := errors.New("unreachable")
	if _, err := pickDefenders(context.Background(), pool, leaveFor(pool, pool[0]), limits.TableDefenders, 1, "a league table", func(client.Entry) (string, error) { return "", stop }); !errors.Is(err, stop) {
		t.Fatalf("%v", err)
	}
}

// compileChildren is the processes this one started to compile a module.
func compileChildren() []int {
	self, err := os.Executable()
	if err != nil {
		return nil
	}
	var pids []int
	dirs, _ := os.ReadDir("/proc")
	for _, d := range dirs {
		pid, err := strconv.Atoi(d.Name())
		if err != nil {
			continue
		}
		stat, _ := os.ReadFile(filepath.Join("/proc", d.Name(), "stat"))
		_, rest, _ := strings.Cut(string(stat), ") ") // after the command's name, which may hold spaces
		f := strings.Fields(rest)
		// The child is this binary run with no arguments. Not its environ:
		// the child makes itself not dumpable, which makes that unreadable.
		cmdline, _ := os.ReadFile(filepath.Join("/proc", d.Name(), "cmdline"))
		if len(f) > 1 && f[1] == strconv.Itoa(os.Getpid()) && string(cmdline) == self+"\x00" {
			pids = append(pids, pid)
		}
	}
	return pids
}

func TestPickDefendersReservesCoachesOnlyAfterSeating(t *testing.T) {
	pool := poolOf(8)
	pool[1].Coach = pool[0].Coach // another bot of the challenger
	pool[3].Coach = pool[2].Coach // an alternative when bot 2 fails to load
	pool[6].Coach, pool[7].Coach = limits.TeamCoach, limits.TeamCoach
	for seed := uint64(1); seed <= 50; seed++ {
		seated := map[string]int{}
		skipped, err := pickDefenders(t.Context(), pool, leaveFor(pool, pool[0]), limits.TableDefenders, seed, "a league table", func(e client.Entry) (string, error) {
			if e.Coach == pool[0].Coach || (e.Coach != limits.TeamCoach && seated[e.Coach] != 0) {
				t.Fatalf("seed %d: offered ineligible bot %s of %s", seed, e.Name, e.Coach)
			}
			if e.Fingerprint == pool[2].Fingerprint {
				return "does not load", nil
			}
			seated[e.Coach]++
			return "", nil
		})
		if err != nil || seated[pool[3].Coach] != 1 || seated[limits.TeamCoach] != 2 || len(seated) != 4 || len(skipped) > 1 {
			t.Fatalf("seed %d: seated %v, skipped %v: %v", seed, seated, skipped, err)
		}
	}
}

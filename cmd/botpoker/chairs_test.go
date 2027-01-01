package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/config"
	"github.com/open-bot-poker-league/botpoker/internal/report"
	"github.com/open-bot-poker-league/botpoker/internal/state"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
)

// chairsSeen checks what the chairs guest wrote at each table of a run:
// at every hand, each chair's fingerprint as results.json seats it.
func chairsSeen(t *testing.T, r report.Results) {
	t.Helper()
	if len(r.Tables) == 0 {
		t.Fatalf("no tables: %+v", r)
	}
	for _, tb := range r.Tables {
		if len(tb.Bots) != 6 || !slices.Contains(tb.Bots, r.Challenger) {
			t.Fatalf("table %d seats %v", tb.Table, tb.Bots)
		}
		name := "output-table" + fmt.Sprint(tb.Table) + ".txt"
		b, err := os.ReadFile(filepath.Join(filepath.Dir(r.ResultsPath), name))
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
		if len(lines) == 0 || lines[0] == "" {
			t.Fatalf("%s is empty", name)
		}
		for _, line := range lines {
			_, chairs, _ := strings.Cut(line, ": ")
			if !slices.Equal(strings.Fields(chairs), tb.Bots) {
				t.Fatalf("%s: %q, want the chairs %v", name, line, tb.Bots)
			}
		}
	}
}

// A bot can tell its opponents apart by fingerprint in every kind of
// run: each chair's State names the bot results.json seats there.
func TestEveryRunNamesTheBotInEachChair(t *testing.T) {
	t.Parallel()
	chairs := bots(t)["chairs"]
	t.Run("table", func(t *testing.T) {
		t.Parallel()
		s, _, _, _ := leagueSetup(t)
		env := testEnv{state.HomeEnv: filepath.Join(t.TempDir(), "home"), config.ServerEnv: s.acc.base}
		code, out, errw := env.botpoker("table", chairs, "--hands", "20", "--seed", "7", "--json")
		var r report.Results
		if code != exitOK || json.Unmarshal([]byte(out), &r) != nil {
			t.Fatalf("%d\n%s\n%s", code, out, errw)
		}
		for _, fp := range r.Tables[0].Bots {
			if fp == r.Challenger {
				continue
			}
			if _, ok := s.bots[fp]; !ok {
				t.Errorf("%s is not in the pool", fp)
			}
		}
		chairsSeen(t, r)
	})
	t.Run("league", func(t *testing.T) {
		t.Parallel()
		s, _, _, env := leagueSetup(t)
		mine := s.addAs(t, "c", "chairs", chairs)
		code, r, errw := leagueRun(t, env, mine.wasm, "--data", mine.data)
		if code != exitOK || r.Challenger != mine.entry.Fingerprint {
			t.Fatalf("exit %d, challenger %s: %s", code, r.Challenger, errw)
		}
		sess := s.issuedSession(t)
		for i, tk := range sess.Tables {
			if !slices.Equal(r.Tables[i].Bots, tk.Seats) {
				t.Fatalf("table %d: %v, issued %v", tk.N, r.Tables[i].Bots, tk.Seats)
			}
		}
		chairsSeen(t, r)
	})
	t.Run("starter", func(t *testing.T) {
		t.Parallel()
		testtier.Push(t)
		p, _, env := starterSetup(t, 6)
		code, out, errw := env.botpoker("starter", chairs, "--hands", "30", "--seed", "3", "--json")
		var r report.Results
		if code != exitOK || json.Unmarshal([]byte(out), &r) != nil {
			t.Fatalf("%d\n%s\n%s", code, out, errw)
		}
		pool := map[string]bool{}
		for _, e := range p.entries {
			pool[e.Fingerprint] = true
		}
		for _, tb := range r.Tables {
			for _, fp := range tb.Bots {
				if fp == r.Challenger {
					continue
				}
				if !pool[fp] {
					t.Errorf("table %d: %s is not a Starter Bot", tb.Table, fp)
				}
			}
		}
		chairsSeen(t, r)
	})
}

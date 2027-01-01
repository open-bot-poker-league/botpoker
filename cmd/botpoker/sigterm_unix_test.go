//go:build unix

package main

import (
	"encoding/json"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/report"
)

// A computer that shuts down sends SIGTERM: league and resume stop as at
// Ctrl-C, with what they played saved.
func TestLeagueStopsAtSIGTERM(t *testing.T) {
	// So that a command that misses the signal fails here, and doesn't end
	// the tests.
	spare := make(chan os.Signal, 1)
	signal.Notify(spare, syscall.SIGTERM)
	defer signal.Stop(spare)
	s, mine, _, env := leagueOf(t, bots(t)["illegal"]) // its first move is logged at once
	s.tables, s.hands = 1, 6000
	for _, args := range [][]string{{"league", mine.wasm, "--data", mine.data}, {"resume"}} {
		t.Run(args[0], func(t *testing.T) {
			var out, errw strings.Builder
			var once sync.Once
			log := writeFunc(func(b []byte) {
				errw.Write(b)
				if strings.HasPrefix(string(b), "table ") && strings.Contains(string(b), ", hand ") {
					once.Do(func() { syscall.Kill(os.Getpid(), syscall.SIGTERM) })
				}
			})
			code := run(env.getenv, append(args, "--json"), &out, log)
			var open answer
			if err := json.Unmarshal([]byte(out.String()), &open); err != nil || code != exitInterrupted {
				t.Fatalf("exit %d, %v: %s%s", code, err, out.String(), errw.String())
			}
			r, err := report.Read(open.ResultsPath)
			if err != nil || r.Stopped != "cancelled" || len(r.Tables) != 1 || r.Tables[0].Saved < 1 || r.Tables[0].Saved >= 6000 {
				t.Errorf("%v, stopped %q, tables %+v", err, r.Stopped, r.Tables)
			}
		})
	}
}

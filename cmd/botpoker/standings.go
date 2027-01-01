package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"text/tabwriter"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/botlabel"
	"github.com/open-bot-poker-league/botpoker/internal/ranking"
	"github.com/open-bot-poker-league/botpoker/internal/state"
)

var standingsCmd = command{"standings", "[--server URL] [--json]",
	"show the league’s public coach leaderboard", standings}

const standingsUsage = `usage: botpoker standings [--server URL] [--json]

Shows the public coach leaderboard, sorted by bb/100 over each coach's
last 25 league sessions. Shows both bb/100 and Finish Points; no sign-in
needed. --json prints the server's response unchanged.`

func standings(getenv func(string) string, args []string, stdout, stderr io.Writer, u *update) int {
	flags, server, asJSON := serverFlags("standings", true)
	if code, ok := parseNone("standings", standingsUsage, flags, args, stdout, stderr); !ok {
		return code
	}
	fail := func(code int, err error) int {
		fmt.Fprintln(stderr, "botpoker standings:", err)
		return code
	}
	home, err := state.Home(getenv)
	if err != nil {
		return fail(exitLocal, err)
	}
	cfg, err := loadConfig(home, stderr)
	if err != nil {
		return fail(local(err, exitUsage), err)
	}
	base := cfg.ServerURL(*server, getenv)
	c, err := u.client(base.Value)
	if err != nil {
		return fail(exitUsage, fmt.Errorf("%v (the server comes from %s)", err, base.From))
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ans, raw, err := c.Standings(ctx)
	if err != nil {
		return fail(fetchExit(ctx, err, err))
	}
	raw = botlabel.EscapeJSON(raw)
	if !*asJSON {
		raw = standingsTable(ans, time.Now())
	}
	if _, err := stdout.Write(raw); err != nil {
		return fail(exitLocal, err)
	}
	return exitOK
}

func standingsTable(ans ranking.Answer, now time.Time) []byte {
	var out bytes.Buffer
	fmt.Fprintln(&out, "Coaches · bb/100 · last 25 sessions")
	if old := ranking.OldScores(ans.OldFrom, now); old != "" {
		fmt.Fprintln(&out, old)
	}
	if len(ans.Rows) == 0 {
		fmt.Fprintln(&out, "No standings for this view yet.")
		return out.Bytes()
	}
	w := tabwriter.NewWriter(&out, 0, 2, 2, ' ', 0)
	fmt.Fprintln(w, "Rank\tCoach\tbb/100\tFinish Points\tHands\tSessions")
	for _, r := range ans.Rows {
		rate := fmt.Sprintf("%+.1f", r.BB100)
		if x := r.PlusMinus(); x != "" {
			rate += " ± " + x
		}
		fmt.Fprintf(w, "%d\t%s\t%s\t%.2f\t%d\t%d\n", r.Rank, botlabel.Show(r.Coach), rate, r.FinishPoints, r.Hands, r.Sessions)
	}
	w.Flush()
	return out.Bytes()
}

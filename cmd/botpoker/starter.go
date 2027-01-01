package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/botlabel"
	"github.com/open-bot-poker-league/botpoker/internal/client"
	"github.com/open-bot-poker-league/botpoker/internal/config"
	"github.com/open-bot-poker-league/botpoker/internal/fingerprint"
	"github.com/open-bot-poker-league/botpoker/internal/play"
	"github.com/open-bot-poker-league/botpoker/internal/report"
	"github.com/open-bot-poker-league/botpoker/internal/state"
)

var starterCmd = command{"starter", "mybot.wasm [--data dir] [--hands N]",
	"play your bot against the Starter Bots, on this computer", starter}

const starterUsage = `usage: botpoker starter mybot.wasm [--data dir] [--hands N] [--seed S] [--server URL] [--json]

Plays your bot against the server's five or six Starter Bots, on this
computer, privately: nothing about your bot leaves it. It asks the server
which bots are the Starter Bots every run; each one's files are downloaded
the first time and kept in the botpoker folder after that.

It plays six tables at once, splitting the hands as evenly as they divide.
With five Starter Bots, your bot faces all five at each table. With six,
each table leaves out a different one. If your bot is itself one of the
six, it plays the other five at one table. If it is one of the five, there
are not enough opponents: change it first, or play another bot.
The run log on stdout says who sits where, how your bot is doing every
1,000 hands and each problem the moment it happens, then a summary and
where the files are, in a new folder under runs/: report.html (a page to
click through), summary.md (the same for an agent), session.sqlite (every
hand), results.json and run.log. Your bot writes to output-tableN.txt
in that folder. With --json, stdout is the results.json object
instead, and the run log goes to stderr.

The same --seed deals the same cards and seats the same listed positions
at the same chairs: run two versions of your bot with one seed to compare
them.

Exit codes: 0 played; 1 your bot failed (it stopped, or could not be
seated); 2 usage; 3 the server could not be reached or its Starter Bots
could not be played; 4 this computer: a file could not be read or written,
or a bot stopped and it could not be shown whose fault that was;
130 stopped by Ctrl-C (what it played is written, and results.json says so).`

// defaultHands is how many hands a run plays without --hands.
const defaultHands = 10000

func starter(getenv func(string) string, args []string, stdout, stderr io.Writer, u *update) int {
	flags := flag.NewFlagSet("starter", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	data := flags.String("data", "", "your bot's data folder")
	hands := flags.Int("hands", defaultHands, "hands to play, split between the tables")
	seed := flags.Uint64("seed", 0, "the deal's seed (0: a random one)")
	server := flags.String("server", "", "the server's address")
	asJSON := flags.Bool("json", false, "print the results.json object instead of the summary")
	wasm, err := parse(flags, args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(stdout, starterUsage)
		return exitOK
	}
	if err == nil && *hands < play.Seats {
		err = fmt.Errorf("--hands %d: give at least %d", *hands, play.Seats)
	}
	if err != nil {
		fmt.Fprintf(stderr, "botpoker starter: %v\n\n%s\n", err, starterUsage)
		return exitUsage
	}
	// log is the run log: on stdout, or on stderr when stdout is JSON; once
	// the run's folder is made, run.log too.
	stderr = &lockedWriter{w: stderr}
	var log io.Writer = stdout
	if *asJSON {
		log = stderr
	}
	fail := func(code int, err error) int {
		fmt.Fprintln(stderr, "botpoker starter:", err)
		return code
	}

	home, unlock, code, err := beginRun(getenv, false)
	if err != nil {
		return fail(code, err)
	}
	defer unlock()
	cfg, err := loadConfig(home, stderr)
	if err != nil {
		return fail(local(err, exitUsage), err)
	}
	base := cfg.ServerURL(*server, getenv)
	c, err := u.client(base.Value)
	if err != nil {
		return fail(exitUsage, fmt.Errorf("%v (the server comes from %s)", err, base.From))
	}
	if wasm, err = filepath.Abs(wasm); err != nil {
		return fail(exitLocal, err)
	}
	if *data != "" {
		if *data, err = filepath.Abs(*data); err != nil {
			return fail(exitLocal, err)
		}
	}
	me, err := fingerprint.Dir(wasm, *data)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, fingerprint.ErrNotFolder) || errors.Is(err, fingerprint.ErrNotFile) {
		return fail(exitUsage, err)
	}
	if err != nil {
		return fail(local(err, exitBot), err)
	}
	st, err := state.Open(home)
	if err != nil {
		return fail(exitLocal, err)
	}

	ctx, stop := interrupts(stderr, false)
	defer stop()
	fish, code, err := starterBots(ctx, c, st, me.Hex, log)
	if err != nil {
		if errors.Is(err, client.ErrUnreachable) {
			err = fmt.Errorf("%v\nIs the server at %s running? It comes from %s; set it with --server, %s or botpoker config set server URL",
				err, c.Base(), base.From, config.ServerEnv)
		}
		return fail(code, err)
	}

	started := time.Now()
	run, err := st.NewRun(state.Beginner, started)
	if err != nil {
		return fail(exitLocal, err)
	}
	logFile, err := os.Create(run.Log)
	if err != nil {
		return fail(exitLocal, err)
	}
	defer logFile.Close()
	log = io.MultiWriter(log, logFile)

	challenger := play.Seat{Label: strings.TrimSuffix(filepath.Base(wasm), ".wasm"), Fingerprint: me.Hex, WasmPath: wasm, DataDir: *data, Own: true}
	against := "the six Starter Bots"
	tableCount := play.Seats
	if len(fish) == play.Seats-1 {
		against = "the five Starter Bots"
	}
	if i := slices.IndexFunc(fish, func(f play.Seat) bool { return f.Fingerprint == me.Hex }); i >= 0 {
		fmt.Fprintf(log, "starter  your bot is the Starter Bot %s: it plays the other five, at one table\n", botlabel.Show(fish[i].Label))
		fish = slices.Delete(fish, i, i+1)
		against = "the other five Starter Bots"
		tableCount = 1
	}
	tables := tablesOf(challenger, fish, tableCount)
	at := fmt.Sprintf("%d tables", len(tables))
	if len(tables) == 1 {
		at = "one table"
	}
	fmt.Fprintf(log, "starter  %s (%s) vs %s, %s hands at %s\n",
		challenger.Label, me.Short(), against, thousands(*hands), at)
	res, err := playRun(ctx, run, tables, play.Options{Hands: *hands, Seed: *seed, ShuffleSeats: true, Log: log})
	if err != nil {
		return fail(playExit(err))
	}
	fmt.Fprintf(log, "done      %s hands in %s\n", thousands(res.Hands), time.Since(started).Round(time.Second))

	r := results(res, run, c.Base(), wasm, *data, started)
	if err := readScores(&r); err != nil {
		return fail(exitLocal, err)
	}
	var out io.Writer = log // the summary ends the run log
	if *asJSON {
		out = stdout
	}
	if *asJSON {
		r.BotpokerUpdate = u.json()
	}
	if err := finishRun(out, stderr, *asJSON, &r); err != nil {
		return fail(finishExit(err))
	}
	if *asJSON { // run.log gets the summary too
		report.Summary(logFile, r)
	}
	return runExit(res)
}

// starterBots checks that the marked pool can seat the challenger, then
// fetches the Starter Bots into their folders in
// the state folder unless a copy there still has its fingerprint. They
// come in a fixed order (by name, then fingerprint), so a seed deals the
// same tables every run. code is the exit code for err.
func starterBots(ctx context.Context, c *client.Client, st *state.State, challenger string, log io.Writer) (fish []play.Seat, code int, err error) {
	pool, err := c.Pool(ctx)
	if err != nil {
		code, err := fetchExit(ctx, err, err)
		return nil, code, err
	}
	var entries []client.Entry
	for _, e := range pool {
		if e.Beginner {
			entries = append(entries, e)
		}
	}
	switch len(entries) {
	case play.Seats - 1:
		for _, e := range entries {
			if e.Fingerprint == challenger {
				return nil, exitUsage, fmt.Errorf("this is the Starter Bot %s itself, and only four others are left to play it. Change it first, or play another bot", botlabel.Show(e.Name))
			}
		}
	case play.Seats:
	default:
		return nil, exitNetwork, fmt.Errorf("the server at %s names %d Starter Bots, not 5 or 6", c.Base(), len(entries))
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Name != entries[j].Name {
			return entries[i].Name < entries[j].Name
		}
		return entries[i].Fingerprint < entries[j].Fingerprint
	})
	if err := diskShort(st, entries); err != nil {
		return nil, exitLocal, fmt.Errorf("too little disk space for the Starter Bots: %w. Nothing was downloaded. Free some space first", err)
	}
	for _, e := range entries {
		dir, err := st.BotDir(e.Fingerprint)
		if err != nil {
			return nil, exitNetwork, err
		}
		bot, err := c.Fetch(ctx, e, dir)
		if client.Gone(err) {
			return nil, exitNetwork, fmt.Errorf("the Starter Bot %s %s (%s) was retired on the server after it listed it: its operator is changing the Starter Bots. Run starter again in a few minutes",
				botlabel.Show(e.Name), botlabel.Show(e.Version), fingerprint.Short(e.Fingerprint))
		}
		if err != nil {
			code, err := fetchExit(ctx, err, err)
			return nil, code, err
		}
		fmt.Fprintf(log, "bot       %s %s (%s)  %s\n", botlabel.Show(e.Name), botlabel.Show(e.Version), fingerprint.Short(e.Fingerprint), dir)
		fish = append(fish, play.Seat{Label: e.Name, Version: e.Version, Fingerprint: e.Fingerprint, WasmPath: bot.Wasm, DataDir: bot.Data})
	}
	return fish, exitOK, nil
}

// tablesOf seats the challenger first at each table. With six opponents,
// table i+1 leaves out opponent i; with five, every table seats all five.
func tablesOf(challenger play.Seat, fish []play.Seat, count int) [][]play.Seat {
	tables := make([][]play.Seat, count)
	for out := range tables {
		seats := make([]play.Seat, 1, play.Seats)
		seats[0] = challenger
		for i, f := range fish {
			if len(fish) < play.Seats || i != out {
				seats = append(seats, f)
			}
		}
		tables[out] = seats
	}
	return tables
}

// results is the run's results.json.
func results(res play.Result, run state.RunDir, server, wasm, data string, started time.Time) report.Results {
	r := report.Results{Kind: state.Beginner, StartedAt: started, Elapsed: time.Since(started).Seconds(), Server: server,
		Challenger: res.Seats[0].Fingerprint, Wasm: wasm, Data: data, Seed: res.Seed, Hands: res.Hands, Stopped: res.Stopped,
		DBPath: run.DB, ResultsPath: run.Results, LogPath: run.Log}
	r.Seats, r.Defenders, r.Tables = seatsAndTables(res)
	r.Fuel = res.Fuel
	return r
}

// thousands writes n with thousands separators.
func thousands(n int) string {
	s := fmt.Sprint(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

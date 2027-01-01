package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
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

var tableCmd = command{"table", "bot.wasm [--data dir] [bot.wasm [--data dir] ...] [--hands N]",
	"play up to six of your bots at one table, the other seats from the pool, on this computer", table}

const tableUsage = `usage: botpoker table bot.wasm [--data dir] [bot.wasm [--data dir] ...] [--hands N] [--seed S] [--fixed-seats] [--server URL] [--json]

Plays one to six of your bots at one six-seat table, on this computer:
two versions of a bot against each other, say. Each --data names the
data folder of the wasm file before it:

  botpoker table v1/mybot.wasm --data v1/data v2/mybot.wasm --data v2/data

The bots need not be published. The seats they leave are filled with
bots drawn at random from the server's pool: never one you gave, at
most one per coach (OBPL Team excepted) and, if you are signed in,
never one you published (the Starter Bots excepted). Each is downloaded once and checked first; one that would
not load here is skipped and another drawn. Given six bots, botpoker
asks the server for nothing. Nothing is uploaded.

The run log on stdout says who sits where, how the first bot is doing
every 1,000 hands and each problem the moment it happens, then a
summary: a line for each bot (yours marked *) and the first bot's
scores. The run's folder under runs/ holds report.html (a page to click
through), summary.md (the same for an agent), session.sqlite, results.json,
run.log and each of your bots' stdout and stderr: output-table1.txt for
one bot, output-table1-seatS.txt (S its seat) for each of several. With --json, stdout is the results.json object instead,
and the run log goes to stderr.

--hands is the table's length (default 10,000). The same --seed deals the
same cards and seats the same listed positions at the same chairs. It also
repeats the pool draw while the eligible pool is unchanged. To keep the
listed order, use --fixed-seats.

Exit codes: 0 played; 1 one of your bots failed (it stopped, or could
not be seated); 2 usage; 3 the server could not be reached, a pool bot
faulted, or too few of the pool's bots would load here to fill the
table; 4 this computer: a file could not be read or written, or a bot
stopped and it could not be shown whose fault that was; 130 stopped by
Ctrl-C (what it played is written, and results.json says so).`

// tableHands is a table's length unless --hands says otherwise.
const tableHands = 10000

func table(getenv func(string) string, args []string, stdout, stderr io.Writer, u *update) int {
	flags := flag.NewFlagSet("table", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	hands := flags.Int("hands", tableHands, "hands to play")
	seed := flags.Uint64("seed", 0, "the table's seed (0: a random one)")
	fixedSeats := flags.Bool("fixed-seats", false, "seat bots in the original order instead of using the seed")
	server := flags.String("server", "", "the server's address")
	asJSON := flags.Bool("json", false, "print the results.json object instead of the summary")
	bots, err := tableArgs(flags, args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(stdout, tableUsage)
		return exitOK
	}
	switch {
	case err != nil:
	case len(bots) == 0:
		err = errors.New("name your bots' wasm files")
	case len(bots) > play.Seats:
		err = fmt.Errorf("%d bots: a table seats %d", len(bots), play.Seats)
	case *hands < 1:
		err = fmt.Errorf("--hands %d: play at least one hand", *hands)
	}
	if err != nil {
		fmt.Fprintf(stderr, "botpoker table: %v\n\n%s\n", err, tableUsage)
		return exitUsage
	}
	stderr = &lockedWriter{w: stderr}
	var log io.Writer = stdout
	if *asJSON {
		log = stderr
	}
	fail := func(code int, err error) int {
		fmt.Fprintln(stderr, "botpoker table:", err)
		return code
	}

	home, unlock, code, err := beginRun(getenv, false)
	if err != nil {
		return fail(code, err)
	}
	defer unlock()
	yours, mine, code, err := localSeats(bots)
	if err != nil {
		return fail(code, err)
	}
	cfg, err := loadConfig(home, stderr)
	if err != nil {
		return fail(local(err, exitUsage), err)
	}
	st, err := state.Open(home)
	if err != nil {
		return fail(exitLocal, err)
	}

	ctx, stop := interrupts(stderr, false)
	defer stop()
	// Your bots are checked first, before anything is asked of the server.
	for _, s := range yours {
		err := play.Check(ctx, s)
		switch {
		case ctx.Err() != nil:
			return fail(exitInterrupted, errors.New("stopped by Ctrl-C"))
		case errors.Is(err, play.ErrLocal):
			return fail(exitLocal, unjudged(s, err))
		case err != nil:
			return fail(exitBot, fmt.Errorf("%s (%s) would not load: %v", botlabel.Show(s.Label), fingerprint.Short(s.Fingerprint), noted(err)))
		}
	}
	if *seed == 0 {
		*seed = randomSeed()
	}
	seats := append([]play.Seat(nil), yours...)
	var skipped []report.Skip
	hereOnly := false
	var from string // the server the pool bots came from
	if need := play.Seats - len(yours); need > 0 {
		base := cfg.ServerURL(*server, getenv)
		c, err := u.client(base.Value)
		if err != nil {
			return fail(exitUsage, fmt.Errorf("%v (the server comes from %s)", err, base.From))
		}
		from = c.Base()
		pool, err := c.Pool(ctx)
		if err != nil {
			return fail(fetchExit(ctx, err, serverError(err, c, base)))
		}
		leave, code, err := notToDraw(ctx, getenv, home, c, base, pool, mine, log)
		if err != nil {
			return fail(code, err)
		}
		var drawn []play.Seat
		var drawCode int
		drawn, skipped, hereOnly, drawCode, err = fill(ctx, c, base, st, log, pool, leave, need, *seed, "this table", "table")
		if err != nil {
			return fail(drawCode, err)
		}
		seats = append(seats, drawn...)
	}
	nameApart(seats, len(yours))
	names := make([]string, len(yours))
	for i, s := range seats[:len(yours)] {
		names[i] = fmt.Sprintf("%s (%s)", botlabel.Show(s.Label), fingerprint.Short(s.Fingerprint))
	}
	if from != "" {
		fmt.Fprintf(log, "table     %s and %s from %s, seed %d\n", strings.Join(names, ", "), atTablePool(len(seats)-len(yours)), from, *seed)
	} else {
		fmt.Fprintf(log, "table     %s, seed %d\n", strings.Join(names, ", "), *seed)
	}

	started := time.Now()
	run, err := st.NewRun(state.Table, started)
	if err != nil {
		return fail(exitLocal, err)
	}
	logFile, err := os.Create(run.Log)
	if err != nil {
		return fail(exitLocal, err)
	}
	defer logFile.Close()
	log = io.MultiWriter(log, logFile)
	res, err := playRun(ctx, run, [][]play.Seat{seats}, play.Options{Hands: *hands, Seed: *seed, ShuffleSeats: !*fixedSeats, Log: log})
	if err != nil {
		var se *play.SeatError
		if errors.As(err, &se) && mine[se.Seat.Fingerprint] && !errors.Is(err, play.ErrLocal) {
			return fail(exitBot, noted(err)) // one of yours, though it loaded alone a moment ago
		}
		return fail(playExit(err))
	}
	fmt.Fprintf(log, "done      %s hands in %s\n", thousands(res.Hands), time.Since(started).Round(time.Second))

	r := report.Results{Kind: state.Table, StartedAt: started, Elapsed: time.Since(started).Seconds(), Server: from,
		Challenger: yours[0].Fingerprint, Wasm: yours[0].WasmPath, Data: yours[0].DataDir, Seed: res.Seed, Hands: res.Hands,
		Stopped: res.Stopped, DBPath: run.DB, ResultsPath: run.Results, LogPath: run.Log, Skipped: skipped, HereOnly: hereOnly}
	for _, s := range yours {
		r.Local = append(r.Local, s.Fingerprint)
	}
	r.Seats, r.Defenders, r.Tables = seatsAndTables(res)
	r.Fuel = res.Fuel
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
	return tableExit(res, mine)
}

// localArg is a bot given on the command line: its wasm file and data
// folder ("" for none).
type localArg struct{ wasm, data string }

// tableArgs parses table's command line: flags anywhere, the wasm files
// in order, and each --data for the wasm file before it. It is the one
// place that says how a bot's data folder is given.
func tableArgs(flags *flag.FlagSet, args []string) ([]localArg, error) {
	var bots []localArg
	var rest []string // the other flags, for flags to parse
	for i := 0; i < len(args); i++ {
		arg := args[i]
		name, value, hasValue := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		switch {
		case arg == "--" || !strings.HasPrefix(arg, "-") || arg == "-":
			if arg == "--" {
				for _, a := range args[i+1:] {
					bots = append(bots, localArg{wasm: a})
				}
				i = len(args)
				continue
			}
			bots = append(bots, localArg{wasm: arg})
		case name == "data":
			if !hasValue {
				if i+1 == len(args) {
					return nil, errors.New("--data needs a folder")
				}
				i++
				value = args[i]
			}
			switch {
			case len(bots) == 0:
				return nil, fmt.Errorf("--data %s: give it after the wasm file whose folder it is", value)
			case bots[len(bots)-1].data != "":
				return nil, fmt.Errorf("--data %s: %s has its data folder already, %s", value, bots[len(bots)-1].wasm, bots[len(bots)-1].data)
			case value == "":
				return nil, errors.New("--data needs a folder")
			}
			bots[len(bots)-1].data = value
		default:
			rest = append(rest, arg)
			if takesNext(flags, arg) && i+1 < len(args) {
				i++
				rest = append(rest, args[i])
			}
		}
	}
	if err := flags.Parse(rest); err != nil {
		return nil, err
	}
	return bots, nil
}

// notToDraw are the bots the fill leaves out: the ones given (mine) and,
// if the coach is signed in, every bot the coach has published but the
// Starter Bots. Not signed in, the log says the coach's own may be drawn.
func notToDraw(ctx context.Context, getenv func(string) string, home string, c *client.Client, base config.Value, pool []client.Entry,
	mine map[string]bool, log io.Writer) (map[string]bool, int, error) {
	leave := maps.Clone(mine)
	a, code, err := signIn(getenv, home, c.Base())
	if err != nil {
		return nil, code, err
	}
	if a.token == "" {
		fmt.Fprintf(log, "          not signed in: the draw can't leave out bots you published (botpoker login%s signs you in)\n", serverFlag(base))
		return leave, exitOK, nil
	}
	owned, err := c.WithToken(a.token).MyBots(ctx)
	if client.NeedsSignIn(err) {
		fmt.Fprintf(log, "          the server no longer takes your sign-in (from %s): the draw can't leave out bots you published (botpoker login%s signs you in again)\n", a.from, serverFlag(base))
		return leave, exitOK, nil
	}
	if err != nil {
		code, err := fetchExit(ctx, err, serverError(err, c, base))
		return nil, code, err
	}
	starter := map[string]bool{}
	for _, e := range pool {
		starter[e.Fingerprint] = e.Beginner
	}
	for _, b := range owned {
		if !starter[b.Fingerprint] {
			leave[b.Fingerprint] = true
		}
	}
	return leave, exitOK, nil
}

// localSeats are the bots given on the command line, as seats in the
// order given, and their fingerprints; code is the exit code for err.
// Display names distinguish local versions even when they share a file.
func localSeats(args []localArg) (seats []play.Seat, mine map[string]bool, code int, err error) {
	mine = map[string]bool{}
	given := map[string]string{} // fingerprint: the wasm file that gave it
	for _, arg := range args {
		wasm, data := arg.wasm, arg.data
		if wasm, err = filepath.Abs(wasm); err != nil {
			return nil, nil, exitLocal, err
		}
		if data != "" {
			if data, err = filepath.Abs(data); err != nil {
				return nil, nil, exitLocal, err
			}
		}
		print, err := fingerprint.Dir(wasm, data)
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, fingerprint.ErrNotFolder) || errors.Is(err, fingerprint.ErrNotFile) {
			return nil, nil, exitUsage, err
		}
		if err != nil {
			return nil, nil, local(err, exitBot), err
		}
		if first, ok := given[print.Hex]; ok {
			return nil, nil, exitUsage, fmt.Errorf("%s and %s%s are the same bot (fingerprint %s): give each bot once", first, arg.wasm, dataFlag(arg.data), print.Short())
		}
		given[print.Hex], mine[print.Hex] = arg.wasm+dataFlag(arg.data), true
		seats = append(seats, play.Seat{Label: strings.TrimSuffix(filepath.Base(wasm), ".wasm"), Fingerprint: print.Hex, WasmPath: wasm, DataDir: data, Own: true})
	}
	return seats, mine, exitOK, nil
}

// nameApart assigns display labels to local seats, in command-line order.
// Published labels and the raw names are reserved before any name is generated.
func nameApart(seats []play.Seat, local int) {
	used, raw := map[string]bool{}, map[string]int{}
	for _, s := range seats {
		raw[s.Label]++
		used[s.Label] = true
	}
	type rename struct {
		index int
		names [3]string
	}
	var pending []rename
	for i, s := range seats[:local] {
		if raw[s.Label] == 1 {
			continue
		}
		var names [3]string
		if path := labelPath(s.DataDir); path != "" {
			names[0] = folderLabel(path)
			names[1] = folderLabel(filepath.Dir(path))
		}
		if folder := folderLabel(filepath.Dir(labelPath(s.WasmPath))); folder != "" && botlabel.CheckName(s.Label) == nil {
			name := folder + "/" + s.Label
			if botlabel.Show(name) == name {
				names[2] = name
			}
		}
		pending = append(pending, rename{i, names})
	}
	for tier := 0; tier < 3; tier++ {
		count := map[string]int{}
		for _, p := range pending {
			count[p.names[tier]]++
		}
		left := pending[:0]
		for _, p := range pending {
			name := p.names[tier]
			if name == "" || count[name] != 1 || used[name] {
				left = append(left, p)
				continue
			}
			seats[p.index].Label, used[name] = name, true
		}
		pending = left
	}
	for _, p := range pending {
		stem := p.names[2]
		if stem == "" {
			stem = seats[p.index].Label
			if botlabel.CheckName(stem) != nil {
				stem = "bot"
			}
		}
		for n := 1; ; n++ {
			name := fmt.Sprintf("%s #%d", stem, n)
			if botlabel.Show(name) != name {
				stem, n = "bot", 0
				continue
			}
			if !used[name] {
				seats[p.index].Label, used[name] = name, true
				break
			}
		}
	}
}

// Path resolution is only for display. It never changes the inputs that
// were opened or fingerprinted, and a failure is not a run error.
func labelPath(path string) string {
	if path == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return filepath.Clean(path)
}

func folderLabel(path string) string {
	name := filepath.Base(path)
	if botlabel.CheckName(name) != nil {
		return ""
	}
	return name
}

// atTablePool says how many bots come from the pool.
func atTablePool(n int) string {
	if n == 1 {
		return "one bot"
	}
	return fmt.Sprintf("%d bots", n)
}

// tableExit is a played table's exit code: 1 if one of the coach's bots
// (mine) faulted, 3 if a pool bot did, 130 if an interrupt cut it short,
// else 0.
func tableExit(res play.Result, mine map[string]bool) int {
	code := exitOK
	for _, s := range res.Seats {
		switch {
		case s.Fault == "":
		case mine[s.Fingerprint]:
			return exitBot
		default:
			code = exitNetwork
		}
	}
	if code == exitOK && res.Stopped == "cancelled" {
		return exitInterrupted
	}
	return code
}

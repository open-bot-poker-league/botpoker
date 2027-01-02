package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/botlabel"
	"github.com/open-bot-poker-league/botpoker/internal/client"
	"github.com/open-bot-poker-league/botpoker/internal/config"
	"github.com/open-bot-poker-league/botpoker/internal/health"
	"github.com/open-bot-poker-league/botpoker/internal/play"
	"github.com/open-bot-poker-league/botpoker/internal/report"
	"github.com/open-bot-poker-league/botpoker/internal/scores/tally"
	"github.com/open-bot-poker-league/botpoker/internal/sessiondb"
	"github.com/open-bot-poker-league/botpoker/internal/shellword"
	"github.com/open-bot-poker-league/botpoker/internal/state"
)

// seatsAndTables are a run's bots and tables as results.json lists them:
// every bot over the run, the challenger first; the defenders, in the
// order they first sit; and each table's bots in seat order.
func seatsAndTables(res play.Result) ([]report.Seat, []string, []report.Table) {
	var seats []report.Seat
	var defenders []string
	for i, s := range res.Seats {
		seats = append(seats, report.Seat{Label: s.Label, Version: s.Version, Fingerprint: s.Fingerprint, Hands: s.Hands,
			Chips: s.Chips, BB100: s.BB100, SE2: s.SE2, Fault: s.Fault, Health: s.Health})
		if i > 0 {
			defenders = append(defenders, s.Fingerprint)
		}
	}
	var tables []report.Table
	for _, t := range res.Tables {
		rt := report.Table{Table: t.Table, Hands: t.Hands}
		for _, s := range t.Seats {
			rt.Bots = append(rt.Bots, s.Fingerprint)
		}
		tables = append(tables, rt)
	}
	return seats, defenders, tables
}

// playRun plays tables in run's folder and its new session.sqlite.
func playRun(ctx context.Context, run state.RunDir, tables [][]play.Seat, o play.Options) (play.Result, error) {
	db, err := sessiondb.Create(run.DB, sessiondb.Session{Challenger: tables[0][0].Fingerprint})
	if err != nil {
		return play.Result{}, fmt.Errorf("%w: %w", play.ErrLocal, err)
	}
	o.DB, o.OutputDir = db, run.Dir
	res, err := play.Play(ctx, tables, o)
	if cerr := db.Close(); err == nil && cerr != nil {
		return play.Result{}, fmt.Errorf("%w: %w", play.ErrLocal, cerr)
	}
	return res, err
}

// readScores reads r's scores from its session.sqlite.
func readScores(r *report.Results) error {
	bots := make([][]string, len(r.Tables))
	for i, t := range r.Tables {
		bots[i] = t.Bots
	}
	s, err := tally.Read(r.DBPath, bots)
	r.Scores = s
	return err
}

// playExit is the exit code for an error from play.Play, and the error to
// print: 130 for Ctrl-C while the bots were compiling; 4 for a file on
// this computer; for a bot that could not be
// seated, 1 if it is the challenger and 3 if it is another (the server's
// copy is the problem); 2 for anything else, which is botpoker's own
// mistake in building the tables. A bot that could not be seated is named
// as the coach's or an opponent.
func playExit(err error) (int, error) {
	var se *play.SeatError
	switch {
	case errors.Is(err, context.Canceled):
		return exitInterrupted, errors.New("stopped by Ctrl-C")
	case errors.Is(err, play.ErrLocal):
		return exitLocal, err
	case errors.As(err, &se) && !se.Challenger:
		return exitNetwork, fmt.Errorf("an opponent would not load here, so nothing was played. Your bot is not the problem: %w", notedBy(err, health.OpponentNote))
	case se != nil && errors.Is(err, play.ErrBot):
		return exitBot, fmt.Errorf("your bot would not load, so nothing was played: %w", noted(err))
	case errors.Is(err, play.ErrBot):
		return exitBot, err
	}
	return exitUsage, internalError(err)
}

// noted is err, and what to add if it is a bot of the coach's that did not
// start for a reason that may not be the bot's (health.Note).
func noted(err error) error { return notedBy(err, health.Note) }

// notedBy is noted with the words of note, by the fault's kind.
func notedBy(err error, note func(kind string) string) error {
	var start *play.StartError
	if errors.As(err, &start) {
		if start.Local != "" {
			err = fmt.Errorf("%w (%s)", err, oneLine(start.Local))
		}
		if s := note(string(start.Fault.Kind)); s != "" {
			return fmt.Errorf("%w\n%s", err, s)
		}
	}
	return err
}

// timedOut is whether err is a bot that ran out of time as it started: that
// says nothing about its memory.
func timedOut(err error) bool {
	var start *play.StartError
	return errors.As(err, &start) && start.Fault.Kind == arena.FaultDeadline
}

// finishRun ends a starter or table run: it writes results.json and the files that
// show the run, then prints the summary or, with asJSON, the results. r gets
// what those files are.
func finishRun(out, stderr io.Writer, asJSON bool, r *report.Results) error {
	if err := report.Write(*r); err != nil {
		return err
	}
	addViews(r, filepath.Dir(r.ResultsPath), false, stderr)
	if asJSON {
		return report.JSON(out, *r)
	}
	return report.Summary(out, *r)
}

// printJSON prints v, a command's --json object, on one line. It may hold text
// from the server.
func printJSON(w io.Writer, v any) {
	if b, err := json.Marshal(v); err == nil {
		w.Write(append(botlabel.EscapeJSON(b), '\n'))
	}
}

// writeViews writes the files that show a run.
var writeViews = report.WriteViews

// addViews writes the files that show r into dir, its folder (again: not for
// the first time), and adds them to r. The run stands whatever comes of it:
// what goes wrong is one line on stderr, and Ctrl-C ends only the writing.
func addViews(r *report.Results, dir string, again bool, stderr io.Writer) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	v, err := writeViews(ctx, *r, dir, again)
	if err != nil {
		fmt.Fprintf(stderr, "botpoker: %s\n", oneLine(err.Error()))
	}
	r.Views = v
}

// finishExit is the exit code for an error from finishRun, and the
// error to print: 2 for results that fail report's check, which botpoker
// built wrongly; 4 for results.json not written.
func finishExit(err error) (int, error) {
	if errors.Is(err, report.ErrInvalid) {
		return exitUsage, internalError(err)
	}
	return exitLocal, err
}

// internalError is err as botpoker's own mistake, for exit 2.
func internalError(err error) error {
	return fmt.Errorf("internal botpoker error, not your bot or your flags (please report it): %w", err)
}

// fetchExit is the exit code for an error from the server's client, and
// the error to print, shown (err itself, or err with advice): 130 and
// "stopped by Ctrl-C" if ctx was cancelled (the client reports that as the
// server unreached); 4 for a file this computer could not read or write;
// else 3 (the server unreached, refused, or its files not what it said).
func fetchExit(ctx context.Context, err, shown error) (int, error) {
	var pathErr *fs.PathError
	var linkErr *os.LinkError
	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		return exitInterrupted, errors.New("stopped by Ctrl-C")
	case !errors.Is(err, client.ErrUnreachable) && (errors.As(err, &pathErr) || errors.As(err, &linkErr)):
		return exitLocal, shown
	}
	return exitNetwork, shown
}

// runExit is a played run's exit code: 1 if the challenger faulted, 3 if
// another bot did (the server's copy is the problem), 130 if an interrupt
// cut it short, else 0.
func runExit(res play.Result) int {
	if res.Seats[0].Fault != "" {
		return exitBot
	}
	for _, s := range res.Seats[1:] {
		if s.Fault != "" {
			return exitNetwork
		}
	}
	if res.Stopped == "cancelled" {
		return exitInterrupted
	}
	return exitOK
}

// oneLine is s on one line: a reason in a list or a log line.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// serverError says what went wrong talking to the server, and where the
// server's address came from when it could not be reached.
func serverError(err error, c *client.Client, base config.Value) error {
	var refused *client.Error
	switch {
	case errors.Is(err, client.ErrUnreachable):
		return fmt.Errorf("%v\nIs the server at %s running? It comes from %s; set it with --server, %s or botpoker config set server URL", err, c.Base(), base.From, config.ServerEnv)
	case errors.As(err, &refused):
		return fmt.Errorf("the server refused it: %s", refused.Message)
	}
	return err
}

// dataFlag is the --data part of a command line, quoted for a shell.
func dataFlag(data string) string {
	if data == "" {
		return ""
	}
	return " --data " + shellword.Quote(data)
}

// serverFlag is the --server flag that names base again, "" if a command finds
// that server without it. A server from the environment is named: it may have
// been set for one command only.
func serverFlag(base config.Value) string {
	switch base.From {
	case "flag", "env " + config.ServerEnv:
		return " --server " + shellword.Quote(base.Value)
	}
	return ""
}

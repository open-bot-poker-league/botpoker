package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/botlabel"
	"github.com/open-bot-poker-league/botpoker/internal/report"
	"github.com/open-bot-poker-league/botpoker/internal/state"
)

var reportCmd = command{"report", "<run> [<run> ...] [--json] [--server URL]", "show everything a starter, table or league run found, or several runs together", reportRun}

const reportUsage = `usage: botpoker report <run> [<run> ...] [--json] [--server URL]

--server is accepted but ignored; report reads local files.

Shows a finished run's whole report, from its results.json: your bot's
result and its four parts, each table with your bot's rank there, where
your hands ended, your result by position, how your bot played, and each
opponent. <run> is the name of the run's folder under runs/ in the botpoker
folder, or the path of a run's folder. With --json it prints the run's
results.json object instead.

It also writes report.html and summary.md again, as the run itself did, and
says where they are. If fewer of the run's hands can be read now than when they
were written, it leaves them as they were.

With several runs it writes one report.html and summary.md over all of them,
into a new folder of its own under runs/, and prints your bot's result over
all and in each. The runs can be of any kind, but all must be of the same
version of your bot. Each table counts once: of tables that were dealt the
same hands, only the one that played the most is counted. With --json it
prints that result, the runs, the hints with how many hands could be read for
them (hands_read), and the two files' paths as a JSON object. If only one of
the runs is left to count, it shows that run as if you had named it alone: its
own two files are written again, and --json prints its results.json object.

Exit codes: 0 shown; 2 usage, no such run, or runs that can't be in one
report; 4 a results.json could not be read, is not a run's results, or is
from an older botpoker (which kept no scores), or the report over several
runs could not be written; 130 stopped by Ctrl-C as it was written.`

func reportRun(getenv func(string) string, args []string, stdout, stderr io.Writer, _ *update) int {
	flags := flag.NewFlagSet("report", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.String("server", "", "accepted but ignored")
	asJSON := flags.Bool("json", false, "print the results.json object")
	runs, err := parseSome(flags, args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(stdout, reportUsage)
		return exitOK
	}
	if err == nil && len(runs) == 0 {
		err = errors.New("name the run")
	}
	if err != nil {
		fmt.Fprintf(stderr, "botpoker report: %v\n\n%s\n", err, reportUsage)
		return exitUsage
	}
	fail := func(code int, err error) int {
		fmt.Fprintln(stderr, "botpoker report:", botlabel.Escape(err.Error()))
		return code
	}
	var named []report.Named
	for _, run := range runs {
		var r report.Results
		dir, err := runDir(getenv, run)
		if err == nil {
			r, err = report.Read(filepath.Join(dir, "results.json"))
		}
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return fail(exitUsage, fmt.Errorf("no run %s: %w", run, err))
		case err != nil:
			return fail(exitLocal, err)
		}
		named = append(named, report.Named{Name: filepath.Base(dir), Dir: dir, Results: report.In(dir, r)})
	}
	one := named[0]
	if len(named) > 1 {
		parts, err := report.Choose(named)
		if err != nil {
			return fail(exitUsage, err)
		}
		only, ok := parts.One()
		if !ok {
			return reportSeveral(getenv, parts, *asJSON, stdout, stderr)
		}
		one = only
		for _, n := range parts.Notes() {
			fmt.Fprintln(stderr, "botpoker report:", n)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	r := one.Results
	r.Views, err = writeViews(ctx, r, one.Dir, true)
	if ctx.Err() != nil {
		return fail(exitInterrupted, ctx.Err())
	}
	if err != nil {
		fmt.Fprintln(stderr, "botpoker:", botlabel.Escape(oneLine(err.Error())))
	}
	if *asJSON {
		err = report.JSON(stdout, r)
	} else {
		err = report.Full(stdout, r)
	}
	if err != nil {
		return fail(exitLocal, err)
	}
	return exitOK
}

// reportSeveral writes and prints one report over parts.
func reportSeveral(getenv func(string) string, parts report.Parts, asJSON bool, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	s, err := report.WriteSeveral(ctx, parts, func() (string, error) {
		home, err := state.Home(getenv)
		if err != nil {
			return "", err
		}
		st, err := state.Open(home)
		if err != nil {
			return "", err
		}
		run, err := st.NewRun(state.Several, time.Now())
		return run.Dir, err
	})
	if err == nil {
		if asJSON {
			err = s.JSON(stdout)
		} else {
			err = s.Text(stdout)
		}
	}
	if err == nil {
		return exitOK
	}
	fmt.Fprintln(stderr, "botpoker report:", botlabel.Escape(err.Error()))
	switch {
	case ctx.Err() != nil:
		return exitInterrupted
	case errors.Is(err, report.ErrRuns):
		return exitUsage
	}
	return exitLocal
}

// parseSome parses args, whose flags may stand before, between and after the
// rest, which it returns. After a "--" nothing is a flag.
func parseSome(flags *flag.FlagSet, args []string) (rest []string, err error) {
	for {
		if err := flags.Parse(args); err != nil {
			return nil, err
		}
		left := flags.Args()
		if n := len(args) - len(left); len(left) == 0 || n > 0 && args[n-1] == "--" {
			return append(rest, left...), nil
		}
		rest, args = append(rest, left[0]), left[1:]
	}
}

// runDir is the folder of run, as a command names it: a run's folder
// under runs/ in the botpoker folder, or (with a slash in it) a path. It is
// absolute, so that the run is read from the folder its files are written to.
func runDir(getenv func(string) string, run string) (string, error) {
	if strings.ContainsRune(run, '/') || strings.ContainsRune(run, filepath.Separator) {
		return realPath(run)
	}
	home, err := state.Home(getenv)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, "runs", run)
	if filepath.IsAbs(dir) {
		return dir, nil
	}
	return realPath(dir)
}

// realPath is path, absolute and with no symlinks: the folder that the system
// opens for it. filepath.Abs may give another, since it takes a ".." off the
// path's text, and the working folder by the name the shell came to it.
func realPath(path string) (string, error) {
	path, err := filepath.EvalSymlinks(path)
	if err != nil || filepath.IsAbs(path) {
		return path, err
	}
	if filepath.VolumeName(path) != "" || os.IsPathSeparator(path[0]) { // Windows: from a drive's folder, or its root
		return filepath.Abs(path)
	}
	dir, err := os.Getwd()
	if err == nil {
		dir, err = filepath.EvalSymlinks(dir)
	}
	return filepath.Join(dir, path), err
}

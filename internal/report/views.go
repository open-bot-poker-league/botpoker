package report

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/open-bot-poker-league/botpoker/internal/botlabel"
	"github.com/open-bot-poker-league/botpoker/internal/runpage"
	"github.com/open-bot-poker-league/botpoker/internal/scores/spots"
)

// The files that show a run by spots, in its folder.
const (
	summaryFile = "summary.md"  // for agents
	htmlFile    = "report.html" // for people
)

// writeHTML writes the run's page.
var writeHTML = runpage.Write

// maxHTMLHands is the most hands a page is written for: it holds each of them.
var maxHTMLHands = 200_000

// Views are the files that show a run by spots, and what the end of the run's
// text says of them.
type Views struct {
	Hints         []spots.Hint
	TooFew        bool   // no kind of decision came up often enough for a hint
	Hands         int    // they are from
	Summary, HTML string // the files' paths, "" for one not written
	NoHTML        string // why there is no page, if that isn't an error
	Kept          string // why the files of an earlier time were left as they are, a whole sentence; "" for new ones
}

// WriteViews writes the files that show r by spots into dir, its folder: each
// whole or not at all. It is nil, with no error, if there is nothing to show: no
// table has a result.
//
// A run stands without these files, so whatever goes wrong here is only an
// error to print, and what was written before it stays.
//
// Written again, they aren't if the summary that is there covers more hands than
// can be read now, or none can be: the error then says why which can't.
func WriteViews(ctx context.Context, r Results, dir string, again bool) (v *Views, err error) {
	written := true // what goes wrong is the writing
	defer func() {
		if err != nil && written {
			err = fmt.Errorf("the run's %w. Its results are not affected", err)
		}
	}()
	keep := r.Hands <= maxHTMLHands
	run, sums, sources, err := bySpots(ctx, r, keep)
	if err != nil {
		return nil, fmt.Errorf("%s and %s could not be written: %w", summaryFile, htmlFile, err)
	}
	if r.Hands == 0 {
		return nil, nil
	}
	if again {
		v, left, err := earlier(dir, run, sums)
		if err != nil {
			written = false
			return nil, err
		}
		if left {
			written = false
			return v, unread(run)
		}
	}
	return write(ctx, dir, []Results{r}, run, sums, sources, keep)
}

// earlier are the files in dir from an earlier time, and whether they are to be
// left: new ones would cover fewer hands, or none.
const maxSummaryBytes = 16 << 20

func earlier(dir string, run *spots.Run, sums *spots.Sums) (v *Views, left bool, err error) {
	summary, page := filepath.Join(dir, summaryFile), filepath.Join(dir, htmlFile)
	v = &Views{Hands: sums.Hands}
	b, err := readRegular(summary, maxSummaryBytes, summaryFile, "")
	if err == nil {
		v.Summary = summary
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, false, err
	}
	if isFile(page) {
		v.HTML = page
	}
	had, known := covers(b)
	switch gone := missing(run); {
	case v.Summary == "" && sums.Hands == 0:
		if v.HTML == "" {
			return nil, true, nil
		}
		v.Kept = "The page is left as it was: none of your bot's hands can be read now."
	case v.Summary == "":
		return nil, false, nil
	case known && sums.Hands < had:
		left := "none of them"
		if sums.Hands > 0 {
			left = "only " + thousands(sums.Hands)
		}
		v.Kept = fmt.Sprintf("The files below are left as they were: the summary covers %s, and %s can be read now.", handCount(had), left)
	case sums.Hands == 0:
		v.Kept = "The files below are left as they were: none of your bot's hands can be read now."
	case !known && gone > 0:
		v.Kept = fmt.Sprintf("The files below are left as they were: the hands of %d of the %d tables can't be read now.", gone, len(run.Tables))
	default:
		return nil, false, nil
	}
	return v, true, nil
}

// unread says why which of run's hands can't be read.
func unread(run *spots.Run) error {
	var why []string
	tables := map[string][]int{}
	for _, t := range run.Tables {
		if t.Missing == "" {
			continue
		}
		if tables[t.Missing] == nil {
			why = append(why, t.Missing)
		}
		tables[t.Missing] = append(tables[t.Missing], t.Table)
	}
	for i, w := range why {
		why[i] = fmt.Sprintf("%s: %s", numbers("table", tables[w]), w)
	}
	return fmt.Errorf("not all of your bot's hands can be read. %s", strings.Join(why, "; "))
}

// caught makes a panic an error: what goes wrong as files are written that a run
// stands without must not end it.
func caught(err *error) {
	if p := recover(); p != nil {
		*err = fmt.Errorf("internal botpoker error (please report it): %v", p)
	}
}

// write writes the summary and the page of runs, which run is by spots, into
// dir. keep says that run has its hands. An error names the file it is about.
func write(ctx context.Context, dir string, runs []Results, run *spots.Run, sums *spots.Sums, sources []spots.Source, keep bool) (*Views, error) {
	v := &Views{Hints: run.Hints, TooFew: run.TooFew, Hands: sums.Hands}
	file := func(name string, write func(io.Writer) error) (path string, err error) {
		path = filepath.Join(dir, name)
		defer func() {
			if err != nil {
				path, err = "", fmt.Errorf("%s could not be written: %w", name, err)
			}
		}()
		defer caught(&err)
		return path, writeFile(ctx, path, write)
	}
	var err, pageErr error
	v.Summary, err = file(summaryFile, func(w io.Writer) error { return agentSummary(w, runs, run, sums, sources) })
	switch {
	case sums.Hands == 0:
		v.NoHTML = "none of your bot's hands are on this computer"
	case !keep:
		v.NoHTML = fmt.Sprintf("a page is written for up to %s hands", thousands(maxHTMLHands))
	default:
		v.HTML, pageErr = file(htmlFile, func(w io.Writer) error { return writeHTML(w, run) })
	}
	if err != nil && pageErr != nil {
		return v, fmt.Errorf("%w; %w", err, pageErr)
	}
	return v, cmp.Or(err, pageErr)
}

// bySpots is r by spots, from the hands of each of its tables: in its folder, or, of
// a league session, in that of the run that finished the table.
func bySpots(ctx context.Context, r Results, keep bool) (run *spots.Run, sums *spots.Sums, sources []spots.Source, err error) {
	defer caught(&err)
	run = &spots.Run{Kind: r.Kind, Session: r.Session, Started: started(r), Bot: botOf(r.Seats[0])}
	for _, s := range r.Seats[1:] {
		run.Opponents = append(run.Opponents, botOf(s))
	}
	if r.HereOnly {
		run.Notes = []string{hereOnly}
	}
	me := r.Seats[0]
	run.Result = spots.Result{Hands: me.Hands, BB100: me.BB100, SE2: me.SE2, Net: me.BB100 * float64(me.Hands) / 100}
	var none []int
	for _, o := range r.Scores.Opponents {
		if i := slices.IndexFunc(run.Opponents, func(b spots.Bot) bool { return b.Fingerprint == o.Fingerprint }); i >= 0 {
			run.Opponents[i].Own = spots.Result{Hands: o.Own.Hands, BB100: o.Own.BB100, SE2: o.Own.SE2, Net: o.Own.BB100 * float64(o.Own.Hands) / 100}
		}
	}
	sources, none = sourcesOf(r)
	run.NotCounted = none
	sums, err = spots.Read(ctx, run, r.Scores.BigBlind, sources, keep)
	return run, sums, sources, err
}

// sourcesOf are r's tables with a hand of the coach's bot, and the numbers of
// those with none.
func sourcesOf(r Results) (sources []spots.Source, none []int) {
	for i, t := range r.Tables {
		score := r.Scores.Tables[i]
		if score.Hands == 0 {
			none = append(none, t.Table)
			continue
		}
		path := t.HandsPath
		if path == "" && t.State == "" { // not a league session's, or from before they said where
			path = r.DBPath
		}
		src := spots.Source{Bots: t.Bots, Score: score, Path: path}
		if elsewhere(path) {
			src.Path, src.Lost, src.Looked = "", path, filepath.Dir(r.ResultsPath)
		} else if path != "" {
			if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
				src.Path, src.Lost = "", path
			}
		}
		sources = append(sources, src)
	}
	return sources, none
}

func botOf(s Seat) spots.Bot {
	return spots.Bot{Label: s.Label, Version: s.Version, Fingerprint: s.Fingerprint}
}

func isFile(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular()
}

// writeFile writes a file whole or not at all: under another name first.
func writeFile(ctx context.Context, path string, write func(io.Writer) error) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	defer func() {
		tmp.Close() // open still if write panicked, and Windows removes no open file
		os.Remove(tmp.Name())
	}()
	if err = write(&untilDone{ctx, tmp}); err == nil {
		err = tmp.Sync() // before the rename, or a power cut could leave an empty file
	}
	if err := errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// untilDone is a writer that fails once ctx has ended.
type untilDone struct {
	ctx context.Context
	io.Writer
}

func (w *untilDone) Write(b []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	return w.Writer.Write(b)
}

// luck is what is said with every hint.
const luck = "One session can still be luck. Look for lines that come back."

// tooFew is said when nothing could have stood out.
var tooFew = fmt.Sprintf("Too few hands to tell where folding would have been better: no kind of bet, call or check came up %d times.", spots.HintHands)

// ending ends a run's text: where folding would have been better, and the files.
func ending(b *strings.Builder, r Results) {
	if r.Views != nil {
		hintLines(b, r.Views, luck)
	}
	fileLines(b, r.Views, func() { hands(b, r) })
}

// hintLines say where folding would have been better, and what to keep in mind.
func hintLines(b *strings.Builder, v *Views, luck string) {
	switch {
	case v.Kept != "":
		b.WriteString(v.Kept + "\n")
	case v.Hands == 0:
	case v.TooFew:
		b.WriteString(tooFew + "\n")
	case len(v.Hints) == 0:
		fmt.Fprintf(b, "No spot stands out where folding would have been better. %s\n", luck)
	default:
		b.WriteString("Where folding would have been better:\n")
		for _, h := range v.Hints {
			fmt.Fprintf(b, "  %s\n", hintLine(h))
		}
		fmt.Fprintf(b, "  %s\n", luck)
	}
}

// fileLines name the files, those for scripts by sqlite. v may be nil.
func fileLines(b *strings.Builder, v *Views, sqlite func()) {
	if v != nil && v.Summary != "" {
		fmt.Fprintf(b, "Summary (for agents, ~%dk tokens): %s\n", tokens(v.Summary), botlabel.Escape(v.Summary))
	}
	sqlite()
	switch {
	case v == nil:
	case v.HTML != "":
		fmt.Fprintf(b, "Drillable HTML (for humans%s): %s\n", size(v.HTML), botlabel.Escape(v.HTML))
	case v.NoHTML != "":
		fmt.Fprintf(b, "Drillable HTML: not written, %s\n", v.NoHTML)
	}
}

func hintLine(h spots.Hint) string {
	return fmt.Sprintf("%s: %s bb, %s times, %s%s each", h.Text, whole(h.Net), thousands(h.Hands), signed(h.Mean), plusMinus(h.SE2))
}

// whole is a number of big blinds, rounded, with its sign.
func whole(bb float64) string {
	n := thousands(int(math.RoundToEven(bb)))
	if bb > 0 && n != "0" {
		return "+" + n
	}
	return n
}

// tokens is about how many thousand tokens the summary is: measured, a token
// is some 1.9 bytes of its tables and queries.
func tokens(path string) int { return max(1, int(math.Round(float64(fileSize(path))/1900))) }

func fileSize(path string) int64 {
	fi, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return fi.Size()
}

// size is a file's size as it follows other words: ", 9.8 MB", or "" if the
// file is gone.
func size(path string) string {
	n := float64(fileSize(path))
	switch {
	case n == 0:
		return ""
	case n < 1e6:
		return fmt.Sprintf(", %.0f kB", max(1, n/1e3))
	}
	return fmt.Sprintf(", %.1f MB", n/1e6)
}

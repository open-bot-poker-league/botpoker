// Command train trains Sturgeon's blueprint: external-sampling Monte Carlo
// CFR over six-seat hold'em, on the engine's own hands, with every spot
// keyed by package cfr6, the code the bot plays with (../README.md
// says how to run it and what it costs).
//
// A run writes to its folder: state.bin, the whole training state (every
// infoset's regrets, strategy sums and visits), and cfr6.bp, the blueprint
// the bot reads, both at every checkpoint and at the end. --resume
// continues a run from its state.bin.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"time"

	"github.com/open-bot-poker-league/botpoker/starterbots/sturgeon/cfr6"
)

const (
	stateFile     = "state.bin"
	blueprintFile = "cfr6.bp"
)

func main() {
	if os.Getenv("GOGC") == "" {
		// The table is most of the heap and never garbage: collecting at
		// half its size again, not twice, keeps a run near 1.7 times the
		// table instead of 2.
		debug.SetGCPercent(50)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

// blueprintIterations is the iteration the blueprint at path was written
// at, or -1 if there is none that the bot would read.
func blueprintIterations(path string) int64 {
	b, err := os.ReadFile(path)
	if err != nil {
		return -1
	}
	bp, err := cfr6.ParseBlueprint(b)
	if err != nil {
		return -1
	}
	return bp.Header.Iterations
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("train", flag.ContinueOnError)
	fl.SetOutput(stderr)
	def := DefaultConfig()
	out := fl.String("out", "", "the new folder to write the run to")
	resume := fl.String("resume", "", "continue the run in this folder from its last checkpoint")
	iters := fl.Int64("iterations", 40_000_000, "iterations to train in all (with --resume: raise it to train more)")
	every := fl.Int64("checkpoint", 10_000_000, "write state.bin and cfr6.bp every this many iterations")
	report := fl.Int64("report", 1_000_000, "print progress every this many iterations")
	workers := fl.Int("workers", runtime.GOMAXPROCS(0), "goroutines")
	capacity := fl.Int("capacity", 0, fmt.Sprintf("table slots, a power of two (default %d; with --resume, the run's own)", DefaultCapacity))
	seed := fl.Uint64("seed", def.Seed, "the run's seed")
	limp := fl.Float64("limp", def.LimpProb, "the chance a seat able to limp limps (a chance event; the bot never limps)")
	discEvery := fl.Int64("discount-every", def.DiscountEvery, "linear CFR: discount every this many iterations")
	linearUntil := fl.Int64("linear-until", def.LinearUntil, "linear CFR: until this iteration")
	pruneAfter := fl.Int64("prune-after", def.PruneAfter, "prune actions with very negative regret from this iteration on")
	if err := fl.Parse(args); err != nil || fl.NArg() > 0 {
		return 2
	}
	fail := func(code int, err error) int {
		fmt.Fprintln(stderr, "train:", err)
		return code
	}
	set := map[string]bool{}
	fl.Visit(func(f *flag.Flag) { set[f.Name] = true })
	switch {
	case *workers < 1:
		return fail(2, errors.New("--workers must be at least 1"))
	case *every < 1 || *report < 1:
		return fail(2, errors.New("--checkpoint and --report must be at least 1"))
	case *capacity != 0 && !powerOfTwo(*capacity):
		return fail(2, fmt.Errorf("--capacity %d is not a power of two", *capacity))
	}
	var tr *Trainer
	dir := *out
	switch {
	case (*out == "") == (*resume == ""):
		return fail(2, errors.New("give --out for a new run or --resume for one to continue"))
	case *resume != "":
		dir = *resume
		var fixed []string
		for _, name := range []string{"seed", "limp", "discount-every", "linear-until", "prune-after"} {
			if set[name] {
				fixed = append(fixed, "--"+name)
			}
		}
		if len(fixed) > 0 {
			return fail(2, fmt.Errorf("%s: a resumed run keeps its own settings (its state's)", strings.Join(fixed, ", ")))
		}
		var err error
		if tr, err = Load(filepath.Join(dir, stateFile), *capacity, *workers); err != nil {
			return fail(1, err)
		}
		if *iters <= tr.Iterations() {
			return fail(2, fmt.Errorf("--iterations %d: the run has trained %d; raise it to train more", *iters, tr.Iterations()))
		}
		fmt.Fprintf(stdout, "resumed %s at iteration %d: %d infosets\n", dir, tr.Iterations(), tr.T.Used())
		// A checkpoint writes state.bin, then cfr6.bp: stopped between the
		// two, the folder's blueprint is older than its state, or missing.
		// The blueprint is a function of the state, so write it again.
		if blueprintIterations(filepath.Join(dir, blueprintFile)) != tr.Iterations() {
			n, err := tr.WriteBlueprint(filepath.Join(dir, blueprintFile), 1)
			if err != nil {
				return fail(1, err)
			}
			fmt.Fprintf(stdout, "%s was not from iteration %d: wrote it again (%d infosets)\n", blueprintFile, tr.Iterations(), n)
		}
	default:
		cfg := def
		cfg.Seed, cfg.LimpProb, cfg.DiscountEvery, cfg.LinearUntil, cfg.PruneAfter = *seed, *limp, *discEvery, *linearUntil, *pruneAfter
		if err := cfg.check(); err != nil {
			return fail(2, err)
		}
		if *iters < 1 {
			return fail(2, errors.New("--iterations must be at least 1"))
		}
		if _, err := os.Stat(filepath.Join(dir, stateFile)); err == nil {
			return fail(2, fmt.Errorf("%s already holds a run: --resume %s continues it", dir, dir))
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fail(1, err)
		}
		c := *capacity
		if c == 0 {
			c = DefaultCapacity
		}
		tr = New(cfg, c, *workers)
	}
	fmt.Fprintf(stdout, "table %d MiB (%d slots: full at %d infosets at most), %d workers\n",
		tr.T.Bytes()>>20, len(tr.T.keys), maxInfosets(len(tr.T.keys)), tr.Workers)
	saved := tr.Iterations() // the iteration the folder's state.bin is at
	if *resume == "" {
		saved = -1
	}
	save := func() error {
		if err := tr.Save(filepath.Join(dir, stateFile)); err != nil {
			return err
		}
		n, err := tr.WriteBlueprint(filepath.Join(dir, blueprintFile), 1)
		if err != nil {
			return err
		}
		saved = tr.Iterations()
		fmt.Fprintf(stdout, "checkpoint at iteration %d: %s, %s (%d infosets)\n", saved, stateFile, blueprintFile, n)
		return nil
	}
	start := time.Now()
	for tr.Iterations() < *iters {
		i0, t0 := tr.Iterations(), time.Now()
		next := min(*iters, (i0/(*report)+1)*(*report), (i0/(*every)+1)*(*every))
		if err := tr.Run(ctx, next-i0); err != nil {
			where := fmt.Sprintf("its last checkpoint, iteration %d", saved)
			if saved < 0 {
				where = "nothing: it stopped before its first checkpoint"
			}
			if errors.Is(err, ErrFull) {
				fmt.Fprintf(stderr, "train: the table is full at %d infosets; %s holds %s\n", tr.T.Used(), dir, where)
				if saved >= 0 {
					fmt.Fprintf(stderr, "train: continue with a larger table: --resume %s --capacity %d\n", dir, 2*len(tr.T.keys))
				}
				return 1
			}
			fmt.Fprintf(stderr, "train: interrupted; %s holds %s\n", dir, where)
			if saved >= 0 {
				fmt.Fprintf(stderr, "train: --resume %s continues from there\n", dir)
			}
			return 130
		}
		dt := time.Since(t0).Seconds()
		if it := tr.Iterations(); it%*report == 0 || it == *iters {
			fmt.Fprintf(stdout, "iteration %d  %.0f it/s  infosets %d  elapsed %s\n", it,
				float64(it-i0)/dt, tr.T.Used(), time.Since(start).Round(time.Second))
		}
		if it := tr.Iterations(); it%*every == 0 || it == *iters {
			if err := save(); err != nil {
				return fail(1, err)
			}
		}
	}
	return 0
}

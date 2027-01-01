// Command train searches for a better Stickleback genome with a genetic
// algorithm, the search that made the genome Stickleback ships with
// (../README.md says how to run it and what it costs).
//
// Each genome plays the published Starter Bots, each in the engine's
// sandbox as at a league table: at every table the genome, played
// natively through package strategy (the code the bot runs), sits with
// five copies of one opponent. Its fitness is 0.75 times its mean bb/100
// over the opponents plus 0.25 times its worst. Every generation keeps two
// controls (the neutral genome and the one it started from) and its two
// best, and breeds the rest from its best third; the best of each
// generation then play again on fresh deals, and the best of those is the
// run's genome.json, in the bot's own format.
//
// A run writes to its folder: curve.jsonl (every genome's scores),
// checkpoint.json (after every generation; --resume continues from it)
// and, at the end, genome.json.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/botlabel"
	"github.com/open-bot-poker-league/botpoker/internal/compilechild"
	"github.com/open-bot-poker-league/botpoker/internal/fingerprint"
	"github.com/open-bot-poker-league/botpoker/internal/session"
	"github.com/open-bot-poker-league/botpoker/sdk"
	"github.com/open-bot-poker-league/botpoker/starterbots/internal/fishpool"
)

//go:embed genes.json
var genesJSON []byte

// DefaultOpponents are the Starter Bots a genome plays (--fish names
// others). Archerfish is left out because its search makes it far slower
// than the rest, and Perch because the league may not mark it as an
// opponent. Stickleback is the shipped bot, so the search also plays the
// genome it started from.
const DefaultOpponents = "Bass,Stickleback,Sturgeon,Piranha"

func main() {
	compilechild.Serve() // a compile child is this program run again
	session.CompileWith(compilechild.Compile)
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, os.Getenv))
}

// Settings are what a run searches with. They are kept in its checkpoint:
// a resumed run uses them, not new flags.
type Settings struct {
	Fish         []string `json:"fish"`
	Prints       []string `json:"prints"` // each fish's fingerprint: a resume refuses changed fish
	Size         int      `json:"size"`
	Generations  int      `json:"generations"`
	Hands        int      `json:"hands"`
	Tables       int      `json:"tables"`
	SelectTables int      `json:"select_tables"`
	Seed         uint64   `json:"seed"`
	Start        genome   `json:"start"` // the genome the run started from
}

// checkpoint is a run's state after a generation.
type checkpoint struct {
	Settings   Settings `json:"settings"`
	Next       int      `json:"next"` // the next generation to play
	Pop        []genome `json:"pop"`  // its population
	Candidates []genome `json:"candidates"`
	RNG        []byte   `json:"rng"`
	CurveRows  int      `json:"curve_rows"` // curve.jsonl's rows up to here
}

func genSeed(s Settings, gen int) uint64         { return mix(s.Seed, 1, uint64(gen)) }
func selectSeed(s Settings) uint64               { return mix(s.Seed, 2) }
func gaRNG(s Settings) *rand.PCG                 { return rand.NewPCG(mix(s.Seed, 3), mix(s.Seed, 4)) }
func controls(genes []Gene, s Settings) []genome { return []genome{neutral(genes), s.Start} }

func run(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	fl := flag.NewFlagSet("train", flag.ContinueOnError)
	fl.SetOutput(stderr)
	out := fl.String("out", "", "the new folder to write the run to")
	resume := fl.String("resume", "", "continue the run in this folder from its last generation")
	from := fl.String("from", filepath.Join("starterbots", "stickleback", "genome.json"), "the genome to start from, in the bot's genome.json format")
	fish := fl.String("fish", DefaultOpponents, "the Starter Bots each genome plays, by name")
	size := fl.Int("size", 8, "genomes in a generation")
	gens := fl.Int("generations", 4, "generations to play (with --resume: raise it to play more)")
	hands := fl.Int("hands", 1500, "hands at each table")
	tables := fl.Int("tables", 2, "tables against each opponent, per genome")
	selTables := fl.Int("select-tables", 4, "tables against each opponent when the generations' best play again")
	seed := fl.Uint64("seed", 1, "the run's seed: its deals and its breeding")
	parallel := fl.Int("parallel", min(4, runtime.NumCPU()), "tables played at once: each seats five copies of its opponent")
	server := fl.String("server", "", "the server whose Starter Bots to play (default: botpoker's)")
	fishDir := fl.String("fish-dir", "", "play the Starter Bots built into this folder by go run ./starterbots/build, not the server's")
	if err := fl.Parse(args); err != nil || fl.NArg() > 0 {
		return 2
	}
	fail := func(code int, err error) int {
		fmt.Fprintln(stderr, "train:", err)
		return code
	}
	genes, err := parseGenes(genesJSON)
	if err != nil {
		return fail(1, err)
	}
	var ck *checkpoint
	dir := *out
	switch {
	case (*out == "") == (*resume == ""):
		return fail(2, errors.New("give --out for a new run or --resume for one to continue"))
	case *resume != "":
		dir = *resume
		var fixed []string
		fl.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "resume", "generations", "parallel", "server", "fish-dir":
			default:
				fixed = append(fixed, "--"+f.Name)
			}
		})
		if len(fixed) > 0 {
			return fail(2, fmt.Errorf("%s: a resumed run keeps its own settings (its checkpoint's)", strings.Join(fixed, ", ")))
		}
		if ck, err = readCheckpoint(dir, genes); err != nil {
			return fail(1, err)
		}
		set := false
		fl.Visit(func(f *flag.Flag) { set = set || f.Name == "generations" })
		if set {
			if *gens < ck.Next {
				return fail(2, fmt.Errorf("--generations %d: the run has played %d", *gens, ck.Next))
			}
			ck.Settings.Generations = *gens
			if err := ck.Settings.check(genes); err != nil {
				return fail(2, err)
			}
		}
	default:
		start, err := os.ReadFile(*from)
		if err != nil {
			return fail(2, fmt.Errorf("the genome to start from: %w (run from the SDK's folder, or give --from)", err))
		}
		g, err := readGenome(genes, start)
		if err != nil {
			return fail(2, fmt.Errorf("%s: %w", *from, err))
		}
		s := Settings{Fish: strings.Split(*fish, ","), Size: *size, Generations: *gens, Hands: *hands,
			Tables: *tables, SelectTables: *selTables, Seed: *seed, Start: g}
		if err := s.check(genes); err != nil {
			return fail(2, err)
		}
		ck = &checkpoint{Settings: s}
	}
	if *parallel < 1 {
		return fail(2, errors.New("--parallel must be at least 1"))
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	found, err := fishpool.Find(ctx, ck.Settings.Fish, *fishDir, *server, getenv)
	if err != nil {
		return fail(1, err)
	}
	var prints []string
	for _, f := range found {
		p, err := fingerprint.Dir(f.Wasm, f.Data)
		if err != nil {
			return fail(1, fmt.Errorf("%s: %w", botlabel.Show(f.Name), err))
		}
		prints = append(prints, p.Hex)
	}
	if ck.Settings.Prints == nil {
		ck.Settings.Prints = prints
	} else if !slices.Equal(ck.Settings.Prints, prints) {
		return fail(1, errors.New("the Starter Bots are not the ones this run started with (their fingerprints differ)"))
	}
	ev := &evaluator{genes: genes, hands: ck.Settings.Hands, parallel: *parallel}
	for _, f := range found {
		p, err := fishpool.Compile(ctx, f)
		if err != nil {
			return fail(1, err)
		}
		ev.opponents = append(ev.opponents, opponent{f.Name, func() (sdk.Bot, error) { return p.Seat() }})
		fmt.Fprintf(stderr, "train: opponent %s  %s\n", botlabel.Show(f.Name), f.Wasm)
	}
	if *resume == "" {
		if err := newRunDir(dir); err != nil {
			return fail(1, err)
		}
	}
	if err := evolve(ctx, dir, genes, ck, ev.score, stderr); err != nil {
		if ctx.Err() != nil {
			fmt.Fprintf(stderr, "train: interrupted; go run ./starterbots/stickleback/train --resume %s continues from its last generation\n", dir)
			return 130
		}
		return fail(1, err)
	}
	fmt.Fprintf(stdout, "%s\n", filepath.Join(dir, "genome.json"))
	return 0
}

// scorer is evaluator.score, or a stand-in.
type scorer func(ctx context.Context, gs []genome, seed uint64, tables int) ([]Score, error)

// evolve plays ck's run from its next generation to its end, writing
// curve.jsonl, a checkpoint after every generation, and genome.json.
func evolve(ctx context.Context, dir string, genes []Gene, ck *checkpoint, score scorer, log io.Writer) error {
	s := ck.Settings
	src := gaRNG(s)
	if ck.RNG != nil {
		if err := src.UnmarshalBinary(ck.RNG); err != nil {
			return fmt.Errorf("checkpoint: %w", err)
		}
	}
	rng := rand.New(src)
	ctrl := controls(genes, s)
	if ck.Pop == nil {
		var err error
		if ck.Pop, err = populate(rng, genes, s.Size, ctrl, ctrl, mutation(0)); err != nil {
			return err
		}
		ck.Candidates = ctrl
	}
	curve, err := openCurve(filepath.Join(dir, "curve.jsonl"), ck.CurveRows)
	if err != nil {
		return err
	}
	defer curve.Close()
	isControl := func(g genome) string {
		for i, c := range ctrl {
			if slices.Equal(g, c) {
				return [...]string{"neutral", "start"}[i]
			}
		}
		return ""
	}
	for gen := ck.Next; gen < s.Generations; gen++ {
		start := time.Now()
		seed := genSeed(s, gen)
		scores, err := score(ctx, ck.Pop, seed, s.Tables)
		if err != nil {
			return fmt.Errorf("generation %d: %w", gen, err)
		}
		for i, g := range ck.Pop {
			if err := curve.row(genes, s, "train", gen, i, seed, s.Tables, g, scores[i], isControl(g)); err != nil {
				return err
			}
		}
		ranks := rank(ck.Pop, scores)
		fits := make([]float64, len(ranks))
		for i, r := range ranks {
			fits[i] = r.score.Fitness
		}
		med := median(fits)
		if err := curve.write(map[string]any{"stage": "generation", "gen": gen, "best": ranks[0].score.Fitness,
			"median": med, "seconds": time.Since(start).Seconds()}); err != nil {
			return err
		}
		fmt.Fprintf(log, "train: generation %d of %d: best %+.2f, median %+.2f, %s\n", gen+1, s.Generations,
			ranks[0].score.Fitness, med, time.Since(start).Round(time.Second))
		for _, r := range ranks {
			if isControl(r.g) == "" {
				if !slices.ContainsFunc(ck.Candidates, func(c genome) bool { return slices.Equal(c, r.g) }) {
					ck.Candidates = append(ck.Candidates, r.g)
				}
				break
			}
		}
		parents := make([]genome, 0, max(3, s.Size/3))
		for _, r := range ranks[:min(len(ranks), max(3, s.Size/3))] {
			parents = append(parents, r.g)
		}
		if ck.Pop, err = populate(rng, genes, s.Size, append(slices.Clone(ctrl), parents[:2]...), parents, mutation(gen)); err != nil {
			return err
		}
		ck.Next = gen + 1
		if ck.RNG, err = src.MarshalBinary(); err != nil {
			return err
		}
		ck.CurveRows = curve.rows
		if err := writeCheckpoint(dir, ck); err != nil {
			return err
		}
	}
	// The generations' best and the controls play again, on deals none of
	// them was chosen on.
	seed := selectSeed(s)
	scores, err := score(ctx, ck.Candidates, seed, s.SelectTables)
	if err != nil {
		return fmt.Errorf("selection: %w", err)
	}
	for i, g := range ck.Candidates {
		if err := curve.row(genes, s, "selection", -1, i, seed, s.SelectTables, g, scores[i], isControl(g)); err != nil {
			return err
		}
	}
	best := rank(ck.Candidates, scores)[0]
	if err := curve.write(map[string]any{"stage": "winner", "fitness": best.score.Fitness, "control": isControl(best.g),
		"seed": seed, "genome": named(genes, best.g)}); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(named(genes, best.g), "", "  ")
	if err != nil {
		return err
	}
	if c := isControl(best.g); c != "" {
		fmt.Fprintf(log, "train: the %s genome won the selection: no genome bred in this run beat it on fresh deals\n", c)
	}
	return writeFile(filepath.Join(dir, "genome.json"), append(raw, '\n'))
}

func median(xs []float64) float64 {
	s := slices.Clone(xs)
	slices.Sort(s)
	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}
	return (s[n/2-1] + s[n/2]) / 2
}

// newRunDir makes a new run's folder, and any folders above it that are
// missing (--out runs/first in a folder with no runs/). A folder that
// already exists is refused: it may hold another run.
func newRunDir(dir string) error {
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	return os.Mkdir(dir, 0o755)
}

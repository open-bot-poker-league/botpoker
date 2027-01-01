// Command selfplay plays the hands Piranha's trainer learns from
// (train/train.py starts it; see docs/training.md). The net being trained
// and its earlier snapshots play natively, through package nn, the code
// the bot itself runs; the other chairs are the server's published
// Starter Bots, each in the engine's sandbox, as at a real table.
//
// The opponents come from the server's pool, fetched into botpoker's
// folder, or with --fish-dir from a folder built by starterbots/build
// (package fishpool).
//
// selfplay starts once per training run: it finds and seats the
// opponents, prints one JSON line {"ready": ...} on standard output, then
// plays a round for each JSON line it reads on standard input:
//
//	{"weights": "w.bin", "snapshots": ["s1.bin"], "samples": 32768, "seed": 7, "out": "batch.bin"}
//
// and answers each with one JSON line: {"out", "samples", "hands",
// "learner_bb100", "seconds"}, or {"error"}. weights and snapshots are
// weights files (piranha.bin's format); out is a batch file (record.go).
// It exits at the end of its input.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/botlabel"
	"github.com/open-bot-poker-league/botpoker/internal/compilechild"
	"github.com/open-bot-poker-league/botpoker/internal/session"
	"github.com/open-bot-poker-league/botpoker/starterbots/piranha/nn"
)

func main() {
	compilechild.Serve() // a compile child is this program run again
	session.CompileWith(compilechild.Compile)
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv))
}

// request is one round's line on standard input.
type request struct {
	Weights   string   `json:"weights"`
	Snapshots []string `json:"snapshots"`
	Samples   int      `json:"samples"`
	Seed      uint64   `json:"seed"`
	Out       string   `json:"out"`
	Logits    string   `json:"logits,omitempty"` // also write every record's 13 logits here, float32 (the parity check)
}

// answer is one round's line on standard output.
type answer struct {
	Out          string  `json:"out,omitempty"`
	Samples      int     `json:"samples,omitempty"`
	Hands        int     `json:"hands,omitempty"`
	LearnerBB100 float64 `json:"learner_bb100"`
	Seconds      float64 `json:"seconds,omitempty"`
	Error        string  `json:"error,omitempty"`
}

func run(args []string, in io.Reader, out, log io.Writer, getenv func(string) string) int {
	fl := flag.NewFlagSet("selfplay", flag.ContinueOnError)
	fl.SetOutput(log)
	workers := fl.Int("workers", min(4, runtime.NumCPU()), "tables played at once: each holds its own copy of every opponent")
	learners := fl.Int("learners", 2, "chairs at each table that play the net being trained")
	snapshots := fl.Int("snapshots", 1, "chairs at each table that play earlier weights")
	opponents := fl.String("opponents", DefaultOpponents, "the Starter Bots in the other chairs, by name (empty: none)")
	server := fl.String("server", "", "the server whose Starter Bots to play (default: botpoker's)")
	fishDir := fl.String("fish-dir", "", "play the Starter Bots built into this folder by go run ./starterbots/build, not the server's")
	if err := fl.Parse(args); err != nil {
		return 2
	}
	var names []string
	if *opponents != "" {
		names = strings.Split(*opponents, ",")
	}
	t := Table{Learners: *learners, Snapshots: *snapshots}
	if *workers < 1 || t.Learners < 1 || t.Snapshots < 0 || t.Learners+t.Snapshots > chairs || chairs-t.Learners-t.Snapshots > len(names) {
		fmt.Fprintf(log, "selfplay: %d learner and %d snapshot chairs leave %d of %d chairs to %d opponents\n",
			t.Learners, t.Snapshots, chairs-t.Learners-t.Snapshots, chairs, len(names))
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	ws := make([]*worker, *workers)
	for i := range ws {
		ws[i] = &worker{}
	}
	var opp *seated
	if len(names) > 0 {
		var err error
		if opp, err = setUpOpponents(ctx, names, *fishDir, *server, *workers, log, getenv); err != nil {
			fmt.Fprintln(log, "selfplay:", err)
			return 1
		}
		defer opp.close()
		for i, w := range ws {
			w.opp, w.idx = opp, i
		}
	}
	enc := json.NewEncoder(out)
	enc.Encode(map[string]any{"ready": true, "workers": *workers, "opponents": names, "record_size": RecordSize})

	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 1<<16), 1<<20)
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) == "" {
			continue
		}
		var req request
		a := answer{}
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			a.Error = "not a round: " + err.Error()
		} else if a, err = round(req, t, ws); err != nil {
			a = answer{Error: botlabel.Escape(err.Error())} // it can name a file in the run folder
		}
		if err := enc.Encode(a); err != nil {
			return 1
		}
		if opp != nil {
			if err := opp.reseat(log); err != nil {
				fmt.Fprintln(log, "selfplay:", err)
				return 1
			}
		}
		if ctx.Err() != nil {
			return 130
		}
	}
	return 0
}

// setUpOpponents finds the named fish and seats them.
func setUpOpponents(ctx context.Context, names []string, dir, server string, workers int, log io.Writer, getenv func(string) string) (*seated, error) {
	fish, err := findOpponents(ctx, names, dir, server, log, getenv)
	if err != nil {
		return nil, err
	}
	return seatOpponents(ctx, fish, workers)
}

// round plays req.
func round(req request, t Table, ws []*worker) (answer, error) {
	if req.Samples < 1 || req.Out == "" || req.Weights == "" {
		return answer{}, errors.New("a round needs weights, samples and out")
	}
	start := time.Now()
	net, err := loadNet(req.Weights)
	if err != nil {
		return answer{}, err
	}
	r := Round{Net: net, Samples: req.Samples, Seed: req.Seed, Logits: req.Logits != ""}
	for _, p := range req.Snapshots {
		n, err := loadNet(p)
		if err != nil {
			return answer{}, err
		}
		r.Snapshots = append(r.Snapshots, n)
	}
	res := play(r, t, ws)
	if err := writeFile(req.Out, func(w io.Writer) error { return writeBatch(w, res.Records) }); err != nil {
		return answer{}, err
	}
	if req.Logits != "" {
		if err := writeFile(req.Logits, func(w io.Writer) error { return writeLogits(w, res.Logits) }); err != nil {
			return answer{}, err
		}
	}
	bb100 := 0.0
	if res.LearnerHands > 0 {
		bb100 = 100 * res.LearnerChips / float64(res.LearnerHands)
	}
	return answer{Out: req.Out, Samples: len(res.Records), Hands: res.Hands, LearnerBB100: bb100, Seconds: time.Since(start).Seconds()}, nil
}

func loadNet(path string) (*nn.Net, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	n, err := nn.Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return n, nil
}

// writeFile writes path through a buffer, beside it first and then moved
// into place, so a reader never sees half a file. The new file is made in a
// folder of its own, so a link in a run folder from somebody else is replaced
// and never written through.
func writeFile(path string, write func(io.Writer) error) error {
	dir, err := os.MkdirTemp(filepath.Dir(path), ".new-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	tmp := filepath.Join(dir, filepath.Base(path))
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	w := bufio.NewWriterSize(f, 1<<20)
	err = write(w)
	if err == nil {
		err = w.Flush()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// writeLogits writes ls as float32 little endian, 13 to a record.
func writeLogits(w io.Writer, ls [][nn.NActions]float32) error {
	b := make([]byte, 4*nn.NActions)
	for _, l := range ls {
		for i, v := range l {
			putFloat(b[4*i:], v)
		}
		if _, err := w.Write(b); err != nil {
			return err
		}
	}
	return nil
}

package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/open-bot-poker-league/botpoker/engine"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
	"github.com/open-bot-poker-league/botpoker/starterbots/internal/fishpool"
	"github.com/open-bot-poker-league/botpoker/starterbots/piranha/nn"
)

// goldenRecord is the record testdata/record.bin holds; train/nets.py's
// check reads the same file and expects these values.
func goldenRecord() Record {
	var r Record
	r.Obs.N = 3
	r.Obs.Ones[0], r.Obs.Ones[1], r.Obs.Ones[2] = 5, 300, 823
	for i := range r.Obs.Reals {
		r.Obs.Reals[i] = float32(i) / 8
	}
	for i := range r.Others {
		r.Others[i] = uint16(10 + i)
	}
	r.Others[8], r.Others[9] = none, none
	r.Entry, r.Street, r.Mask = 4, 2, 0b1_0000_0001_0011
	r.LogP, r.Reward, r.Equity = -1.25, -3.5, 0.375
	return r
}

// The batch file is byte for byte testdata/record.bin: one header and
// the golden record twice.
func TestBatchLayout(t *testing.T) {
	if RecordSize != 868 {
		t.Fatalf("RecordSize %d", RecordSize)
	}
	var buf bytes.Buffer
	if err := writeBatch(&buf, []Record{goldenRecord(), goldenRecord()}); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("SELFPLAY_WRITE_GOLDEN") != "" {
		if err := os.WriteFile("testdata/record.bin", buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile("testdata/record.bin")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(buf.Bytes(), want) {
		t.Fatal("the batch file differs from testdata/record.bin")
	}
	b := buf.Bytes()
	if string(b[:4]) != "PTB1" || binary.LittleEndian.Uint32(b[4:]) != RecordSize || binary.LittleEndian.Uint64(b[8:]) != 2 || len(b) != headerSize+2*RecordSize {
		t.Fatalf("header % x, %d bytes", b[:16], len(b))
	}
	// Spot fields at their documented offsets.
	rec := b[headerSize:]
	if binary.LittleEndian.Uint16(rec[2*3:]) != none || binary.LittleEndian.Uint16(rec[2*2:]) != 823 {
		t.Fatal("ones")
	}
	o := 2*nn.MaxOnes + 4*nn.R
	if binary.LittleEndian.Uint16(rec[o:]) != 10 || binary.LittleEndian.Uint16(rec[o+18:]) != none {
		t.Fatal("others")
	}
	o += 2 * nOthers
	if rec[o] != 4 || rec[o+1] != 2 || binary.LittleEndian.Uint16(rec[o+2:]) != 0b1_0000_0001_0011 {
		t.Fatal("entry, street, mask")
	}
	if math.Float32frombits(binary.LittleEndian.Uint32(rec[o+4:])) != -1.25 || math.Float32frombits(binary.LittleEndian.Uint32(rec[o+12:])) != 0.375 {
		t.Fatal("logp, equity")
	}
}

// zeroWeights is a weights file of zeros: every legal entry equally likely.
func zeroWeights(t *testing.T) string {
	t.Helper()
	data := make([]byte, nn.Size)
	copy(data, nn.WeightsMagic)
	p := filepath.Join(t.TempDir(), "w.bin")
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func netOf(t *testing.T, path string) *nn.Net {
	t.Helper()
	n, err := loadNet(path)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// A round without opponents: every chair is a net. Its records are what
// the format says, the same seed plays the same round, and the chips the
// learner chairs win are the chips they lose when all six learn.
func TestRound(t *testing.T) {
	t.Parallel()
	net := netOf(t, zeroWeights(t))
	ws := []*worker{{}, {}}
	r := Round{Net: net, Samples: 120, Seed: 9, Logits: true}
	a := play(r, Table{Learners: 2, Snapshots: 4}, ws)
	if len(a.Records) < 120 || len(a.Logits) != len(a.Records) || a.Hands == 0 {
		t.Fatalf("%d records, %d logits, %d hands", len(a.Records), len(a.Logits), a.Hands)
	}
	for i, rec := range a.Records {
		if !rec.Mask.Has(int(rec.Entry)) || rec.LogP > 0 || rec.Equity < 0 || rec.Equity > 1 || rec.Street > 3 || rec.Obs.N == 0 {
			t.Fatalf("record %d: %+v", i, rec)
		}
		if got := float32(nn.LogProb(&a.Logits[i], rec.Mask, int(rec.Entry))); got != rec.LogP {
			t.Fatalf("record %d: logp %v, its logits give %v", i, rec.LogP, got)
		}
	}
	b := play(r, Table{Learners: 2, Snapshots: 4}, []*worker{{}, {}})
	if !reflect.DeepEqual(a, b) {
		t.Fatal("the same round played twice differs")
	}
	all := play(Round{Net: net, Samples: 60, Seed: 3}, Table{Learners: 6}, ws)
	if math.Abs(all.LearnerChips) > 1e-6 || all.LearnerHands != 6*all.Hands {
		t.Fatalf("six learners won %v over %d chair-hands of %d hands", all.LearnerChips, all.LearnerHands, all.Hands)
	}
}

func TestEquity(t *testing.T) {
	c := func(s string) []engine.Card {
		var out []engine.Card
		for i := 0; i < len(s); i += 2 {
			k, err := engine.ParseCard(s[i : i+2])
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, k)
		}
		return out
	}
	h := func(s string) [2]engine.Card { x := c(s); return [2]engine.Card{x[0], x[1]} }
	board := c("2c7d9hJsQs")
	for _, tc := range []struct {
		hole string
		opp  []string
		want float64
	}{
		{"AsKs", []string{"3c4d"}, 1},
		{"3c4d", []string{"AsKs"}, 0},
		{"AhKc", []string{"AdKd"}, 0.5},
		{"AhKc", []string{"AdKd", "AcKh"}, 1.0 / 3},
		{"AhKc", nil, 1},
	} {
		var opp [][2]engine.Card
		for _, o := range tc.opp {
			opp = append(opp, h(o))
		}
		if got := equity(h(tc.hole), opp, board, nil); math.Abs(got-tc.want) > 1e-12 {
			t.Fatalf("%s vs %v: %v, want %v", tc.hole, tc.opp, got, tc.want)
		}
	}
}

// The protocol: a ready line, then an answer per round line, and the batch
// file the answer names.
func TestProtocol(t *testing.T) {
	t.Parallel()
	w := zeroWeights(t)
	dir := t.TempDir()
	out := filepath.Join(dir, "b.bin")
	quoted := func(path string) string { // as JSON: on Windows a path has backslashes
		b, err := json.Marshal(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	lines := []string{
		`{"weights": ` + quoted(w) + `, "samples": 40, "seed": 1, "out": ` + quoted(out) + `}`,
		`not json`,
		`{"weights": ` + quoted(filepath.Join(dir, "none.bin")) + `, "samples": 40, "out": ` + quoted(out) + `}`,
	}
	var stdout, stderr bytes.Buffer
	code := run([]string{"--workers", "2", "--opponents", "", "--snapshots", "4"}, strings.NewReader(strings.Join(lines, "\n")+"\n"), &stdout, &stderr, func(string) string { return "" })
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	dec := json.NewDecoder(&stdout)
	var ready map[string]any
	if err := dec.Decode(&ready); err != nil || ready["ready"] != true || ready["record_size"] != float64(RecordSize) {
		t.Fatalf("ready %v %v", ready, err)
	}
	var a answer
	if err := dec.Decode(&a); err != nil || a.Error != "" || a.Samples < 40 || a.Out != out {
		t.Fatalf("answer %+v %v", a, err)
	}
	b, err := os.ReadFile(out)
	if err != nil || binary.LittleEndian.Uint64(b[8:]) != uint64(a.Samples) || len(b) != headerSize+a.Samples*RecordSize {
		t.Fatalf("batch of %d bytes for %d samples (%v)", len(b), a.Samples, err)
	}
	for _, want := range []string{"not a round", "none.bin"} {
		var e answer
		if err := dec.Decode(&e); err != nil || !strings.Contains(e.Error, want) {
			t.Fatalf("want an error naming %q: %+v %v", want, e, err)
		}
	}
	if code := run([]string{"--opponents", "", "--snapshots", "1"}, strings.NewReader(""), &stdout, &stderr, func(string) string { return "" }); code != 2 {
		t.Fatalf("three empty chairs and no opponents: exit %d", code)
	}
}

// buildWasm builds the Go bot in pkg (relative to this folder) as a module.
func buildWasm(t *testing.T, pkg string) string {
	t.Helper()
	wasm := filepath.Join(t.TempDir(), filepath.Base(pkg)+".wasm")
	build := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-ldflags=-buildid=", "-buildmode=c-shared", "-o", wasm, pkg)
	build.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return wasm
}

// Opponents play from their modules in the sandbox, each worker with its
// own copies, and one that faults is seated again after the round.
func TestOpponentsInTheSandbox(t *testing.T) {
	t.Parallel()
	testtier.Push(t)
	perch, bass := buildWasm(t, "../../../perch"), buildWasm(t, "../../../bass")
	exits := buildWasm(t, "../../../../internal/arena/testdata/guests/exit")
	ops := []fishpool.Fish{{Name: "Perch", Wasm: perch}, {Name: "Bass", Wasm: bass}, {Name: "Perch2", Wasm: perch}}
	s, err := seatOpponents(context.Background(), ops, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	if s.bots[0][0] == s.bots[1][0] {
		t.Fatal("two workers share a copy")
	}
	ws := []*worker{{opp: s, idx: 0}, {opp: s, idx: 1}}
	res := play(Round{Net: netOf(t, zeroWeights(t)), Samples: 200, Seed: 4}, Table{Learners: 2, Snapshots: 1}, ws)
	if len(res.Records) < 200 {
		t.Fatalf("%d records", len(res.Records))
	}
	for _, b := range append(s.bots[0], s.bots[1]...) {
		if r := b.Report(); r.Fault != nil || r.Decisions == 0 {
			t.Fatalf("an opponent: %d decisions, fault %v", r.Decisions, r.Fault)
		}
	}
	// A module that exits at its first move faults; reseat replaces it, and
	// the worker's next round plays the new copy, not the closed one.
	bad, err := seatOpponents(context.Background(), []fishpool.Fish{{Name: "Perch", Wasm: perch}, {Name: "Bass", Wasm: bass}, {Name: "Exits", Wasm: exits}}, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer bad.close()
	ws = []*worker{{opp: bad, idx: 0}}
	first := bad.bots[0][2]
	play(Round{Net: netOf(t, zeroWeights(t)), Samples: 50, Seed: 5}, Table{Learners: 2, Snapshots: 1}, ws)
	if first.Report().Fault == nil {
		t.Fatal("the exit guest played without a fault")
	}
	var log bytes.Buffer
	if err := bad.reseat(&log); err != nil {
		t.Fatal(err)
	}
	fresh := bad.bots[0][2]
	if fresh == first || !strings.Contains(log.String(), "Exits faulted") {
		t.Fatalf("not seated again: %q", log.String())
	}
	if got := ws[0].opponents()[2]; got != fresh {
		t.Fatal("the worker still holds the closed copy")
	}
	play(Round{Net: netOf(t, zeroWeights(t)), Samples: 50, Seed: 6}, Table{Learners: 2, Snapshots: 1}, ws)
	if fresh.Report().Decisions == 0 {
		t.Fatal("the next round did not play the new copy")
	}
}

// What an opponent draws from its Rand changes nothing but its own play: not
// the cards, the chairs, nor another bot's moves.
func TestOpponentsHaveTheirOwnRand(t *testing.T) {
	t.Parallel()
	testtier.Push(t)
	round := func(pkg string) Result {
		wasm := buildWasm(t, pkg)
		s, err := seatOpponents(context.Background(), []fishpool.Fish{{Name: "A", Wasm: wasm}, {Name: "B", Wasm: wasm}, {Name: "C", Wasm: wasm}}, 2)
		if err != nil {
			t.Fatal(err)
		}
		defer s.close()
		res := play(Round{Net: netOf(t, zeroWeights(t)), Samples: 200, Seed: 4}, Table{Learners: 2, Snapshots: 1}, []*worker{{opp: s, idx: 0}, {opp: s, idx: 1}})
		for _, b := range append(s.bots[0], s.bots[1]...) {
			if r := b.Report(); r.Fault != nil || r.Decisions == 0 {
				t.Fatalf("%s: %d decisions, fault %v", pkg, r.Decisions, r.Fault)
			}
		}
		return res
	}
	if !reflect.DeepEqual(round("../../../../internal/arena/testdata/guests/caller"), round("./testdata/drawer")) {
		t.Fatal("the round changes with what the opponents draw")
	}
}

// The default opponents don't need Perch: the league can stop marking it as
// an opponent. train.py passes its own default, which has to be the same.
func TestDefaultOpponents(t *testing.T) {
	var marked []fishpool.Fish
	for _, n := range []string{"Archerfish", "Bass", "Piranha", "Stickleback", "Sturgeon"} {
		marked = append(marked, fishpool.Fish{Name: n})
	}
	if _, err := fishpool.Pick(marked, strings.Split(DefaultOpponents, ",")); err != nil {
		t.Error(err)
	}
	py, err := os.ReadFile(filepath.Join("..", "train.py"))
	if err != nil {
		t.Fatal(err)
	}
	if want := `"--opponents", default="` + DefaultOpponents + `"`; !strings.Contains(string(py), want) {
		t.Errorf("train.py has no %s", want)
	}
}

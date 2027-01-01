package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-bot-poker-league/botpoker/engine"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
	"github.com/open-bot-poker-league/botpoker/sdk"
	"github.com/open-bot-poker-league/botpoker/starterbots/sturgeon/cfr6"
)

// testConfig is Sturgeon's training with its phases (linear CFR's
// discounts, then pruning) shrunk to fit a test's few thousand iterations.
func testConfig() Config {
	c := DefaultConfig()
	c.DiscountEvery, c.LinearUntil, c.PruneAfter = 500, 2000, 1500
	return c
}

const testCapacity = 1 << 16

func train(t *testing.T, tr *Trainer, n int64) {
	t.Helper()
	if err := tr.Run(context.Background(), n); err != nil {
		t.Fatal(err)
	}
}

func save(t *testing.T, tr *Trainer, name string) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := tr.Save(path); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func blueprint(t *testing.T, tr *Trainer) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), "cfr6.bp")
	if _, err := tr.WriteBlueprint(path, 1); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A run saved, loaded and continued is the run that never stopped: the
// same state file and the same blueprint, byte for byte, through a
// discount, the start of pruning and a table of another size.
func TestResumeIsTheUninterruptedRun(t *testing.T) {
	straight := New(testConfig(), testCapacity, 1)
	train(t, straight, 3000)
	want, wantBP := save(t, straight, "a"), blueprint(t, straight)

	for _, c := range []struct {
		stop     int64
		capacity int
	}{{1250, 0}, {1500, 1 << 17}} {
		first := New(testConfig(), testCapacity, 1)
		train(t, first, c.stop)
		path := filepath.Join(t.TempDir(), stateFile)
		if err := first.Save(path); err != nil {
			t.Fatal(err)
		}
		tr, err := Load(path, c.capacity, 1)
		if err != nil {
			t.Fatal(err)
		}
		if tr.Iterations() != c.stop || tr.T.Used() != first.T.Used() {
			t.Fatalf("loaded at %d with %d infosets, saved at %d with %d", tr.Iterations(), tr.T.Used(), c.stop, first.T.Used())
		}
		train(t, tr, 3000-c.stop)
		got := save(t, tr, "b")
		if c.capacity != 0 { // the header records the table's size, and only that differs
			gh, grecs := stateParts(t, got)
			wh, wrecs := stateParts(t, want)
			if gh["capacity"] != float64(c.capacity) {
				t.Errorf("capacity %v in the header, want %d", gh["capacity"], c.capacity)
			}
			gh["capacity"] = wh["capacity"]
			got = stateFrom(gh, grecs)
			if !bytes.Equal(grecs, wrecs) {
				t.Errorf("stopped at %d, capacity %d: the records differ from the uninterrupted run's", c.stop, c.capacity)
			}
			want = stateFrom(wh, wrecs)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("stopped at %d, capacity %d: the state differs from the uninterrupted run's", c.stop, c.capacity)
		}
		if got := blueprint(t, tr); !bytes.Equal(got, wantBP) {
			t.Errorf("stopped at %d, capacity %d: the blueprint differs from the uninterrupted run's", c.stop, c.capacity)
		}
	}
}

// What the trainer writes is what the bot reads, and plays legal moves
// from.
func TestTheBotPlaysTheBlueprint(t *testing.T) {
	tr := New(testConfig(), testCapacity, 1)
	train(t, tr, 2000)
	bp, err := cfr6.ParseBlueprint(blueprint(t, tr))
	if err != nil {
		t.Fatal(err)
	}
	if bp.Header.Iterations != 2000 || bp.Header.Infosets == 0 || bp.Header.Abstraction != cfr6.AbstractionID {
		t.Fatalf("header %+v", bp.Header)
	}
	bot := cfr6.NewBot(bp)
	r := rand.New(rand.NewPCG(3, 4))
	for hand := 1; hand <= 500; hand++ {
		deck := r.Perm(52)
		cs := make([]engine.Card, engine.RingCards(6))
		for i := range cs {
			cs[i] = engine.Card(deck[i])
		}
		stacks := make([]int, 6)
		for i := range stacks {
			stacks[i] = 4000 + r.IntN(36000)
		}
		h, err := engine.NewRingHand(stacks, r.IntN(6), 50, 100, cs)
		if err != nil {
			t.Fatal(err)
		}
		for !h.Over() {
			s := sdk.RingState(h, hand, h.ToAct(), 100, r)
			a := bot.Act(s)
			if !s.Legal.Allows(a) {
				t.Fatalf("hand %d: %v is not legal (%+v)", hand, a, s.Legal)
			}
			if err := sdk.PlayRing(h, a); err != nil {
				t.Fatal(err)
			}
		}
	}
	if bot.Decisions == 0 || bot.Fallbacks == bot.Decisions {
		t.Fatalf("decisions %d, fallbacks %d", bot.Decisions, bot.Fallbacks)
	}
}

// testdata/small.bp is what this trainer writes in 20,000 iterations on one
// worker with Sturgeon's settings: the trainer still trains the bot.
func TestTheTrainerWritesSmallBP(t *testing.T) {
	testtier.Push(t)
	want := smallBP(t)
	tr := New(DefaultConfig(), 1<<19, 1)
	train(t, tr, 20_000)
	if !bytes.Equal(blueprint(t, tr), want) {
		t.Fatal("the trainer's 20,000 iterations differ from testdata/small.bp")
	}
}

// Workers share the table without locks; the race detector checks every
// access is atomic.
func TestWorkersShareTheTable(t *testing.T) {
	testtier.Push(t)
	tr := New(testConfig(), testCapacity, 4)
	train(t, tr, 3000)
	if tr.Iterations() != 3000 || tr.T.Used() == 0 {
		t.Fatalf("%d iterations, %d infosets", tr.Iterations(), tr.T.Used())
	}
	if _, err := Load(filepath.Join(t.TempDir(), "none"), 0, 1); err == nil {
		t.Fatal("loaded a file that does not exist")
	}
	path := filepath.Join(t.TempDir(), stateFile)
	if err := tr.Save(path); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path, 0, 4); err != nil {
		t.Fatal(err)
	}
}

// A table takes keys up to its share of 70%, however many of them want the same
// slot, and then refuses new ones and still finds the old.
func TestATableFillsToItsShare(t *testing.T) {
	const capacity = 1 << 10
	T, most := NewTable(capacity), int(maxInfosets(capacity))
	key := func(n int) uint64 { return uint64(n+1) * capacity } // all of them start at slot 0
	for n := range most {
		if at := T.Slot(key(n)); at != n {
			t.Fatalf("key %d of %d: slot %d", n, most, at)
		}
	}
	if at := T.Slot(key(most)); at != -1 || T.Refused() != 1 || T.Used() != int64(most) {
		t.Errorf("one key more: slot %d, %d refused, %d used of %d", at, T.Refused(), T.Used(), most)
	}
	if at := T.Slot(key(most - 1)); at != most-1 {
		t.Errorf("the last key again: slot %d", at)
	}
}

// A search ends in a table without a free slot, which tiny ones can come to.
func TestASearchOfAFullTableEnds(t *testing.T) {
	for capacity := 1; capacity <= 16; capacity *= 2 {
		T := NewTable(capacity)
		for i := range T.keys {
			T.keys[i] = uint64(i + 1)
		}
		T.used.Store(int64(capacity))
		at := make(chan int, 1)
		go func() { at <- T.Slot(1000) }()
		select {
		case i := <-at:
			if i != -1 || T.Refused() != 1 {
				t.Errorf("%d slots: slot %d, %d refused", capacity, i, T.Refused())
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%d slots: the search doesn't end", capacity)
		}
	}
}

// stateParts splits a state file into its header and records, and puts
// them back together with a sha256 that matches, so a test can damage one
// part at a time.
func stateParts(t *testing.T, b []byte) (map[string]any, []byte) {
	t.Helper()
	n := binary.LittleEndian.Uint32(b[12:])
	var h map[string]any
	if err := json.Unmarshal(b[16:16+n], &h); err != nil {
		t.Fatal(err)
	}
	return h, b[16+n : len(b)-sha256.Size]
}

func stateFrom(h map[string]any, recs []byte) []byte {
	head, _ := json.Marshal(h)
	var b bytes.Buffer
	b.WriteString(stateMagic)
	binary.Write(&b, binary.LittleEndian, [2]uint32{stateVersion, uint32(len(head))})
	b.Write(head)
	b.Write(recs)
	sum := sha256.Sum256(b.Bytes())
	return append(b.Bytes(), sum[:]...)
}

// A state file that isn't one Save wrote, or doesn't fit this code, is
// refused with what is wrong.
func TestLoadRefusesABadState(t *testing.T) {
	tr := New(testConfig(), 1<<14, 1)
	train(t, tr, 600)
	good := save(t, tr, "a")
	h, recs := stateParts(t, good)
	if _, err := load(bytes.NewReader(stateFrom(h, recs)), 0, 1); err != nil {
		t.Fatalf("stateFrom's rebuilt file: %v", err)
	}
	edit := func(change func(h map[string]any, recs []byte) []byte) []byte {
		h, recs := stateParts(t, good)
		return change(h, bytes.Clone(recs))
	}
	recSwap := func(h map[string]any, recs []byte) []byte {
		a, b := bytes.Clone(recs[:recordSize]), bytes.Clone(recs[recordSize:2*recordSize])
		copy(recs, b)
		copy(recs[recordSize:], a)
		return stateFrom(h, recs)
	}
	nan := func(off int) func(h map[string]any, recs []byte) []byte {
		return func(h map[string]any, recs []byte) []byte {
			binary.LittleEndian.PutUint32(recs[recordSize+off:], math.Float32bits(float32(math.NaN())))
			return stateFrom(h, recs)
		}
	}
	flip := bytes.Clone(good)
	flip[len(flip)/2] ^= 1
	for _, c := range []struct {
		name, want string
		raw        []byte
		capacity   int
	}{
		{"empty", "too short", nil, 0},
		{"another file", "not a training state", append([]byte("CFR6BP01"), good[8:]...), 0},
		{"another version", "format 2", func() []byte { b := bytes.Clone(good); b[8] = 2; return b }(), 0},
		{"a byte flipped", "sha256 does not match", flip, 0},
		{"cut short", "ends at infoset", good[:len(good)-100], 0},
		{"cut before the sha256", "ends before its sha256", good[:len(good)-1], 0},
		{"a byte after it", "more after its sha256", append(bytes.Clone(good), 0), 0},
		{"another abstraction", "trained on abstraction cfr6-v2", edit(func(h map[string]any, recs []byte) []byte {
			h["abstraction"] = "cfr6-v2"
			return stateFrom(h, recs)
		}), 0},
		{"an abstraction with a terminal's codes", `trained on abstraction cfr6\x1b[2J with`, edit(func(h map[string]any, recs []byte) []byte {
			h["abstraction"] = "cfr6\x1b[2J"
			return stateFrom(h, recs)
		}), 0},
		{"an unknown field with them", `unknown field "extra\x1b[2J"`, edit(func(h map[string]any, recs []byte) []byte {
			h["extra\x1b[2J"] = 1
			return stateFrom(h, recs)
		}), 0},
		{"an unknown field", "unknown field", edit(func(h map[string]any, recs []byte) []byte {
			h["extra"] = 1
			return stateFrom(h, recs)
		}), 0},
		{"a discount missing", "0 discounts after 600 iterations", edit(func(h map[string]any, recs []byte) []byte {
			h["discounts"] = 0
			return stateFrom(h, recs)
		}), 0},
		{"bad settings", "limp_prob", edit(func(h map[string]any, recs []byte) []byte {
			h["config"].(map[string]any)["limp_prob"] = 1.5
			return stateFrom(h, recs)
		}), 0},
		{"more infosets than records", "ends at infoset", edit(func(h map[string]any, recs []byte) []byte {
			h["infosets"] = h["infosets"].(float64) + 1
			return stateFrom(h, recs)
		}), 0},
		{"fewer infosets than records", "sha256 does not match", edit(func(h map[string]any, recs []byte) []byte {
			h["infosets"] = h["infosets"].(float64) - 1
			return stateFrom(h, recs)
		}), 0},
		{"keys out of order", "not ascending", edit(recSwap), 0},
		{"a key twice", "not ascending", edit(func(h map[string]any, recs []byte) []byte {
			copy(recs[recordSize:recordSize+8], recs[:8])
			return stateFrom(h, recs)
		}), 0},
		{"a regret not a number", "not a number", edit(nan(12)), 0},
		{"a sum not a number", "not a number", edit(nan(12 + 4*cfr6.NumActions)), 0},
		{"a negative sum", "negative sum", edit(func(h map[string]any, recs []byte) []byte {
			binary.LittleEndian.PutUint32(recs[recordSize+12+4*cfr6.NumActions:], math.Float32bits(-1))
			return stateFrom(h, recs)
		}), 0},
		{"a table too small", "give a larger capacity", good, 1 << 8},
		{"a table too large", "takes 22 GiB; if you want that, give --capacity 536870912", edit(func(h map[string]any, recs []byte) []byte {
			h["capacity"] = 1 << 29
			return stateFrom(h, recs)
		}), 0},
		{"a table no computer has", "asks for a table of 4611686018427387904 slots", edit(func(h map[string]any, recs []byte) []byte {
			h["capacity"] = 1 << 62
			return stateFrom(h, recs)
		}), 0},
	} {
		_, err := load(bytes.NewReader(c.raw), c.capacity, 1)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want an error saying %q", c.name, err, c.want)
		}
	}
	if _, err := load(bytes.NewReader(good), 0, 1); err != nil {
		t.Fatalf("the good file: %v", err)
	}
	// A run with a larger table goes on when the coach says so.
	large := edit(func(h map[string]any, recs []byte) []byte {
		h["capacity"] = 1 << 29
		return stateFrom(h, recs)
	})
	if tr, err := load(bytes.NewReader(large), 1<<14, 1); err != nil || len(tr.T.keys) != 1<<14 {
		t.Fatalf("a large run with a capacity given: %v", err)
	}
}

func smallBP(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "cfr6", "testdata", "small.bp"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func cli(t *testing.T, ctx context.Context, args ...string) (int, string, string) {
	t.Helper()
	var out, errb strings.Builder
	code := run(ctx, args, &out, &errb)
	return code, out.String(), errb.String()
}

func TestTheCommand(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "run")
	small := []string{"--workers", "1", "--capacity", "65536", "--checkpoint", "400", "--report", "200", "--discount-every", "500", "--linear-until", "2000", "--prune-after", "1500"}
	code, out, errs := cli(t, ctx, append([]string{"--out", dir, "--iterations", "1000"}, small...)...)
	if code != 0 {
		t.Fatalf("new run: exit %d: %s", code, errs)
	}
	for _, want := range []string{"checkpoint at iteration 400", "checkpoint at iteration 800", "checkpoint at iteration 1000", "iteration 1000 "} {
		if !strings.Contains(out, want) {
			t.Errorf("new run: no %q in\n%s", want, out)
		}
	}
	state, err := os.ReadFile(filepath.Join(dir, stateFile))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, blueprintFile)); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"--out", dir}, 2, "already holds a run"},
		{[]string{"--resume", dir, "--iterations", "1000"}, 2, "has trained 1000"},
		{[]string{"--resume", dir, "--iterations", "2000", "--seed", "2", "--limp", "0.1"}, 2, "--seed, --limp: a resumed run keeps"},
		{[]string{"--resume", dir, "--out", dir}, 2, "give --out for a new run or --resume"},
		{[]string{"--iterations", "10"}, 2, "give --out for a new run or --resume"},
		{[]string{"--out", t.TempDir(), "--capacity", "1000"}, 2, "not a power of two"},
		{[]string{"--out", t.TempDir(), "--limp", "1"}, 2, "limp_prob"},
		{[]string{"--resume", t.TempDir()}, 1, stateFile},
	} {
		code, _, errs := cli(t, ctx, c.args...)
		if code != c.code || !strings.Contains(errs, c.want) {
			t.Errorf("%v: exit %d, %q; want exit %d and %q", c.args, code, errs, c.code, c.want)
		}
	}
	if now, _ := os.ReadFile(filepath.Join(dir, stateFile)); !bytes.Equal(now, state) {
		t.Fatal("a refused command changed state.bin")
	}

	// Resumed, it is the run that went to 1600 in one go.
	code, out, errs = cli(t, ctx, "--resume", dir, "--iterations", "1600", "--workers", "1", "--checkpoint", "400", "--report", "200")
	if code != 0 || !strings.Contains(out, "resumed "+dir+" at iteration 1000") {
		t.Fatalf("resume: exit %d: %s%s", code, out, errs)
	}
	straight := filepath.Join(t.TempDir(), "straight")
	if code, _, errs := cli(t, ctx, append([]string{"--out", straight, "--iterations", "1600"}, small...)...); code != 0 {
		t.Fatalf("straight run: exit %d: %s", code, errs)
	}
	for _, f := range []string{stateFile, blueprintFile} {
		a, _ := os.ReadFile(filepath.Join(dir, f))
		b, _ := os.ReadFile(filepath.Join(straight, f))
		if len(a) == 0 || !bytes.Equal(a, b) {
			t.Errorf("%s: the resumed run's differs from the straight run's", f)
		}
	}
}

// A table that fills stops the run without touching what the last
// checkpoint wrote, and says how to go on with a larger one.
func TestAFullTableStopsTheRun(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "run")
	ctx := context.Background()
	code, _, errs := cli(t, ctx, "--out", dir, "--iterations", "100", "--checkpoint", "50", "--workers", "2", "--capacity", "4096")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	state, _ := os.ReadFile(filepath.Join(dir, stateFile))
	bp, _ := os.ReadFile(filepath.Join(dir, blueprintFile))
	code, _, errs = cli(t, ctx, "--resume", dir, "--iterations", "100000", "--checkpoint", "100000", "--workers", "2")
	if code != 1 || !strings.Contains(errs, "the table is full") || !strings.Contains(errs, "iteration 100") ||
		!strings.Contains(errs, "--resume "+dir+" --capacity 8192") {
		t.Fatalf("exit %d: %s", code, errs)
	}
	now, _ := os.ReadFile(filepath.Join(dir, stateFile))
	nowBP, _ := os.ReadFile(filepath.Join(dir, blueprintFile))
	if !bytes.Equal(now, state) || !bytes.Equal(nowBP, bp) {
		t.Fatal("the stopped run changed its checkpoint")
	}
	if code, _, errs := cli(t, ctx, "--resume", dir, "--iterations", "200", "--capacity", "8192", "--workers", "2"); code != 0 {
		t.Fatalf("resume with a larger table: exit %d: %s", code, errs)
	}
	// Before any checkpoint there is nothing to resume, and it says so.
	code, _, errs = cli(t, ctx, "--out", filepath.Join(t.TempDir(), "r"), "--iterations", "100000", "--capacity", "1024", "--workers", "2")
	if code != 1 || !strings.Contains(errs, "before its first checkpoint") || strings.Contains(errs, "--resume") {
		t.Fatalf("exit %d: %s", code, errs)
	}
}

// Interrupted, a run keeps its last checkpoint and exits 130.
func TestAnInterruptedRun(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "run")
	if code, _, errs := cli(t, context.Background(), "--out", dir, "--iterations", "100", "--workers", "1", "--capacity", "4096"); code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	state, _ := os.ReadFile(filepath.Join(dir, stateFile))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	code, _, errs := cli(t, ctx, "--resume", dir, "--iterations", "1000000", "--workers", "1")
	if code != 130 || !strings.Contains(errs, "iteration 100") || !strings.Contains(errs, "--resume "+dir+" continues") {
		t.Fatalf("exit %d: %s", code, errs)
	}
	if now, _ := os.ReadFile(filepath.Join(dir, stateFile)); !bytes.Equal(now, state) {
		t.Fatal("the interrupted run changed its checkpoint")
	}
	// Stopped between a checkpoint's two files, a run's blueprint is older
	// than its state, or gone; a resume writes it again, the same bytes.
	bp, _ := os.ReadFile(filepath.Join(dir, blueprintFile))
	for name, damage := range map[string]func(path string){
		"missing": func(path string) { os.Remove(path) },
		"older":   func(path string) { os.WriteFile(path, smallBP(t), 0o644) },
		"damaged": func(path string) { os.WriteFile(path, bp[:len(bp)/2], 0o644) },
	} {
		damage(filepath.Join(dir, blueprintFile))
		code, out, errs := cli(t, ctx, "--resume", dir, "--iterations", "1000000", "--workers", "1")
		if code != 130 || !strings.Contains(out, "wrote it again") {
			t.Fatalf("%s: exit %d: %s%s", name, code, out, errs)
		}
		if now, _ := os.ReadFile(filepath.Join(dir, blueprintFile)); !bytes.Equal(now, bp) {
			t.Fatalf("%s: the blueprint written again differs from the checkpoint's", name)
		}
	}
	if _, out, _ := cli(t, ctx, "--resume", dir, "--iterations", "1000000", "--workers", "1"); strings.Contains(out, "wrote it again") {
		t.Fatal("rewrote a blueprint that matched its state")
	}
	// The workers stop at once: no iteration starts after the interrupt.
	tr := New(testConfig(), testCapacity, 2)
	if err := tr.Run(ctx, 1000); err == nil || tr.T.Used() != 0 || tr.Iterations() != 0 {
		t.Fatalf("after the interrupt: %v, %d infosets, %d iterations", err, tr.T.Used(), tr.Iterations())
	}
}

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"math/rand/v2"

	"github.com/open-bot-poker-league/botpoker/internal/testfs"
)

func testGenes(t *testing.T) []Gene {
	t.Helper()
	genes, err := parseGenes(genesJSON)
	if err != nil {
		t.Fatal(err)
	}
	return genes
}

func shipped(t *testing.T, genes []Gene) genome {
	t.Helper()
	raw, err := os.ReadFile("../genome.json")
	if err != nil {
		t.Fatal(err)
	}
	g, err := readGenome(genes, raw)
	if err != nil {
		t.Fatal("the shipped genome:", err)
	}
	return g
}

// genes.json names every number of the policy, and the shipped genome
// lies within the search's ranges.
func TestGenesAndTheShippedGenome(t *testing.T) {
	genes := testGenes(t)
	g := shipped(t, genes)
	if slices.Equal(g, neutral(genes)) {
		t.Fatal("the shipped genome is the neutral one")
	}
	raw, _ := json.Marshal(named(genes, g))
	if back, err := readGenome(genes, raw); err != nil || !slices.Equal(back, g) {
		t.Fatalf("round trip: %v", err)
	}
	if p := policy(genes, g); p.OpenUTG != g[0] {
		t.Fatalf("policy OpenUTG %v, gene %v", p.OpenUTG, g[0])
	}
}

func TestBadGenesAndGenomes(t *testing.T) {
	for _, c := range []struct{ raw, want string }{
		{`[["OpenUTG", 0.06, 0.72]]`, "not [name"},
		{`[["Nope", 0, 1, 0.5]]`, "not a number in strategy.Genome"},
		{`[["OpenUTG", 0, 1, 0.5], ["OpenUTG", 0, 1, 0.5]]`, "twice"},
		{`[["OpenUTG", 0, 1, 2]]`, "not within"},
		{`[["OpenUTG", 0, 1, 0.5]]`, "1 genes for the"},
	} {
		if _, err := parseGenes([]byte(c.raw)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.raw, err, c.want)
		}
	}
	genes := testGenes(t)
	m := named(genes, neutral(genes))
	edit := func(f func(map[string]any)) []byte {
		n := map[string]any{}
		for k, v := range m {
			n[k] = v
		}
		f(n)
		raw, _ := json.Marshal(n)
		return raw
	}
	for _, c := range []struct {
		raw  []byte
		want string
	}{
		{edit(func(n map[string]any) { delete(n, "CbetFreq") }), "no value for CbetFreq"},
		{edit(func(n map[string]any) { n["Extra"] = 1.0 }), "unknown settings [Extra]"},
		{edit(func(n map[string]any) { n["OpenUTG"] = 5.0 }), "outside the search's range"},
		{edit(func(n map[string]any) { n["OpenUTG"] = "x" }), "cannot unmarshal"},
	} {
		if _, err := readGenome(genes, c.raw); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v, want %q", err, c.want)
		}
	}
}

// A child takes each gene from one of its parents, unless mutated, and
// always stays within the ranges.
func TestChild(t *testing.T) {
	genes := testGenes(t)
	rng := rand.New(rand.NewPCG(1, 2))
	a, b := neutral(genes), shipped(t, genes)
	from, moved, fromB, differ := 0, 0, 0, 0
	for range 200 {
		c := child(rng, genes, a, b, 0.5)
		for i, x := range genes {
			if c[i] < x.Lo || c[i] > x.Hi {
				t.Fatalf("%s = %v outside [%v, %v]", x.Name, c[i], x.Lo, x.Hi)
			}
			if c[i] == a[i] || c[i] == b[i] {
				from++
			} else {
				moved++
			}
			if a[i] != b[i] {
				differ++
				if c[i] == b[i] {
					fromB++
				}
			}
		}
	}
	// A gene comes from the second parent 35% of the time; 75% of those stay put.
	if share := float64(fromB) / float64(differ); share < 0.2 || share > 0.32 {
		t.Fatalf("%.2f of genes came from the second parent, want about 0.26", share)
	}
	// 25% of genes mutate; a few mutations clamp back onto a parent's value.
	if share := float64(moved) / float64(from+moved); share < 0.15 || share > 0.3 {
		t.Fatalf("%.2f of genes moved, want about 0.25", share)
	}
	if math.Abs(mutation(0)-0.14) > 1e-12 || math.Abs(mutation(1)-0.12) > 1e-12 || mutation(9) != 0.06 {
		t.Fatal("mutation schedule")
	}
}

// fakeScore scores a genome by how many of its genes are near target's
// (within 2% of the gene's range): the search should climb it.
type fakeScore struct {
	genes  []Gene
	target genome
}

func (f *fakeScore) score(_ context.Context, gs []genome, seed uint64, tables int) ([]Score, error) {
	out := make([]Score, len(gs))
	for i, g := range gs {
		var near float64
		for j, x := range f.genes {
			if math.Abs(g[j]-f.target[j]) <= 0.02*(x.Hi-x.Lo) {
				near++
			}
		}
		m := near
		out[i] = Score{Fitness: m, Means: []float64{m, m}, Rates: [][]float64{make([]float64, tables), make([]float64, tables)}}
	}
	return out, nil
}

func testSettings(genes []Gene, start genome, gens int) Settings {
	return Settings{Fish: []string{"A", "B"}, Prints: []string{"a", "b"}, Size: 6, Generations: gens, Hands: 10, Tables: 2, SelectTables: 3, Seed: 7, Start: start}
}

func readCurve(t *testing.T, dir string) []map[string]any {
	t.Helper()
	f, err := os.Open(filepath.Join(dir, "curve.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var rows []map[string]any
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var r map[string]any
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, r)
	}
	return rows
}

// Every generation holds both controls and the last one's two best; the
// best candidate on the selection deals becomes genome.json.
func TestEvolve(t *testing.T) {
	genes := testGenes(t)
	start := shipped(t, genes)
	// The target is half of each control.
	target := slices.Concat(neutral(genes)[:len(genes)/2], start[len(genes)/2:])
	f := &fakeScore{genes: genes, target: target}
	dir := t.TempDir()
	ck := &checkpoint{Settings: testSettings(genes, start, 6)}
	if err := evolve(context.Background(), dir, genes, ck, f.score, &strings.Builder{}); err != nil {
		t.Fatal(err)
	}
	rows := readCurve(t, dir)
	byGen := map[float64][]map[string]any{}
	var gens, selection []map[string]any
	for _, r := range rows {
		switch r["stage"] {
		case "train":
			byGen[r["gen"].(float64)] = append(byGen[r["gen"].(float64)], r)
		case "generation":
			gens = append(gens, r)
		case "selection":
			selection = append(selection, r)
		}
	}
	if len(byGen) != 6 || len(gens) != 6 {
		t.Fatalf("%d generations played, %d summaries", len(byGen), len(gens))
	}
	key := func(r map[string]any) string { raw, _ := json.Marshal(r["genome"]); return string(raw) }
	ctrl := map[string]string{}
	for _, c := range []string{"neutral", "start"} {
		for _, r := range byGen[0] {
			if r["control"] == c {
				ctrl[c] = key(r)
			}
		}
	}
	if len(ctrl) != 2 {
		t.Fatal("the first generation lacks a control")
	}
	for g := 0.0; g < 6; g++ {
		pop := byGen[g]
		if len(pop) != 6 {
			t.Fatalf("generation %v: %d genomes", g, len(pop))
		}
		seen := map[string]bool{}
		for _, r := range pop {
			if seen[key(r)] {
				t.Fatalf("generation %v holds a genome twice", g)
			}
			seen[key(r)] = true
		}
		for c, k := range ctrl {
			if !seen[k] {
				t.Fatalf("generation %v lacks the %s control", g, c)
			}
		}
		if g > 0 {
			prev := slices.Clone(byGen[g-1])
			slices.SortStableFunc(prev, func(a, b map[string]any) int {
				return compareFloat(b["fitness"].(float64), a["fitness"].(float64))
			})
			for _, r := range prev[:2] {
				if !seen[key(r)] {
					t.Fatalf("generation %v dropped an elite of generation %v", g, g-1)
				}
			}
		}
	}
	// The elites carry over and the fake scores don't depend on the deals,
	// so the best never falls.
	for g := 1; g < 6; g++ {
		if gens[g]["best"].(float64) < gens[g-1]["best"].(float64) {
			t.Fatalf("the best fell from %v to %v", gens[g-1]["best"], gens[g]["best"])
		}
	}
	// Selection: both controls and each generation's best non-control, once each.
	if len(selection) < 3 || len(selection) > 8 {
		t.Fatalf("%d candidates", len(selection))
	}
	best := selection[0]
	for _, r := range selection {
		if r["tables"].(float64) != 3 || len(r["rates"].(map[string]any)["A"].([]any)) != 3 {
			t.Fatal("selection played the training tables")
		}
		if r["fitness"].(float64) > best["fitness"].(float64) {
			best = r
		}
	}
	raw, err := os.ReadFile(filepath.Join(dir, "genome.json"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := readGenome(genes, raw)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(named(genes, got))
	if string(b) != key(best) {
		t.Fatal("genome.json is not the selection's best")
	}
	if w := rows[len(rows)-1]; w["stage"] != "winner" {
		t.Fatalf("last row %v", w["stage"])
	}
}

func compareFloat(a, b float64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// A run stopped after a generation and resumed, even with rows written
// past its checkpoint, ends exactly as one that ran straight through.
func TestResumeMatchesARunStraightThrough(t *testing.T) {
	genes := testGenes(t)
	start := shipped(t, genes)
	straight := t.TempDir()
	f := &fakeScore{genes: genes, target: neutral(genes)}
	if err := evolve(context.Background(), straight, genes, &checkpoint{Settings: testSettings(genes, start, 3)}, f.score, &strings.Builder{}); err != nil {
		t.Fatal(err)
	}
	stopped := t.TempDir()
	first := &checkpoint{Settings: testSettings(genes, start, 1)}
	if err := evolve(context.Background(), stopped, genes, first, f.score, &strings.Builder{}); err != nil {
		t.Fatal(err)
	}
	// A crash in generation 2 leaves rows the checkpoint doesn't cover.
	cf, err := os.OpenFile(filepath.Join(stopped, "curve.jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	cf.WriteString(`{"stage":"train","gen":1,"partial":true}` + "\n")
	cf.Close()
	ck, err := readCheckpoint(stopped, genes)
	if err != nil || ck.Next != 1 {
		t.Fatalf("checkpoint %+v %v", ck, err)
	}
	ck.Settings.Generations = 3
	if err := evolve(context.Background(), stopped, genes, ck, f.score, &strings.Builder{}); err != nil {
		t.Fatal(err)
	}
	a, _ := os.ReadFile(filepath.Join(straight, "genome.json"))
	b, _ := os.ReadFile(filepath.Join(stopped, "genome.json"))
	if string(a) != string(b) {
		t.Fatal("genome.json differs after a resume")
	}
	ra, rb := readCurve(t, straight), readCurve(t, stopped)
	for _, rows := range [][]map[string]any{ra, rb} {
		for _, r := range rows {
			delete(r, "seconds") // wall time
		}
	}
	x, _ := json.Marshal(ra)
	y, _ := json.Marshal(rb)
	if string(x) != string(y) {
		t.Fatalf("the curve differs after a resume: %d rows vs %d", len(ra), len(rb))
	}
}

// A run folder from somebody else can hold a link where the run writes: the
// link is replaced, and the file it leads to stays as it was.
func TestResumeWritesThroughNoLink(t *testing.T) {
	genes := testGenes(t)
	dir, outside := t.TempDir(), t.TempDir()
	f := &fakeScore{genes: genes, target: neutral(genes)}
	first := &checkpoint{Settings: testSettings(genes, shipped(t, genes), 1)}
	if err := evolve(context.Background(), dir, genes, first, f.score, io.Discard); err != nil {
		t.Fatal(err)
	}
	first.Settings.Generations = 2 // one more to play
	links := map[string][]byte{}
	for _, name := range []string{checkpointFile, "genome.json", checkpointFile + ".tmp", "curve.jsonl.tmp", "genome.json.tmp"} {
		was, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			was = []byte("mine")
		}
		if err := os.WriteFile(filepath.Join(outside, name), was, 0o644); err != nil {
			t.Fatal(err)
		}
		os.Remove(filepath.Join(dir, name))
		testfs.Symlink(t, filepath.Join(outside, name), filepath.Join(dir, name))
		links[name] = was
	}
	if err := evolve(context.Background(), dir, genes, first, f.score, io.Discard); err != nil {
		t.Fatal(err)
	}
	for name, was := range links {
		if now, err := os.ReadFile(filepath.Join(outside, name)); err != nil || !bytes.Equal(now, was) {
			t.Errorf("%s: the run wrote through the link (%v)", name, err)
		}
		if strings.HasSuffix(name, ".tmp") {
			continue // never the run's
		}
		if fi, err := os.Lstat(filepath.Join(dir, name)); err != nil || !fi.Mode().IsRegular() {
			t.Errorf("%s: not a file of the run's own: %v %v", name, fi, err)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".*")); len(left) > 0 {
		t.Errorf("the run left %v behind", left)
	}
}

// folderFiles is every file in dir: its kind, its rights, when it was written,
// and what is in it.
func folderFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == dir {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		var b []byte
		if fi.Mode().IsRegular() {
			b, err = os.ReadFile(p)
		}
		files[p] = fmt.Sprint(fi.Mode(), fi.ModTime().UnixNano(), string(b))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// refusesCurve resumes a run whose curve.jsonl put has replaced (the real one
// is moved to where put is told), and wants it refused with nothing written.
func refusesCurve(t *testing.T, put func(path, moved string)) {
	t.Helper()
	genes := testGenes(t)
	dir, moved := t.TempDir(), filepath.Join(t.TempDir(), "mine")
	f := &fakeScore{genes: genes, target: neutral(genes)}
	ck := &checkpoint{Settings: testSettings(genes, shipped(t, genes), 1)}
	if err := evolve(context.Background(), dir, genes, ck, f.score, io.Discard); err != nil {
		t.Fatal(err)
	}
	ck.Settings.Generations = 2
	curve := filepath.Join(dir, "curve.jsonl")
	if err := os.Rename(curve, moved); err != nil {
		t.Fatal(err)
	}
	put(curve, moved)
	before, was := folderFiles(t, dir), folderFiles(t, filepath.Dir(moved))
	ended := make(chan error, 1)
	go func() { ended <- evolve(context.Background(), dir, genes, ck, f.score, io.Discard) }()
	select {
	case err := <-ended:
		if err == nil || !strings.HasPrefix(err.Error(), curve+" is a link, or not a file at all") {
			t.Errorf("not refused: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the run waits for it")
	}
	if now := folderFiles(t, dir); !maps.Equal(now, before) {
		t.Errorf("the run's folder changed: %q, not %q", now, before)
	}
	if now := folderFiles(t, filepath.Dir(moved)); !maps.Equal(now, was) {
		t.Errorf("the file outside changed: %q", now)
	}
}

// curve.jsonl keeps its earlier rows, so if it is a link its text would end up
// in the run's folder, for whoever gets that back.
func TestResumeRefusesALinkedCurve(t *testing.T) {
	refusesCurve(t, func(path, moved string) { testfs.Symlink(t, moved, path) })
}

// A checkpoint that parses but isn't a state of its run is refused
// before the run's files are touched: a resume would rewrite curve.jsonl
// to the rows it names.
func TestResumeRefusesABadCheckpoint(t *testing.T) {
	genes := testGenes(t)
	dir := t.TempDir()
	f := &fakeScore{genes: genes, target: neutral(genes)}
	if err := evolve(context.Background(), dir, genes, &checkpoint{Settings: testSettings(genes, shipped(t, genes), 2)}, f.score, &strings.Builder{}); err != nil {
		t.Fatal(err)
	}
	good, err := os.ReadFile(filepath.Join(dir, checkpointFile))
	if err != nil {
		t.Fatal(err)
	}
	curve, _ := os.ReadFile(filepath.Join(dir, "curve.jsonl"))
	if _, err := readCheckpoint(dir, genes); err != nil {
		t.Fatalf("the run's own checkpoint: %v", err)
	}
	edit := func(change func(m map[string]any)) []byte {
		var m map[string]any
		if err := json.Unmarshal(good, &m); err != nil {
			t.Fatal(err)
		}
		change(m)
		raw, _ := json.Marshal(m)
		return raw
	}
	settings := func(m map[string]any) map[string]any { return m["settings"].(map[string]any) }
	for name, raw := range map[string][]byte{
		"no curve rows":       edit(func(m map[string]any) { m["curve_rows"] = 0 }),
		"a curve row short":   edit(func(m map[string]any) { m["curve_rows"] = 13 }),
		"next 0":              edit(func(m map[string]any) { m["next"] = 0; m["curve_rows"] = 0 }),
		"next past the run":   edit(func(m map[string]any) { m["next"] = 3; m["curve_rows"] = 21 }),
		"no population":       edit(func(m map[string]any) { delete(m, "pop") }),
		"a genome short":      edit(func(m map[string]any) { m["pop"] = m["pop"].([]any)[1:] }),
		"a gene out of range": edit(func(m map[string]any) { m["pop"].([]any)[0].([]any)[0] = 1e9 }),
		"no controls":         edit(func(m map[string]any) { m["candidates"] = m["candidates"].([]any)[2:] }),
		"too many candidates": edit(func(m map[string]any) { c := m["candidates"].([]any); m["candidates"] = append(c, c[0], c[0]) }),
		"no random state":     edit(func(m map[string]any) { delete(m, "rng") }),
		"a gene short": edit(func(m map[string]any) {
			g := m["pop"].([]any)[0].([]any)
			m["pop"].([]any)[0] = g[:len(g)-1]
		}),
		"size 0, no population": edit(func(m map[string]any) {
			settings(m)["size"] = 0
			m["pop"] = []any{}
			m["curve_rows"] = m["next"].(float64)
		}),
		"null fingerprints":  edit(func(m map[string]any) { settings(m)["prints"] = nil }),
		"no fingerprints":    edit(func(m map[string]any) { delete(settings(m), "prints") }),
		"no hands":           edit(func(m map[string]any) { settings(m)["hands"] = 0 }),
		"too many tables":    edit(func(m map[string]any) { settings(m)["tables"] = 1 << 40 }),
		"too many to select": edit(func(m map[string]any) { settings(m)["select_tables"] = 1 << 40 }),
		"rows that overflow": edit(func(m map[string]any) {
			// 7 rows a generation for 1<<61 generations wraps to -(1<<61).
			settings(m)["generations"] = 1 << 62
			m["next"] = 1 << 61
			m["curve_rows"] = -(1 << 61)
		}),
		"next 0, nothing else off": edit(func(m map[string]any) {
			m["next"] = 0
			m["curve_rows"] = 0
			m["candidates"] = m["candidates"].([]any)[:2]
		}),
		"more after it":    append(slices.Clone(good), []byte("{}")...),
		"a stray ]":        append(slices.Clone(good), []byte("]")...),
		"a stray }":        append(slices.Clone(good), []byte("\n}")...),
		"a second object":  append(slices.Clone(good), []byte(" {\"next\": 1}")...),
		"an unknown field": edit(func(m map[string]any) { m["extra"] = 1 }),
	} {
		if err := os.WriteFile(filepath.Join(dir, checkpointFile), raw, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := readCheckpoint(dir, genes); err == nil {
			t.Errorf("%s: accepted", name)
		}
		var stderr strings.Builder
		if code := run([]string{"--resume", dir}, &strings.Builder{}, &stderr, func(string) string { return "" }); code != 1 {
			t.Errorf("%s: --resume exit %d, want 1 (%s)", name, code, stderr.String())
		}
		if now, _ := os.ReadFile(filepath.Join(dir, "curve.jsonl")); string(now) != string(curve) {
			t.Fatalf("%s: curve.jsonl changed", name)
		}
	}
}

// Settings are refused at the start if the run's results, or those of the
// selection at its end, couldn't all be kept.
func TestRunsThatCouldNotEndAreRefused(t *testing.T) {
	genes := testGenes(t)
	for _, c := range []struct {
		name                              string
		size, generations, tables, choice int
		want                              string
	}{
		{"a large population, a small selection", 256, 1, 1, 100_000, ""},
		{"a small population, a long run", 8, 1_000_000, 2, 4, ""},
		{"too many tables", 256, 1, 100_000, 4, "lower --size or --tables"},
		{"too many genomes to select from", 8, 1_000_000, 2, 1000, "lower --generations or --select-tables"},
		{"generations up to the last number", 8, math.MaxInt, 2, 4, "lower --generations or --select-tables"},
		{"and just under it", 8, math.MaxInt - 2, 2, 4, "lower --generations or --select-tables"},
	} {
		s := testSettings(genes, shipped(t, genes), c.generations)
		s.Fish = []string{"A", "B", "C", "D", "E", "F"}
		s.Size, s.Tables, s.SelectTables = c.size, c.tables, c.choice
		if err := s.check(genes); (err == nil) != (c.want == "") || err != nil && (!strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "for -")) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
	// A run that is continued with more generations is checked again.
	dir := t.TempDir()
	f := &fakeScore{genes: genes, target: neutral(genes)}
	if err := evolve(context.Background(), dir, genes, &checkpoint{Settings: testSettings(genes, shipped(t, genes), 1)}, f.score, io.Discard); err != nil {
		t.Fatal(err)
	}
	var stderr strings.Builder
	code := run([]string{"--resume", dir, "--generations", "1000000000"}, io.Discard, &stderr, func(string) string { return "" })
	if code != 2 || !strings.Contains(stderr.String(), "lower --generations or --select-tables") {
		t.Errorf("--resume with a billion generations: exit %d, %s", code, stderr.String())
	}
}

func TestFlags(t *testing.T) {
	dir := t.TempDir()
	code := func(args ...string) int {
		return run(args, &strings.Builder{}, &strings.Builder{}, func(string) string { return "" })
	}
	for _, c := range []struct {
		args []string
		want int
	}{
		{nil, 2},
		{[]string{"--out", "x", "--resume", "y"}, 2},
		{[]string{"--resume", dir, "--hands", "5"}, 2},
		{[]string{"--out", filepath.Join(dir, "n"), "--size", "3"}, 2},
		{[]string{"--out", filepath.Join(dir, "n"), "--from", filepath.Join(dir, "missing.json")}, 2},
		{[]string{"--resume", dir}, 1}, // no checkpoint there
	} {
		if got := code(c.args...); got != c.want {
			t.Errorf("%v: exit %d, want %d", c.args, got, c.want)
		}
	}
}

// A new run's folder may be below folders that don't exist yet; one that
// exists is refused.
func TestNewRunDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "runs", "first")
	if err := newRunDir(dir); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		t.Fatalf("%v %v", fi, err)
	}
	if err := newRunDir(dir); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("an existing folder: %v", err)
	}
}

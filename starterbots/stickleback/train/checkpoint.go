package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
)

const checkpointFile = "checkpoint.json"

// readCheckpoint reads dir's checkpoint and checks it before anything
// of the run's is touched: a resume rewrites curve.jsonl from it.
func readCheckpoint(dir string, genes []Gene) (*checkpoint, error) {
	path := filepath.Join(dir, checkpointFile)
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("%w (a run writes its checkpoint after its first generation)", err)
	}
	var ck checkpoint
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&ck); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	// More() is false at a stray closing delimiter, so ask for real EOF.
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("%s: more after the checkpoint", path)
	}
	if err := ck.check(genes); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &ck, nil
}

// check is whether s is a run's settings: what a new run's flags must
// give, and what a checkpoint must hold.
func (s Settings) check(genes []Gene) error {
	if s.Size < 4 || s.Generations < 1 || s.Hands < 1 || s.Tables < 1 || s.SelectTables < 1 {
		return errors.New("--size must be at least 4 and --generations, --hands, --tables and --select-tables at least 1")
	}
	if len(s.Fish) == 0 {
		return errors.New("no Starter Bots to play")
	}
	if err := canKeep(s.Size, len(s.Fish), s.Tables); err != nil {
		return fmt.Errorf("%w; lower --size or --tables", err)
	}
	// The selection plays the two controls and at most one genome of each
	// generation. A run that couldn't end is refused before it begins.
	if err := canKeep(2+min(s.Generations, maxResults), len(s.Fish), s.SelectTables); err != nil {
		return fmt.Errorf("the selection at the end: %w; lower --generations or --select-tables", err)
	}
	if err := inRange(genes, s.Start); err != nil {
		return fmt.Errorf("the genome to start from: %w", err)
	}
	if slices.Equal(s.Start, neutral(genes)) {
		return errors.New("the genome to start from is the neutral genome, which every run keeps anyway")
	}
	return nil
}

// check is whether ck is a state evolve can resume from: one written
// after generation ck.Next-1 of its settings' run.
func (ck *checkpoint) check(genes []Gene) error {
	s := ck.Settings
	if err := s.check(genes); err != nil {
		return err
	}
	if len(s.Prints) != len(s.Fish) {
		return fmt.Errorf("%d fingerprints for %d Starter Bots", len(s.Prints), len(s.Fish))
	}
	if ck.Next < 1 || ck.Next > s.Generations {
		return fmt.Errorf("next generation %d is outside the run's 1 to %d", ck.Next, s.Generations)
	}
	if len(ck.Pop) != s.Size {
		return fmt.Errorf("%d genomes in the population, not %d", len(ck.Pop), s.Size)
	}
	for i, g := range ck.Pop {
		if err := inRange(genes, g); err != nil {
			return fmt.Errorf("population genome %d: %w", i, err)
		}
	}
	ctrl := controls(genes, s)
	if len(ck.Candidates) < len(ctrl) || len(ck.Candidates) > len(ctrl)+ck.Next ||
		!slices.Equal(ck.Candidates[0], ctrl[0]) || !slices.Equal(ck.Candidates[1], ctrl[1]) {
		return fmt.Errorf("the candidates are not the controls and at most one genome per generation played")
	}
	for i, g := range ck.Candidates {
		if err := inRange(genes, g); err != nil {
			return fmt.Errorf("candidate %d: %w", i, err)
		}
	}
	if err := new(rand.PCG).UnmarshalBinary(ck.RNG); err != nil {
		return fmt.Errorf("the breeding's random state: %w", err)
	}
	// Each generation writes a row per genome and one for itself.
	if ck.Next > math.MaxInt/(s.Size+1) || ck.CurveRows != ck.Next*(s.Size+1) {
		return fmt.Errorf("curve_rows %d: %d generations of %d genomes write %d", ck.CurveRows, ck.Next, s.Size, ck.Next*(s.Size+1))
	}
	return nil
}

// inRange is whether g has one value per gene, each within its range.
func inRange(genes []Gene, g genome) error {
	if len(g) != len(genes) {
		return fmt.Errorf("%d values for %d genes", len(g), len(genes))
	}
	for i, x := range genes {
		if !(g[i] >= x.Lo && g[i] <= x.Hi) {
			return fmt.Errorf("%s = %v is outside the search's range [%v, %v]", x.Name, g[i], x.Lo, x.Hi)
		}
	}
	return nil
}

func writeCheckpoint(dir string, ck *checkpoint) error {
	raw, err := json.MarshalIndent(ck, "", " ")
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(dir, checkpointFile), append(raw, '\n'))
}

// writeFile replaces path with data, never leaving it half written. The new
// file is made in a folder of its own beside path and then moved, so a link in
// a run folder from somebody else is replaced and never written through.
func writeFile(path string, data []byte) error {
	dir, err := os.MkdirTemp(filepath.Dir(path), ".new-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	tmp := filepath.Join(dir, filepath.Base(path))
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// curveFile is curve.jsonl, open for appending.
type curveFile struct {
	f    *os.File
	rows int
}

// openCurve opens path keeping its first keep rows: rows a resumed run
// wrote after its last checkpoint are played again, so they go. In a run folder
// from somebody else path can be a link to a file of the coach's, whose text
// would then be kept in the folder, or a pipe, which never ends: both are
// refused, unopened.
func openCurve(path string, keep int) (*curveFile, error) {
	var kept []byte
	if keep > 0 {
		fi, err := os.Lstat(path)
		if err != nil {
			return nil, err
		}
		if !fi.Mode().IsRegular() {
			return nil, fmt.Errorf("%s is a link, or not a file at all, so it isn't read. Put the run's own %s in its place, then resume again", path, filepath.Base(path))
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		sc := bufio.NewScanner(bytes.NewReader(raw))
		sc.Buffer(nil, 1<<24)
		for n := 0; n < keep; n++ {
			if !sc.Scan() {
				return nil, fmt.Errorf("%s has fewer rows than its checkpoint names (%d)", path, keep)
			}
			kept = append(append(kept, sc.Bytes()...), '\n')
		}
	}
	if err := writeFile(path, kept); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	return &curveFile{f, keep}, nil
}

func (c *curveFile) write(row map[string]any) error {
	raw, err := json.Marshal(row)
	if err != nil {
		return err
	}
	if _, err := c.f.Write(append(raw, '\n')); err != nil {
		return err
	}
	c.rows++
	return nil
}

// row is one genome's scores. control names it when it is a control.
func (c *curveFile) row(genes []Gene, s Settings, stage string, gen, i int, seed uint64, tables int, g genome, sc Score, control string) error {
	means, rates := map[string]float64{}, map[string][]float64{}
	for o, name := range s.Fish {
		means[name], rates[name] = sc.Means[o], sc.Rates[o]
	}
	row := map[string]any{"stage": stage, "gen": gen, "i": i, "seed": seed, "tables": tables, "hands": s.Hands,
		"fitness": sc.Fitness, "means": means, "rates": rates, "genome": named(genes, g), "seconds": sc.Seconds}
	if control != "" {
		row["control"] = control
	}
	return c.write(row)
}

func (c *curveFile) Close() error { return c.f.Close() }

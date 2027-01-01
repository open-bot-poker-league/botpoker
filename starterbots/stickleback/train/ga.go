package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"sort"

	"github.com/open-bot-poker-league/botpoker/starterbots/stickleback/strategy"
)

// Gene is one number of the genome the search varies: a field of
// strategy.Genome, the range it stays in, and its neutral value (the
// Perch-like setting the first search started from).
type Gene struct {
	Name            string
	Lo, Hi, Neutral float64
}

// parseGenes reads genes.json: one [name, lo, hi, neutral] per gene, one
// gene for every field of strategy.Genome.
func parseGenes(raw []byte) ([]Gene, error) {
	var rows [][4]any
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, fmt.Errorf("genes: %w", err)
	}
	typ := reflect.TypeOf(strategy.Genome{})
	genes := make([]Gene, len(rows))
	seen := map[string]bool{}
	for i, r := range rows {
		name, ok := r[0].(string)
		lo, ok1 := r[1].(float64)
		hi, ok2 := r[2].(float64)
		mid, ok3 := r[3].(float64)
		if !ok || !ok1 || !ok2 || !ok3 {
			return nil, fmt.Errorf("genes: row %d is not [name, lo, hi, neutral]", i+1)
		}
		if f, ok := typ.FieldByName(name); !ok || f.Type.Kind() != reflect.Float64 {
			return nil, fmt.Errorf("genes: %s is not a number in strategy.Genome", name)
		}
		if seen[name] {
			return nil, fmt.Errorf("genes: %s twice", name)
		}
		if !(lo < hi) || mid < lo || mid > hi {
			return nil, fmt.Errorf("genes: %s: neutral %v is not within [%v, %v]", name, mid, lo, hi)
		}
		seen[name] = true
		genes[i] = Gene{name, lo, hi, mid}
	}
	if len(genes) != typ.NumField() {
		return nil, fmt.Errorf("genes: %d genes for the %d fields of strategy.Genome", len(genes), typ.NumField())
	}
	return genes, nil
}

// A genome is one value per gene, in genes.json's order.
type genome []float64

func neutral(genes []Gene) genome {
	g := make(genome, len(genes))
	for i, x := range genes {
		g[i] = x.Neutral
	}
	return g
}

// policy is g as the bot's strategy.Genome.
func policy(genes []Gene, g genome) strategy.Genome {
	var p strategy.Genome
	v := reflect.ValueOf(&p).Elem()
	for i, x := range genes {
		v.FieldByName(x.Name).SetFloat(g[i])
	}
	return p
}

// named is g as the bot's genome.json holds it: name -> value.
func named(genes []Gene, g genome) map[string]float64 {
	m := make(map[string]float64, len(genes))
	for i, x := range genes {
		m[x.Name] = g[i]
	}
	return m
}

// readGenome is a genome.json (the bot's format) as a genome: every gene
// named once, nothing else, each value within its range.
func readGenome(genes []Gene, raw []byte) (genome, error) {
	var m map[string]*float64
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	g := make(genome, len(genes))
	for i, x := range genes {
		v := m[x.Name]
		if v == nil {
			return nil, fmt.Errorf("no value for %s", x.Name)
		}
		g[i] = *v
	}
	if err := inRange(genes, g); err != nil {
		return nil, err
	}
	if len(m) != len(genes) {
		var extra []string
		for k := range m {
			if !slices.ContainsFunc(genes, func(x Gene) bool { return x.Name == k }) {
				extra = append(extra, k)
			}
		}
		sort.Strings(extra)
		return nil, fmt.Errorf("unknown settings %v", extra)
	}
	return g, nil
}

// child is a cross of a and b, mutated: each gene comes from a with
// probability 0.65, otherwise from b; then, with probability 0.25, it
// moves by a normal step of scale times its range, and is clamped to it.
func child(rng *rand.Rand, genes []Gene, a, b genome, scale float64) genome {
	g := make(genome, len(genes))
	for i, x := range genes {
		v := b[i]
		if rng.Float64() < 0.65 {
			v = a[i]
		}
		if rng.Float64() < 0.25 {
			v += rng.NormFloat64() * scale * (x.Hi - x.Lo)
		}
		g[i] = min(x.Hi, max(x.Lo, v))
	}
	return g
}

// mutation is the step scale of the children bred after generation gen
// (0 for the first population too): 0.14 of a gene's range, 0.02 less
// for each generation after the first, never below 0.06.
func mutation(gen int) float64 { return max(0.06, 0.14-0.02*float64(gen)) }

// populate is a population of size: the controls and elites first, each
// once, then distinct children of parents.
func populate(rng *rand.Rand, genes []Gene, size int, keep, parents []genome, scale float64) ([]genome, error) {
	var pop []genome
	add := func(g genome) {
		if !slices.ContainsFunc(pop, func(h genome) bool { return slices.Equal(g, h) }) {
			pop = append(pop, g)
		}
	}
	for _, g := range keep {
		if len(pop) < size {
			add(g)
		}
	}
	for range 10000 {
		if len(pop) == size {
			return pop, nil
		}
		add(child(rng, genes, parents[rng.IntN(len(parents))], parents[rng.IntN(len(parents))], scale))
	}
	return nil, fmt.Errorf("could not breed %d distinct genomes", size)
}

// ranked is a population sorted best first; a tie keeps population order.
type rated struct {
	g     genome
	i     int
	score Score
}

func rank(pop []genome, scores []Score) []rated {
	r := make([]rated, len(pop))
	for i := range pop {
		r[i] = rated{pop[i], i, scores[i]}
	}
	slices.SortStableFunc(r, func(a, b rated) int { return cmp.Compare(b.score.Fitness, a.score.Fitness) })
	return r
}

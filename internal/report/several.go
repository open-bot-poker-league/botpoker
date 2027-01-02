package report

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/botlabel"
	"github.com/open-bot-poker-league/botpoker/internal/scores"
	"github.com/open-bot-poker-league/botpoker/internal/scores/spots"
	"github.com/open-bot-poker-league/botpoker/internal/state"
)

// Named is a run as it was named for a report over several.
type Named struct {
	Name    string // its folder's
	Dir     string
	Results Results
}

// Several is a report over several runs of one version of a bot: each table
// once, all of them together.
type Several struct {
	Run   *spots.Run // with no hands
	Views *Views
	Dir   string // the report's own folder
}

// ErrRuns is for runs that can't be in one report.
var ErrRuns = errors.New("no report over these runs")

// Parts are the runs of a report, the earliest first.
type Parts []*part

// part is one of them.
type part struct {
	Named
	over     []over         // the runs named that it stands for
	sources  []spots.Source // its tables that count
	none     []int          // those with no hand of the coach's bot
	readable map[int]bool   // by number, whether a table's hands can be read, once that was asked
	repeated []repeat       // those that count in another run
}

// over is a run that was passed over: Session if for a newer one of its league
// session, else because it was named twice.
type over struct {
	name    string
	session bool
}

// repeat are tables whose hands are also in of, which counts them.
type repeat struct {
	of     *part
	more   bool // of played more of them
	unread bool // as many, but only of's can be read
	tables []int
}

// Choose picks what counts of runs, each table once. Of a league session it is
// the newest run's results, which are the whole session's: a table that these
// leave out, they leave out on purpose. Two tables of one seed, with the same
// bots in the same chairs, were dealt the same hands, as far as each went. Of
// copies of one run it is the one with the most tables whose hands can be read.
func Choose(runs []Named) (Parts, error) {
	runs = slices.Clone(runs)
	slices.SortStableFunc(runs, func(a, b Named) int {
		return cmp.Or(a.Results.StartedAt.Compare(b.Results.StartedAt), strings.Compare(a.Name, b.Name))
	})
	var all Parts
	at := map[string]*part{}
	for _, n := range slices.Backward(runs) {
		r := n.Results
		key := "session " + r.Session
		if r.Session == "" {
			key = fmt.Sprint(r.StartedAt.UTC().Format(time.RFC3339Nano), r.Kind, r.Seed, r.Challenger)
		}
		if p := at[key]; p != nil {
			older := !r.StartedAt.Equal(p.Results.StartedAt)
			if c := newPart(n); !older && n.Dir != p.Dir && c.canRead() > p.canRead() {
				n, c.over = p.Named, p.over
				*p = *c
			}
			p.over = append(p.over, over{n.Name, older})
			continue
		}
		p := newPart(n)
		at[key] = p
		all = append(all, p)
	}
	slices.Reverse(all)
	if err := oneBot(all); err != nil {
		return nil, err
	}
	all.once()
	return all, nil
}

func newPart(n Named) *part {
	p := &part{Named: n, readable: map[int]bool{}}
	p.sources, p.none = sourcesOf(n.Results)
	return p
}

// reads is whether the hands of s, a table of p, can be read.
func (p *part) reads(s spots.Source) bool {
	can, known := p.readable[s.Score.Table]
	if !known {
		can = spots.Readable(context.Background(), s, p.Results.Scores.BigBlind)
		p.readable[s.Score.Table] = can
	}
	return can
}

// canRead is at how many of p's tables the hands can be read.
func (p *part) canRead() (n int) {
	for _, s := range p.sources {
		if p.reads(s) {
			n++
		}
	}
	return n
}

// once leaves each table that was dealt the same hands as another in one run
// only: the one that played the most of them; of equals the newest, or the
// newest whose hands can be read.
func (ps Parts) once() {
	type table struct {
		seed   uint64
		number int
		bots   string
	}
	key := func(p *part, s spots.Source) table {
		return table{p.Results.Seed, s.Score.Table, fmt.Sprint(s.Bots)}
	}
	type owner struct {
		*part
		spots.Source
	}
	owners := map[table]owner{}
	for _, p := range ps { // the newest last
		if p.Results.Seed == 0 { // a league session's: the league issues each seed once
			continue
		}
		for _, s := range p.sources {
			o, ok := owners[key(p, s)]
			if !ok || s.Score.Hands > o.Score.Hands || s.Score.Hands == o.Score.Hands && (p.reads(s) || !o.reads(o.Source)) {
				owners[key(p, s)] = owner{p, s}
			}
		}
	}
	for _, p := range ps {
		p.sources = slices.DeleteFunc(p.sources, func(s spots.Source) bool {
			o, ok := owners[key(p, s)]
			if !ok || o.part == p {
				return false
			}
			more := o.Score.Hands > s.Score.Hands
			unread := !more && !p.reads(s) && o.reads(o.Source)
			i := slices.IndexFunc(p.repeated, func(r repeat) bool { return r.of == o.part && r.more == more && r.unread == unread })
			if i < 0 {
				i = len(p.repeated)
				p.repeated = append(p.repeated, repeat{of: o.part, more: more, unread: unread})
			}
			p.repeated[i].tables = append(p.repeated[i].tables, s.Score.Table)
			return true
		})
	}
}

// counted are the runs with something of their own.
func (ps Parts) counted() Parts {
	return slices.DeleteFunc(slices.Clone(ps), func(p *part) bool { return len(p.sources) == 0 && len(p.repeated) > 0 })
}

// One is the run that ps come down to, if only one of them counts.
func (ps Parts) One() (Named, bool) {
	if c := ps.counted(); len(c) == 1 {
		return c[0].Named, true
	}
	return Named{}, false
}

// Notes are what to know of the runs before their figures are read, in whole
// sentences. They name a run that counts by its number.
func (ps Parts) Notes() (out []string) {
	say := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }
	counted := ps.counted()
	number := func(p *part) string {
		if len(counted) == 1 {
			return botlabel.Escape(p.Name)
		}
		return fmt.Sprintf("run %d", slices.Index(counted, p)+1)
	}
	kinds := map[string][]int{}
	for i, p := range counted {
		kind := state.CommandOf(p.Results.Kind)
		kinds[kind] = append(kinds[kind], i+1)
	}
	if len(kinds) > 1 {
		var each []string
		for _, k := range byFirst(kinds) {
			each = append(each, fmt.Sprintf("%s (%s)", k, numbers("run", kinds[k])))
		}
		say("These runs are of different kinds: %s.", strings.Join(each, ", "))
	}
	for i, p := range counted {
		if p.Results.HereOnly && len(counted) > 1 { // one run's own report says it
			say("Run %d: %s", i+1, hereOnly)
		}
	}
	seeds := counted.sameCards()
	for _, seed := range byFirst(seeds) {
		say("Seed %d is the seed of %s, so the same cards were dealt in each: together they say less than as many new hands would, and the ± over all of them can be too small.", seed, numbers("run", seeds[seed]))
	}
	for _, p := range ps {
		in, name := p, botlabel.Escape(p.Name)
		if slices.Contains(counted, p) {
			name = number(p)
		} else {
			in = p.repeated[0].of
		}
		for _, r := range p.repeated {
			what := name + " is"
			if in == p || len(p.repeated) > 1 {
				what = are(numbers("table", r.tables)+" of "+name, len(r.tables))
				what = strings.ToUpper(what[:1]) + what[1:]
			}
			more := ""
			switch {
			case r.more:
				more = ", which played more of them"
			case r.unread:
				more = ", and only there can they be read"
			}
			say("%s not counted: the same hands, with the same seed, bots and chairs, are in %s%s.", what, number(r.of), more)
		}
		for _, o := range p.over {
			if o.session {
				say("%s is not counted by itself: it is of the same League Session as %s, which is newer and covers the session up to then.", botlabel.Escape(o.name), number(in))
			} else {
				say("%s was named more than once, and counts once.", botlabel.Escape(o.name))
			}
		}
	}
	return out
}

// sameCards are the runs, by number, that share a seed and a table's number, by
// seed: a table's cards come from the two.
func (ps Parts) sameCards() map[uint64][]int {
	type table struct {
		seed   uint64
		number int
	}
	at := map[table][]int{}
	for i, p := range ps {
		for _, s := range p.sources {
			if p.Results.Seed != 0 {
				k := table{p.Results.Seed, s.Score.Table}
				at[k] = append(at[k], i+1)
			}
		}
	}
	seeds := map[uint64][]int{}
	for k, runs := range at {
		if len(runs) > 1 {
			seeds[k.seed] = append(seeds[k.seed], runs...)
		}
	}
	for seed, runs := range seeds {
		slices.Sort(runs)
		seeds[seed] = slices.Compact(runs)
	}
	return seeds
}

// WriteSeveral writes one report over ps into a folder that newDir makes, once
// there is something to write. If the writing fails, the folder is removed.
func WriteSeveral(ctx context.Context, ps Parts, newDir func() (string, error)) (s *Several, err error) {
	defer caught(&err)
	counted := ps.counted()
	hands := 0
	for _, p := range counted {
		for _, s := range p.sources {
			hands += s.Score.Hands
		}
	}
	if hands == 0 {
		return nil, fmt.Errorf("%w: none has a result with a hand of your bot", ErrRuns)
	}
	keep := hands <= maxHTMLHands
	run, sums, sources, err := counted.together(ctx, keep)
	if err != nil {
		return nil, err
	}
	run.Notes = ps.Notes()
	dir, err := newDir()
	if err != nil {
		return nil, err
	}
	results := make([]Results, len(counted))
	for i, p := range counted {
		results[i] = p.Results
	}
	v, err := write(ctx, dir, results, run, sums, sources, keep)
	if err != nil {
		return nil, errors.Join(err, os.RemoveAll(dir))
	}
	run.Hands = nil
	return &Several{Run: run, Views: v, Dir: dir}, nil
}

// together is ps by spots, as if they were one run.
func (ps Parts) together(ctx context.Context, keep bool) (*spots.Run, *spots.Sums, []spots.Source, error) {
	newest := ps[len(ps)-1].Results
	run := &spots.Run{Kind: ps[0].Results.Kind, Started: started(ps[0].Results), Bot: botOf(newest.Seats[0])}
	var sources []spots.Source
	seen := map[string]bool{}
	bigBlind := 0
	for i, p := range ps {
		r := p.Results
		if r.Kind != run.Kind {
			run.Kind = ""
		}
		if b := r.Scores.BigBlind; b != 0 && bigBlind != 0 && b != bigBlind {
			return nil, nil, nil, fmt.Errorf("%w: their big blinds are of %d and %d chips", ErrRuns, bigBlind, b)
		}
		bigBlind = max(bigBlind, r.Scores.BigBlind)
		for _, s := range r.Seats[1:] {
			sat := slices.ContainsFunc(p.sources, func(x spots.Source) bool { return slices.Contains(x.Bots, s.Fingerprint) })
			if sat && !seen[s.Fingerprint] {
				seen[s.Fingerprint] = true
				run.Opponents = append(run.Opponents, botOf(s))
			}
		}
		for j := range p.sources {
			p.sources[j].Run = i + 1
		}
		sources = append(sources, p.sources...)
		run.Runs = append(run.Runs, spots.Part{Name: p.Name, Kind: r.Kind, Session: r.Session, Started: started(r),
			Result: resultOf(p.sources, r.Scores.BigBlind), NotCounted: p.none})
	}
	run.Result = resultOf(sources, bigBlind)
	sums, err := spots.Read(ctx, run, bigBlind, sources, keep)
	return run, sums, sources, err
}

// resultOf is the result over tables, from each one's own.
func resultOf(tables []spots.Source, bigBlind int) spots.Result {
	var n int
	var sum, squares float64
	var by scores.Tables
	for _, t := range tables {
		s := t.Score
		if s.Hands == 0 {
			continue
		}
		hands, chips := float64(s.Hands), float64(s.Chips)
		n += s.Hands
		sum += chips
		by.Add(s.Hands, s.Chips)
		// scores.Rate turned round: the squares that the table's ± was made of.
		squares += math.Pow(s.SE2/2*float64(bigBlind)/100, 2)*hands*(hands-1) + chips*chips/hands
	}
	bb100, se := scores.Result(n, sum, squares, by, max(1, bigBlind))
	return spots.Result{Hands: n, BB100: bb100, SE2: se, Net: sum / float64(max(1, bigBlind))}
}

func started(r Results) string { return r.StartedAt.UTC().Format(time.RFC3339) }

// oneBot is an error that names the runs of each version, if ps are of more
// than one.
func oneBot(ps Parts) error {
	var versions []string // in the order they first come
	of := map[string][]string{}
	for _, p := range ps {
		fp := p.Results.Challenger
		if of[fp] == nil {
			versions = append(versions, fp)
		}
		of[fp] = append(of[fp], botlabel.Escape(p.Name))
	}
	if len(versions) < 2 {
		return nil
	}
	var b strings.Builder
	for _, v := range versions {
		fmt.Fprintf(&b, "\n  %s: %s", short(v), strings.Join(of[v], ", "))
	}
	return fmt.Errorf("%w: they are not all of the same version of your bot, and one report would hide what changed between the versions. By fingerprint:%s", ErrRuns, b.String())
}

// numbers names things in a sentence: "run 2", "runs 1, 3 and 4".
func numbers(what string, ns []int) string {
	if len(ns) == 1 {
		return what + " " + list(ns)
	}
	return what + "s " + list(ns[:len(ns)-1]) + " and " + list(ns[len(ns)-1:])
}

// are is what with its verb, for n things.
func are(what string, n int) string {
	if n == 1 {
		return what + " is"
	}
	return what + " are"
}

// byFirst are m's keys, the one with the earliest run first.
func byFirst[K comparable](m map[K][]int) []K {
	keys := make([]K, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b K) int { return cmp.Compare(m[a][0], m[b][0]) })
	return keys
}

// Text prints s.
func (s *Several) Text(w io.Writer) error {
	var b strings.Builder
	run := s.Run
	fmt.Fprintf(&b, "%s over %s\n", botlabel.Show(run.Bot.Label), count(len(run.Runs), "run"))
	line := func(r spots.Result, tables int) string {
		out := fmt.Sprintf("%s bb/100%s, %s bb over %s", signed(r.BB100), plusMinus(r.SE2), whole(r.Net), handCount(r.Hands))
		switch {
		case tables > 1:
			out += fmt.Sprintf(", first at %d of %d tables", r.Firsts, tables)
		case r.Firsts == 1:
			out += ", first at its table"
		}
		if r.Points != nil {
			out += fmt.Sprintf(", %.2f Finish Points a table", *r.Points)
		}
		return out
	}
	fmt.Fprintf(&b, "All: %s\n", line(run.Result, len(run.Tables)))
	for i, p := range run.Runs {
		fmt.Fprintf(&b, "%4d. %s: ", i+1, botlabel.Escape(p.Name))
		if p.Tables == 0 {
			b.WriteString("no table with a result\n")
			continue
		}
		b.WriteString(line(p.Result, p.Tables) + "\n")
	}
	for _, n := range run.Notes {
		b.WriteString(n + "\n")
	}
	if gone := missing(run); gone > 0 {
		fmt.Fprintf(&b, "The hands of %d of the %d tables can't be shown, so what follows is from the others. The summary says why.\n", gone, len(run.Tables))
	}
	hintLines(&b, s.Views, luckOf(run, s.Views.Hands))
	fileLines(&b, s.Views, func() {})
	_, err := io.WriteString(w, b.String())
	return err
}

// JSON prints s as the --json object.
func (s *Several) JSON(w io.Writer) error {
	b, err := json.MarshalIndent(struct {
		Bot     spots.Bot    `json:"bot"`
		Runs    []spots.Part `json:"runs"`
		Notes   []string     `json:"notes,omitempty"`
		Result  spots.Result `json:"result"`
		Read    int          `json:"hands_read"` // of the result's: the hints are from these
		Hints   []spots.Hint `json:"hints"`
		RunDir  string       `json:"run_dir"`
		Summary string       `json:"summary_path"`
		HTML    string       `json:"html_path,omitempty"`
	}{s.Run.Bot, s.Run.Runs, s.Run.Notes, s.Run.Result, s.Views.Hands, s.Run.Hints, s.Dir, s.Views.Summary, s.Views.HTML}, "", "  ")
	if err == nil {
		_, err = w.Write(append(botlabel.EscapeJSON(b), '\n'))
	}
	return err
}

// missing is how many of run's tables have no hands to show.
func missing(run *spots.Run) (n int) {
	for _, t := range run.Tables {
		if t.Missing != "" {
			n++
		}
	}
	return n
}

// luckOf is what to keep in mind of the hints over hands of run.
func luckOf(run *spots.Run, hands int) string {
	if len(run.Runs) == 0 {
		return luck
	}
	from := map[int]bool{} // the runs that the hands are of
	for _, t := range run.Tables {
		if t.Missing == "" {
			from[t.Run] = true
		}
	}
	return fmt.Sprintf("From %s of %s. It can still be luck: look for lines that come back in new runs.", handCount(hands), count(len(from), "run"))
}

// In is r with the paths of the files that are in dir, its folder, which may
// have been moved or copied since they were written down, to another system too.
func In(dir string, r Results) Results {
	here := func(path string) string {
		if elsewhere(path) {
			return cmp.Or(foundIn(dir, path), path)
		}
		if path != "" {
			if p := filepath.Join(dir, filepath.Base(path)); isFile(p) {
				return p
			}
		}
		return path
	}
	old := r.DBPath
	r.DBPath, r.ResultsPath, r.LogPath = here(r.DBPath), here(r.ResultsPath), here(r.LogPath)
	if elsewhere(r.ResultsPath) {
		r.ResultsPath = state.RunIn(dir).Results // r is from there, whatever it says
	}
	r.Tables = slices.Clone(r.Tables)
	for i := range r.Tables {
		if r.Tables[i].HandsPath == old {
			r.Tables[i].HandsPath = r.DBPath
		}
	}
	return r
}

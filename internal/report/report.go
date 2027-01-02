// Package report writes what a starter, table or league run found:
// results.json in the run's folder, the --json object (the same document,
// on stdout, but for BotpokerUpdate, which only it carries) and the summary that ends the run log. A run is one table
// (table) or several (starter, and a league session's tables), each
// seating the challenger and five others.
package report

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/botlabel"
	"github.com/open-bot-poker-league/botpoker/internal/fuel"
	"github.com/open-bot-poker-league/botpoker/internal/health"
	"github.com/open-bot-poker-league/botpoker/internal/scores"
	"github.com/open-bot-poker-league/botpoker/internal/state"
	"github.com/open-bot-poker-league/botpoker/internal/version"
)

// Seat is one bot's result over the whole run, at every table it sat at.
type Seat struct {
	Label       string  `json:"label"`
	Version     string  `json:"version,omitempty"` // as published; none for a bot not published
	Fingerprint string  `json:"fingerprint"`
	Hands       int     `json:"hands"` // hands it played
	Chips       int64   `json:"chips"` // its net over those hands
	BB100       float64 `json:"bb100"` // big blinds won per 100 hands
	SE2         float64 `json:"se2"`   // BB100's ±
	Fault       string  `json:"fault,omitempty"`
	// Health is how the bot held up, for the coach's own bots: none for
	// the others, nor in results an older botpoker wrote.
	Health *health.Health `json:"health,omitempty"`
}

// Table is one table of the run: the bots it seated, by fingerprint in
// chair order. In league the challenger is first, and a session's table
// also has its issued seed and how it stands.
type Table struct {
	Table       int      `json:"table"` // from 1, as in session.sqlite: a league session's table number
	Hands       int      `json:"hands"` // in league those of a finished table, whose result is counted here; else 0
	Bots        []string `json:"bots"`
	Seed        uint64   `json:"seed,string,omitempty"`  // league: the table's deal seed
	Uploaded    bool     `json:"uploaded,omitempty"`     // league: the server has the table
	NotUploaded string   `json:"not_uploaded,omitempty"` // league: why it does not

	// The rest is league's, and no older botpoker's.

	State     State  `json:"state,omitempty"`
	Saved     int    `json:"hands_saved,omitempty"` // of a table with no result: how many of its hands are saved
	NotScored string `json:"not_scored,omitempty"`  // why a table that the server has isn't counted here
	HandsPath string `json:"hands_path,omitempty"`  // the newest session.sqlite that has its hands, if one is left
}

// State is how a league session's table stands.
type State string

const (
	Sent        State = "sent"         // the server has it, and it counts
	NotSent     State = "not sent"     // finished here
	OtherResult State = "other result" // the server has a result for it that isn't the one saved here
	Missing     State = "missing"      // the server counts it missing
	Waiting     State = "waiting"      // the next run plays it, or goes on with it
	SetAside    State = "set aside"    // it can't be finished
)

// states are the States, and what a session's line says of the tables in each.
var states = []struct {
	state State
	says  string
}{{Sent, "sent"}, {NotSent, "finished but not sent"}, {OtherResult, "the league has another result for"}, {Missing, "missing"},
	{Waiting, "still to finish"}, {SetAside, "set aside, which can't be finished"}}

// Results is a run's results.json. A league run's is the report of its whole
// session, as it stood when the run ended: every table once, whichever run
// played it, and only finished ones counted. Seed is written as a string: JSON
// readers that keep numbers as doubles would round a 64-bit seed.
type Results struct {
	Kind        string        `json:"kind"` // state.Beginner, state.League or state.Table
	StartedAt   time.Time     `json:"started_at"`
	Elapsed     float64       `json:"elapsed_s"`              // seconds the run took
	Server      string        `json:"server,omitempty"`       // the server the bots came from
	Challenger  string        `json:"challenger"`             // the coach's bot's fingerprint
	Local       []string      `json:"local,omitempty"`        // table: the bots given on the command line, in order, the challenger first
	Wasm        string        `json:"wasm"`                   // the coach's bot's module
	Data        string        `json:"data,omitempty"`         // and its data folder
	Defenders   []string      `json:"defenders"`              // the other bots, in the order they first sit
	Seed        uint64        `json:"seed,string"`            // the run's seed; 0 for a league session, whose tables each have one
	Session     string        `json:"session,omitempty"`      // league: the session's id
	Over        bool          `json:"session_over,omitempty"` // league: the session has closed, or the server has answered for every table
	Hands       int           `json:"hands"`
	Stopped     string        `json:"stopped,omitempty"` // why the run stopped early
	Seats       []Seat        `json:"seats"`             // the challenger, then each defender, in Defenders' order
	Tables      []Table       `json:"tables"`
	DBPath      string        `json:"db_path"` // session.sqlite, with no hands if a league run dealt none; "" if there is no such file
	ResultsPath string        `json:"results_path"`
	LogPath     string        `json:"log_path"`
	Skipped     []Skip        `json:"skipped,omitempty"`        // table: pool bots drawn and passed over
	HereOnly    bool          `json:"only_bots_here,omitempty"` // table: a bot was passed over, as the disk had under 50 MiB free, and from then on only bots here already were drawn; false if none was, however full the disk
	Scores      scores.Scores `json:"scores"`                   // the challenger's, from session.sqlite
	// BotpokerUpdate is how to update botpoker, when the server named a
	// newer one current: in the --json object only, never in results.json.
	BotpokerUpdate *version.Update `json:"botpoker_update,omitempty"`
	Fuel           *fuel.Summary   `json:"fuel_per_decision,omitempty"` // challenger only
	// Views are the files that show the run by spots, once they are written:
	// their paths are in the --json object only.
	Views *Views `json:"-"`
}

// Skip is a bot a table run drew from the pool and passed over, because
// it would not load on this computer, or this computer had no room for it: who it
// is and why, in one line.
type Skip struct {
	Fingerprint string `json:"fingerprint"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	Coach       string `json:"coach"`
	Reason      string `json:"reason"`
	// ThisComputer is that the computer had too little disk space, or memory to
	// compile it: nothing is known against the bot.
	ThisComputer bool `json:"this_computer,omitempty"`
}

// hereOnly says what Results.HereOnly does.
const hereOnly = "The disk had too little space to download more bots, so only bots already on this computer were drawn after that."

// seatsAtATable is how many bots a table seats.
const seatsAtATable = 6

// Check says what is wrong with r, if anything: an unknown kind, a path
// that is not absolute (on this system or another), seats that are not the
// challenger and then the defenders in order, a defender declared twice, a bb/100 that is not a
// number, a table run of more than one table, a league session whose
// tables do not each say whether they were uploaded (or an older league
// run, of one table, that is not one), a session or table seeds where
// the run has none, local bots where the run has none, a table run whose local bots are not
// the challenger and then defenders, once each, or tables that do not seat
// the challenger (first in league) and five different defenders, whose
// hands are out of range or do not add up to the run's, or scores that do not agree
// with the run's hands, tables and the challenger's net. Its error is
// ErrInvalid: a run builds its results, so results that fail the check
// are a mistake in the program, not in the bot or on the disk.
func (r *Results) Check() error {
	if err := r.check(); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	return nil
}

// ErrInvalid is the error of results that fail Check.
var ErrInvalid = errors.New("report: results that do not add up")

func (r *Results) check() error {
	if r.Kind != state.Beginner && r.Kind != state.League && r.Kind != state.Table {
		return fmt.Errorf("no run kind %q", r.Kind)
	}
	for _, p := range []struct{ name, path string }{{"db_path", r.DBPath}, {"results_path", r.ResultsPath}, {"log_path", r.LogPath}} {
		if p.path == "" && p.name == "db_path" && r.session() {
			continue
		}
		if !filepath.IsAbs(p.path) && !elsewhere(p.path) {
			return fmt.Errorf("%s %q is not an absolute path", p.name, p.path)
		}
	}
	for _, t := range r.Tables {
		if p := t.HandsPath; p != "" && !filepath.IsAbs(p) && !elsewhere(p) {
			return fmt.Errorf("table %d's hands_path %q is not an absolute path", t.Table, p)
		}
	}
	if err := r.checkSession(); err != nil {
		return err
	}
	if len(r.Defenders) < seatsAtATable-1 || len(r.Seats) != 1+len(r.Defenders) {
		return fmt.Errorf("%d seats and %d defenders, want at least %d defenders and a seat for each bot", len(r.Seats), len(r.Defenders), seatsAtATable-1)
	}
	for i, s := range r.Seats {
		want := r.Challenger
		if i > 0 {
			want = r.Defenders[i-1]
		}
		if s.Fingerprint != want {
			return fmt.Errorf("seat entry %d holds %s, want %s", i+1, short(s.Fingerprint), short(want))
		}
		if math.IsNaN(s.BB100) || math.IsInf(s.BB100, 0) || math.IsNaN(s.SE2) || math.IsInf(s.SE2, 0) {
			return fmt.Errorf("%s's bb/100 is %v ± %v", botlabel.Show(s.Label), s.BB100, s.SE2)
		}
		if s.Hands < 0 || s.Hands > r.Hands {
			return fmt.Errorf("%s played %d hands of the run's %d", botlabel.Show(s.Label), s.Hands, r.Hands)
		}
		if s.Health != nil {
			if err := s.Health.Check(len(r.Tables)); err != nil {
				return fmt.Errorf("%s: %v", botlabel.Show(s.Label), err)
			}
		}
	}
	if len(r.Tables) == 0 {
		return errors.New("no tables")
	}
	defenders := map[string]bool{}
	for _, d := range r.Defenders {
		if defenders[d] {
			return fmt.Errorf("%s is declared twice as a defender", short(d))
		}
		defenders[d] = true
	}
	if err := r.checkLocal(defenders); err != nil {
		return err
	}
	for _, s := range r.Skipped {
		if r.Kind == state.Beginner {
			return errors.New("a starter run skips no bots")
		}
		if defenders[s.Fingerprint] || s.Fingerprint == r.Challenger {
			return fmt.Errorf("%s is both skipped and seated", short(s.Fingerprint))
		}
	}
	if (r.Kind == state.Table || r.Kind == state.League && r.Session == "") && len(r.Tables) != 1 {
		return fmt.Errorf("a %s run plays one table, not %d", r.Kind, len(r.Tables))
	}
	seated, hands := map[string]bool{}, 0
	for i, t := range r.Tables {
		if t.Table != i+1 {
			return fmt.Errorf("table %d is listed %d-th", t.Table, i+1)
		}
		challenger := slices.Index(t.Bots, r.Challenger)
		if len(t.Bots) != seatsAtATable || challenger < 0 {
			return fmt.Errorf("table %d does not seat the challenger and %d defenders", t.Table, seatsAtATable-1)
		}
		if r.Kind == state.League && challenger != 0 {
			return fmt.Errorf("league table %d does not seat the challenger first", t.Table)
		}
		if t.Hands < 0 || t.Hands > r.Hands {
			return fmt.Errorf("table %d played %d hands of the run's %d", t.Table, t.Hands, r.Hands)
		}
		here := map[string]bool{}
		for chair, fp := range t.Bots {
			if chair == challenger {
				continue
			}
			if !defenders[fp] {
				return fmt.Errorf("table %d seats %s, not a defender", t.Table, short(fp))
			}
			if here[fp] {
				return fmt.Errorf("table %d seats %s twice", t.Table, short(fp))
			}
			here[fp], seated[fp] = true, true
		}
		hands += t.Hands
	}
	if len(seated) != len(defenders) {
		return fmt.Errorf("%d of the %d defenders sit at no table", len(defenders)-len(seated), len(defenders))
	}
	if hands != r.Hands {
		return fmt.Errorf("the tables played %d hands, the run %d", hands, r.Hands)
	}
	return r.checkScores()
}

// checkSession checks what only a league session has: its id, no run
// seed, and at each table the seed it was issued and whether it was
// uploaded (one or the other), and a state that goes with the rest, but for
// an older botpoker's, which has none. A league run with no session id is from an
// older botpoker: one table, none of these.
func (r *Results) checkSession() error {
	session := r.session()
	if r.Session != "" && !session {
		return fmt.Errorf("a %s run has no session", r.Kind)
	}
	if session && r.Seed != 0 {
		return errors.New("a league session has a seed at each table, not one for the run")
	}
	for _, t := range r.Tables {
		switch {
		case !session && (t.Seed != 0 || t.Uploaded || t.NotUploaded != ""):
			return fmt.Errorf("table %d has a seed or an upload, in a run that is not a league session", t.Table)
		case session && t.Seed == 0:
			return fmt.Errorf("table %d of the session has no seed", t.Table)
		case session && t.Uploaded == (t.NotUploaded != ""):
			return fmt.Errorf("table %d of the session is uploaded and not, or neither", t.Table)
		case (t.State == "") != (r.Tables[0].State == ""), !session && t.State != "":
			return fmt.Errorf("table %d has the state %q, unlike the others", t.Table, t.State)
		case t.State == "":
			continue
		}
		result := t.Hands > 0
		var ok bool
		switch t.State {
		case Sent, NotSent, OtherResult:
			ok = result == (t.NotScored == "")
		case Missing:
			ok = !result || t.NotScored == ""
		case Waiting:
			ok = !result && !r.Over
		case SetAside:
			ok = !result
		}
		if !ok || t.Uploaded != (t.State == Sent) || t.Saved < 0 || result && t.Saved > 0 {
			return fmt.Errorf("table %d can't be as listed: %+v", t.Table, t)
		}
	}
	return nil
}

// session says whether r is of a league session.
func (r *Results) session() bool { return r.Kind == state.League && r.Session != "" }

// checkLocal checks a table run's bots given on the command line: the
// challenger first, then defenders, none twice, at most a table's worth;
// any other run has none.
func (r *Results) checkLocal(defenders map[string]bool) error {
	if r.Kind != state.Table {
		if len(r.Local) > 0 {
			return fmt.Errorf("a %s run lists local bots", r.Kind)
		}
		return nil
	}
	if len(r.Local) == 0 || len(r.Local) > seatsAtATable || r.Local[0] != r.Challenger {
		return fmt.Errorf("a table run's %d local bots, the challenger not first", len(r.Local))
	}
	seen := map[string]bool{}
	for i, fp := range r.Local {
		if seen[fp] || i > 0 && !defenders[fp] {
			return fmt.Errorf("local bot %s is listed twice or does not sit", short(fp))
		}
		seen[fp] = true
	}
	return nil
}

// checkScores checks the scores against the rest: the challenger sits
// every hand of the run (in a league session, every hand until it
// faulted at a table, after which a stand-in plays its chair), and its
// four parts and its tables add up to its hands and its net.
func (r *Results) checkScores() error {
	s, me := r.Scores, r.Seats[0]
	standIns := r.session()
	if s.Hands != me.Hands || me.Hands > r.Hands || me.Hands < r.Hands && !standIns {
		return fmt.Errorf("scores of %d hands and the challenger's %d, in a run of %d", s.Hands, me.Hands, r.Hands)
	}
	if len(s.Tables) != len(r.Tables) {
		return fmt.Errorf("scores at %d tables of %d", len(s.Tables), len(r.Tables))
	}
	var n int
	var chips int64
	for _, p := range s.Split.Parts() {
		n, chips = n+p.Hands, chips+p.Chips
	}
	if n != me.Hands || chips != me.Chips {
		return fmt.Errorf("the four parts are %d hands and %d chips, the challenger %d and %d", n, chips, me.Hands, me.Chips)
	}
	chips = 0
	ranked := 0
	for i, t := range s.Tables {
		if t.Table != i+1 || t.Hands > r.Tables[i].Hands || t.Hands < r.Tables[i].Hands && !standIns {
			return fmt.Errorf("scores of table %d, %d hands, listed %d-th; the run's table played %d", t.Table, t.Hands, i+1, r.Tables[i].Hands)
		}
		if (t.Hands == 0) != (t.Rank == 0) || t.Rank < 0 || t.Rank > seatsAtATable {
			return fmt.Errorf("rank %d at table %d, after %d hands", t.Rank, t.Table, t.Hands)
		}
		if t.Rank > 0 {
			ranked++
		}
		chips += t.Chips
	}
	if chips != me.Chips || s.Rank.Tables != ranked {
		return fmt.Errorf("the tables' scores are %d chips, ranked at %d tables; the challenger's net is %d, the rank's tables %d", chips, ranked, me.Chips, s.Rank.Tables)
	}
	// A run that dealt no hand may still know its big blind (its info row
	// is written when it is cut short before the first deal).
	if s.BigBlind < 0 || s.Hands > 0 && s.BigBlind == 0 {
		return fmt.Errorf("a big blind of %d in %d hands", s.BigBlind, s.Hands)
	}
	n, chips = 0, 0
	for _, p := range s.Endings.Parts() {
		n, chips = n+p.Hands, chips+p.Chips
	}
	if n != me.Hands || chips != me.Chips {
		return fmt.Errorf("the endings are %d hands and %d chips, the challenger %d and %d", n, chips, me.Hands, me.Chips)
	}
	n, chips = 0, 0
	for _, p := range s.Positions.Nets() {
		n, chips = n+p.Hands, chips+p.Chips
	}
	if n != me.Hands || chips != me.Chips {
		return fmt.Errorf("the positions are %d hands and %d chips, the challenger %d and %d", n, chips, me.Hands, me.Chips)
	}
	defenders, seen := map[string]bool{}, map[string]bool{}
	for _, d := range r.Defenders {
		defenders[d] = true
	}
	for _, o := range s.Opponents {
		if !defenders[o.Fingerprint] || seen[o.Fingerprint] || o.Own.Hands < 1 || o.Own.Hands > s.Hands {
			return fmt.Errorf("an opponent %s of %d hands: not a defender, listed twice or its hands out of range", short(o.Fingerprint), o.Own.Hands)
		}
		seen[o.Fingerprint] = true
	}
	return nil
}

// Write checks r and writes it to r.ResultsPath, whole or not at all. Once it
// returns, the file is there after a crash of the computer too, and so is the
// run's folder. On Windows, which can't flush a folder, that is sure only for
// what is in the file: after a power cut its name, or the folder's, may be gone.
func Write(r Results) error {
	r.BotpokerUpdate = nil // a note for this run's output, not a result
	r.Views = nil          // nor are these
	if elsewhere(r.ResultsPath) {
		return fmt.Errorf("%w: results_path %q is another system's", ErrInvalid, r.ResultsPath)
	}
	b, err := encode(r)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(r.ResultsPath), ".results-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), r.ResultsPath); err != nil {
		return err
	}
	dir := filepath.Dir(r.ResultsPath)
	return errors.Join(syncDir(dir), syncDir(filepath.Dir(dir)))
}

// JSON checks r and prints it to w: the --json object, the same document
// as results.json but for BotpokerUpdate and the paths of Views, which only it
// carries.
func JSON(w io.Writer, r Results) error {
	b, err := encode(r)
	if err != nil {
		return err
	}
	_, err = w.Write(b)
	return err
}

func encode(r Results) ([]byte, error) {
	if err := r.Check(); err != nil {
		return nil, err
	}
	var views Views
	if r.Views != nil {
		views = *r.Views
	}
	// Keep db_path for existing readers; the explicit names are derived
	// here so old saved reports also get them when printed with --json.
	b, err := json.MarshalIndent(struct {
		Results
		RunDir    string `json:"run_dir"`
		HandsPath string `json:"hands_path"`
		Summary   string `json:"summary_path,omitempty"`
		HTML      string `json:"html_path,omitempty"`
	}{Results: r, RunDir: filepath.Dir(r.ResultsPath), HandsPath: r.DBPath, Summary: views.Summary, HTML: views.HTML}, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(botlabel.EscapeJSON(b), '\n'), nil
}

// broke says, in whole lines, what went wrong with the coach's bots, or
// "" if nothing did; and, when a run was cut short by an opponent alone,
// that it was the opponent.
func broke(r Results) string {
	var b strings.Builder
	after := "The run ended there."
	if r.Session != "" {
		after = "From there a stand-in checked or folded for it: the league counts those hands, the numbers below don't."
	}
	stopped := false
	for _, s := range r.Seats {
		if s.Health == nil { // an opponent, or an older botpoker's results: faults says why it stopped
			mine := s.Fingerprint == r.Challenger || slices.Contains(r.Local, s.Fingerprint)
			stopped = stopped || mine && s.Fault != ""
			continue
		}
		who := "Your bot"
		if len(r.Local) > 1 {
			who += " " + s.name(0)
		}
		at := map[int]bool{} // the tables that dealt, or that it stopped at before a deal
		for _, t := range r.Tables {
			at[t.Table] = t.Hands > 0 && slices.Contains(t.Bots, s.Fingerprint)
		}
		for _, e := range s.Health.Stops {
			at[e.Table], stopped = true, true
		}
		played := 0
		for _, yes := range at {
			if yes {
				played++
			}
		}
		b.WriteString(s.Health.Text(who, played, after))
	}
	if r.Stopped == "fault" && !stopped {
		for _, s := range r.Seats {
			if s.Fault != "" {
				fmt.Fprintf(&b, "The run ended early because an opponent stopped, not your bot: %s\n", s.name(0))
			}
		}
	}
	return b.String()
}

// faults lists why each bot stopped that broke has not given the reason
// for: the opponents, and any bot in an older botpoker's results.
func faults(b *strings.Builder, r Results) {
	for _, s := range r.Seats {
		if s.Fault != "" && (s.Health == nil || len(s.Health.Stops) == 0) {
			fmt.Fprintf(b, "Fault, %s: %s\n", s.name(0), botlabel.Escape(s.Fault))
		}
	}
}

// Summary prints the end of the run log: what broke, each bot's result,
// each table's bots, the challenger's scores, why the run stopped if it
// did, the seed, the upload, and where the files are.
func Summary(w io.Writer, r Results) error {
	if err := r.Check(); err != nil {
		return err
	}
	var b strings.Builder
	if s := broke(r); s != "" {
		b.WriteString(s + "\n")
	}
	fmt.Fprintf(&b, "  %-20s  %-12s  %8s  %8s  %6s\n", "bot", "fingerprint", "hands", "bb/100", "±")
	label := map[string]string{}
	local := map[string]bool{r.Challenger: true}
	for _, fp := range r.Local {
		local[fp] = true
	}
	for _, s := range r.Seats {
		mark := " "
		if local[s.Fingerprint] {
			mark = "*"
		}
		fmt.Fprintf(&b, "%s %-20s  %-12s  %8s  %8s  %6s\n", mark, s.name(20), short(s.Fingerprint), thousands(s.Hands), signed(s.BB100), column(s.SE2))
		if _, ok := label[s.Fingerprint]; !ok {
			label[s.Fingerprint] = s.name(0)
		}
	}
	for i := 0; i < len(r.Tables); i++ {
		t := r.Tables[i]
		if last := untouched(r.Tables, i); last > i {
			fmt.Fprintf(&b, "Tables %d to %d, %s%s\n", t.Table, r.Tables[last].Table, tableHands(t), upload(t))
			i = last
			continue
		}
		names := make([]string, len(t.Bots))
		for i, fp := range t.Bots {
			names[i] = label[fp]
		}
		fmt.Fprintf(&b, "Table %d, %s%s: %s\n", t.Table, tableHands(t), upload(t), strings.Join(names, ", "))
	}
	scoreBoard(&b, r)
	if r.Stopped != "" {
		fmt.Fprintf(&b, "Stopped early: %s\n", botlabel.Escape(r.Stopped))
	}
	faults(&b, r)
	for _, s := range r.Skipped {
		why := botlabel.Escape(s.Reason)
		if !s.ThisComputer {
			why = "would not load here: " + why
		}
		fmt.Fprintf(&b, "Skipped, %s %s by %s (%s): %s\n", botlabel.Quote(s.Name), botlabel.Show(s.Version), botlabel.Show(s.Coach), short(s.Fingerprint), why)
	}
	if r.HereOnly {
		b.WriteString(hereOnly + "\n")
	}
	fmt.Fprintf(&b, "%s\n", seedLine(r))
	sessionTables(&b, r, false) // the tables' lines are above
	if r.Session != "" {
		up := 0
		for _, t := range r.Tables {
			if t.Uploaded {
				up++
			}
		}
		fmt.Fprintf(&b, "Tables uploaded: %d of %d\n", up, len(r.Tables))
	}
	fmt.Fprintf(&b, "Results: %s\nRun log: %s\n", botlabel.Escape(r.ResultsPath), botlabel.Escape(r.LogPath))
	ending(&b, r)
	_, err := io.WriteString(w, b.String())
	return err
}

// untouched is the last of the tables from i on that one line can stand for:
// those in a row that wait for the same reason, with no hand saved.
func untouched(tables []Table, i int) int {
	j := i
	for ; j < len(tables); j++ {
		if t := tables[j]; t.State != Waiting || t.Saved > 0 || t.NotUploaded != tables[i].NotUploaded || t.Table != tables[i].Table+j-i {
			break
		}
	}
	return max(i, j-1)
}

// tableHands is how many hands a table's line names: those of its result or, if
// it has none, those saved.
func tableHands(t Table) string {
	switch {
	case t.Saved > 0:
		return handCount(t.Saved) + " saved"
	case t.State == Waiting:
		return "no hands saved yet"
	}
	return handCount(t.Hands)
}

// UploadUnknown introduces the diagnostic stored in the existing not_uploaded field.
const UploadUnknown = "saved here; whether the league counted it is unknown: "

// upload is how a summary's table line says whether a league session's
// table was uploaded: nothing for a run that uploads nothing.
func upload(t Table) string {
	is, why := ", uploaded", t.NotScored
	switch {
	case t.NotUploaded != "":
		is, why = ", not uploaded", t.NotUploaded
		// Render the saved diagnostic without contradicting it. This does not
		// decide whether a result counts or change the saved report format.
		if strings.HasPrefix(why, UploadUnknown) {
			is = ""
		}
		if t.NotScored != "" {
			why += "; " + t.NotScored
		}
	case !t.Uploaded:
		return ""
	}
	if why != "" {
		is += " (" + botlabel.Escape(strings.TrimSuffix(why, ".")) + ")"
	}
	return is
}

// sessionTables says how a league session's tables stand, which of them the
// numbers cover, and what is known of the others: with each, a line for every
// table that isn't in the numbers.
func sessionTables(b *strings.Builder, r Results, each bool) {
	if r.Session == "" || r.Tables[0].State == "" { // an older botpoker's say all that is known
		return
	}
	in := map[State]int{}
	scored := 0
	for _, t := range r.Tables {
		in[t.State]++
		if t.Hands > 0 {
			scored++
		}
	}
	var parts []string
	for _, s := range states {
		if in[s.state] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", in[s.state], s.says))
		}
	}
	fmt.Fprintf(b, "%s: %s.\n", count(len(r.Tables), "table"), strings.Join(parts, "; "))
	if each {
		for i := 0; i < len(r.Tables); i++ {
			t := r.Tables[i]
			last := untouched(r.Tables, i)
			switch {
			case last > i:
				fmt.Fprintf(b, "Tables %d to %d, %s: %s.\n", t.Table, r.Tables[last].Table, tableHands(t), botlabel.Escape(strings.TrimSuffix(t.NotUploaded, ".")))
				i = last
			case t.NotScored != "":
				fmt.Fprintf(b, "Table %d isn't in the numbers here: %s.\n", t.Table, botlabel.Escape(strings.TrimSuffix(t.NotScored, ".")))
			case t.Hands == 0:
				fmt.Fprintf(b, "Table %d, %s: %s.\n", t.Table, tableHands(t), botlabel.Escape(strings.TrimSuffix(t.NotUploaded, ".")))
			}
		}
	}
	if scored == 0 {
		none := "No table is finished here yet"
		if r.Over {
			none = "The session is over, and no table was finished here"
		}
		b.WriteString(none + ", so there is no result to show.\n")
		return
	}
	fmt.Fprintf(b, "The numbers cover the %s finished here, %s.", count(scored, "table"), handCount(r.Hands))
	least := "" // another computer with a copy of the session may have sent more
	if r.Over && in[SetAside] > 0 {
		least = "at least "
	}
	fmt.Fprintf(b, " The leaderboards count %sthe %d sent", least, in[Sent])
	if n := in[OtherResult]; n > 0 {
		fmt.Fprintf(b, ", and the league's other result for %d more", n)
	}
	if !r.Over {
		b.WriteString(", once the session is over")
	}
	b.WriteString(".")
	if in[Missing] > 0 || r.Over && in[Sent]+in[OtherResult] < len(r.Tables) {
		b.WriteString(" A table that the league doesn't have counts there as missing.")
	}
	b.WriteString("\n")
}

// hands says where the run's hands are, or each table's of a league session.
func hands(b *strings.Builder, r Results) {
	at := map[string][]int{}
	var paths []string
	all := true // the finished tables' are in one that is left
	for _, t := range r.Tables {
		if t.HandsPath == "" {
			all = all && t.Hands == 0
			continue
		}
		if at[t.HandsPath] == nil {
			paths = append(paths, t.HandsPath)
		}
		at[t.HandsPath] = append(at[t.HandsPath], t.Table)
	}
	if len(paths) == 0 || len(paths) == 1 && paths[0] == r.DBPath && all {
		if r.DBPath != "" {
			sqliteLine(b, "SQLite", r.DBPath, r)
		}
		return
	}
	for _, p := range paths {
		sqliteLine(b, "SQLite, table "+list(at[p]), p, r)
	}
}

func sqliteLine(b *strings.Builder, what, path string, r Results) {
	if elsewhere(path) {
		fmt.Fprintf(b, "%s: not in %s. The run was made on another system, where it was %s\n", what, botlabel.Escape(filepath.Dir(r.ResultsPath)), botlabel.Escape(path))
		return
	}
	if !isFile(path) {
		fmt.Fprintf(b, "%s: gone, it was at %s\n", what, botlabel.Escape(path))
		return
	}
	fmt.Fprintf(b, "%s (for scripts%s): %s\n", what, size(path), botlabel.Escape(path))
}

// list is numbers as text: "1, 2, 5".
func list(ns []int) string {
	words := make([]string, len(ns))
	for i, n := range ns {
		words[i] = strconv.Itoa(n)
	}
	return strings.Join(words, ", ")
}

func count(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// handCount is a number of hands: "1 hand", "12,000 hands".
func handCount(n int) string {
	if n == 1 {
		return "1 hand"
	}
	return thousands(n) + " hands"
}

// seedLine names what replays the run: its seed, or a league session's
// id (each of its tables has its own seed).
func seedLine(r Results) string {
	if r.Session != "" {
		return "Session: " + botlabel.Escape(r.Session)
	}
	return fmt.Sprintf("Seed: %d", r.Seed)
}

// scoreBoard writes the challenger's scores: its result, the result's
// four parts and its rank at the tables.
func scoreBoard(b *strings.Builder, r Results) {
	me, s := r.Seats[0], r.Scores
	b.WriteString("\n")
	scoreHeader(b, r)
	if r.Hands == 0 {
		return
	}
	row := func(label, rate, se, hands string) {
		fmt.Fprintf(b, "  %-24s %9s %6s %9s\n", label, rate, se, hands)
	}
	row("", "bb/100", "±", "hands")
	row("result", signed(me.BB100), column(me.SE2), thousands(me.Hands))
	for i, p := range s.Split.Parts() {
		row("  "+partNames[i], signed(p.BB100), column(p.SE2), thousands(p.Hands))
	}
	ranks := make([]string, len(s.Tables))
	for i, t := range s.Tables {
		ranks[i] = "-"
		if t.Rank > 0 {
			ranks[i] = strconv.Itoa(t.Rank)
		}
	}
	if len(s.Tables) == 1 {
		fmt.Fprintf(b, "  %-24s %9s    (one table)\n", "table rank", fmt.Sprintf("%s of %d", ranks[0], s.Rank.Of))
	} else {
		fmt.Fprintf(b, "  %-24s %9s %6s    tables 1-%d: %s\n", "table rank", fmt.Sprintf("%.1f of %d", s.Rank.Mean, s.Rank.Of), column(s.Rank.SE2),
			len(s.Tables), strings.Join(ranks, " "))
	}
	b.WriteString(scoreNotes)
	if r.Views == nil || r.Views.Summary == "" { // else the summary has it, or points to it
		fmt.Fprintf(b, "  Full report: botpoker report %s\n", botlabel.Escape(filepath.Base(filepath.Dir(r.ResultsPath))))
	}
}

// scoreHeader names the challenger and what it played.
func scoreHeader(b *strings.Builder, r Results) {
	me := r.Seats[0]
	n := len(r.Tables)
	if r.Tables[0].State != "" { // those that count
		n = 0
		for _, t := range r.Tables {
			if t.Hands > 0 {
				n++
			}
		}
	}
	tables := fmt.Sprintf("%d tables", n)
	if n == 1 {
		tables = "one table"
	}
	fmt.Fprintf(b, "Your bot %s (%s) vs %s: %s, %s\n", me.name(0), short(me.Fingerprint), against(r), handCount(r.Hands), tables)
}

// partNames name the four parts of the result, in Split.Parts' order.
var partNames = [...]string{"won without showdown", "lost without showdown", "won at showdown", "lost at showdown"}

// plusMinusIs is what ± means, in every text that has one.
const plusMinusIs = "± is 2 standard errors: the true number is usually within it of the one shown"

const scoreNotes = `  ` + plusMinusIs + `.
  A result within its ± of zero hasn't shown much. The four lines under the
  result add up to it: won is a hand that gained chips, lost one that didn't
  (a free fold is lost, at 0). A table rank is mostly the luck of that
  table's cards.
`

// column is a ± in a column of its own, "-" for one that isn't known.
func column(se2 float64) string { return cmp.Or(scores.PlusMinus(se2), "-") }

// plusMinus is a ± after its number, and nothing for one that isn't known.
func plusMinus(se2 float64) string {
	if x := scores.PlusMinus(se2); x != "" {
		return " ± " + x
	}
	return ""
}

// against says whom the challenger played.
func against(r Results) string {
	switch {
	case r.Kind == state.League:
		return "five bots from the league's pool"
	case r.Kind == state.Table:
		return atTable(len(r.Local)-1, seatsAtATable-len(r.Local))
	case len(r.Defenders) == seatsAtATable:
		return "the six Starter Bots"
	case len(r.Defenders) == seatsAtATable-1 && len(r.Tables) > 1:
		// Starter keeps every planned table in the results, even if the
		// run stops early. The old five-opponent run had just one table.
		return "the five Starter Bots"
	}
	return "the other five Starter Bots"
}

// atTable says whom a table run's challenger played: mine more of the
// coach's bots and pool bots from the pool.
func atTable(mine, pool int) string {
	words := [...]string{"no", "one", "two", "three", "four", "five"}
	var parts []string
	switch {
	case mine == 1:
		parts = append(parts, "your other bot")
	case mine > 1:
		parts = append(parts, "your other "+words[mine]+" bots")
	}
	switch {
	case pool == 1:
		parts = append(parts, "one bot from the league's pool")
	case pool > 1:
		parts = append(parts, words[pool]+" bots from the league's pool")
	}
	return strings.Join(parts, " and ")
}

// short is the 12 hex characters of a fingerprint shown to people.
func short(fp string) string {
	if len(fp) > 12 {
		return fp[:12]
	}
	return fp
}

// name is how people are shown the bot: its label, then its version if it
// has one, so two versions of one bot read as two bots. Over n characters
// (n > 0), the label is cut short, not the version.
// Both are escaped and cut (package botlabel): a results file holds
// labels as the server gave them, which may predate its checks.
func (s Seat) name(n int) string {
	label, version := botlabel.Show(s.Label), botlabel.Show(s.Version)
	if version == "" {
		return clip(label, n)
	}
	if n <= 0 {
		return label + " " + version
	}
	return clip(label, max(n-len([]rune(version))-1, 4)) + " " + version
}

func clip(s string, n int) string {
	if r := []rune(s); n > 0 && len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

func signed(f float64) string {
	s := decimals(f, 1)
	if f > 0 && s != "0.0" {
		return "+" + s
	}
	return s
}

// decimals is f with so many decimals. What rounds to 0 has no minus.
func decimals(f float64, n int) string {
	s := strconv.FormatFloat(f, 'f', n, 64)
	if strings.Trim(s, "-0.") == "" {
		return strings.TrimPrefix(s, "-")
	}
	return s
}

func thousands(n int) string {
	s := strconv.Itoa(n)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	if neg {
		s = "-" + s
	}
	return s
}

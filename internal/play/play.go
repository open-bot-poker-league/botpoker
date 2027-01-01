// Package play plays tables of six wasm bots on this computer: the tables
// behind botpoker's starter and league commands. It saves every hand in the
// session's file (sessiondb) and writes a run log as it goes: progress about every
// 1,000 hands, and each problem a bot has (an illegal move, an error, a
// fault) the hand it happens.
package play

import (
	"cmp"
	"context"
	crand "crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/bothelper"
	"github.com/open-bot-poker-league/botpoker/internal/botlabel"
	"github.com/open-bot-poker-league/botpoker/internal/figures"
	"github.com/open-bot-poker-league/botpoker/internal/fingerprint"
	"github.com/open-bot-poker-league/botpoker/internal/fuel"
	"github.com/open-bot-poker-league/botpoker/internal/health"
	"github.com/open-bot-poker-league/botpoker/internal/room"
	"github.com/open-bot-poker-league/botpoker/internal/scores"
	"github.com/open-bot-poker-league/botpoker/internal/scores/spots"
	"github.com/open-bot-poker-league/botpoker/internal/session"
	"github.com/open-bot-poker-league/botpoker/internal/sessiondb"
	"github.com/open-bot-poker-league/botpoker/internal/tablelog"
	"github.com/open-bot-poker-league/botpoker/sdk"
)

// The kinds of error Play returns once its arguments are good, for a
// caller to tell apart with errors.Is: ErrBot, a bot that cannot be
// seated (its module does not compile, or its data does not fit its
// seat); ErrLocal, a failure on this computer (a module or data file that
// cannot be read, the session's file that cannot be written). An
// error seating a bot is a *SeatError, naming the bot.
var (
	ErrBot   = errors.New("a bot cannot be seated")
	ErrLocal = errors.New("a local file failed")
)

// kindError is an error marked as ErrBot or ErrLocal; it reads as the
// error itself.
type kindError struct{ kind, err error }

func (e kindError) Error() string   { return e.err.Error() }
func (e kindError) Unwrap() []error { return []error{e.kind, e.err} }

// SeatError is Play's error seating one bot: which bot, at which table,
// and why. It is ErrLocal (errors.Is) if a file could not be read, else
// ErrBot.
type SeatError struct {
	Table      int  // from 1
	Seat       Seat // the bot
	Challenger bool // whether it is the challenger
	Err        error
	kind       error
}

func (e *SeatError) Error() string {
	return fmt.Sprintf("play: %s: %v", botlabel.Show(e.Seat.Label), e.Err)
}
func (e *SeatError) Unwrap() []error { return []error{e.kind, e.Err} }

// seatError is the failure to seat s at table n.
func seatError(n int, s Seat, challenger bool, err error) error {
	return &SeatError{Table: n, Seat: s, Challenger: challenger, Err: err, kind: seatKind(err)}
}

// StartError is why a bot whose module loaded did not start: Fault, which
// stopped it as its constructor ran.
type StartError struct {
	Fault *arena.Fault
	// Local, from Check, is what the bot's process wrote as it failed, "" for
	// nothing. It may name this computer's folders, so Error leaves it out.
	Local string
}

func (e *StartError) Error() string { return "did not start: " + e.Fault.String() }

// seatKind is whose an error seating a bot is: ErrLocal if a file could
// not be read, or this computer could not show whose fault the bot's stop
// was, or botpoker failed as the bot started, else ErrBot.
func seatKind(err error) error {
	var pe *fs.PathError
	var u *session.Undecided
	var se *StartError
	if errors.As(err, &pe) || errors.As(err, &u) || errors.As(err, &se) && se.Fault.Kind == arena.FaultHost {
		return ErrLocal
	}
	return ErrBot
}

// Seats is how many seats a table has.
const Seats = 6

// progressEvery is how often, in hands over all the tables, the run log
// says how the challenger is doing.
const progressEvery = 1000

// Seat is a bot to seat. Seat 0 of every table is the challenger, the bot
// the run is for, the same at every table; the others are its opponents.
// Tables takes Memory, Unavailable and UnavailableKind from the session's file,
// whatever they are here.
type Seat struct {
	Label   string // how the run log and the session's file name it
	Version string // its version as published, "" for none: the run log shows it beside Label
	// Fingerprint is its fingerprint, 64 lowercase hex digits: every
	// chair's State at its table shows it (sdk.SeatState.Fingerprint).
	Fingerprint string
	WasmPath    string
	DataDir     string // "" for none
	// Listing, if set, is its files as they were when it was checked: it is
	// given those and no others. For Tables: a table is given up if one of
	// them has changed as the bot is seated, or as it stops.
	Listing *session.Listing
	// Unavailable, for Tables, is why the bot cannot be seated here (its
	// files could not be had): it is not loaded, and a stand-in plays its
	// chair from the first hand. A league upload carries this text, so it
	// must hold nothing about this computer. "" for a bot to load.
	Unavailable string
	// UnavailableKind is the kind of fault it has at each table then: how
	// it stopped as it was checked, or arena.FaultHost if the failure was
	// not the bot's. "" is FaultNotLoaded.
	UnavailableKind arena.FaultKind
	// Memory is the most memory it may use at a table, in bytes; 0 for all
	// a seat holds.
	Memory uint64
	// Own is a bot of the coach's, from a file on this computer (a run's
	// challenger, every bot `table` is given): Play writes its output to
	// the run folder and shows its errors in full. A bot from the pool is
	// not Own: its output and error text are neither saved nor shown.
	Own bool
}

// Name is how the run log names the bot: its label, then its version if
// it has one, so two versions of one bot read as two bots.
// Both are escaped and cut (package botlabel): a label can come from a
// server that holds it from before it checked labels.
func (s Seat) Name() string {
	if s.Version == "" {
		return botlabel.Show(s.Label)
	}
	return botlabel.Show(s.Label) + " " + botlabel.Show(s.Version)
}

// TablesOptions are a Tables run's settings.
type TablesOptions struct {
	DB        *sessiondb.DB
	Log       io.Writer // the run log; nil for none
	OutputDir string    // optional folder for each Own bot's output file (OutputFile)
	Parallel  int       // the most tables played at once, if there is the memory for them; 0 for all of them
	// Memory is the memory there is now; nil is room.Read.
	Memory func() (room.Memory, error)
	// Starting, if set, is called before each table's bots are loaded, one
	// table at a time. If it cancels ctx, that table isn't started.
	Starting func()
	// Upload is a finished table as the server is to get it, saved with the
	// table's last hand. An error leaves that table to play, and the run goes on.
	Upload func(TableResult) ([]byte, error)
}

// Options are a run's settings.
type Options struct {
	Hands        int           // hands to play, over all the tables: split evenly, the remainder to the first tables
	Seed         uint64        // the deal's seed; 0 for a random one
	ShuffleSeats bool          // seat by run seed and table number, keeping the first listed bot as challenger
	DB           *sessiondb.DB // just made: Play prepares it
	Log          io.Writer     // the run log; nil for none
	OutputDir    string        // optional folder for each Own bot's output file (OutputFile)
}

// SeatResult is how one bot did, over every table it sat at.
type SeatResult struct {
	Fingerprint string
	Label       string
	Version     string
	Hands       int     // hands it played
	Chips       int64   // its net over those hands
	BB100       float64 // big blinds won per 100 hands (0 with no hands)
	SE2         float64 // its ±, as scores.Result has it (0 under 2 hands, and in a TableResult)
	Fault       string  // "" or why it stopped
	// FaultKind is the kind of Fault: an arena.FaultKind, or FaultNotLoaded.
	FaultKind string
	// FaultDecision, in a TableResult, is which of the bot's own decisions at
	// the table Fault stopped it in, from 1; 0 for one as it loaded.
	FaultDecision int
	// Health is how one of the coach's own bots (Seat.Own) held up, over
	// the run: in a Result's Seats only, nil for a pool bot.
	Health *health.Health
}

// FaultNotLoaded is a Tables seat's fault kind when its bot could not be
// seated at all (Seat.Unavailable, or a module that would not load).
const FaultNotLoaded arena.FaultKind = "not loaded"

// TableResult is one table.
type TableResult struct {
	Table int          // its number, from 1
	Seed  uint64       // its deal's seed
	Hands int          // hands it played
	Seats []SeatResult // in chair order: each bot's own hands and net, not its stand-in's
	// Nets are each hand's net in chips per chair, in hand order: a
	// chair's column is its bot's hands and then any stand-in's, so each
	// row adds up to 0.
	Nets [][]int
	// Digest is the SHA-256, in hex, of the table's hand lines in hand
	// order: each session.HandLine with every seat's Name empty, as JSON,
	// then a newline.
	Digest string
	// Figures are what those hands don't show of the coach's own bots, for a report.
	Figures *Figures
	// Totals are what those hands add up to for each bot, by chair, for an
	// upload: nil if there is none, or if they couldn't be counted.
	Totals *figures.Table

	State sessiondb.State
	// Why, in a Tables run, is what stopped a table that is ToPlay, or why one
	// that is SetAside can't be finished. It is "" for a table that waits only
	// because the run ended first: Result.Stopped, or the run's error, says why
	// that was.
	Why string
	// Saved is how many of its hands are saved.
	Saved int
}

// Result is how the run went.
type Result struct {
	Hands int    // dealt in this run, those of an earlier run that it dealt again included
	Seed  uint64 // the seed played, to replay the run
	// Seats are every bot, the challenger first, then the others in the
	// order they first sit; a bot at several tables is one entry.
	Seats   []SeatResult
	Tables  []TableResult
	Fuel    *fuel.Summary // challenger only, from actual guest calls
	Stopped string        // "" or why the run stopped before Options.Hands: "fault", "cancelled", "memory"
	// NoRoom, of Tables, is why Stopped is "memory": with no table under
	// way, this computer didn't have the memory for the next.
	NoRoom *room.NoRoom
}

// Play plays tables (each Seats seats, the challenger first) at once, for
// o.Hands hands between them, and saves them and every hand in o.DB. Its error
// (ErrBot or ErrLocal, past bad arguments) is for a run that could not start
// (a module that cannot be read or compiled, a bot that faults while it loads
// (StartError), data that does not fit its seat) or whose hands could not be
// saved: then the Result is empty, since the hands played are more than were
// saved. A bot that faults is in the Result: its Fault says why, and every
// table stops after that hand. The first bot that can't be seated ends the
// run: no later seat is loaded. A cancelled ctx stops every table before its
// next hand; while the tables are being seated, it stops a compile under way,
// and if that compile stops Play's error is ctx's.
func Play(ctx context.Context, tables [][]Seat, o Options) (Result, error) {
	return playWithOutput(ctx, tables, o, openNew)
}

// openNew creates an output file that must not exist.
func openNew(path string) (io.WriteCloser, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
}

// openMore opens an output file that an earlier run may have begun.
func openMore(path string) (io.WriteCloser, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
}

func playWithOutput(ctx context.Context, tables [][]Seat, o Options, openOutput func(string) (io.WriteCloser, error)) (Result, error) {
	if len(tables) == 0 {
		return Result{}, errors.New("play: no tables")
	}
	if o.Hands < len(tables) {
		return Result{}, fmt.Errorf("play: %d hands for %d tables", o.Hands, len(tables))
	}
	if o.Seed == 0 {
		o.Seed = randomSeed()
	}
	var seatingSeed uint64
	if o.ShuffleSeats {
		seatingSeed = o.Seed
	}
	var bots []Seat
	plan := make([]sessiondb.Table, len(tables))
	for i, seats := range tables {
		if len(seats) != Seats {
			return Result{}, fmt.Errorf("play: table %d has %d seats, not %d", i+1, len(seats), Seats)
		}
		if seats[0] != tables[0][0] {
			return Result{}, fmt.Errorf("play: table %d's challenger is %s, not %s", i+1, botlabel.Show(seats[0].Label), botlabel.Show(tables[0][0].Label))
		}
		t := sessiondb.Table{Table: i + 1, Seed: tableSeed(o.Seed, i+1), Hands: o.Hands / len(tables), Chairs: make([]int, Seats)}
		if i < o.Hands%len(tables) {
			t.Hands++
		}
		for listed, chair := range seatChairs(seatingSeed, i+1, Seats) {
			var n int
			n, bots = numberOf(seats[listed], bots, seats[:listed])
			t.Chairs[chair] = n
		}
		plan[i] = t
	}
	if err := o.DB.Prepare(PlayFormat, rows(bots), plan); err != nil {
		return Result{}, kindError{ErrLocal, err}
	}
	r, err := playPlan(ctx, bots, runConfig{db: o.DB, log: o.Log, outputDir: o.OutputDir, parallel: len(tables), openOutput: openOutput})
	if err != nil {
		return Result{}, err
	}
	r.Seed = o.Seed
	return r, nil
}

// numberOf is s's number among bots, and those with it. Two copies of it at one
// table, where before are seated already, are two bots.
func numberOf(s Seat, bots, before []Seat) (int, []Seat) {
	copies := 0
	for _, b := range before {
		if b == s {
			copies++
		}
	}
	for n, b := range bots {
		if b == s {
			if copies == 0 {
				return n, bots
			}
			copies--
		}
	}
	return len(bots), append(bots, s)
}

// rows are seats as a session's file has them.
func rows(seats []Seat) []sessiondb.Bot {
	bots := make([]sessiondb.Bot, len(seats))
	for i, s := range seats {
		bots[i] = sessiondb.Bot{Fingerprint: s.Fingerprint, Name: s.Label, Version: s.Version, Own: s.Own,
			Memory: int64(cmp.Or(s.Memory, session.SeatMemory())), OutKind: string(s.UnavailableKind), OutWhy: s.Unavailable}
	}
	return bots
}

// Tables plays the tables of o.DB that are still to play, each with its own
// seed and to its own hand cap, at most o.Parallel at once (a new table
// starting as one ends), and saves every hand there. seats are the file's
// bots, in its order; their memory, and whether one sits out, are as the file
// says. A table that was begun before is played again up to where its log ends
// and on from there. A table starts only once there is the memory for all that
// its bots may use (package room); if there isn't, and no table is under way,
// the run stops there (Result.NoRoom), with the tables that have ended in the
// Result. Every seat to load has passed Check. Unlike Play's, its tables never
// stop one another: a bot that faults, or that is Unavailable, stands up for a
// stand-in that checks or folds for the rest of that table, the challenger
// included. A table stops, still to play (TableResult.Why), if a bot's stop
// there can't be judged, or if a bot doesn't load or start there (but for its
// time limit): it did when it was checked, so that is this computer's trouble,
// and a stand-in would let a coach be rid of a strong opponent by spoiling its
// files. Every other table plays all its hands unless ctx is cancelled (which
// stops starting tables, and stops each table under way before its next hand)
// or a write fails. A table's bots are closed as it ends. done, if set, is
// called once for each table that is finished and saved, from the goroutine
// that played it. Its error is ErrLocal: a file of this computer's failed (an
// output file, the session's); then the Result has only its Tables.
//
// Every table is in the Result with its State, one that never started too. One
// whose log is damaged, or that has no tries left, is SetAside before any bot
// is loaded. A table that stops is not begun again in the same run.
func Tables(ctx context.Context, seats []Seat, o TablesOptions, done func(TableResult)) (Result, error) {
	return tablesWithOutput(ctx, seats, o, done, openMore)
}

func tablesWithOutput(ctx context.Context, seats []Seat, o TablesOptions, done func(TableResult), openOutput func(string) (io.WriteCloser, error)) (Result, error) {
	memory := o.Memory
	if memory == nil {
		memory = room.Read
	}
	return playPlan(ctx, slices.Clone(seats), runConfig{db: o.DB, log: o.Log, outputDir: o.OutputDir, parallel: o.Parallel, memory: memory,
		starting: o.Starting, upload: o.Upload, standUp: true, done: done, openOutput: openOutput})
}

// runConfig is how playPlan plays: Play's way (every table seated before
// the first deal, a fault anywhere stopping every table) or, with
// standUp, Tables'.
type runConfig struct {
	db         *sessiondb.DB
	outputDir  string
	log        io.Writer
	parallel   int
	memory     func() (room.Memory, error)       // standUp's
	starting   func()                            // standUp's; may be nil
	upload     func(TableResult) ([]byte, error) // may be nil
	standUp    bool
	done       func(TableResult)
	openOutput func(string) (io.WriteCloser, error)
}

// playPlan plays the tables of c.db; seats are its bots.
func playPlan(ctx context.Context, seats []Seat, c runConfig) (Result, error) {
	format, bots, tables, err := c.db.Plan()
	if err != nil {
		return Result{}, kindError{ErrLocal, err}
	}
	if format != PlayFormat {
		return Result{}, fmt.Errorf("play: the session's play format is %d, not %d", format, PlayFormat)
	}
	if len(tables) == 0 || len(seats) != len(bots) {
		return Result{}, fmt.Errorf("play: %d tables to play, and %d seats for %d bots", len(tables), len(seats), len(bots))
	}
	for i, b := range bots {
		s := &seats[i]
		if !fingerprint.Valid(s.Fingerprint) { // every chair's State shows it
			return Result{}, fmt.Errorf("play: %s has no valid fingerprint: %q", botlabel.Show(s.Label), s.Fingerprint)
		}
		if s.Fingerprint != b.Fingerprint {
			return Result{}, fmt.Errorf("play: %s's fingerprint is %q, and the session's bot %d is %q", botlabel.Show(s.Label), s.Fingerprint, i, b.Fingerprint)
		}
		s.Memory, s.Unavailable, s.UnavailableKind = uint64(b.Memory), b.OutWhy, arena.FaultKind(b.OutKind)
	}
	if c.log == nil {
		c.log = io.Discard
	}
	if c.parallel <= 0 || c.parallel > len(tables) {
		c.parallel = len(tables)
	}
	run := &run{log: c.log, totals: map[string]*total{}, cfg: c, db: c.db, said: map[string]bool{}}
	if c.outputDir != "" {
		budget, err := newOutputBudget(c.outputDir, maxRunOutput, func() { run.logf("%s\n", outputLimitNotice) })
		if err != nil {
			return Result{}, kindError{ErrLocal, err}
		}
		run.cfg.openOutput = func(path string) (io.WriteCloser, error) {
			f, err := c.openOutput(path)
			if err != nil {
				return nil, err
			}
			return &budgetOutput{WriteCloser: f, budget: budget}, nil
		}
	}
	run.helpers.Log = func(s string) { run.logf("a bot's process: %s\n", s) }
	defer run.close()
	hands := 0
	for _, x := range tables {
		hands += x.Hands
		run.tables = append(run.tables, run.newTable(x, seats))
	}
	if c.standUp {
		run.feed(ctx)
	} else {
		for _, t := range run.tables {
			if err := run.seat(ctx, t); err != nil {
				return Result{}, err
			}
		}
		run.playAll(ctx)
	}
	r := run.result()
	if !c.standUp { // no later run goes on with a table that ended short
		for i, t := range run.tables {
			if t.state == sessiondb.ToPlay {
				run.saveFigures(t, r.Tables[i])
			}
		}
	}
	if err := run.closeOutputs(); run.err == nil {
		run.err = err
	}
	switch {
	case run.err != nil:
		return Result{Tables: r.Tables}, kindError{ErrLocal, fmt.Errorf("play: %w", run.err)}
	case run.faulted && !c.standUp:
		r.Stopped = "fault"
	case r.Hands < hands && ctx.Err() != nil:
		r.Stopped = "cancelled"
	case run.noRoom != nil:
		r.Stopped, r.NoRoom = "memory", run.noRoom
	}
	return r, nil
}

// run is the tables being played, and what they share: the session's file,
// the run log, each bot's totals and whether to stop.
type run struct {
	log    io.Writer
	cfg    runConfig
	db     *sessiondb.DB
	totals map[string]*total // by bot (key)
	order  []string          // the totals' keys, in encounter order in the supplied lists

	helpers bothelper.Helpers // the bots' processes

	mu      sync.Mutex // guards the rest, and the log while playing. No write to db is made with it held
	tables  []*table
	hands   int
	faulted bool
	err     error                      // a local write or the table failed
	modules map[string]*session.Module // by its files
	noRoom  *room.NoRoom               // it started no more tables for want of memory
	said    map[string]bool            // the Own bots loaded once, by key
}

// table is one table: its bots and how it went.
type table struct {
	n          int
	seed       uint64
	cap        int
	seated     bool             // its bots were loaded, or the first of them
	seats      []Seat           // by chair, as everything here
	order      []int            // the chairs in the order of the run's bots: they are loaded so
	challenger int              // its chair
	bots       []*bothelper.Bot // nil for a seat that is not loaded (Tables)
	// playing is bots for the Gate, which asks what they use at any time.
	playing [Seats]atomic.Pointer[bothelper.Bot]
	notUp   []*arena.Fault // by seat: why a seat that is not loaded is not
	seen    []arena.Report // each seat's report as last looked at
	names   []string       // each entry's label, in the order it sat
	res     session.Result
	nets    [][]int
	digest  hash.Hash
	totals  *totals          // nil if nothing is uploaded
	result  *TableResult     // once it has ended
	fuel    *fuel.Meter      // when the challenger is the coach's bot
	outputs []io.WriteCloser // by seat: an Own bot's output file, nil for none
	// start, by seat, starts a loaded bot, or starts it again (starter).
	start []func(again bool) (*bothelper.Bot, error)
	tries session.Tries // of the whole table, loads and play

	log   *tablelog.Log
	line  *tablelog.Line    // the hand's that ends now: saved with the hand
	last  *session.HandLine // the table's last, saved as it is finished
	state sessiondb.State
	why   string // TableResult.Why
}

// total is one bot's hands and net, over every table it sits at.
type total struct {
	seat    Seat
	hands   int
	sum, sq float64 // its net in chips over the hands, and its square
	fault   string
}

// key names a bot across tables.
func key(s Seat) string { return s.Fingerprint + "\x00" + s.Label }

// seat loads table n's bots and says who sits there in the run log. A bot
// that faults while it loads is said in the run log; under Play it is an
// error, so the run stops before it seats another bot. Under Tables one that
// is Unavailable is not an error: it is said in the run log and a stand-in
// plays its chair. Anything else that keeps a bot from its seat with no fault of
// its own is an asideError: a stand-in then would cost a bot chips for this
// computer's trouble.
func (r *run) seat(ctx context.Context, t *table) error {
	err := r.seatAll(ctx, t)
	if !r.cfg.standUp {
		return err
	}
	if ctx.Err() != nil && (err == nil || errors.Is(err, ctx.Err())) { // a Ctrl-C, which stops no load under way
		err = ctx.Err()
	} else if err == nil || errors.As(err, new(asideError)) {
		return err
	}
	// The run ends here, and not for this table's sake: its try is given back,
	// but not if a bot's stop was being judged: the log refuses that.
	t.log.Stopped()
	return err
}

// newTable is table x, with no bot loaded. If its log can't be played on, it is
// SetAside, and never seated.
func (r *run) newTable(x sessiondb.Table, bots []Seat) *table {
	t := &table{n: x.Table, seed: x.Seed, cap: x.Hands, state: sessiondb.ToPlay, seats: make([]Seat, Seats), seen: make([]arena.Report, Seats),
		start: make([]func(bool) (*bothelper.Bot, error), Seats),
		bots:  make([]*bothelper.Bot, Seats), notUp: make([]*arena.Fault, Seats), digest: sha256.New(),
		outputs: make([]io.WriteCloser, Seats), order: []int{0, 1, 2, 3, 4, 5}, challenger: slices.Index(x.Chairs, 0)}
	if r.cfg.upload != nil {
		t.totals = &totals{c: spots.NewCounter(session.BigBlind)}
	}
	slices.SortFunc(t.order, func(a, b int) int { return x.Chairs[a] - x.Chairs[b] })
	lt := tablelog.Table{Table: x.Table, Seed: x.Seed, Hands: x.Hands, PlayFormat: PlayFormat}
	seats := t.seats
	for chair, n := range x.Chairs {
		s := bots[n]
		seats[chair] = s
		lt.Chairs = append(lt.Chairs, tablelog.Chair{Fingerprint: s.Fingerprint, Memory: int64(s.Memory), SitsOut: s.Unavailable != ""})
	}
	l, err := tablelog.Open(lt, x.Lines, func(l tablelog.Line, hand bool) error {
		if hand {
			t.line = &l
			return nil
		}
		return r.saved(r.db.SaveLine(t.n, l))
	})
	t.log, t.tries.Log = l, l
	if err != nil {
		r.setAside(t, err.Error())
	} else if l.Lost() {
		r.end(t, nil)
	}
	for _, s := range seats {
		t.names = append(t.names, s.Label)
	}
	if r.cfg.standUp {
		t.tries.LoadStop = func(i int, f *arena.Fault) error {
			what := changed(seats[i])
			if !notTheBots(f, what) {
				return nil
			}
			if what != "" {
				what = ", and " + what
			}
			return asideError{t.n, fmt.Errorf("%s started when it was checked, but not now: %s%s.", seats[i].Name(), f, what)}
		}
	}
	return t
}

// saved is err, from a write to the session's file. If it isn't nil the run
// ends: nothing more can be saved.
func (r *run) saved(err error) error {
	if err != nil {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.err = cmp.Or(r.err, err)
	}
	return err
}

// seatAll is seat, but for a Ctrl-C.
func (r *run) seatAll(ctx context.Context, t *table) error {
	n, seats := t.n, t.seats
	r.mu.Lock()
	t.seated = true
	r.mu.Unlock()
	if r.cfg.outputDir != "" {
		for i, s := range seats {
			if !s.Own || s.Unavailable != "" {
				continue
			}
			f, err := r.cfg.openOutput(filepath.Join(r.cfg.outputDir, OutputFile(n, i, seats)))
			if err != nil {
				return kindError{ErrLocal, err}
			}
			t.outputs[i] = f
		}
	}
	labels := make([]string, len(seats))
	for i, s := range seats {
		labels[i] = s.Name()
	}
	r.logf("table %d: %s\n", n, strings.Join(labels, ", "))
	if r.cfg.standUp { // the first load uses a try, so not before every bot's files are there
		for _, s := range seats {
			if s.Unavailable != "" {
				continue
			}
			if _, err := r.files(ctx, s); ctx.Err() != nil {
				return ctx.Err()
			} else if err != nil {
				return notNow(n, s, err)
			}
		}
	}
	for _, i := range t.order {
		s := seats[i]
		k := key(s)
		r.mu.Lock()
		if r.totals[k] == nil {
			r.totals[k] = &total{seat: s}
			r.order = append(r.order, k)
		}
		r.mu.Unlock()
		if r.cfg.standUp && ctx.Err() != nil {
			return ctx.Err()
		}
		b, err := r.load(ctx, t, i, s)
		if b != nil && s.Own && !r.said[k] {
			r.said[k] = true
			r.mu.Lock()
			Said(r.log, s.Label, b.Report().Output)
			r.mu.Unlock()
		}
		if err != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		if f := (*savedStop)(nil); errors.As(err, &f) {
			t.notUp[i] = f.fault
			r.logf("table %d: %s did not start when the table was first played: %s\n", n, s.Name(), f.fault)
			r.mu.Lock()
			r.totals[k].fault = f.fault.String()
			r.mu.Unlock()
			continue
		}
		if u := (*session.Undecided)(nil); errors.As(err, &u) {
			return undecided(n, s, u)
		}
		if err != nil {
			r.mu.Lock()
			unsaved := r.err
			r.mu.Unlock()
			if unsaved != nil { // the session's file can't be written: not the bot's doing
				return kindError{ErrLocal, fmt.Errorf("play: %w", unsaved)}
			}
		}
		if err != nil && (!r.cfg.standUp || errors.Is(err, errOutput)) {
			if errors.Is(err, errOutput) {
				return kindError{ErrLocal, err}
			}
			return seatError(n, s, i == t.challenger, err)
		}
		if errors.As(err, new(asideError)) {
			return err
		}
		if err != nil && s.Unavailable == "" {
			return notNow(n, s, err)
		}
		if err != nil {
			t.notUp[i] = &arena.Fault{Kind: cmp.Or(s.UnavailableKind, FaultNotLoaded), Detail: s.Unavailable}
			r.logf("table %d: %s sits out (%s); a check or fold is played for it\n", n, s.Name(), s.Unavailable)
			r.mu.Lock()
			r.totals[k].fault = t.notUp[i].String()
			r.mu.Unlock()
			continue
		}
		t.bots[i] = b
		t.playing[i].Store(b)
		t.seen[i] = b.Report()
		if f := t.seen[i].Fault; f != nil {
			if ctx.Err() != nil {
				return ctx.Err() // Ctrl-C while it loaded: not the bot's doing
			}
			r.logf("table %d: %s did not start: %s\n", n, s.Name(), f)
			if !r.cfg.standUp {
				return seatError(n, s, i == t.challenger, &StartError{Fault: f})
			}
			r.mu.Lock()
			r.totals[k].fault = f.String()
			r.mu.Unlock()
		}
	}
	return nil
}

// notTheBots is whether f, the stop of a bot as it loaded for a table, is
// this computer's doing and gives up the table; what is changed's. A load
// depends only on what the bot is given, all but its time limit, and it
// started when it was checked: something here changed. (A FaultHost,
// botpoker's own, seats a stand-in and says so.)
func notTheBots(f *arena.Fault, what string) bool {
	return what != "" || f.Unread || f.Kind != arena.FaultHost && f.Kind != arena.FaultDeadline
}

// asideError is why table n can't go on, though no bot is at fault: this
// computer's trouble.
type asideError struct {
	n   int
	err error
}

func (e asideError) Error() string { return fmt.Sprintf("table %d: %v", e.n, e.err) }
func (e asideError) Unwrap() error { return e.err }

// notNow is err, why s, which passed Check, can't be loaded at table n.
func notNow(n int, s Seat, err error) error {
	return asideError{n, fmt.Errorf("%s loaded when it was checked, but not now: %w.", s.Name(), err)}
}

// undecided is u at table n, with s the bot that stopped there: this
// computer's trouble, not the bot's. How it stopped is shown for an Own
// bot only, as anywhere.
func undecided(n int, s Seat, u *session.Undecided) error {
	how := ""
	if s.Own {
		how = fmt.Sprintf(" It stopped so: %s.", u.Fault)
	}
	return kindError{ErrLocal, asideError{n, fmt.Errorf("%s: %w.%s", s.Name(), u, how)}}
}

// closeBots frees the memory of t's bots.
func (t *table) closeBots() {
	for i, b := range t.bots {
		if b != nil {
			b.Close()
		}
		t.bots[i] = nil
	}
}

// errOutput marks a failure of an Own bot's output file: a local failure,
// never the bot's.
var errOutput = errors.New("output file")

// changed says which of s's files is not as its Listing says, "" if none is
// or it has no Listing.
func changed(s Seat) string {
	if s.Listing == nil {
		return ""
	}
	return s.Listing.Changed()
}

// module loads s's bot.
func module(ctx context.Context, s Seat) (*session.Module, error) {
	if s.Listing != nil {
		return s.Listing.Load(ctx, s.Label)
	}
	return session.Load(ctx, s.Label, s.WasmPath, s.DataDir)
}

// savedStop is a bot that t's log says stopped as it loaded: it isn't loaded
// again.
type savedStop struct{ fault *arena.Fault }

func (e *savedStop) Error() string { return e.fault.String() }

// load loads and starts seat i's bot at t. The bot of a load that stopped is
// returned with the error, closed.
func (r *run) load(ctx context.Context, t *table, i int, s Seat) (*bothelper.Bot, error) {
	if s.Unavailable != "" {
		return nil, errors.New(s.Unavailable)
	}
	m, err := r.files(ctx, s)
	if err != nil {
		return nil, err
	}
	o := bothelper.Options{Own: s.Own, Seed: t.seed, Entry: i, Memory: s.Memory}
	if t.outputs[i] != nil {
		o.Output = t.outputs[i]
	}
	if i == t.challenger && s.Own {
		t.fuel = new(fuel.Meter)
		o.DecisionFuelUsed = t.fuel.Add
	}
	loaded, failed, err := t.log.Load(i)
	if err != nil {
		return nil, err
	}
	if failed != nil {
		return nil, &savedStop{&arena.Fault{Kind: arena.FaultKind(failed.Kind), Detail: failed.Text}}
	}
	if loaded {
		o.Timeouts.StartTimeout = session.RepeatTimeout
	}
	t.start[i] = starter(&r.helpers, m, o)
	b, err := session.Settle(ctx, &t.tries, i, t.start[i])
	if err != nil {
		return b, err
	}
	if t.outputs[i] != nil {
		if err := b.OutputError(); err != nil {
			b.Close()
			return nil, fmt.Errorf("%w: %w", errOutput, err)
		}
	}
	return b, nil
}

// moduleKey is one for the seats whose bots have the same files, and so
// share a process.
func moduleKey(s Seat) string { return s.WasmPath + "\x00" + s.DataDir }

// files is s's bot, its files as they were when it was checked.
func (r *run) files(ctx context.Context, s Seat) (*session.Module, error) {
	m, err := r.module(ctx, s)
	if err != nil {
		return nil, err
	}
	if what := changed(s); what != "" { // asked once they are read, or a change just before would be missed
		return nil, errors.New(what)
	}
	return m, nil
}

// module is s's bot, loaded once for the run: its helper is found by it.
func (r *run) module(ctx context.Context, s Seat) (*session.Module, error) {
	r.mu.Lock()
	m := r.modules[moduleKey(s)]
	r.mu.Unlock()
	if m != nil {
		return m, nil
	}
	m, err := module(ctx, s)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.modules == nil {
		r.modules = map[string]*session.Module{}
	}
	r.modules[moduleKey(s)] = m
	return m, nil
}

// starter starts a bot of m's as o says; again, alone and from nothing,
// past what its earlier starts wrote and metered.
func starter(hs *bothelper.Helpers, m *session.Module, o bothelper.Options) func(again bool) (*bothelper.Bot, error) {
	var last *bothelper.Bot
	return func(again bool) (*bothelper.Bot, error) {
		if again {
			o.Past = last.Past()
			o.Alone = true
			o.Timeouts = arena.Limits{StartTimeout: session.RepeatTimeout, DecisionTimeout: session.RepeatTimeout}
		}
		b, err := hs.Start(m, o)
		if err == nil {
			last = b
		}
		return b, err
	}
}

// logf writes to the run log.
func (r *run) logf(format string, a ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	fmt.Fprintf(r.log, format, a...)
}

// saidLines is the most of what a bot wrote while it loaded that a log
// shows.
const saidLines = 20

// Said shows in log what a bot wrote to standard output or error while it
// loaded (a rules bot's warnings about its book, say), at most saidLines
// lines; nothing if it wrote nothing. A run shows each Own bot's once,
// from its first table. The lines sit two spaces in from the label, which
// may itself be indented to sit under a header of its own. The bot may be a
// stranger's: what it wrote is made safe to print.
func Said(log io.Writer, label string, out []byte) {
	text := strings.TrimRight(string(out), "\n")
	if strings.TrimSpace(text) == "" {
		return
	}
	in := label[:len(label)-len(strings.TrimLeft(label, " "))] + "  "
	lines := strings.Split(text, "\n")
	fmt.Fprintf(log, "%s wrote while it loaded:\n", label)
	for _, l := range lines[:min(len(lines), saidLines)] {
		l = strings.ReplaceAll(strings.TrimRight(l, "\r"), "\t", "    ")
		fmt.Fprintf(log, "%s%s\n", in, botlabel.Escape(l))
	}
	if len(lines) > saidLines {
		more := len(lines) - saidLines
		fmt.Fprintf(log, "%s(%d more %s)\n", in, more, map[bool]string{true: "line", false: "lines"}[more == 1])
	}
}

// Check seats s alone, as Play seats a bot at a table, and closes it: nil
// if Play could seat it, else why not (it does not load, or it faulted
// starting). Its error is ErrLocal (errors.Is) if a file could not be
// read, as Play's SeatError is, else ErrBot. A league run checks each bot
// it draws from the pool, so that one which can't be seated is skipped
// rather than ending the table. If ctx ends while it compiles, and the
// compile stops, the error is ctx's alone, neither ErrLocal nor ErrBot.
func Check(ctx context.Context, s Seat) error {
	m, err := module(ctx, s)
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return kindError{seatKind(err), err}
	}
	var mu sync.Mutex
	local := ""
	hs := bothelper.Helpers{Log: func(s string) {
		mu.Lock()
		defer mu.Unlock()
		local = s
	}}
	defer hs.Close()
	b, err := session.Settle(ctx, new(session.Tries), 0, starter(&hs, m, bothelper.Options{Own: s.Own, Memory: s.Memory}))
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		m.Forget() // refused: this process keeps no module it won't play
		return kindError{seatKind(err), err}
	}
	defer b.Close()
	if f := b.Report().Fault; f != nil {
		m.Forget()
		hs.Close() // all it said is in local
		err := &StartError{f, local}
		return kindError{seatKind(err), err}
	}
	return nil
}

// outputError is the first failure writing an Own bot's output file (a
// seat whose bot is not loaded has written nothing).
func (t *table) outputError() error {
	for i, b := range t.bots {
		if t.outputs[i] != nil && b != nil {
			if err := b.OutputError(); err != nil {
				return err
			}
		}
	}
	return nil
}

// OutputFile is the name of the file, in a run's folder, that the Own bot
// at seat i of table n (counting from 1) writes to: output-tableN.txt, or
// output-tableN-seatS.txt (S counting from 1) when more than one of the
// coach's bots sits at the table.
func OutputFile(n, i int, seats []Seat) string {
	own := 0
	for _, s := range seats {
		if s.Own {
			own++
		}
	}
	if own > 1 {
		return fmt.Sprintf("output-table%d-seat%d.txt", n, i+1)
	}
	return fmt.Sprintf("output-table%d.txt", n)
}

func (r *run) closeOutputs() error {
	var err error
	for _, t := range r.tables {
		for i, f := range t.outputs {
			if f != nil {
				if e := f.Close(); err == nil {
					err = e
				}
				t.outputs[i] = nil
			}
		}
	}
	return err
}

func (r *run) close() {
	r.closeOutputs()
	r.helpers.Close()
}

// playAll plays every table at once, each to its cap, until a fault, a
// failed write or ctx stops them all: Play's way.
func (r *run) playAll(ctx context.Context) {
	var wg sync.WaitGroup
	for _, t := range r.tables {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.playTable(ctx, t)
		}()
	}
	wg.Wait()
}

// feed seats and plays the tables in order, at most r.cfg.parallel at once and
// each once there is the memory for it: Tables' way. It starts no table once
// ctx is cancelled or a write has failed, or there is no memory for one.
func (r *run) feed(ctx context.Context) {
	var wg sync.WaitGroup
	defer wg.Wait()
	gate := room.NewGate(r.cfg.parallel, r.cfg.memory, r.logf)
	for _, t := range r.tables {
		if t.state == sessiondb.SetAside {
			continue
		}
		if r.stopped(ctx) { // before its bots are read
			return
		}
		seats, chairs := r.asks(ctx, t)
		place, err := gate.Enter(ctx, seats)
		if err == nil && r.cfg.starting != nil {
			r.cfg.starting()
		}
		if r.stopped(ctx) {
			if place != nil {
				place.Leave()
			}
			return
		}
		if err != nil {
			r.mu.Lock()
			errors.As(err, &r.noRoom)
			r.mu.Unlock()
			return
		}
		err = r.seat(ctx, t)
		if errors.As(err, new(*session.Undecided)) || errors.As(err, new(asideError)) {
			r.end(t, err)
			place.Leave()
			continue
		}
		if err != nil {
			place.Leave()
			r.mu.Lock()
			if r.err == nil && ctx.Err() == nil {
				r.err = err
			}
			r.mu.Unlock()
			return
		}
		uses := make([]func() uint64, len(seats))
		for k, chair := range chairs {
			playing := &t.playing[chair]
			uses[k] = func() uint64 {
				if b := playing.Load(); b != nil {
					return b.Uses()
				}
				return 0
			}
		}
		place.Loaded(uses)
		wg.Go(func() {
			defer place.Leave()
			r.playTable(ctx, t)
		})
	}
}

// asks is what t's bots may use, for the Gate, and the chair of each. A bot that is Unavailable takes nothing. One that can't be read counts
// for all it is given; seat then says what is wrong with it.
func (r *run) asks(ctx context.Context, t *table) (seats []room.Seat, chairs []int) {
	for _, i := range t.order {
		s := t.seats[i]
		if s.Unavailable != "" {
			continue
		}
		memory, code := cmp.Or(s.Memory, session.SeatMemory()), uint64(0)
		if m, err := r.module(ctx, s); err == nil {
			if n, err := m.Allowed(s.Memory); err == nil {
				memory = n
			}
			code, _ = m.CodeBytes() // the start says what is wrong with it
		}
		seats, chairs = append(seats, room.Seat{Bot: moduleKey(s), Memory: memory, Code: code}), append(chairs, i)
	}
	return seats, chairs
}

// stopped is whether ctx or a failed write has stopped the run.
func (r *run) stopped(ctx context.Context) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return ctx.Err() != nil || r.err != nil
}

type activityKey struct{}

// TrackTables lets the caller distinguish a stop during play, when the
// current hand finishes first, from one during setup or reporting.
func TrackTables(ctx context.Context) (context.Context, func() bool) {
	var active atomic.Int64
	return context.WithValue(ctx, activityKey{}, &active), func() bool { return active.Load() > 0 }
}

// playTable plays t to its cap, or until it is stopped.
func (r *run) playTable(ctx context.Context, t *table) {
	// Asked once before the first deal: session.Play deals a hand before it asks Stop.
	if r.stopped(ctx) {
		t.log.Stopped()
		return
	}
	players := make([]sdk.Bot, Seats)
	for i, b := range t.bots {
		if b == nil {
			players[i] = notLoaded{t.notUp[i]}
			continue
		}
		players[i] = named{b, t.seats[i].Fingerprint}
	}
	active, _ := ctx.Value(activityKey{}).(*atomic.Int64)
	if active != nil {
		active.Add(1)
	}
	res, err := session.Play(session.Config{
		Seed: t.seed, Players: players, Challenger: t.challenger, HandCap: t.cap,
		ChallengerStandsUp: r.cfg.standUp, Context: ctx,
		Again: func(i int) (session.Repeater, error) { // only a chair's first entry is a bot
			old := t.bots[i].Report()
			b, err := t.start[i](true)
			if err != nil {
				return nil, &session.Undecided{Fault: old.Fault, Err: fmt.Errorf("it could not be started again: %w", err)}
			}
			t.bots[i] = b
			t.playing[i].Store(b)
			return named{b, t.seats[i].Fingerprint}, nil
		},
		Tries: &t.tries,
		Changed: func(i int) string {
			if what := changed(t.seats[i]); what != "" {
				return what + " since it was checked"
			}
			return ""
		},
		// Under Play a seat that faults stops the run after its hand, so
		// this only fills the chair that one hand needs; under Tables
		// the stand-in plays the chair to the table's end.
		Replace: func(int) (sdk.Bot, error) {
			r.mu.Lock()
			t.names = append(t.names, "(empty)")
			r.mu.Unlock()
			return sittingOut{}, nil
		},
		Stop: func(int) bool {
			r.mu.Lock()
			defer r.mu.Unlock()
			return ctx.Err() != nil || r.err != nil || (r.faulted && !r.cfg.standUp)
		},
		OnHand: func(h session.HandRecord) { r.hand(t, h) },
	})
	if active != nil {
		active.Add(-1)
	}
	if u := (*session.Undecided)(nil); errors.As(err, &u) {
		err = undecided(t.n, t.seats[u.Entry], u)
	}
	r.mu.Lock()
	t.res = res
	r.stops(t)
	whole := err == nil && len(t.nets) == t.cap // every hand is saved, or is t.last
	if !r.cfg.standUp && r.err == nil {
		r.err = err
	}
	if res.Stopped == "fault" {
		r.faulted = true
	}
	tr := r.tableResult(t)
	r.mu.Unlock()
	if whole {
		err = r.finish(t, tr)
	}
	if r.cfg.standUp {
		t.closeBots() // for the next table
		if t.state != sessiondb.Finished {
			r.end(t, err)
		}
	}
	r.mu.Lock()
	tr = r.tableResult(t)
	t.result = &tr
	r.mu.Unlock()
	if t.state == sessiondb.Finished && r.cfg.done != nil {
		r.cfg.done(tr)
	}
}

// finish saves t's last hand, with its figures and what is to be uploaded of it,
// tr. If that can't be made, only t waits.
func (r *run) finish(t *table, tr TableResult) error {
	var upload []byte
	if r.cfg.upload != nil {
		var err error
		if upload, err = r.cfg.upload(tr); err != nil {
			return err
		}
	}
	figures, err := json.Marshal(tr.Figures)
	if err == nil {
		err = r.db.Finish(*t.line, *t.last, upload, figures)
	}
	if r.saved(err) == nil {
		t.state = sessiondb.Finished
	}
	return err
}

// saveFigures saves those of t, which ended short with the result tr.
func (r *run) saveFigures(t *table, tr TableResult) {
	figures, err := json.Marshal(tr.Figures)
	if err == nil {
		err = r.db.SaveFigures(t.n, tr.Saved, figures)
	}
	r.saved(err)
}

// saved is how many of t's hands the session's file has: not yet one whose line
// waits to be saved with it.
func (t *table) saved() int {
	n := t.log.Hands()
	if t.line != nil && t.state != sessiondb.Finished {
		n--
	}
	return n
}

// stops tells the run of the bots that stopped at t and that hand didn't see:
// a stop in t's log is applied without asking the bot, which then knows
// nothing of it. r.mu is held.
func (r *run) stops(t *table) {
	for i := range min(Seats, len(t.res.Entries)) { // each chair's first entry is its bot's
		f := t.res.Entries[i].Fault
		if f == nil || t.notUp[i] != nil || t.seen[i].Fault != nil {
			continue
		}
		t.seen[i].Fault, t.seen[i].Decisions = f, max(t.seen[i].Decisions, f.Decision)
		r.stoppedBot(t, i, f)
	}
}

// stoppedBot says that seat i's bot stopped at t, by f; r.mu is held.
func (r *run) stoppedBot(t *table, i int, f *arena.Fault) {
	then := ""
	if r.cfg.standUp {
		then = "; a check or fold is played for it to the table's end"
	}
	fmt.Fprintf(r.log, "table %d, hand %d: %s stopped: %s%s\n", t.n, f.Hand, t.seats[i].Name(), f, then)
	r.totals[key(t.seats[i])].fault = f.String()
	r.faulted = true
}

// hand saves one of t's hands, logs each new problem a bot has, and the
// progress.
func (r *run) hand(t *table, h session.HandRecord) {
	l := session.NewHandLine(t.n, h, func(e int) string { return t.names[e] })
	// Whatever has happened to the run, a hand that is in the log is saved with
	// its line, or the log would lack it. A hand dealt again is there already.
	if h.Hand == t.cap {
		t.last = &l
	} else if t.line != nil {
		if r.saved(r.db.SaveHand(*t.line, l)) != nil {
			return
		}
		t.line = nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return
	}
	if err := t.outputError(); err != nil {
		r.err = err
		return
	}
	line, err := json.Marshal(session.NewHandLine(t.n, h, func(int) string { return "" }))
	if err != nil {
		r.err = err
		return
	}
	t.digest.Write(append(line, '\n'))
	t.nets = append(t.nets, append([]int(nil), h.Net...))
	if t.totals != nil && t.totals.err == nil {
		if t.totals.add(h, l); t.totals.err != nil {
			fmt.Fprintf(r.log, "table %d: it counts, but goes without its figures for the website: %v\n", t.n, t.totals.err)
		}
	}
	for i, b := range t.bots {
		if b == nil {
			continue
		}
		rep, old := b.Report(), t.seen[i]
		if rep.Illegal+rep.Errors > old.Illegal+old.Errors && old.FirstError == "" {
			detail := "returned an error or an illegal move"
			if t.seats[i].Own {
				detail = rep.FirstError
			}
			fmt.Fprintf(r.log, "table %d, hand %d: %s: %s (a check or fold is played for it; only its first is shown)\n",
				t.n, h.Hand, t.seats[i].Name(), detail)
		}
		if rep.Fault != nil && old.Fault == nil {
			r.stoppedBot(t, i, rep.Fault)
		}
		t.seen[i] = rep
	}
	for c := range Seats {
		if h.Seated[c] != c { // a stand-in's hand is not its bot's
			continue
		}
		tot := r.totals[key(t.seats[c])]
		n := float64(h.Net[c])
		tot.hands, tot.sum, tot.sq = tot.hands+1, tot.sum+n, tot.sq+n*n
	}
	r.hands++
	if r.hands%progressEvery == 0 {
		c := r.totals[r.order[0]]
		bb, _ := scores.Rate(c.hands, c.sum, c.sq, session.BigBlind)
		fmt.Fprintf(r.log, "%9s hands  %s %+.1f bb/100\n", commas(r.hands), c.seat.Name(), bb)
	}
}

// result is how the bot did over tables, those it sat at.
func (t *total) result(tables scores.Tables) SeatResult {
	bb, se := scores.Result(t.hands, t.sum, t.sq, tables, session.BigBlind)
	return SeatResult{Fingerprint: t.seat.Fingerprint, Label: t.seat.Label, Version: t.seat.Version, Hands: t.hands, Chips: int64(t.sum), BB100: bb, SE2: se, Fault: t.fault}
}

// tableResult is how t went; r.mu is held.
func (r *run) tableResult(t *table) TableResult {
	tr := TableResult{Table: t.n, Seed: t.seed, Hands: t.res.Hands, Nets: t.nets, Digest: hex.EncodeToString(t.digest.Sum(nil)), State: t.state, Why: t.why, Totals: t.totals.table()}
	if t.log != nil {
		tr.Saved = t.saved()
	}
	for i, s := range t.seats {
		sr := SeatResult{Fingerprint: s.Fingerprint, Label: s.Label, Version: s.Version}
		var f *arena.Fault
		if i < len(t.res.Entries) { // the first Seats entries are the seats as given
			e := t.res.Entries[i]
			sr.Hands, sr.Chips = max(0, e.To-e.From+1), int64(e.Net)
			if sr.Hands > 0 {
				sr.BB100 = float64(e.Net) / float64(sr.Hands) * 100 / session.BigBlind
			}
			f = e.Fault
		}
		switch {
		case i < len(t.res.Entries): // played: its entry says
		case t.bots[i] != nil:
			f = t.bots[i].Report().Fault
		default:
			f = t.notUp[i]
		}
		if f != nil {
			sr.Fault, sr.FaultKind, sr.FaultDecision = f.String(), string(f.Kind), f.Decision
		}
		tr.Seats = append(tr.Seats, sr)
	}
	tr.Figures = t.figures(tr.Seats)
	return tr
}

func (r *run) result() Result {
	r.mu.Lock()
	defer r.mu.Unlock()
	res := Result{Hands: r.hands}
	var meter fuel.Meter
	by := map[string]scores.Tables{} // each bot's, by key
	for _, t := range r.tables {
		if t.fuel != nil {
			meter.Merge(t.fuel)
		}
		if t.result == nil {
			tr := r.tableResult(t)
			t.result = &tr
		}
		res.Tables = append(res.Tables, *t.result)
		for i, s := range t.result.Seats {
			k := key(t.seats[i])
			at := by[k]
			at.Add(s.Hands, s.Chips)
			by[k] = at
		}
	}
	for _, k := range r.order {
		res.Seats = append(res.Seats, r.totals[k].result(by[k]))
	}
	res.Fuel = meter.Summary()
	r.health(res.Seats)
	return res
}

// health sets the Health of each Own bot among seats, the run's bots in
// r.order, by table number; r.mu is held and every table has its result.
func (r *run) health(seats []SeatResult) {
	at := map[string]*health.Health{}
	for i, k := range r.order {
		if r.totals[k].seat.Own {
			seats[i].Health = &health.Health{}
			at[k] = seats[i].Health
		}
	}
	for _, t := range slices.SortedFunc(slices.Values(r.tables), func(a, b *table) int { return a.n - b.n }) {
		if !t.seated {
			continue
		}
		for i, s := range t.seats {
			h := at[key(s)]
			if h == nil {
				continue
			}
			t.addHealth(h, i, t.result.Seats[i])
		}
	}
}

// seatChairs maps listed positions to physical chairs. Each table gets
// a permutation from its own stream, separate from deals and pool draws.
func seatChairs(seed uint64, table, seats int) []int {
	if seed == 0 {
		chairs := make([]int, seats)
		for i := range chairs {
			chairs[i] = i
		}
		return chairs
	}
	return rand.New(rand.NewPCG(seed, uint64(table)^0x98dd513ba03db67f)).Perm(seats)
}

// tableSeed is table n's seed in a run seeded seed: its own stream, so no
// two tables deal alike.
func tableSeed(seed uint64, n int) uint64 {
	x := seed + uint64(n)*0x9e3779b97f4a7c15
	x ^= x >> 30
	x *= 0xbf58476d1ce4e5b9
	x ^= x >> 27
	x *= 0x94d049bb133111eb
	return x ^ x>>31
}

// named is a bot with its fingerprint, which every chair's State shows for
// the chair it sits in.
type named struct {
	*bothelper.Bot
	fingerprint string
}

func (n named) Fingerprint() string { return n.fingerprint }

// sittingOut fills a faulted seat's chair: for the rest of its hand under
// Play, to the table's end under Tables.
type sittingOut struct{}

func (sittingOut) Act(s sdk.State) sdk.Action { return s.CheckOrFold() }

// notLoaded is a Tables seat whose bot is not loaded: it has faulted
// before the first hand, so the table stands it up for a stand-in.
type notLoaded struct{ fault *arena.Fault }

func (notLoaded) Act(s sdk.State) sdk.Action { return s.CheckOrFold() }
func (n notLoaded) Fault() *arena.Fault      { return n.fault }

func randomSeed() uint64 {
	var b [8]byte
	if _, err := crand.Read(b[:]); err != nil {
		panic(errors.New("play: no random seed: " + err.Error()))
	}
	return binary.LittleEndian.Uint64(b[:]) | 1 // never 0, which means "random"
}

// commas writes n with thousands separators.
func commas(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

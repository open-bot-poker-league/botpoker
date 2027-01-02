package spots

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/open-bot-poker-league/botpoker/internal/figures"
	"github.com/open-bot-poker-league/botpoker/internal/ranking"
	"github.com/open-bot-poker-league/botpoker/internal/scores"
	"github.com/open-bot-poker-league/botpoker/internal/sqlitefile"
)

// Source is a table with a result, and where its hands are.
type Source struct {
	Bots  []string     // the fingerprints of its first entries
	Score scores.Table // as results.json has it: what its hands must add up to
	Path  string       // a session.sqlite; "" if none is there
	Lost  string       // with no Path: where it was, if that is known
	// Looked is the folder searched for a file that was at Lost on another
	// system; "" if Lost is a path of this one.
	Looked string
	Run    int // which of Run.Runs it is of, from 1; 0 if there is only one run
}

// Read fills in r's tables, hints and hands from the tables' hands, and what
// they add up to. r comes with the rest. Unless keep is set, r.Hands stays
// empty: a long run's would fill the memory.
//
// A table whose hands are gone, can't be read or aren't those of its result is
// in r.Tables with the reason, and in nothing else but r.Result. So no table is counted by
// another's hands, or by half of its own. The only error is ctx's.
func Read(ctx context.Context, r *Run, bigBlind int, sources []Source, keep bool) (*Sums, error) {
	index := map[string]int{}
	for i, o := range r.Opponents {
		index[o.Fingerprint] = i
	}
	r.Names, r.Tables, r.Hands, r.Hints = words, []Table{}, []Hand{}, []Hint{}
	if len(r.Runs) > 0 {
		r.Names.Panels = panelsOfSeveral()
	}
	total := figures.Bot{Against: make([]figures.Opponent, len(r.Opponents))}
	var found hints
	points, known := 0., true
	dbs := map[string]*sql.DB{}
	defer func() {
		for _, db := range dbs {
			db.Close()
		}
	}()
	for i, src := range sources {
		t := Table{Table: src.Score.Table, Hands: src.Score.Hands, BB100: src.Score.BB100, SE2: src.Score.SE2, Place: src.Score.Rank}
		if src.Run > 0 {
			t.Table, t.Run, t.Number = i+1, src.Run, src.Score.Table
		}
		if t.Hands > 0 {
			t.Net = t.BB100 * float64(t.Hands) / 100
		}
		if t.Place == 1 {
			r.Result.Firsts++
		}
		if src.Run > 0 {
			part := &r.Runs[src.Run-1]
			part.Tables++
			if t.Place == 1 {
				part.Result.Firsts++
			}
		}
		got, err := readTable(ctx, dbs, src, index, bigBlind)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			t.Missing = err.Error()
			known = false
		} else {
			if t.Points = got.points; t.Points == nil {
				known = false
			} else {
				points += *t.Points
			}
			for j := range got.hands {
				h := &got.hands[j]
				h.Table = t.Table
				count(&total, h, float64(bigBlind))
				found.add(h.Table, h.Number, got.decisions[j])
			}
			if keep {
				r.Hands = append(r.Hands, got.hands...)
			}
		}
		r.Tables = append(r.Tables, t)
	}
	if known && len(r.Tables) > 0 {
		points /= float64(len(r.Tables))
		r.Result.Points = &points
	}
	sums := SumsOf(&total, bigBlind)
	r.TooFew = sums.Hands > 0 && found.tooFew()
	if out, behind := found.worst(float64(bigBlind)); len(out) > 0 {
		r.Hints, sums.Behind = out, behind
	}
	return sums, nil
}

// Readable is whether the hands of src can be read, all of them.
func Readable(ctx context.Context, src Source, bigBlind int) bool {
	dbs := map[string]*sql.DB{}
	_, err := readTable(ctx, dbs, src, nil, bigBlind)
	for _, db := range dbs {
		db.Close()
	}
	return err == nil
}

// tableHands are one table's.
type tableHands struct {
	hands     []Hand
	decisions [][]decision // by hand
	points    *float64
}

var streets = map[string]int{"preflop": 0, "flop": 1, "turn": 2, "river": 3}

// readTable reads the hands of src that the coach's bot was in.
func readTable(ctx context.Context, dbs map[string]*sql.DB, src Source, index map[string]int, bigBlind int) (*tableHands, error) {
	if src.Path == "" {
		if src.Looked != "" {
			return nil, fmt.Errorf("the file with its hands isn't in %s. The run was made on another system, where it was %s", src.Looked, src.Lost)
		}
		if src.Lost != "" {
			return nil, fmt.Errorf("the file with its hands is gone: %s", src.Lost)
		}
		return nil, errors.New("the run that played it was cut off before its hands were saved, or its folder is gone")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	db := dbs[src.Path]
	if db == nil {
		var err error
		db, err = openHandsDB(src.Path)
		if err != nil {
			return nil, fmt.Errorf("its hands can't be read from %s: %w", src.Path, err)
		}
		dbs[src.Path] = db
	}
	got, err := scan(ctx, db, src, index, bigBlind)
	if err != nil {
		return nil, fmt.Errorf("its hands can't be read from %s: %w", src.Path, err)
	}
	return got, nil
}

// openHandsDB checks the files SQLite will actually open. Diagnostics use
// the run's original path, even when the database itself is a link.
func openHandsDB(path string) (*sql.DB, error) {
	const maxHandsDBBytes = 64 << 30
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, fileCause(err)
	}
	fi, err := os.Stat(resolved)
	if err != nil {
		return nil, fileCause(err)
	}
	if !fi.Mode().IsRegular() {
		return nil, errors.New("the hands database is not a regular file")
	}
	if fi.Size() > maxHandsDBBytes {
		return nil, fmt.Errorf("the hands database is %d bytes, over the %d-byte limit", fi.Size(), maxHandsDBBytes)
	}
	for _, suffix := range []string{"-journal", "-wal", "-shm"} {
		fi, err := os.Lstat(resolved + suffix)
		switch {
		case errors.Is(err, os.ErrNotExist):
			continue
		case err != nil:
			return nil, fmt.Errorf("%q: %w", path+suffix, fileCause(err))
		case !fi.Mode().IsRegular():
			return nil, fmt.Errorf("%q is not a regular file", path+suffix)
		}
	}
	uri, err := sqlitefile.URI(resolved, "mode=ro") // missing is an error, not a new database
	if err != nil {
		return nil, fileCause(err)
	}
	return sql.Open("sqlite", uri)
}

// fileCause drops a filesystem error's path, not its underlying cause.
func fileCause(err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

func scan(ctx context.Context, db *sql.DB, src Source, index map[string]int, bigBlind int) (*tableHands, error) {
	n := src.Score.Table
	t := table{number: n, challenger: None}
	blind := 0
	if err := db.QueryRowContext(ctx, "SELECT big_blind FROM session").Scan(&blind); err != nil {
		return nil, err
	}
	if blind != bigBlind || blind <= 0 {
		return nil, fmt.Errorf("a big blind of %d, where the results have %d", blind, bigBlind)
	}
	t.bigBlind = float64(bigBlind)
	if err := db.QueryRowContext(ctx, "SELECT chair FROM chairs WHERE table_no = ? AND bot = 0", n).Scan(&t.challenger); err != nil {
		return nil, fmt.Errorf("your bot's seat: %w", err)
	}
	if t.challenger < 0 || t.challenger >= len(src.Bots) {
		return nil, fmt.Errorf("your bot is entry %d of %d bots", t.challenger, len(src.Bots))
	}
	for entry, fp := range src.Bots {
		o, ok := index[fp]
		if entry == t.challenger || !ok {
			o = None
		}
		t.opponents = append(t.opponents, o)
	}

	hands, err := db.QueryContext(ctx, "SELECT hand, button, board, coalesce(returned_amount, 0) FROM hands WHERE table_no = ? ORDER BY hand", n)
	if err != nil {
		return nil, err
	}
	defer hands.Close()
	seats, err := newCursor(ctx, db, "SELECT hand, chair, entry, cards, start, put, won, net, folded FROM seats WHERE table_no = ? ORDER BY hand, chair", n)
	if err != nil {
		return nil, err
	}
	defer seats.Close()
	moves, err := newCursor(ctx, db, "SELECT hand, street, chair, kind, cost FROM actions WHERE table_no = ? ORDER BY hand, n", n)
	if err != nil {
		return nil, err
	}
	defer moves.Close()

	got := &tableHands{}
	chips := int64(0)
	chairs := map[int]int64{} // each chair's net over the whole table, with its stand-ins
	for hands.Next() {
		r := &Record{}
		var board string
		if err := hands.Scan(&r.Number, &r.Button, &board, &r.Returned); err != nil {
			return nil, err
		}
		if r.Board, err = parseCards(board); err != nil {
			return nil, fmt.Errorf("hand %d: %w", r.Number, err)
		}
		mine := false
		var s Seat
		var cards string
		err := seats.each(r.Number, func() error {
			return seats.Scan(&seats.hand, &s.Chair, &s.Entry, &cards, &s.Start, &s.Put, &s.Won, &s.Net, &s.Folded)
		}, func() (err error) {
			if s.Chair < 0 || s.Chair >= len(words.Positions) || s.Entry < 0 {
				return fmt.Errorf("entry %d in chair %d", s.Entry, s.Chair)
			}
			if s.Entry == t.challenger {
				mine = true
				chips += s.Net
			}
			chairs[s.Chair] += s.Net
			s.Cards, err = parseCards(cards)
			r.Seats = append(r.Seats, s)
			return err
		})
		if err == nil {
			var m Move
			var street string
			err = moves.each(r.Number, func() error {
				return moves.Scan(&moves.hand, &street, &m.Chair, &m.Kind, &m.Cost)
			}, func() error {
				var ok bool
				if m.Street, ok = streets[street]; !ok {
					return fmt.Errorf("a move on street %q", street)
				}
				r.Moves = append(r.Moves, m)
				return nil
			})
		}
		if err == nil && mine {
			var h Hand
			var ds []decision
			if h, ds, err = t.sort(r); err == nil {
				got.hands, got.decisions = append(got.hands, h), append(got.decisions, ds)
			}
		}
		if err != nil {
			return nil, fmt.Errorf("hand %d: %w", r.Number, err)
		}
	}
	if err := errors.Join(hands.Err(), seats.Err(), moves.Err()); err != nil {
		return nil, err
	}
	if seats.more || moves.more {
		return nil, errors.New("there are seats or moves of no hand")
	}
	if len(got.hands) != src.Score.Hands || chips != src.Score.Chips {
		return nil, fmt.Errorf("they are %d hands and %+d chips, and the table's result is %d hands and %+d chips",
			len(got.hands), chips, src.Score.Hands, src.Score.Chips)
	}
	if len(chairs) == len(words.Positions) {
		var nets [6]int64
		for c, net := range chairs {
			nets[c] = net
		}
		p := float64(ranking.FinishUnits(nets)[t.challenger]) / ranking.FinishScale
		got.points = &p
	}
	return got, nil
}

// cursor reads rows that begin with a hand's number, hand by hand.
type cursor struct {
	*sql.Rows
	more bool // a row is waiting
	hand int  // its hand
}

func newCursor(ctx context.Context, db *sql.DB, query string, table int) (*cursor, error) {
	rows, err := db.QueryContext(ctx, query, table)
	if err != nil {
		return nil, err
	}
	c := &cursor{Rows: rows}
	c.more = rows.Next()
	return c, nil
}

// each reads each row of that hand with scan, which sets c.hand, and then calls
// add. A row of a later hand stays, to be read again.
func (c *cursor) each(hand int, scan, add func() error) error {
	for c.more {
		if err := scan(); err != nil {
			return err
		}
		if c.hand > hand {
			return nil
		}
		if c.hand < hand {
			return fmt.Errorf("a row of hand %d, which isn't there", c.hand)
		}
		if err := add(); err != nil {
			return err
		}
		c.more = c.Next()
	}
	return c.Err()
}

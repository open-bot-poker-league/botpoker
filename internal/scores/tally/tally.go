// Package tally adds up the challenger's scores (package scores): each
// table's hands to a Table, as they are played or from a run's session.sqlite,
// and the tables to the scores.
package tally

import (
	"database/sql"
	"fmt"

	"github.com/open-bot-poker-league/botpoker/internal/scores"
	"github.com/open-bot-poker-league/botpoker/internal/sqlitefile"
)

// Read reads the scores from the session.sqlite at path, of a run whose
// tables seat tables[i] (fingerprints, in seat order: a table's first
// entries). One with no hands (a run stopped before its first deal) has
// scores of no hands.
func Read(path string, tables [][]string) (scores.Scores, error) {
	ts, err := Tables(path, tables)
	if err != nil {
		return scores.Scores{}, err
	}
	s, err := Scores(ts)
	if err != nil {
		return scores.Scores{}, fmt.Errorf("scores: %s: %w", path, err)
	}
	return s, nil
}

// Tables is Read, but for each table by itself.
func Tables(path string, tables [][]string) ([]*Table, error) {
	// Read-only, so a missing file is an error and not a new database.
	uri, err := sqlitefile.URI(path, "mode=ro")
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", uri)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	db.SetMaxOpenConns(2) // the seats and the actions are read side by side
	ts, err := read(db, tables)
	if err != nil {
		return nil, fmt.Errorf("scores: %s: %w", path, err)
	}
	return ts, nil
}

// read reads what each table's hands add up to.
func read(db *sql.DB, tables [][]string) ([]*Table, error) {
	ts := make([]*Table, len(tables))
	for i, bots := range tables {
		ts[i] = &Table{N: i + 1, Bots: bots, Challenger: -1}
	}
	bb := 0
	if err := db.QueryRow("SELECT big_blind FROM session").Scan(&bb); err != nil {
		return nil, err
	}
	if bb <= 0 {
		return nil, fmt.Errorf("a big blind of %d", bb)
	}
	for _, t := range ts {
		t.BigBlind = bb
	}
	return ts, readHands(db, ts)
}

// streets numbers the streets.
var streets = map[string]int{"preflop": 0, "flop": 1, "turn": 2, "river": 3}

// readHands reads where the challenger sits, then every hand in order, its
// seats and its moves, each to its table of ts.
func readHands(db *sql.DB, ts []*Table) error {
	rows, err := db.Query("SELECT table_no, chair FROM chairs WHERE bot = 0")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var table, chair int
		if err := rows.Scan(&table, &chair); err != nil {
			return err
		}
		if table >= 1 && table <= len(ts) {
			ts[table-1].Challenger = chair
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, t := range ts {
		if t.Challenger >= min(len(t.Bots), seatsAtATable) {
			return fmt.Errorf("table %d: the challenger is entry %d of %d bots", t.N, t.Challenger, len(t.Bots))
		}
	}

	seats, err := db.Query(`SELECT s.table_no, s.hand, h.button, h.showdown, s.chair, s.entry, s.net, s.folded
		FROM seats s JOIN hands h ON h.table_no = s.table_no AND h.hand = s.hand
		ORDER BY s.table_no, s.hand, s.chair`)
	if err != nil {
		return err
	}
	defer seats.Close()
	acts, err := db.Query(`SELECT table_no, hand, street, chair, kind FROM actions ORDER BY table_no, hand, n`)
	if err != nil {
		return err
	}
	defer acts.Close()
	// next is the next move not yet given to a hand, at (at[0], at[1]).
	var next Action
	at, more := [2]int{}, false
	advance := func() error {
		if more = acts.Next(); !more {
			return acts.Err()
		}
		var street string
		if err := acts.Scan(&at[0], &at[1], &street, &next.Chair, &next.Kind); err != nil {
			return err
		}
		s, ok := streets[street]
		if !ok {
			return fmt.Errorf("table %d, hand %d: a move on street %q", at[0], at[1], street)
		}
		next.Street = s
		return nil
	}
	if err := advance(); err != nil {
		return err
	}
	finish := func(table int, h Hand) error {
		if more && (at[0] < table || at[0] == table && at[1] < h.Number) {
			return fmt.Errorf("table %d, hand %d: moves and no seats", at[0], at[1])
		}
		for more && at == [2]int{table, h.Number} {
			h.Actions = append(h.Actions, next)
			if err := advance(); err != nil {
				return err
			}
		}
		if table < 1 || table > len(ts) {
			return fmt.Errorf("hands at table %d of %d", table, len(ts))
		}
		t := ts[table-1]
		if t.Challenger < 0 {
			return fmt.Errorf("table %d has hands and no challenger", table)
		}
		return t.Add(h)
	}
	var h Hand
	of := 0 // h's table
	for seats.Next() {
		var x Seat
		var table, number, button int
		var showdown bool
		if err := seats.Scan(&table, &number, &button, &showdown, &x.Chair, &x.Entry, &x.Net, &x.Folded); err != nil {
			return err
		}
		if table != of || number != h.Number {
			if h.Seats != nil {
				if err := finish(of, h); err != nil {
					return err
				}
			}
			of, h = table, Hand{Number: number, Button: button, Showdown: showdown}
		}
		if x.Entry < 0 || x.Entry < seatsAtATable && (table < 1 || table > len(ts) || x.Entry >= len(ts[table-1].Bots)) {
			return fmt.Errorf("table %d, hand %d: entry %d, not one of the run's bots", table, number, x.Entry)
		}
		h.Seats = append(h.Seats, x)
	}
	if err := seats.Err(); err != nil {
		return err
	}
	if h.Seats != nil {
		if err := finish(of, h); err != nil {
			return err
		}
	}
	if more {
		return fmt.Errorf("table %d, hand %d: moves and no seats", at[0], at[1])
	}
	return nil
}

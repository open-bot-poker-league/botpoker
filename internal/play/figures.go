package play

import (
	"fmt"

	"github.com/open-bot-poker-league/botpoker/internal/figures"
	"github.com/open-bot-poker-league/botpoker/internal/fuel"
	"github.com/open-bot-poker-league/botpoker/internal/health"
	"github.com/open-bot-poker-league/botpoker/internal/scores/spots"
	"github.com/open-bot-poker-league/botpoker/internal/scores/tally"
	"github.com/open-bot-poker-league/botpoker/internal/session"
)

// FiguresFormat is the version of Figures as JSON, and of what they count.
const FiguresFormat = 1

// Figures are what a report says of the coach's bots at one table that its saved
// hands don't show. A table that is played again from its log has them of every
// hand from the first, so they are never added to those of an earlier run.
type Figures struct {
	Format int `json:"format"`
	// Fuel is the challenger's, if it is the coach's bot, else nil. A saved stop
	// is applied without asking the bot, so the fuel of that one decision is only
	// in the figures of the run it stopped in.
	Fuel *fuel.Meter `json:"fuel,omitempty"`
	// Health is that of each of the coach's own bots, by its chair.
	Health map[int]*health.Health `json:"health,omitempty"`
}

// figures are t's, with seats the results of its chairs.
func (t *table) figures(seats []SeatResult) *Figures {
	x := &Figures{Format: FiguresFormat, Fuel: t.fuel, Health: map[int]*health.Health{}}
	for i, s := range t.seats {
		if s.Own {
			x.Health[i] = &health.Health{}
			t.addHealth(x.Health[i], i, seats[i])
		}
	}
	return x
}

// addHealth adds to h how chair i's bot, whose result is s, held up at t.
func (t *table) addHealth(h *health.Health, i int, s SeatResult) {
	rep := t.seen[i]
	h.Add(t.n, rep.Decisions, rep.Errors, rep.Illegal, rep.FirstError)
	if s.Fault != "" {
		h.Stop(t.n, s.FaultKind, s.Fault)
	}
}

// totals are what a table's hands add up to for each of its six bots, for its
// upload. They are counted from the table's first hand, also one that is dealt
// again. A hand that can't be counted leaves the table without them: err says
// why, and nothing else of the table hangs on it.
type totals struct {
	c   *spots.Counter
	err error
}

func (x *totals) add(h session.HandRecord, l session.HandLine) {
	if x.err != nil {
		return
	}
	defer func() {
		if p := recover(); p != nil {
			x.err = fmt.Errorf("hand %d: %v", h.Hand, p)
		}
	}()
	r := &spots.Record{Number: l.Hand, Button: l.Button, Board: h.Ring.Board()}
	if l.Returned != nil {
		r.Returned = int64(l.Returned.Amount)
	}
	for _, s := range l.Seats {
		hole := h.Ring.Seats[s.Chair].Hole
		r.Seats = append(r.Seats, spots.Seat{Chair: s.Chair, Entry: s.Entry, Cards: hole[:],
			Start: int64(s.Start), Put: int64(s.Put), Won: int64(s.Won), Net: int64(s.Won - s.Put), Folded: s.Folded})
	}
	for _, e := range l.Events {
		r.Moves = append(r.Moves, spots.Move{Action: tally.Action{Street: e.Round, Chair: e.Seat, Kind: e.Kind}, Cost: int64(e.Cost)})
	}
	x.err = x.c.Add(r)
}

// table is the figures so far, nil if a hand couldn't be counted.
func (x *totals) table() *figures.Table {
	if x == nil || x.err != nil {
		return nil
	}
	return x.c.Table()
}

package session

// HandLine is one hand of a table, whole and finished, as the hand log
// stores it: the facts a replay or a player's statistics need, every
// seat's cards included. Its key is (table, hand).
type HandLine struct {
	Table    int
	Hand     int
	Button   int
	Blinds   []Blind
	Board    []string
	Showdown bool
	Seats    []HandSeat
	Events   []Event
	Pots     []Pot
	Returned *Blind
}

// HandSeat is a chair in one hand: who sat there (its entry in the
// table's record, and that entry's name) and how the hand went for it.
type HandSeat struct {
	Chair  int
	Entry  int
	Name   string
	Start  int
	Stack  int // after the hand, before any rebuy
	Off    int // its chips off the table as it was played (Entry.Off)
	Put    int
	Won    int
	Folded bool
	AllIn  bool
	Cards  []string
}

// NewHandLine is a finished hand as a hand-log line; name is an entry's name.
func NewHandLine(table int, r HandRecord, name func(entry int) string) HandLine {
	h := r.Ring
	l := HandLine{Table: table, Hand: r.Hand, Button: h.Button, Blinds: Blinds(h),
		Board: Cards(h.Board()), Showdown: h.Showdown(), Events: Events(h)}
	l.Pots, l.Returned = Pots(h)
	off := func(c int) int {
		if c < len(r.Off) {
			return r.Off[c]
		}
		return 0
	}
	if l.Pots == nil {
		l.Pots = []Pot{}
	}
	won := h.Won()
	for c, s := range h.Seats {
		l.Seats = append(l.Seats, HandSeat{Chair: c, Entry: r.Seated[c], Name: name(r.Seated[c]), Start: Start(h, c),
			Stack: s.Stack, Off: off(c), Put: s.Put, Won: won[c], Folded: s.Folded, AllIn: s.AllIn, Cards: Cards(s.Hole[:])})
	}
	return l
}

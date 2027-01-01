// Package spots sorts every hand of the coach's bot by the spots it was in:
// what it held and did on each street, how it did there, and against whom. A
// run's page and its summary for agents are written from a Run, which Read
// makes from the session.sqlite files that hold the run's hands.
//
// Every number is in big blinds. Labels are as published or as given on the
// command line, so they are text another coach wrote: whoever shows one makes
// it safe for the place it is shown in.
package spots

import (
	"encoding/json"
	"math"
	"strconv"
)

// Run is a run, or a league session, by spots; or several of them together.
type Run struct {
	Kind       string   `json:"kind"`                  // state.Beginner, state.Table or state.League; "" for several of more than one kind
	Session    string   `json:"session,omitempty"`     // league: the session's id
	Started    string   `json:"started"`               // RFC 3339, in UTC
	Runs       []Part   `json:"runs,omitempty"`        // of several: each, the earliest first
	Notes      []string `json:"notes,omitempty"`       // of several: what to know of them, in whole sentences
	Bot        Bot      `json:"bot"`                   // the coach's
	Opponents  []Bot    `json:"opponents"`             // in the order they first sit; a Hand names one by its index here
	Result     Result   `json:"result"`                // over every table counted, those in Tables with Missing too
	Tables     []Table  `json:"tables"`                // every table with a result, by number
	NotCounted []int    `json:"not_counted,omitempty"` // tables with no result (yet), or in whose result the bot played no hand
	Hints      []Hint   `json:"hints"`                 // the worst first, at most three; [] if nothing stands out
	TooFew     bool     `json:"too_few,omitempty"`     // no kind of decision came up HintHands times, so none could be a hint
	Names      Names    `json:"names"`                 // the words for a Hand's numbers
	Hands      []Hand   `json:"hands"`                 // by table, then in the order they were dealt
}

// Part is one of several runs. A league session is one, whichever of its runs
// were named.
type Part struct {
	Name       string `json:"name"` // its folder's
	Kind       string `json:"kind"`
	Session    string `json:"session,omitempty"`
	Started    string `json:"started"`
	Tables     int    `json:"tables"`
	Result     Result `json:"result"`
	NotCounted []int  `json:"not_counted,omitempty"` // as Run's, by the run's own numbers
}

// Bot is a bot of the run.
type Bot struct {
	Label       string `json:"label"`
	Version     string `json:"version,omitempty"`
	Fingerprint string `json:"fingerprint"`
	Own         Result `json:"own,omitzero"` // an opponent's over its hands with the coach's bot, as in results.json; not of several runs
}

// Result is how a bot did, as in results.json.
type Result struct {
	Hands  int      `json:"hands"`
	Net    float64  `json:"net"`
	BB100  float64  `json:"bb100"`
	SE2    float64  `json:"se2"`
	Points *float64 `json:"points,omitempty"` // Finish Points a table, if every table's are known
	Firsts int      `json:"firsts"`           // tables it came first at
}

// Table is one table. The hands of one with Missing are not in Run.Hands.
type Table struct {
	Table   int      `json:"table"`            // its number: of several runs' tables, from 1 over all of them
	Run     int      `json:"run,omitempty"`    // of several: which, from 1, in Run.Runs
	Number  int      `json:"number,omitempty"` // of several: its number in that run
	Hands   int      `json:"hands"`            // that the coach's bot played
	Net     float64  `json:"net"`
	BB100   float64  `json:"bb100"`
	SE2     float64  `json:"se2"`
	Place   int      `json:"place"`             // 1 is best; 0 if it played no hand
	Points  *float64 `json:"points,omitempty"`  // Finish Points: none if the hands are gone
	Missing string   `json:"missing,omitempty"` // why its hands can't be shown
}

// Hint is a spot where folding would have been better.
type Hint struct {
	Text   string  `json:"text"`   // "Called a bet with middle pair on the river"
	Street int     `json:"street"` // 0 preflop to 3 river
	Had    int     `json:"had"`    // what it held there: an index into Names.Dealt or Names.Held
	Did    int     `json:"did"`    // what it did: into Names.First before the flop, else Names.Did
	Hands  int     `json:"hands"`
	Net    float64 `json:"net"`  // chips from that decision on, where a fold is 0
	Mean   float64 `json:"mean"` // of a hand
	SE2    float64 `json:"se2"`  // of Mean
}

// Names are the words for the numbers in a Hand, each by its index.
type Names struct {
	Streets   []string    `json:"streets"`
	Positions []string    `json:"positions"`
	Endings   []string    `json:"endings"`
	Dealt     []string    `json:"dealt"`      // what it was dealt
	DealtWith []string    `json:"dealt_with"` // Dealt as it follows "with"
	Seated    []string    `json:"seated"`     // Positions as they follow "you were"
	Situation []string    `json:"situation"`  // what became of the hand before the flop
	First     []string    `json:"first"`      // its first move before the flop
	Held      []string    `json:"held"`       // what it held after the flop
	Did       [4][]string `json:"did"`        // what it did, by street; Did[0] is Situation
	River     []string    `json:"river"`      // facing a bet on the river
	RiverSays []string    `json:"river_says"` // after a number of River's: none if it was won or lost
	Panels    []Panel     `json:"panels"`     // the tables of figures, in order
}

// None is the value of a Hand's field that has none.
const None = -1

// Hand is one hand of the coach's bot. In JSON it is an array, since a run has
// thousands:
//
//	[table, net, pot, position, ending, first,
//	 [had, did, had, did, had, did, had, did], a pair a street, -1 for none
//	 [[river, bb], ...],
//	 flags,
//	 [[opponent, from, net, flags, bluffs], ...]]
type Hand struct {
	Table    int
	Number   int // in its table, from 1; not in the JSON
	Net      float64
	Pot      float64 // the final pot, without what was returned
	Position int     // into Names.Positions; None at a table of fewer than six
	Ending   int     // into Names.Endings
	First    int     // into Names.First; None if it folded, checked or had no move
	Streets  [4]Street
	River    []River // each time it faced a bet on the river and called or folded, but for those river leaves out
	Flags    Flags   // the coach's bot's
	Against  []Against
}

// Street is what the coach's bot held and did on a street.
type Street struct{ Had, Did int }

// River is a call or a fold on the river, judged by every player's cards.
type River struct {
	Kind int     // into Names.River
	BB   float64 // what it won or lost by it, or gave up or saved by folding, over all the pots
}

// Against is one opponent in a hand. A stand-in for a bot that stopped is none.
type Against struct {
	Opponent int     // into Run.Opponents
	From     float64 // what the coach's bot won from it, or lost to it (below 0)
	Net      float64 // its own net
	Flags    Flags
	Bluffs   Bluffs
}

// Flags are what a bot's style is counted by.
type Flags int

const (
	Chose      Flags = 1 << iota // put chips in before the flop by choice: VPIP
	Raised                       // raised before the flop: PFR
	CouldCBet                    // had the chance to c-bet
	CBet                         // did
	FacedCBet                    // faced a c-bet
	FoldedCBet                   // folded to it
)

// Bluffs are the folds after the flop to the other's bet, between the coach's
// bot and one opponent.
type Bluffs int

const (
	ItFolded      Bluffs = 1 << iota // the opponent folded to the coach's bot
	ItFoldedBest                     // and had the better hand
	YouFolded                        // the coach's bot folded to it
	YouFoldedBest                    // and had the better hand
)

// MarshalJSON writes h as the array that Hand describes.
func (h Hand) MarshalJSON() ([]byte, error) {
	b := make([]byte, 0, 160)
	n := func(x int) { b = strconv.AppendInt(b, int64(x), 10) }
	// f writes x to the hundredth of a chip. x is that fine already: this takes
	// off what the division by the big blind left.
	f := func(x float64) { b = strconv.AppendFloat(b, math.Round(x*1e4)/1e4+0, 'f', -1, 64) }
	b = append(b, '[')
	n(h.Table)
	b = append(b, ',')
	f(h.Net)
	b = append(b, ',')
	f(h.Pot)
	for _, x := range []int{h.Position, h.Ending, h.First} {
		b = append(b, ',')
		n(x)
	}
	b = append(b, ",["...)
	for i, s := range h.Streets {
		if i > 0 {
			b = append(b, ',')
		}
		n(s.Had)
		b = append(b, ',')
		n(s.Did)
	}
	b = append(b, "],["...)
	for i, r := range h.River {
		if i > 0 {
			b = append(b, ',')
		}
		b = append(b, '[')
		n(r.Kind)
		b = append(b, ',')
		f(r.BB)
		b = append(b, ']')
	}
	b = append(b, "],"...)
	n(int(h.Flags))
	b = append(b, ",["...)
	for i, a := range h.Against {
		if i > 0 {
			b = append(b, ',')
		}
		b = append(b, '[')
		n(a.Opponent)
		b = append(b, ',')
		f(a.From)
		b = append(b, ',')
		f(a.Net)
		b = append(b, ',')
		n(int(a.Flags))
		b = append(b, ',')
		n(int(a.Bluffs))
		b = append(b, ']')
	}
	return append(b, "]]"...), nil
}

var _ json.Marshaler = Hand{}

// words are every Run's Names.
var words = Names{
	Streets:   []string{"preflop", "flop", "turn", "river"},
	Positions: []string{"BTN", "SB", "BB", "UTG", "HJ", "CO"},
	Endings:   []string{"Folded before the flop", "Folded on the flop", "Folded on the turn", "Folded on the river", "Won, everyone else folded", "Showdown"},
	Dealt:     []string{"Pair, tens or better", "Pair, nines or lower", "Ace-king, ace-queen", "Any other ace", "Two cards ten or higher", "Suited, close together", "Everything else"},
	DealtWith: []string{"tens or better", "a small pair", "ace-king or ace-queen", "a weaker ace", "two high cards", "a suited hand, close together", "a weak hand"},
	Seated:    []string{"on the button", "in the small blind", "in the big blind", "under the gun", "in the hijack", "in the cutoff"},
	Situation: situations,
	First:     []string{"Limped", "Called a raise", "Called a 3-bet or bigger", "Raised first", "Made a 3-bet or bigger"},
	Held:      []string{"Two pair or better", "Overpair", "Top pair", "Middle pair", "Low pair", "A draw", "Nothing"},
	Did: [4][]string{
		situations,
		append([]string{"C-bet", "Skipped the c-bet", "Bet, not the raiser"}, answers...),
		append([]string{"Bet again", "Had the lead, checked", "Bet without the lead"}, answers...),
		append([]string{"Bet again", "Had the lead, checked", "Bet without the lead"}, answers...),
	},
	River:     []string{"Called with the best hand", "Called and was beaten", "Folded the best hand", "Folded and was beaten"},
	RiverSays: []string{"", "", "given up", "saved"},
	Panels:    panels,
}

var (
	situations = []string{"Folded before the flop", "Won before the flop", "Limped, heads-up", "Limped, multiway", "You raised",
		"You called a raise, heads-up", "You called a raise, multiway", "3-bet pot or bigger"}
	answers = []string{"Raised a bet", "Called a bet", "Folded to a bet", "Checked, nobody bet", "All-in already"}
)

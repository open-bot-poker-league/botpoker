package spots

import "slices"

// Panel is one table of figures, as the page and the summary both show it.
type Panel struct {
	Key     string   `json:"key"` // had- or did- and a street; bl, opp, pos, end, riv, t
	Title   string   `json:"title"`
	Columns []string `json:"columns"`
	Note    string   `json:"note,omitempty"` // how to read it
}

// panels are every Run's tables, in the order they are shown.
var panels = []Panel{
	streetPanel("had-preflop", "What you were dealt", "Suited, close together: 8♥ 6♥, say, and nothing higher than a king."),
	streetPanel("did-preflop", "What you did preflop", "3-bet pot or bigger: two raises or more, yours or not."),
	streetPanel("had-flop", "What you flopped", heldNote+drawNote),
	streetPanel("did-flop", "What you did on the flop", "C-bet: you made the last raise before the flop and bet it first. "+didNote),
	streetPanel("had-turn", "What you had on the turn", heldNote+drawNote),
	streetPanel("did-turn", "What you did on the turn", leadNote+didNote),
	streetPanel("had-river", "What you had on the river", heldNote),
	streetPanel("did-river", "What you did on the river", leadNote+didNote),
	{"bl", "Who bluffed whom", []string{"", "Folded a better hand to you", "You folded a better hand to it"},
		"After the flop, when one of you bet and the other folded. Better: the better hand at that moment, by both players’ cards. The share is of all such folds."},
	{"opp", "Opponents", []string{"Bot", "VPIP", "PFR", "C-bet", "Folds to c-bet", "Your net against it", "Per 100 hands", "Its own bb/100"},
		"VPIP and PFR: how often it put chips in, and raised, before the flop by choice. C-bet: how often it bet the flop when it made the last raise before it. " +
			"Folds to c-bet: how often it folded when such a bet came to it. /N: the chances it had."},
	{"pos", "Your positions", []string{"Seat", "Hands", "Net bb", "bb/100"}, ""},
	{"end", "Where your hands ended", []string{"", "Hands", "Share", "Net bb"}, ""},
	{"riv", "Facing a bet on the river", []string{"", "Times", "bb"},
		"Judged by every player’s cards, shown down or not. Calls: what they won or lost. A fold itself wins or loses nothing: given up is what a call would have won after paying for it, saved is what a call would have cost. Left out: raises, ties for every pot you played for, and calls and folds that come to exactly 0."},
	{"t", "Tables", []string{"Table", "Place", "Finish Points", "Net bb", "bb/100"}, ""},
}

// panelsOfSeveral are panels for several runs: its tables name their run, and
// its opponents, which may differ from run to run, say how many hands they were
// there for.
func panelsOfSeveral() []Panel {
	out := slices.Clone(panels)
	for i := range out {
		switch p := &out[i]; p.Key {
		case "opp":
			p.Columns = slices.Insert(slices.Clone(p.Columns), 1, "Hands")
			p.Note = "Hands: those it was dealt in with you. " + p.Note
		case "t":
			p.Columns = slices.Insert(slices.Clone(p.Columns), 0, "Run")
		}
	}
	return out
}

const (
	heldNote = "By your two cards and the board so far; the result is the whole hand’s."
	drawNote = " A draw: a flush draw or an open-ended straight draw, no pair."
	leadNote = "The lead: you made the last bet or raise on the street before. "
	didNote  = "After a check without the lead, how you answered a bet counts. All-in already: no decision left."
)

func streetPanel(key, title, note string) Panel {
	return Panel{key, title, []string{"", "Hands", "Avg pot", "bb a hand", "Net bb"}, note}
}

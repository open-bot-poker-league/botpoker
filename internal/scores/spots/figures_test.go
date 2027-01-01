package spots

import (
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/figures"
)

// A Bot has a place for every word, and no more.
func TestFiguresHaveAPlaceForEachWord(t *testing.T) {
	s, w := SumsOf(&figures.Bot{}, 100), Words()
	same := func(what string, places, words int) {
		if places != words {
			t.Errorf("%s: %d places for %d words", what, places, words)
		}
	}
	same("dealt", len(s.Had[0]), len(w.Dealt))
	for i := range 3 {
		same("held", len(s.Had[i+1]), len(w.Held))
	}
	for i := range w.Did {
		same("did", len(s.Did[i]), len(w.Did[i]))
	}
	same("positions", len(s.Positions), len(w.Positions))
	same("endings", len(s.Endings), len(w.Endings))
	same("river", len(s.River), len(w.River))
	same("seats", figures.Seats, len(w.Positions))
}

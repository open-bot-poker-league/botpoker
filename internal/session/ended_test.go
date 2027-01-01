package session

import (
	"reflect"
	"slices"
	"testing"

	"github.com/open-bot-poker-league/botpoker/sdk"
)

// watcher plays loosely enough to bust and folds often enough that the
// big blind is sometimes left a walk, and keeps every State it is shown.
type watcher struct {
	seen []sdk.State
}

func (w *watcher) Act(s sdk.State) sdk.Action {
	w.seen = append(w.seen, s)
	l, r := s.Legal, s.Rand
	switch {
	case l.Fold && r.IntN(5) < 3:
		return sdk.Action{Kind: sdk.Fold}
	case l.CanRaise() && r.IntN(4) == 0:
		if r.IntN(3) == 0 {
			return sdk.Action{Kind: sdk.Raise, To: l.MaxTo}
		}
		return sdk.Action{Kind: sdk.Raise, To: l.MinTo}
	}
	return s.CheckOrCall()
}

// Each bot is shown every hand of its stint before its last decision
// exactly once, at every decision of the next hand it has one in; what it
// is shown is the hand as it was played, with cards only where they were
// shown at a showdown.
func TestEndedHands(t *testing.T) {
	var bots []*watcher
	newBot := func() sdk.Bot { w := &watcher{}; bots = append(bots, w); return w }
	players := make([]sdk.Bot, 6)
	for i := range players {
		players[i] = newBot()
	}
	hands := map[int]HandRecord{}
	res, err := Play(Config{Seed: 685, Players: players, Challenger: 0, HandCap: 3000, ReplaceBusted: true,
		Replace: func(int) (sdk.Bot, error) { return newBot(), nil },
		OnHand:  func(h HandRecord) { hands[h.Hand] = h }})
	if err != nil {
		t.Fatal(err)
	}
	var walks, folded, shown, nothing, replaced int
	for _, e := range res.Entries {
		w := e.Player.(*watcher)
		if e.From > 1 && len(w.seen) > 0 && w.seen[0].Hand == e.From {
			replaced++
			if len(w.seen[0].Ended) != 0 {
				t.Fatalf("a bot that sat down for hand %d is shown %d hands at its first decision", e.From, len(w.seen[0].Ended))
			}
		}
		next := e.From // the next hand it should be shown
		for i, s := range w.seen {
			if i > 0 && w.seen[i-1].Hand == s.Hand {
				if !reflect.DeepEqual(s.Ended, w.seen[i-1].Ended) {
					t.Fatalf("hand %d: chair %d is shown other ended hands at its second decision", s.Hand, e.Chair)
				}
				continue
			}
			if len(s.Ended) > 1 {
				walks++
			}
			for _, end := range s.Ended {
				if end.Hand != next {
					t.Fatalf("hand %d: chair %d is shown hand %d, want %d", s.Hand, e.Chair, end.Hand, next)
				}
				next++
				rec := hands[end.Hand]
				if want := sdk.RingEnd(rec.Ring, end.Hand, e.Chair); !reflect.DeepEqual(end, want) {
					t.Fatalf("hand %d as chair %d is shown it:\n got %+v\nwant %+v", end.Hand, e.Chair, end, want)
				}
				h := rec.Ring
				if end.Hole != h.Seats[e.Chair].Hole || !slices.Equal(end.Board, h.Board()) || len(end.History) != len(h.Log) {
					t.Fatalf("hand %d: the hole cards, board or moves are not the hand's", end.Hand)
				}
				any := false
				for c, x := range end.Seats {
					switch {
					case x.Won != h.Won()[c]:
						t.Fatalf("hand %d: chair %d won %d, is shown %d", end.Hand, c, h.Won()[c], x.Won)
					case x.Shown != (h.Showdown() && !h.Seats[c].Folded):
						t.Fatalf("hand %d: chair %d (folded %v, showdown %v) shown %v", end.Hand, c, h.Seats[c].Folded, h.Showdown(), x.Shown)
					case x.Shown && x.Cards != h.Seats[c].Hole, !x.Shown && x.Cards != [2]sdk.Card{}:
						t.Fatalf("hand %d: chair %d's cards are shown as %v", end.Hand, c, x.Cards)
					}
					any = any || x.Shown
					if h.Showdown() && h.Seats[c].Folded {
						folded++
					}
				}
				if any {
					shown++
				} else {
					nothing++
				}
			}
			if next != s.Hand {
				t.Fatalf("hand %d: chair %d has been shown up to hand %d", s.Hand, e.Chair, next-1)
			}
		}
	}
	t.Logf("%d hands, %d entries (%d replacements that played); shown more than one hand %d times; showdowns %d, with a folded seat's cards kept %d times; hands with nothing shown %d",
		res.Hands, len(res.Entries), replaced, walks, shown, folded, nothing)
	if walks == 0 || folded == 0 || nothing == 0 || shown == 0 || replaced == 0 {
		t.Fatal("the table did not play every case this test checks")
	}
}

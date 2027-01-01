package session

import (
	"testing"

	"github.com/open-bot-poker-league/botpoker/engine"
	"github.com/open-bot-poker-league/botpoker/sdk"
	"github.com/open-bot-poker-league/botpoker/sdk/rules"
)

// ruleBook folds most hands before the flop, opens some (so that its open
// sometimes ends the hand) and mixes its moves after the flop.
const ruleBook = `
rules:
  - name: open
    when: {street: preflop, action: unopened, hand: top 25%}
    play: [raise 3x 80%, call]
  - name: preflop
    when: {street: preflop, hand: "not top 25%"}
    play: [fold 75%, call 15%, raise 3x]
  - name: postflop
    when: {street: [flop, turn, river], hand: any}
    play: [raise 60% pot 30%, call 30%, check 20%, fold]
`

// ruleBot is a rules bot that notes the hands it has a decision in.
type ruleBot struct {
	*rules.Bot
	decided map[int]bool
	last    int
}

func (b *ruleBot) Act(s sdk.State) sdk.Action {
	b.decided[s.Hand], b.last = true, s.Hand
	return b.Bot.Act(s)
}

// standIn checks or folds, as the stand-in for a bot that could not play.
type standIn struct{}

func (standIn) Act(s sdk.State) sdk.Action { return s.CheckOrFold() }

var statNames = []string{"vpip", "pfr", "limp", "3bet", "4bet", "fold_to_3bet", "cbet", "fold_to_cbet",
	"check_raise", "fold_to_4bet", "barrel", "fold_to_barrel", "fold_to_river_bet", "aggression"}

// After a table, a rules bot's counts are those of every hand before the
// one it made its last decision in, every move of each counted once: the
// hands it folded early in or had no decision in, those a defender that
// faulted or busted played and those its replacement played included.
// Some are counted here straight from the hand records; all of them as
// the hands' records, given at once, count.
func TestRulesBotCountsEveryHandItIsShown(t *testing.T) {
	book, err := rules.Parse("book.yaml", []byte(ruleBook))
	if err != nil {
		t.Fatal(err)
	}
	const hero = 0
	bot := &ruleBot{Bot: rules.New(book), decided: map[int]bool{}}
	var recs []HandRecord
	res, err := Play(Config{Seed: 744, HandCap: 600, Challenger: hero, ReplaceBusted: true,
		Players: []sdk.Bot{bot, standIn{}, &watcher{}, &dies{name: "dies", at: 200}, doa{}, Random{}},
		Replace: func(int) (sdk.Bot, error) { return Random{}, nil },
		OnHand:  func(h HandRecord) { recs = append(recs, h) }})
	if err != nil {
		t.Fatal(err)
	}
	if res.Hands != 600 || len(res.Entries) < 7 {
		t.Fatalf("%d hands, %d entries: want 600 and a replacement", res.Hands, len(res.Entries))
	}
	// Straight from the records: hands, each chair's chances at vpip (a
	// move before the flop) and its moves after the flop.
	type tally struct{ hands, vpipOf, vpipYes, aggrOf, aggrYes int }
	want := map[int]*tally{}
	of := func(chair int) *tally {
		if want[chair] == nil {
			want[chair] = &tally{}
		}
		return want[chair]
	}
	var ended []sdk.HandEnd
	var walks, foldedEarly, itsBetEnded int
	for _, r := range recs {
		if r.Hand >= bot.last {
			break
		}
		ended = append(ended, sdk.RingEnd(r.Ring, r.Hand, hero))
		moved, put := map[int]bool{}, map[int]bool{} // before the flop
		heroFolded := false
		for _, a := range r.Ring.Log {
			if a.Seat == hero {
				heroFolded = heroFolded || a.Kind == engine.ActFold
				continue
			}
			if heroFolded {
				foldedEarly++
			}
			chips := a.Kind == engine.ActBet || a.Kind == engine.ActCall
			if a.Round == 0 {
				moved[a.Seat] = true
				put[a.Seat] = put[a.Seat] || chips
			} else if chips {
				w := of(a.Seat)
				w.aggrOf++
				if a.Kind == engine.ActBet {
					w.aggrYes++
				}
			}
		}
		for i := range r.Ring.Seats {
			if i == hero {
				continue
			}
			w := of(i)
			w.hands++
			if moved[i] {
				w.vpipOf++
			}
			if put[i] {
				w.vpipYes++
			}
		}
		if !bot.decided[r.Hand] {
			walks++
		}
		if log := r.Ring.Log; !r.Ring.Showdown() && lastBettor(log) == hero && log[len(log)-1].Kind == engine.ActFold {
			itsBetEnded++
		}
	}
	t.Logf("%d hands counted, to its last decision in hand %d; %d with no decision, %d moves after the bot folded, %d ended by its bet; %d entries",
		len(ended), bot.last, walks, foldedEarly, itsBetEnded, len(res.Entries))
	if walks == 0 || foldedEarly == 0 || itsBetEnded == 0 {
		t.Fatal("the table should have each kind of hand")
	}
	all := rules.NewStats()
	all.See(sdk.State{Hand: bot.last, Seat: hero, Seats: make([]sdk.SeatState, 6), Ended: ended})
	for seat := 1; seat < 6; seat++ {
		for _, stat := range statNames {
			got, n := bot.Stats.Get(seat, stat)
			if w, wn := all.Get(seat, stat); got != w || n != wn {
				t.Errorf("chair %d %s: %+v in %d hands, want %+v in %d", seat, stat, got, n, w, wn)
			}
		}
		w := of(seat)
		if _, n := bot.Stats.Get(seat, "vpip"); n != w.hands {
			t.Errorf("chair %d: seen in %d hands, want %d", seat, n, w.hands)
		}
		if c, _ := bot.Stats.Get(seat, "vpip"); c != (rules.Count{Yes: w.vpipYes, Of: w.vpipOf}) {
			t.Errorf("chair %d: vpip %+v, want %d/%d", seat, c, w.vpipYes, w.vpipOf)
		}
		if c, _ := bot.Stats.Get(seat, "aggression"); c != (rules.Count{Yes: w.aggrYes, Of: w.aggrOf}) {
			t.Errorf("chair %d: aggression %+v, want %d/%d", seat, c, w.aggrYes, w.aggrOf)
		}
	}
}

// lastBettor is the chair of the last bet or raise in log, or -1.
func lastBettor(log []engine.RingAction) int {
	for i := len(log) - 1; i >= 0; i-- {
		if log[i].Kind == engine.ActBet {
			return log[i].Seat
		}
	}
	return -1
}

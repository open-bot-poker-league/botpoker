package session

import (
	"fmt"
	"testing"

	"github.com/open-bot-poker-league/botpoker/sdk"
)

// From the hand log alone: each line's chips add up, and summing a seat's
// hands gives every entry's net in the table's result, rebuys and chips
// moved off the table and all, without playing the table again; each
// seat's off is its entry's.
func TestHandLogNeedsNoRerun(t *testing.T) {
	t.Parallel()
	var lines []HandLine
	names := func(e int) string { return fmt.Sprintf("p%d", e) }
	ps := six(Random{})
	ps[2] = &dies{name: "d", at: 300} // stands up: its chair's later hands are another entry's
	r := &replacements{bots: []sdk.Bot{Random{}}}
	res, err := Play(Config{Seed: 7, Players: ps, Replace: r.next, HandCap: 1500,
		OnHand: func(r HandRecord) { lines = append(lines, NewHandLine(3, r, names)) }})
	if err != nil {
		t.Fatal(err)
	}
	net, off := make([]int, len(res.Entries)), make([]int, len(res.Entries))
	showdowns := 0
	for i, l := range lines {
		if l.Table != 3 || l.Hand != i+1 || len(l.Seats) != 6 || len(l.Board) > 5 {
			t.Fatalf("line %d: %+v", i, l)
		}
		put, start, stack, inPots := 0, 0, 0, 0
		for _, s := range l.Seats {
			if s.Stack != s.Start-s.Put+s.Won || len(s.Cards) != 2 || s.Name != names(s.Entry) {
				t.Fatalf("hand %d seat %+v", l.Hand, s)
			}
			put, start, stack = put+s.Put, start+s.Start, stack+s.Stack
			net[s.Entry] += s.Stack - s.Start
			off[s.Entry] = s.Off
		}
		for _, x := range l.Blinds {
			inPots += x.Amount
		}
		for _, e := range l.Events {
			inPots += e.Cost
		}
		pots := 0
		for _, p := range l.Pots {
			pots += p.Amount
		}
		if l.Returned != nil {
			pots += l.Returned.Amount
		}
		if start != stack || inPots != put || pots != put {
			t.Fatalf("hand %d: start %d stack %d, put %d by actions %d, pots %d", l.Hand, start, stack, put, inPots, pots)
		}
		if l.Showdown {
			showdowns++
		}
	}
	if len(lines) != res.Hands || showdowns == 0 {
		t.Fatalf("%d lines for %d hands, %d showdowns", len(lines), res.Hands, showdowns)
	}
	rebuys, moved := 0, 0
	for e, x := range res.Entries {
		if net[e] != x.Net || off[e] != x.Off {
			t.Errorf("entry %d: the log sums to %d with %d off, the table says %d with %d", e, net[e], off[e], x.Net, x.Off)
		}
		rebuys += x.Rebuys
		moved += x.Off
	}
	if rebuys == 0 || moved == 0 || len(res.Entries) != 7 {
		t.Fatalf("%d rebuys, %d chips moved off, %d entries: the test does not see them", rebuys, moved, len(res.Entries))
	}
}

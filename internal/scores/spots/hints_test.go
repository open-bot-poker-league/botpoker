package spots

import (
	"math"
	"testing"
)

// fill adds n hands with a decision of that kind, half of which win a and half b.
func fill(h *hints, table, n int, k spot, a, b int64) {
	for i := range n {
		chips := a
		if i%2 == 1 {
			chips = b
		}
		h.add(table, i+1, []decision{{k.street, k.had, k.did, chips}})
	}
}

func TestHints(t *testing.T) {
	var h hints
	fill(&h, 1, 30, spot{3, middlePair, calledBet}, -300, -500)  // -120 bb
	fill(&h, 2, 29, spot{2, nothing, raisedBet}, -3000, -5000)   // too few
	fill(&h, 3, 40, spot{1, draw, calledBet}, 5000, -5100)       // too close to 0
	fill(&h, 4, 100, spot{0, 6, 4}, -1000, -1200)                // -1,100 bb
	fill(&h, 5, 50, spot{1, topPair, ledOn}, 1000, 900)          // wins
	fill(&h, 6, 60, spot{2, lowPair, foldedToBet - 1}, -10, -20) // -9 bb
	fill(&h, 7, 60, spot{3, lowPair, calledBet}, -10, -14)       // -7.2 bb: a fourth
	out, behind := h.worst(100)
	want := []string{"Made a 3-bet or bigger with a weak hand before the flop", "Called a bet with middle pair on the river", "Called a bet with low pair on the turn"}
	if len(out) != len(want) || len(behind) != len(want) {
		t.Fatalf("got %+v", out)
	}
	for i, w := range want {
		if out[i].Text != w || out[i].Hands != len(behind[i]) {
			t.Errorf("hint %d is %+v, with %d hands", i+1, out[i], len(behind[i]))
		}
	}
	if x := out[1]; math.Abs(x.Net+120) > 1e-9 || math.Abs(x.Mean+4) > 1e-9 || math.Abs(x.SE2-2*math.Sqrt(1.0/29)) > 1e-9 || x.Street != 3 || x.Had != middlePair || x.Did != calledBet {
		t.Errorf("got %+v", x)
	}
	if b := behind[1]; b[0] != (Behind{1, 2, -5}) || b[29] != (Behind{1, 29, -3}) {
		t.Errorf("from %+v to %+v", b[0], b[29])
	}
}

// A hand that lost in two spots counts for the one that cost more.
func TestAHandCountsForOneHint(t *testing.T) {
	var h hints
	for i := range 45 {
		ds := []decision{{1, draw, calledBet, -2000 - int64(i%2)}}
		if i < 40 {
			ds = append(ds, decision{2, draw, calledBet, -900 - int64(i%2)})
		}
		h.add(1, i+1, ds)
	}
	fill(&h, 2, 29, spot{2, draw, calledBet}, -500, -501)
	if out, _ := h.worst(100); len(out) != 1 || out[0].Street != 1 || out[0].Hands != 45 {
		t.Errorf("got %+v", out)
	}
	h.add(3, 1, []decision{{2, draw, calledBet, -500}}) // 30 of its own now
	if out, _ := h.worst(100); len(out) != 2 || out[1].Hands != 30 {
		t.Errorf("got %+v", out)
	}
}

// A run is too short for a hint until one kind of decision came up often
// enough.
func TestTooFewForAHint(t *testing.T) {
	var h hints
	if !h.tooFew() {
		t.Error("no decision is enough")
	}
	fill(&h, 1, 29, spot{3, middlePair, calledBet}, -300, -500)
	fill(&h, 2, 29, spot{2, middlePair, calledBet}, -300, -500)
	if !h.tooFew() {
		t.Error("29 of each of two are enough")
	}
	fill(&h, 3, 1, spot{2, middlePair, calledBet}, -300, -500)
	if out, _ := h.worst(100); h.tooFew() || len(out) != 1 {
		t.Errorf("30 are too few, or %+v", out)
	}
}

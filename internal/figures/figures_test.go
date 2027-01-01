package figures

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// folded is a table of one hand: bot 0 raises before the flop from under the
// gun, all the others fold, and the big blind loses 100, the small one 50.
func folded() (*Table, [Seats]int, [][]int) {
	t := &Table{Format: Format}
	nets := [Seats]int64{150, -50, -100, 0, 0, 0}
	for i := range t.Bots {
		b := &t.Bots[i]
		b.Hands = 1
		end, did := 0, 0
		if i == 0 {
			end, did = 4, 1
			b.Style = Style{Chose: 1, Raised: 1}
		}
		b.Dealt[6].Hand(nets[i], 250)
		b.Did[0][did].Hand(nets[i], 250)
		b.Positions[i].Hand(nets[i], 250)
		b.Endings[end].Hand(nets[i], 250)
		b.Against = make([]Opponent, Seats)
		for j := range b.Against {
			if j == i {
				continue
			}
			o := &b.Against[j]
			o.Net.Hand(nets[j], 0)
			from := 0.
			if i == 0 {
				from = float64(-nets[j])
			} else if j == 0 {
				from = float64(nets[i])
			}
			o.From.Hand(from)
			if j == 0 {
				o.Style = Style{Chose: 1, Raised: 1}
			}
		}
	}
	return t, [Seats]int{1, 1, 1, 1, 1, 1}, [][]int{{150, -50, -100, 0, 0, 0}}
}

func TestRead(t *testing.T) {
	want, hands, nets := folded()
	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Read(raw, hands, nets)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("read %+v, not %+v", got, want)
	}
	for what, x := range map[string]struct {
		hands [Seats]int
		nets  [][]int
	}{
		"other chips":        {hands, [][]int{{151, -50, -101, 0, 0, 0}}},
		"a hand less":        {[Seats]int{1, 1, 0, 1, 1, 1}, nets},
		"more than there is": {[Seats]int{1, 1, 2, 1, 1, 1}, nets},
		"no hand at all":     {hands, nil},
		"five chairs":        {hands, [][]int{{150, -50, -100, 0, 0}}},
	} {
		if _, err := Read(raw, x.hands, x.nets); err == nil {
			t.Errorf("figures are taken with %s", what)
		}
	}
	for _, c := range [][2]string{
		{`"format":1`, `"format":2`}, {`"format":1`, `"format":1,"more":0`}, {`"hands":1`, `"hands":2`},
		{`"river":[[],[],[],[]]`, `"river":[[],[],[]]`}, {`"river":[[],[],[],[]]`, `"river":[[],[],[],[],[]]`},
		{`"river":[[],[],[],[]]`, `"river":[[1,2500000000],[],[],[]]`}, {`"river":[[],[],[],[]]`, `"river":[[1,5e300],[],[],[]]`}, {`"river":[[],[],[],[]]`, `"river":[[1,0.5],[],[],[]]`},
		{`[1,1,0,0,0,0]`, `[1,2,0,0,0,0]`}, {`[1,150,250,22500]`, `[1,150,250,2]`}, {`[1,150,250,22500]`, `[2,150,250,22500]`}, {`[1,-10000,100000000]`, `[1,-10000,100000001]`}, {`[1,-50,0,2500]`, `[]`},
		{`"folds":[]`, `"folds":[1,0,0,0]`}, {`"against":[`, `"against":[{},`},
	} {
		s := strings.Replace(string(raw), c[0], c[1], 1)
		if s == string(raw) {
			t.Fatalf("no %s in %s", c[0], raw)
		}
		if _, err := Read([]byte(s), hands, nets); err == nil {
			t.Errorf("%s in place of %s is taken", c[1], c[0])
		}
	}
	for _, s := range []string{"", "null", "[]", `"x"`, "{}", string(raw[:len(raw)-1]), strings.Repeat(" ", MaxBytes) + string(raw)} {
		if _, err := Read([]byte(s), hands, nets); err == nil {
			t.Errorf("%.20q is taken", s)
		}
	}
}

// Bots sit in other places from table to table: a session's figures are by bot.
func TestAdd(t *testing.T) {
	one, _, _ := folded()
	s := &Table{}
	s.Add(one, [Seats]int{0, 1, 2, 3, 4, 5})
	s.Add(one, [Seats]int{0, 2, 1, 3, 4, 5})
	if a := s.Bots[0]; a.Hands != 2 || a.All().Net != 300 || a.Against[1].From.Net != 150*PerChip || a.Against[2].Net.Net != -150 || a.Against[3].Net.N != 2 {
		t.Errorf("bot 0: %+v", a)
	}
	if b := s.Bots[1]; b.All() != (Sum{2, -150, 500, 12500}) || b.Against[0].From.Net != -150*PerChip || b.Against[1] != (Opponent{}) {
		t.Errorf("bot 1: %+v", b)
	}
	var b Bot
	b.Add(&one.Bots[0], []int{-1, 6, -1, -1, -1, -1})
	if len(b.Against) != 7 || b.Against[6].From.Net != 50*PerChip || b.Hands != 1 {
		t.Errorf("one opponent of it: %+v", b)
	}
}

// What the numbers of a table alone don't rule out.
func TestReadRefuses(t *testing.T) {
	for what, change := range map[string]func(*Table){
		"a call that won and lost chips":  func(t *Table) { t.Bots[0].River[0] = Judged{1, -5} },
		"a call that lost and won chips":  func(t *Table) { t.Bots[0].River[1] = Judged{1, 5} },
		"a fold that saved less than 0":   func(t *Table) { t.Bots[0].River[3] = Judged{1, -5} },
		"a fold that gave up less than 0": func(t *Table) { t.Bots[0].River[2] = Judged{1, 5} },
		"too many calls":                  func(t *Table) { t.Bots[0].River[0].N = 407 },
		"folds past the largest number": func(t *Table) {
			t.Bots[0].Against[1].Folds = Folds{It: 1 << 62, You: 1 << 62}
			t.Bots[1].Against[0].Folds = Folds{It: 1 << 62, You: 1 << 62}
		},
		"an opponent that won nothing": func(t *Table) { t.Bots[3].Against[2].Net = Sum{N: 1} },
		"two that never met": func(t *Table) {
			t.Bots[3].Against[4], t.Bots[4].Against[3] = Opponent{}, Opponent{}
		},
		"itself as an opponent": func(t *Table) { t.Bots[3].Against[3] = t.Bots[3].Against[4] },
		"another spread": func(t *Table) {
			b := &t.Bots[3]
			b.Dealt[6].Sq, b.Did[0][0].Sq, b.Positions[3].Sq, b.Endings[0].Sq = 9, 9, 9, 9
		},
	} {
		x, hands, nets := folded()
		change(x)
		if raw, err := json.Marshal(x); err != nil {
			t.Fatal(err)
		} else if _, err := Read(raw, hands, nets); err == nil {
			t.Errorf("%s is taken", what)
		}
	}
	// 21 calls of one river are not too many: minimum raises go on for long.
	x, hands, nets := folded()
	x.Bots[0].River[0] = Judged{21, 21 * 15000}
	raw, err := json.Marshal(x)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Read(raw, hands, nets); err != nil {
		t.Error(err)
	}
}

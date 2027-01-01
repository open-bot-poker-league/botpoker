package spots

import (
	"strings"
	"testing"
)

func TestHeld(t *testing.T) {
	for _, c := range []struct {
		hole, board string
		want        int
	}{
		{"Qh 9d", "9h 3d Qs", twoPair},
		{"Ah Ad", "Kc 7d 2s", overpair},
		{"Kh 5d", "Kc 7d 2s", topPair},
		{"7h 5d", "Kc 7d 2s", middlePair},
		{"2h 5d", "Kc 7d 2s", lowPair},
		{"Th Td", "Kc 7d 2s", middlePair},
		{"3h 3d", "Kc 7d 4s", lowPair},
		{"7h 7c", "Kc 7d 2s", twoPair},       // a set
		{"Ah 5h", "Kh 7h 2s", draw},          // to a flush
		{"9h 8d", "7c 6d 2s", draw},          // to a straight, at both ends
		{"Ah Kd", "Qc Jd 2s", nothing},       // at one
		{"Ah 2d", "3c 4d 9s", nothing},       // at one
		{"Ac 2d", "9h 8h 7h 6h", nothing},    // the board's own
		{"Ah 5d", "7c 7d 7s", nothing},       // the board's three
		{"7h 5d", "7c 7d 2s", twoPair},       // three of a kind
		{"4h 4d", "7c 7d 2s", middlePair},    // beside the board's pair
		{"Ah 2d", "3c 4d 5s", twoPair},       // a straight
		{"Kh 5d", "9c 9d 2s", nothing},       // the board's pair
		{"Qh 9d", "9h 3d Qs 3s 3h", twoPair}, // two pair, though a full house now
		{"2h 3d", "9c Tc Jd Qs Kh", nothing}, // the board's straight
		{"Ah 3d", "9c Tc Jd Qs Kh", twoPair}, // a better one
		{"Ah 5h", "Kh 7h 2s 9c 3d", nothing}, // a draw that missed
		{"9h 8d", "7c 6d 2s Kc", draw},       // on the turn
		{"8h 3d", "8c Jd 2s Kc", middlePair}, // between the king and the deuce
		{"Ah 2d", "9c 9d 9h 9s Kc", nothing}, // the board's four, whatever the kicker
		{"9h 2d", "9c 9d 9s Kc", twoPair},    // four of a kind
		{"As 2d", "Ks 9s 5s 3s Jh", twoPair}, // a flush with one card
		{"2d 3d", "Ks 9s 5s 7s Js", nothing}, // the board's flush
	} {
		hole, err := parseCards(c.hole)
		if err != nil {
			t.Fatal(err)
		}
		board, err := parseCards(c.board)
		if err != nil {
			t.Fatal(err)
		}
		if got := held(hole, board); got != c.want {
			t.Errorf("%s on %s: %q, not %q", c.hole, c.board, words.Held[got], words.Held[c.want])
		}
	}
}

func TestDealt(t *testing.T) {
	for want, holes := range []string{"Tc Td|Ac Ad", "9c 9d|2c 2d", "Ac Kd|Qd Ad", "Ac Jd|2c Ac", "Kc Qd|Tc Jc|Td Kc", "9c 8c|8h 6h|Kc 9d", "Kc 9c|7d 2c|9c 8d|9c 6c"} {
		for _, s := range strings.Split(holes, "|") {
			hole, err := parseCards(s)
			if err != nil {
				t.Fatal(err)
			}
			w := want
			if s == "Kc 9d" { // among the close ones to show that a suit is needed
				w = 6
			}
			if got := dealt(hole); got != w {
				t.Errorf("%s: %q, not %q", s, words.Dealt[got], words.Dealt[w])
			}
		}
	}
}

func TestBadCards(t *testing.T) {
	for _, s := range []string{"Ax", "10c", "Ac Kc Qc Jc Tc 9c"} {
		if got, err := parseCards(s); err == nil {
			t.Errorf("%q is %v", s, got)
		}
	}
	if got, err := parseCards(""); err != nil || len(got) != 0 {
		t.Errorf("no cards are %v, %v", got, err)
	}
}

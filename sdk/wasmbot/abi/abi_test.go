package abi

import (
	"bytes"
	"math/rand/v2"
	"reflect"
	"testing"

	"github.com/open-bot-poker-league/botpoker/sdk"
)

func TestStateRoundTrip(t *testing.T) {
	ring := sdk.State{
		Hand: 7, Seat: 2, Button: 5, Round: sdk.Turn, Hole: [2]sdk.Card{51, 0},
		Board: []sdk.Card{1, 2, 3, 4}, Pot: 900, Stack: 4600, InRound: 0,
		Seats: []sdk.SeatState{{Stack: 100, InRound: 0, Folded: true}, {Stack: 0, InRound: 300, Folded: false}, {Stack: 4600, InRound: 0, Folded: false}, {Stack: 20000, InRound: 100, Folded: false}, {Stack: 7, InRound: 0, Folded: true}, {Stack: 1, InRound: 0, Folded: false}},
		Legal: sdk.Legal{Fold: true, Call: 100, MinTo: 200, MaxTo: 4600},
		History: []sdk.Event{{Seat: 0, Round: sdk.Preflop, Kind: sdk.Raise, To: 300, Cost: 250},
			{Seat: 1, Round: sdk.Turn, Kind: sdk.Call, To: 300, Cost: 200}},
		BigBlind: 100, Rand: rand.New(rand.NewPCG(1, 2)),
	}
	headsUp := ring
	headsUp.Seat, headsUp.Button, headsUp.OppStack, headsUp.OppInRound = 1, 0, 4500, 100
	headsUp.Seats = []sdk.SeatState{{Stack: 4500, InRound: 100, Folded: false}, {Stack: 4600, InRound: 0, Folded: false}}
	for _, s := range []sdk.State{ring, headsUp} {
		b := make([]byte, BufferSize)
		n, err := EncodeState(b, s, 7, BaseLayout)
		if err != nil {
			t.Fatal(err)
		}
		got, gen, err := DecodeState(b[:n])
		if err != nil || gen != 7 {
			t.Fatal(gen, err)
		}
		s.Rand = nil
		if !reflect.DeepEqual(got, s) {
			t.Fatalf("round trip:\n got %+v\nwant %+v", got, s)
		}
		if _, _, err := DecodeState(b[:n-4]); err == nil {
			t.Fatal("a truncated state decoded")
		}
		if _, err := EncodeState(make([]byte, n-1), s, 7, BaseLayout); err == nil {
			t.Fatal("a state encoded into a buffer too small for it")
		}
	}
	bad := ring
	bad.Seat = 6
	if _, err := EncodeState(make([]byte, BufferSize), bad, 0, BaseLayout); err == nil {
		t.Fatal("seat 6 of 6 encoded")
	}
	bad.Seats = bad.Seats[:1]
	bad.Seat = 0
	if _, err := EncodeState(make([]byte, BufferSize), bad, 0, BaseLayout); err == nil {
		t.Fatal("a table of one seat encoded")
	}
}

func TestActionRoundTrip(t *testing.T) {
	for _, a := range []sdk.Action{{Kind: sdk.Fold}, {Kind: sdk.Raise, To: 5000}, {Kind: sdk.Kind(-3), To: -1}} {
		r := PackAction(a)
		if r&ErrBit != 0 && a.Kind >= 0 {
			t.Fatalf("%v packs with the error bit", a)
		}
		if got := UnpackAction(r); got != a {
			t.Fatalf("%v round-trips as %v", a, got)
		}
	}
	if r := PackError(12); r&ErrBit == 0 || ErrorLen(r) != 12 {
		t.Fatalf("PackError(12) = %x", r)
	}
}

// A State's ended hands come after its events, and a State with none is
// the one a host sent before them: a guest that reads no further than the
// events (one built before them) reads both alike.
func TestEndedRoundTrip(t *testing.T) {
	s := sdk.State{
		Hand: 9, Seat: 1, Button: 0, Round: sdk.Preflop, Hole: [2]sdk.Card{12, 13},
		Seats:    []sdk.SeatState{{Stack: 9900}, {Stack: 9800, InRound: 100}, {Stack: 5}},
		Legal:    sdk.Legal{Check: true, MinTo: 200, MaxTo: 9900},
		History:  []sdk.Event{{Seat: 0, Kind: sdk.Call, To: 100, Cost: 50}},
		BigBlind: 100,
	}
	plain := make([]byte, BufferSize)
	n0, err := EncodeState(plain, s, 3, BaseLayout)
	if err != nil {
		t.Fatal(err)
	}
	s.Ended = []sdk.HandEnd{
		{Hand: 7, Button: 1, Hole: [2]sdk.Card{0, 1}, Board: []sdk.Card{}, History: []sdk.Event{{Seat: 2, Kind: sdk.Fold}, {Seat: 0, Kind: sdk.Fold}},
			Seats: []sdk.SeatEnd{{}, {Won: 150}, {}}},
		{Hand: 8, Button: 2, Hole: [2]sdk.Card{50, 51}, Board: []sdk.Card{2, 3, 4, 5, 6},
			History: []sdk.Event{{Seat: 0, Kind: sdk.Raise, To: 300, Cost: 300}, {Seat: 1, Kind: sdk.Fold}, {Seat: 2, Kind: sdk.Call, To: 300, Cost: 250}, {Seat: 0, Round: sdk.River, Kind: sdk.Check}, {Seat: 2, Round: sdk.River, Kind: sdk.Check}},
			Seats:   []sdk.SeatEnd{{Shown: true, Cards: [2]sdk.Card{40, 41}, Won: 700}, {}, {Shown: true, Cards: [2]sdk.Card{7, 8}}}},
	}
	b := make([]byte, BufferSize)
	n, err := EncodeState(b, s, 3, BaseLayout)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b[:n0], plain[:n0]) || n <= n0 {
		t.Fatal("the ended hands changed the words before them")
	}
	got, gen, err := DecodeState(b[:n])
	if err != nil || gen != 3 {
		t.Fatal(gen, err)
	}
	if !reflect.DeepEqual(got.Ended, s.Ended) {
		t.Fatalf("round trip:\n got %+v\nwant %+v", got.Ended, s.Ended)
	}
	if old, _, err := DecodeState(b[:n0]); err != nil || old.Ended != nil {
		t.Fatalf("the State without its ended hands: %v, %d hands", err, len(old.Ended))
	}
	for cut := n0 + 4; cut < n; cut += 4 {
		if _, _, err := DecodeState(b[:cut]); err == nil {
			t.Fatalf("a State cut at byte %d of %d decoded", cut, n)
		}
	}
	if _, _, err := DecodeState(append(b[:n:n], 0, 0, 0, 0)); err == nil {
		t.Fatal("a State with a word left over decoded")
	}

	// A buffer too small for every ended hand holds the latest.
	small := make([]byte, n-1)
	m, err := EncodeState(small, s, 3, BaseLayout)
	if err != nil {
		t.Fatal(err)
	}
	if got, _, err := DecodeState(small[:m]); err != nil || len(got.Ended) != 1 || got.Ended[0].Hand != 8 {
		t.Fatalf("in %d bytes: %v, %+v", n-1, err, got.Ended)
	}
	if m, err := EncodeState(make([]byte, n0), s, 3, BaseLayout); err != nil || m != n0 {
		t.Fatalf("with room for none: %d bytes, %v", m, err)
	}
}

// From FuelLayout on, the count of ended hands is sent even when it is 0,
// and the Fuel follows the ended hands. The words before them are
// BaseLayout's, and a reader leaves alone the words a later layout adds.
func TestFuelLayout(t *testing.T) {
	s := sdk.State{
		Hand: 3, Seat: 0, Button: 1, Round: sdk.Flop, Hole: [2]sdk.Card{12, 13}, Board: []sdk.Card{1, 2, 3},
		Seats:    []sdk.SeatState{{Stack: 9900}, {Stack: 9800, InRound: 100}, {Stack: 5}},
		Legal:    sdk.Legal{Check: true, MinTo: 100, MaxTo: 9900},
		History:  []sdk.Event{{Seat: 1, Round: sdk.Flop, Kind: sdk.Raise, To: 100, Cost: 100}},
		BigBlind: 100, Stack: 9900,
		Fuel: sdk.Fuel{Bank: 5_100_000_017, Decision: 1_000_000_000},
	}
	withEnded := s
	withEnded.Ended = []sdk.HandEnd{
		{Hand: 1, Button: 0, Hole: [2]sdk.Card{0, 1}, Board: []sdk.Card{}, History: []sdk.Event{{Seat: 2, Kind: sdk.Fold}, {Seat: 0, Kind: sdk.Fold}},
			Seats: []sdk.SeatEnd{{}, {Won: 150}, {}}},
		{Hand: 2, Button: 2, Hole: [2]sdk.Card{50, 51}, Board: []sdk.Card{2, 3, 4, 5, 6},
			History: []sdk.Event{{Seat: 0, Kind: sdk.Raise, To: 300, Cost: 300}, {Seat: 2, Kind: sdk.Call, To: 300, Cost: 250}},
			Seats:   []sdk.SeatEnd{{Shown: true, Cards: [2]sdk.Card{40, 41}, Won: 700}, {}, {Shown: true, Cards: [2]sdk.Card{7, 8}}}},
	}
	events := 4 * (head + 3*3 + 5*1)
	for _, s := range []sdk.State{s, withEnded} {
		base := make([]byte, BufferSize)
		n0, err := EncodeState(base, s, 9, BaseLayout)
		if err != nil {
			t.Fatal(err)
		}
		b := make([]byte, BufferSize)
		n, err := EncodeState(b, s, 9, FuelLayout)
		if err != nil {
			t.Fatal(err)
		}
		if n0 == events && n != events+4+4*fuelWords || n0 > events && n != n0+4*fuelWords || !bytes.Equal(b[:n0], base[:n0]) {
			t.Fatalf("%d ended hands: %d bytes, %d in BaseLayout, or other words before the fuel", len(s.Ended), n, n0)
		}
		got, gen, err := DecodeState(b[:n])
		want := s
		if err != nil || gen != 9 || !reflect.DeepEqual(got, want) {
			t.Fatalf("%d ended hands, round trip: %v\n got %+v\nwant %+v", len(s.Ended), err, got, want)
		}
		if old, _, err := DecodeState(base[:n0]); err != nil || old.Fuel != (sdk.Fuel{}) {
			t.Fatalf("BaseLayout: %v, fuel %+v", err, old.Fuel)
		}
		later := append(b[:n:n], make([]byte, 4*chairWords*len(s.Seats))...) // ChairsLayout's fingerprints, all none
		later = append(later, 1, 0, 0, 0, 2, 0, 0, 0)                        // as a later layout might add
		if got, _, err := DecodeState(later); err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%d ended hands, with no fingerprints and two words after them: %v, %+v", len(s.Ended), err, got)
		}
		for cut := events + 4; cut < n; cut += 4 {
			if cut == n0 {
				continue // the State without its fuel: BaseLayout's, read as such above
			}
			if _, _, err := DecodeState(b[:cut]); err == nil {
				t.Fatalf("%d ended hands: a State cut at byte %d of %d decoded", len(s.Ended), cut, n)
			}
		}
	}

	// A buffer too small for every ended hand keeps the fuel and the latest hand.
	n, _ := EncodeState(make([]byte, BufferSize), withEnded, 9, FuelLayout)
	small := make([]byte, n-1)
	m, err := EncodeState(small, withEnded, 9, FuelLayout)
	if err != nil {
		t.Fatal(err)
	}
	if got, _, err := DecodeState(small[:m]); err != nil || len(got.Ended) != 1 || got.Ended[0].Hand != 2 || got.Fuel != withEnded.Fuel {
		t.Fatalf("in %d bytes: %v, %d hands, fuel %+v", n-1, err, len(got.Ended), got.Fuel)
	}
	for _, layout := range []int{0, 1, StateLayout + 1} {
		if _, err := EncodeState(make([]byte, BufferSize), s, 9, layout); err == nil {
			t.Fatalf("layout %d encoded", layout)
		}
	}
}

func TestLayout(t *testing.T) {
	for asked, want := range map[int32]int{-1 << 31: BaseLayout, -1: BaseLayout, 0: BaseLayout, 1: BaseLayout, 2: BaseLayout, 3: FuelLayout, 4: ChairsLayout, 5: StateLayout, 99: StateLayout, 1<<31 - 1: StateLayout} {
		if got := Layout(asked); got != want {
			t.Errorf("Layout(%d) = %d, want %d", asked, got, want)
		}
	}
}

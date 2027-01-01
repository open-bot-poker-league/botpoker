package abi

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"reflect"
	"testing"

	"github.com/open-bot-poker-league/botpoker/sdk"
)

// The chairs' fingerprints came in a layout of their own, so a guest that
// asks for an earlier one, as every published one does, is sent the bytes
// it was sent before there were fingerprints, and plays the same game. The
// writer and reader below are this package's as they were just before the
// fingerprints (sdk 0.3.6), copied verbatim but for their names.
func TestEarlierLayoutsAreAsBeforeTheFingerprints(t *testing.T) {
	if head != 22 || maxSeats != 9 || fuelWords != 4 || endHead != 12 {
		t.Fatal("the copies below use head, maxSeats, fuelWords and endHead: copy the values they had (22, 9, 4 and 12) into them")
	}
	r := rand.New(rand.NewPCG(693, 1))
	for i := range 3000 {
		s := randomState(r)
		size := BufferSize
		if i%3 == 0 {
			size = 4 * (head + 3*len(s.Seats) + 5*len(s.History) + fuelWords + r.IntN(200)) // too small for some ended hands
		}
		for _, layout := range []int{BaseLayout, FuelLayout} {
			was, now := make([]byte, size), make([]byte, size)
			n0, err0 := encodeStateAtC74519a(was, s, uint32(i), layout)
			n, err := EncodeState(now, s, uint32(i), layout)
			if n != n0 || (err == nil) != (err0 == nil) || !bytes.Equal(was, now) {
				t.Fatalf("state %d, layout %d: %d bytes (%v), and before the fingerprints %d bytes (%v), or other bytes", i, layout, n, err, n0, err0)
			}
		}
		// A reader from before them leaves the fingerprints alone, as it
		// would any later layout's words, and reads the rest.
		b := make([]byte, size)
		n, err := EncodeState(b, s, uint32(i), ChairsLayout)
		if err != nil {
			continue // too small for its fingerprints and fuel: refused, as above for the fuel
		}
		got, gen, err := decodeStateAtC74519a(b[:n])
		if err != nil || gen != uint32(i) {
			t.Fatalf("state %d: the reader from before the fingerprints: %v", i, err)
		}
		want, _, err := DecodeState(b[:n])
		if err != nil {
			t.Fatalf("state %d: %v", i, err)
		}
		for j := range want.Seats {
			want.Seats[j].Fingerprint = ""
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("state %d: the reader from before the fingerprints reads\n%+v\nwant\n%+v", i, got, want)
		}
	}
}

// From ChairsLayout on, each chair's fingerprint follows the fuel, and ""
// is eight zero words.
func TestChairsLayout(t *testing.T) {
	fp := func(c byte) string { return string(bytes.Repeat([]byte{c}, 64)) }
	s := sdk.State{
		Hand: 3, Seat: 1, Button: 0, Round: sdk.Preflop, Hole: [2]sdk.Card{12, 13}, Board: []sdk.Card{},
		Seats:    []sdk.SeatState{{Stack: 9900, Fingerprint: fp('a')}, {Stack: 9800, InRound: 100, Fingerprint: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}, {Stack: 5}},
		Legal:    sdk.Legal{Check: true, MinTo: 200, MaxTo: 9900},
		History:  []sdk.Event{},
		BigBlind: 100, Stack: 9800, InRound: 100,
		Fuel: sdk.Fuel{Bank: 7, Decision: 5},
	}
	fuel := make([]byte, BufferSize)
	n0, err := EncodeState(fuel, s, 9, FuelLayout)
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, BufferSize)
	n, err := EncodeState(b, s, 9, ChairsLayout)
	if err != nil {
		t.Fatal(err)
	}
	if n != n0+4*chairWords*3 || !bytes.Equal(b[:n0], fuel[:n0]) {
		t.Fatalf("%d bytes, %d in FuelLayout, or other words before the fingerprints", n, n0)
	}
	chairs := b[n0:n]
	if !bytes.Equal(chairs[:32], bytes.Repeat([]byte{0xaa}, 32)) || chairs[32] != 0x01 || chairs[33] != 0x23 || chairs[63] != 0xef || !bytes.Equal(chairs[64:], make([]byte, 32)) {
		t.Fatalf("the fingerprints as sent: %x", chairs)
	}
	got, gen, err := DecodeState(b[:n])
	if err != nil || gen != 9 || !reflect.DeepEqual(got, s) {
		t.Fatalf("round trip: %v\n got %+v\nwant %+v", err, got, s)
	}
	later := append(b[:n:n], 1, 0, 0, 0)
	if got, _, err := DecodeState(later); err != nil || !reflect.DeepEqual(got, s) {
		t.Fatalf("with a word after the fingerprints: %v, %+v", err, got)
	}
	for cut := n0 + 4; cut < n; cut += 4 {
		if _, _, err := DecodeState(b[:cut]); err == nil {
			t.Fatalf("a State cut at byte %d of %d decoded", cut, n)
		}
	}
	for _, bad := range []string{fp('A'), fp('g'), fp('a')[1:], fp('a') + "a", fp('0')} {
		x := s
		x.Seats = append([]sdk.SeatState(nil), s.Seats...)
		x.Seats[2].Fingerprint = bad
		if _, err := EncodeState(make([]byte, BufferSize), x, 9, ChairsLayout); err == nil {
			t.Errorf("fingerprint %q encoded", bad)
		}
		if _, err := EncodeState(make([]byte, BufferSize), x, 9, FuelLayout); err != nil {
			t.Errorf("fingerprint %q in FuelLayout, which sends none: %v", bad, err)
		}
	}
	if _, err := EncodeState(make([]byte, n-1), s, 9, ChairsLayout); err == nil {
		t.Fatal("a State one byte too big for the buffer encoded")
	}
}

// What follows is copied verbatim but for the names.

const (
	stateLayoutAtC74519a = FuelLayout
	endHeadAtC74519a     = 12
)

func encodeStateAtC74519a(b []byte, s sdk.State, randGen uint32, layout int) (int, error) {
	if layout < BaseLayout || layout > stateLayoutAtC74519a {
		return 0, fmt.Errorf("abi: State layout %d; this package writes %d to %d", layout, BaseLayout, stateLayoutAtC74519a)
	}
	n := 4 * (head + 3*len(s.Seats) + 5*len(s.History))
	if layout >= FuelLayout {
		n += 4 * fuelWords
	}
	ended := s.Ended
	for len(ended) > 0 && n+4*endedWordsAtC74519a(ended) > len(b) {
		ended = ended[1:] // the oldest go first; only a hand of thousands of moves needs it
	}
	count := len(ended) > 0 || layout >= FuelLayout
	if count {
		n += 4 * endedWordsAtC74519a(ended)
	}
	switch {
	case n > len(b):
		return 0, fmt.Errorf("abi: a state of %d bytes does not fit %d", n, len(b))
	case len(s.Board) > 5:
		return 0, fmt.Errorf("abi: a board of %d cards", len(s.Board))
	case len(s.Seats) < 2 || len(s.Seats) > maxSeats || s.Seat < 0 || s.Seat >= len(s.Seats):
		return 0, fmt.Errorf("abi: seat %d of %d", s.Seat, len(s.Seats))
	}
	var board [5]int32
	for i, c := range s.Board {
		board[i] = int32(c)
	}
	w := make([]int32, 0, n/4)
	w = append(w, int32(s.Hand), int32(s.Seat), int32(s.Round), int32(s.Hole[0]), int32(s.Hole[1]), int32(len(s.Board)))
	w = append(w, board[:]...)
	w = append(w, int32(s.Pot), bool32AtC74519a(s.Legal.Fold), bool32AtC74519a(s.Legal.Check), int32(s.Legal.Call), int32(s.Legal.MinTo), int32(s.Legal.MaxTo),
		int32(s.BigBlind), int32(s.Button), int32(len(s.Seats)), int32(len(s.History)), int32(randGen))
	for _, x := range s.Seats {
		w = append(w, int32(x.Stack), int32(x.InRound), bool32AtC74519a(x.Folded))
	}
	w = appendEventsAtC74519a(w, s.History)
	if count {
		w = append(w, int32(len(ended)))
		for _, h := range ended {
			if len(h.Board) > 5 || len(h.Seats) < 2 || len(h.Seats) > maxSeats {
				return 0, fmt.Errorf("abi: hand %d ended with a board of %d cards and %d seats", h.Hand, len(h.Board), len(h.Seats))
			}
			var board [5]int32
			for i, c := range h.Board {
				board[i] = int32(c)
			}
			w = append(w, int32(h.Hand), int32(h.Button), int32(h.Hole[0]), int32(h.Hole[1]), int32(len(h.Board)))
			w = append(w, board[:]...)
			w = append(w, int32(len(h.Seats)), int32(len(h.History)))
			for _, x := range h.Seats {
				w = append(w, bool32AtC74519a(x.Shown), int32(x.Cards[0]), int32(x.Cards[1]), int32(x.Won))
			}
			w = appendEventsAtC74519a(w, h.History)
		}
	}
	if layout >= FuelLayout {
		w = appendInt64AtC74519a(w, s.Fuel.Bank)
		w = appendInt64AtC74519a(w, s.Fuel.Decision)
	}
	for i, x := range w {
		binary.LittleEndian.PutUint32(b[4*i:], uint32(x))
	}
	return n, nil
}
func decodeStateAtC74519a(b []byte) (s sdk.State, randGen uint32, err error) {
	if len(b) < 4*head {
		return s, 0, fmt.Errorf("abi: a short state (%d bytes)", len(b))
	}
	at := func(i int) int { return int(int32(binary.LittleEndian.Uint32(b[4*i:]))) }
	s.Hand, s.Seat, s.Round = at(0), at(1), sdk.Round(at(2))
	s.Hole = [2]sdk.Card{sdk.Card(at(3)), sdk.Card(at(4))}
	nb := at(5)
	if nb < 0 || nb > 5 {
		return s, 0, fmt.Errorf("abi: a board of %d cards", nb)
	}
	s.Board = make([]sdk.Card, nb)
	for i := range nb {
		s.Board[i] = sdk.Card(at(6 + i))
	}
	s.Pot = at(11)
	s.Legal = sdk.Legal{Fold: at(12) != 0, Check: at(13) != 0, Call: at(14), MinTo: at(15), MaxTo: at(16)}
	s.BigBlind, s.Button = at(17), at(18)
	ns, nh, randGen := at(19), at(20), uint32(at(21))
	if ns < 2 || ns > maxSeats || s.Seat < 0 || s.Seat >= ns || nh < 0 || 4*(head+3*ns+5*nh) > len(b) {
		return s, 0, fmt.Errorf("abi: seat %d of %d and %d events in %d bytes", s.Seat, ns, nh, len(b))
	}
	s.Seats = make([]sdk.SeatState, ns)
	for i := range ns {
		o := head + 3*i
		s.Seats[i] = sdk.SeatState{Stack: at(o), InRound: at(o + 1), Folded: at(o+2) != 0}
	}
	s.Stack, s.InRound = s.Seats[s.Seat].Stack, s.Seats[s.Seat].InRound
	if ns == 2 {
		s.OppStack, s.OppInRound = s.Seats[1-s.Seat].Stack, s.Seats[1-s.Seat].InRound
	}
	o := head + 3*ns
	s.History, o = eventsAtC74519a(at, o, nh), o+5*nh
	if 4*o == len(b) {
		return s, randGen, nil // BaseLayout with no ended hands, or a host from before them
	}
	words := len(b) / 4
	bad := func(what string) (sdk.State, uint32, error) {
		return s, 0, fmt.Errorf("abi: the ended hands: %s in %d bytes", what, len(b))
	}
	if len(b)%4 != 0 {
		return bad("a part word")
	}
	m := at(o)
	o++
	if m < 0 || m > words {
		return bad(fmt.Sprintf("%d hands", m))
	}
	if m > 0 {
		s.Ended = make([]sdk.HandEnd, m)
	}
	for i := range m {
		if o+endHeadAtC74519a > words {
			return bad("a short hand")
		}
		h := sdk.HandEnd{Hand: at(o), Button: at(o + 1), Hole: [2]sdk.Card{sdk.Card(at(o + 2)), sdk.Card(at(o + 3))}}
		nb, hs, he := at(o+4), at(o+10), at(o+11)
		if nb < 0 || nb > 5 || hs < 2 || hs > maxSeats || he < 0 || o+endHeadAtC74519a+4*hs+5*he > words {
			return bad(fmt.Sprintf("hand %d of %d board cards, %d seats and %d events", h.Hand, nb, hs, he))
		}
		h.Board = make([]sdk.Card, nb)
		for j := range nb {
			h.Board[j] = sdk.Card(at(o + 5 + j))
		}
		o += endHeadAtC74519a
		h.Seats = make([]sdk.SeatEnd, hs)
		for j := range hs {
			h.Seats[j] = sdk.SeatEnd{Shown: at(o) != 0, Cards: [2]sdk.Card{sdk.Card(at(o + 1)), sdk.Card(at(o + 2))}, Won: at(o + 3)}
			o += 4
		}
		h.History, o = eventsAtC74519a(at, o, he), o+5*he
		s.Ended[i] = h
	}
	// Then FuelLayout's fuel, and then whatever later layouts add, which
	// this package does not know and leaves alone: a guest sent a later
	// layout than it asked for reads what it knows of it.
	switch rest := words - o; {
	case rest == 0 && m == 0:
		return bad("0 hands and no fuel") // a count of 0 is sent only with the fuel
	case rest == 0:
	case rest < fuelWords:
		return s, 0, fmt.Errorf("abi: the fuel: %d words of %d in %d bytes", rest, fuelWords, len(b))
	default:
		u := func(i int) uint64 { return uint64(binary.LittleEndian.Uint32(b[4*i:])) }
		s.Fuel = sdk.Fuel{Bank: int64(u(o) | u(o+1)<<32), Decision: int64(u(o+2) | u(o+3)<<32)}
	}
	return s, randGen, nil
}
func endedWordsAtC74519a(hs []sdk.HandEnd) int {
	n := 1
	for _, h := range hs {
		n += endHeadAtC74519a + 4*len(h.Seats) + 5*len(h.History)
	}
	return n
}
func appendInt64AtC74519a(w []int32, x int64) []int32 {
	return append(w, int32(uint32(x)), int32(uint32(uint64(x)>>32)))
}
func appendEventsAtC74519a(w []int32, es []sdk.Event) []int32 {
	for _, e := range es {
		w = append(w, int32(e.Seat), int32(e.Round), int32(e.Kind), int32(e.To), int32(e.Cost))
	}
	return w
}
func eventsAtC74519a(at func(int) int, o, n int) []sdk.Event {
	es := make([]sdk.Event, n)
	for i := range n {
		p := o + 5*i
		es[i] = sdk.Event{Seat: at(p), Round: sdk.Round(at(p + 1)), Kind: sdk.Kind(at(p + 2)), To: at(p + 3), Cost: at(p + 4)}
	}
	return es
}
func bool32AtC74519a(b bool) int32 {
	if b {
		return 1
	}
	return 0
}

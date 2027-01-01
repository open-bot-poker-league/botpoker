package abi

import (
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"reflect"
	"testing"

	"github.com/open-bot-poker-league/botpoker/sdk"
)

// A guest that does not ask for a State layout is sent BaseLayout, which
// is the State a host sent before there were layouts, byte for byte, and
// every reader of it reads it as before. The readers and the writer below
// are this package's as they were before the layouts, copied verbatim but
// for their names: the writer and the strict reader from when the ended
// hands came (every guest built since has that reader, which refuses a
// word it does not expect), and the lenient reader of sdk 0.2.0 as first
// tagged, which reads no further than the events. The Python
// sdk.py reads the same bytes: pybot.wasm asks for no layout, and the
// Perch tests check the State it reads word for word.
func TestOldReadersReadBaseLayout(t *testing.T) {
	if head != 22 || maxSeats != 9 {
		t.Fatal("the old readers below use head and maxSeats: copy the values they had (22 and 9) into them")
	}
	r := rand.New(rand.NewPCG(715, 1))
	for i := range 3000 {
		s := randomState(r)
		size := BufferSize
		if i%3 == 0 {
			size = 4 * (head + 3*len(s.Seats) + 5*len(s.History) + r.IntN(200)) // too small for some ended hands
		}
		was, now := make([]byte, size), make([]byte, size)
		n0, err0 := encodeStateAt1b7fb52(was, s, uint32(i))
		n, err := EncodeState(now, s, uint32(i), BaseLayout)
		if n != n0 || (err == nil) != (err0 == nil) || string(was) != string(now) {
			t.Fatalf("state %d: %d bytes (%v), and before the layouts %d bytes (%v), or other bytes", i, n, err, n0, err0)
		}
		if err != nil {
			continue
		}
		strict, gen0, err0 := decodeStateAt1b7fb52(now[:n])
		if err0 != nil || gen0 != uint32(i) {
			t.Fatalf("state %d: the strict reader: %v", i, err0)
		}
		got, gen, err := DecodeState(now[:n])
		if err != nil || gen != uint32(i) || !reflect.DeepEqual(got, strict) {
			t.Fatalf("state %d: this package reads\n%+v (%v)\nthe strict reader\n%+v", i, got, err, strict)
		}
		lenient, gen1, err1 := decodeStateAtDe8ba12(now[:n])
		strict.Ended = nil
		if err1 != nil || gen1 != uint32(i) || !reflect.DeepEqual(lenient, strict) {
			t.Fatalf("state %d: the lenient reader reads\n%+v (%v)\nthe strict one, but for the ended hands\n%+v", i, lenient, err1, strict)
		}
		want := s
		want.Rand, want.Fuel, want.Ended = nil, sdk.Fuel{}, nil
		want.Seats = append([]sdk.SeatState(nil), s.Seats...)
		for j := range want.Seats {
			want.Seats[j].Fingerprint = ""
		}
		if !reflect.DeepEqual(lenient, want) {
			t.Fatalf("state %d: read as\n%+v\nwant\n%+v", i, lenient, want)
		}
	}
}

// randomState is a State with every field set, its Fuel and most seats'
// fingerprints too, and up to four ended hands.
func randomState(r *rand.Rand) sdk.State {
	card := func() sdk.Card { return sdk.Card(r.IntN(52)) }
	board := func() []sdk.Card {
		b := make([]sdk.Card, []int{0, 3, 4, 5}[r.IntN(4)])
		for i := range b {
			b[i] = card()
		}
		return b
	}
	moves := func(n int, seats int) []sdk.Event {
		es := make([]sdk.Event, n)
		for i := range es {
			es[i] = sdk.Event{Seat: r.IntN(seats), Round: sdk.Round(r.IntN(4)), Kind: sdk.Kind(r.IntN(4)), To: r.IntN(20000), Cost: r.IntN(20000)}
		}
		return es
	}
	ns := 2 + r.IntN(8)
	s := sdk.State{
		Hand: 1 + r.IntN(5000), Seat: r.IntN(ns), Button: r.IntN(ns), Round: sdk.Round(r.IntN(4)),
		Hole: [2]sdk.Card{card(), card()}, Board: board(), Pot: r.IntN(100000), BigBlind: 1 + r.IntN(1000),
		Legal:   sdk.Legal{Fold: r.IntN(2) == 0, Check: r.IntN(2) == 0, Call: r.IntN(5000), MinTo: r.IntN(5000), MaxTo: r.IntN(50000)},
		History: moves(r.IntN(30), ns),
		Fuel:    sdk.Fuel{Bank: r.Int64(), Decision: r.Int64N(1 << 40)},
		Rand:    r,
	}
	s.Seats = make([]sdk.SeatState, ns)
	for i := range s.Seats {
		s.Seats[i] = sdk.SeatState{Stack: r.IntN(40000), InRound: r.IntN(5000), Folded: r.IntN(3) == 0}
		if r.IntN(4) != 0 {
			s.Seats[i].Fingerprint = fmt.Sprintf("%016x%016x%016x%016x", r.Uint64(), r.Uint64(), r.Uint64(), r.Uint64())
		}
	}
	s.Stack, s.InRound = s.Seats[s.Seat].Stack, s.Seats[s.Seat].InRound
	if ns == 2 {
		s.OppStack, s.OppInRound = s.Seats[1-s.Seat].Stack, s.Seats[1-s.Seat].InRound
	}
	for range r.IntN(5) {
		hs := 2 + r.IntN(8)
		h := sdk.HandEnd{Hand: r.IntN(5000), Button: r.IntN(hs), Hole: [2]sdk.Card{card(), card()}, Board: board(), History: moves(r.IntN(40), hs)}
		h.Seats = make([]sdk.SeatEnd, hs)
		for j := range h.Seats {
			if r.IntN(3) == 0 {
				h.Seats[j] = sdk.SeatEnd{Shown: true, Cards: [2]sdk.Card{card(), card()}}
			}
			h.Seats[j].Won = r.IntN(30000)
		}
		s.Ended = append(s.Ended, h)
	}
	return s
}

// What follows is copied verbatim but for the names.

func encodeStateAt1b7fb52(b []byte, s sdk.State, randGen uint32) (int, error) {
	n := 4 * (head + 3*len(s.Seats) + 5*len(s.History))
	ended := s.Ended
	for len(ended) > 0 && n+4*endedWordsAt1b7fb52(ended) > len(b) {
		ended = ended[1:] // the oldest go first; only a hand of thousands of moves needs it
	}
	if len(ended) > 0 {
		n += 4 * endedWordsAt1b7fb52(ended)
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
	w = append(w, int32(s.Pot), bool32At1b7fb52(s.Legal.Fold), bool32At1b7fb52(s.Legal.Check), int32(s.Legal.Call), int32(s.Legal.MinTo), int32(s.Legal.MaxTo),
		int32(s.BigBlind), int32(s.Button), int32(len(s.Seats)), int32(len(s.History)), int32(randGen))
	for _, x := range s.Seats {
		w = append(w, int32(x.Stack), int32(x.InRound), bool32At1b7fb52(x.Folded))
	}
	w = appendEventsAt1b7fb52(w, s.History)
	if len(ended) > 0 {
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
				w = append(w, bool32At1b7fb52(x.Shown), int32(x.Cards[0]), int32(x.Cards[1]), int32(x.Won))
			}
			w = appendEventsAt1b7fb52(w, h.History)
		}
	}
	for i, x := range w {
		binary.LittleEndian.PutUint32(b[4*i:], uint32(x))
	}
	return n, nil
}

func decodeStateAt1b7fb52(b []byte) (s sdk.State, randGen uint32, err error) {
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
	s.History, o = eventsAt1b7fb52(at, o, nh), o+5*nh
	if 4*o == len(b) {
		return s, randGen, nil // a host from before the ended hands, or none to send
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
	if m < 1 || m > words {
		return bad(fmt.Sprintf("%d hands", m))
	}
	s.Ended = make([]sdk.HandEnd, m)
	for i := range m {
		if o+endHeadAt1b7fb52 > words {
			return bad("a short hand")
		}
		h := sdk.HandEnd{Hand: at(o), Button: at(o + 1), Hole: [2]sdk.Card{sdk.Card(at(o + 2)), sdk.Card(at(o + 3))}}
		nb, hs, he := at(o+4), at(o+10), at(o+11)
		if nb < 0 || nb > 5 || hs < 2 || hs > maxSeats || he < 0 || o+endHeadAt1b7fb52+4*hs+5*he > words {
			return bad(fmt.Sprintf("hand %d of %d board cards, %d seats and %d events", h.Hand, nb, hs, he))
		}
		h.Board = make([]sdk.Card, nb)
		for j := range nb {
			h.Board[j] = sdk.Card(at(o + 5 + j))
		}
		o += endHeadAt1b7fb52
		h.Seats = make([]sdk.SeatEnd, hs)
		for j := range hs {
			h.Seats[j] = sdk.SeatEnd{Shown: at(o) != 0, Cards: [2]sdk.Card{sdk.Card(at(o + 1)), sdk.Card(at(o + 2))}, Won: at(o + 3)}
			o += 4
		}
		h.History, o = eventsAt1b7fb52(at, o, he), o+5*he
		s.Ended[i] = h
	}
	if o != words {
		return bad(fmt.Sprintf("%d words left over", words-o))
	}
	return s, randGen, nil
}

func endedWordsAt1b7fb52(hs []sdk.HandEnd) int {
	n := 1
	for _, h := range hs {
		n += endHeadAt1b7fb52 + 4*len(h.Seats) + 5*len(h.History)
	}
	return n
}

func appendEventsAt1b7fb52(w []int32, es []sdk.Event) []int32 {
	for _, e := range es {
		w = append(w, int32(e.Seat), int32(e.Round), int32(e.Kind), int32(e.To), int32(e.Cost))
	}
	return w
}

func eventsAt1b7fb52(at func(int) int, o, n int) []sdk.Event {
	es := make([]sdk.Event, n)
	for i := range n {
		p := o + 5*i
		es[i] = sdk.Event{Seat: at(p), Round: sdk.Round(at(p + 1)), Kind: sdk.Kind(at(p + 2)), To: at(p + 3), Cost: at(p + 4)}
	}
	return es
}

func bool32At1b7fb52(b bool) int32 {
	if b {
		return 1
	}
	return 0
}

const endHeadAt1b7fb52 = 12

func decodeStateAtDe8ba12(b []byte) (s sdk.State, randGen uint32, err error) {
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
	s.History = make([]sdk.Event, nh)
	for i := range nh {
		o := head + 3*ns + 5*i
		s.History[i] = sdk.Event{Seat: at(o), Round: sdk.Round(at(o + 1)), Kind: sdk.Kind(at(o + 2)), To: at(o + 3), Cost: at(o + 4)}
	}
	return s, randGen, nil
}

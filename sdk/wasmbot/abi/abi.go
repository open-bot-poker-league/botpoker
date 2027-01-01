// Package abi is the wire format between the host and a bot
// compiled to WebAssembly: what the wasmbot package speaks on the guest
// side and the arena package on the host side. A bot written in Go never
// needs it (wasmbot does it all); it is the spec for a guest in another
// language.
//
// A guest is a WASI preview 1 reactor module (it exports _initialize, and
// its memory as "memory") with these exports:
//
//	bot_abi() -> i32          the ABI version: Version
//	bot_buffer() -> i32       address of the guest's exchange buffer, BufferSize bytes
//	bot_start() -> i64        build the bot
//	bot_act(n i32) -> i64     the State is the first n bytes of the buffer; return the Action
//
// and may export
//
//	bot_state_layout() -> i32 the highest State layout it reads (StateLayout)
//
// bot_start and bot_act return a Reply: 0 / an Action packed by
// PackAction, or, with ErrBit set, an error whose message is in the
// buffer, its length the low 32 bits.
//
// A State is a run of little-endian int32 words (EncodeState). Its Rand is
// the host's: during bot_act the guest may call the one import besides
// WASI,
//
//	bot.rand(dst i32, n i32) -> i32   write the next n uint64 of State.Rand's source at dst; 0 if done
//
// so that a wasm bot draws exactly the numbers its native self would. A
// guest may draw ahead and keep what it has not used for later decisions,
// as long as it drops them when the State's RandGen changes: the host
// counts up RandGen whenever the State.Rand it is handed is a different
// one.
package abi

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/open-bot-poker-league/botpoker/sdk"
)

// Version is the ABI version a guest returns from bot_abi, the only one
// a host loads.
const Version = 2

// The import the host provides besides WASI.
const (
	ImportModule = "bot"
	ImportRand   = "rand"
	// MaxRand is the most words one bot.rand call may ask for.
	MaxRand = 4096
)

// The export names.
const (
	ExportABI    = "bot_abi"
	ExportBuffer = "bot_buffer"
	ExportStart  = "bot_start"
	ExportAct    = "bot_act"
	// ExportStateLayout is the one export a guest may leave out.
	ExportStateLayout = "bot_state_layout"
)

// A State's layout is which words it has. Each layout is the one before
// it with more words after the last of them:
//
//   - BaseLayout: the head, the seats, the events, and the ended hands
//     when there are any.
//   - FuelLayout: the same, but the count of ended hands is sent even
//     when it is 0; then the Fuel, two words each for Bank and Decision.
//   - ChairsLayout: the same; then, for each chair, the fingerprint of
//     the bot in it, eight words.
//
// A host reads a guest's bot_state_layout once, as it loads the guest,
// and sends it Layout of the answer. A guest without the export gets
// BaseLayout, the State every guest built before the layouts reads.
const (
	BaseLayout   = 2
	FuelLayout   = 3
	ChairsLayout = 4
	// StateLayout is the highest layout this package writes and reads: the
	// one wasmbot asks for.
	StateLayout = ChairsLayout
)

// Layout is the layout to send a guest whose bot_state_layout answered
// asked: the highest that both it and this package read. An answer at
// or below BaseLayout, such as 0, is BaseLayout, and one above
// StateLayout, from a guest built for a later host, is StateLayout.
func Layout(asked int32) int {
	return int(min(max(asked, BaseLayout), StateLayout))
}

// BufferSize is the guest's exchange buffer. A State takes
// 4*(22 + 3 a seat + 5 an event) bytes, its ended hands 4*(1 + 12 a
// hand + 4 a seat + 5 an event) more, its fuel 16 more and its chairs'
// fingerprints 32 a seat; 64 KiB holds about 3,000 events, far more than
// a hand has.
const BufferSize = 64 << 10

const (
	head      = 22 // words before the seats
	maxSeats  = 9
	fuelWords = 4 // Bank and Decision, low word first
	// chairWords is one chair's fingerprint: its 32 bytes, in order.
	chairWords = 8
)

// EncodeState writes s, and the generation of its Rand, into b in the
// given layout and returns the bytes used. The words, in order: Hand,
// Seat, Round, the two hole cards, the board's length and five board
// words, Pot, the Legal (Fold, Check, Call, MinTo, MaxTo), BigBlind,
// Button, the number of seats, the number of events and the Rand's
// generation; then each seat's Stack, InRound and Folded; then each
// event's Seat, Round, Kind, To and Cost. Stack, InRound, OppStack and
// OppInRound are not sent: the guest reads them from Seats.
//
// Then, if State.Ended has any hands, their number and each hand: Hand,
// Button, the two hole cards, the board's length and five board words,
// the number of seats and of events; each seat's Shown, two Cards and
// Won; each event as above. In BaseLayout, with none, nothing follows
// the events: the State a host sent before there were ended hands, so a
// guest that reads no further than the events reads every State, and a
// guest built before them reads the State it always did. Ended hands
// that would not fit the buffer are left out, the oldest first.
//
// From FuelLayout on, the number of ended hands is sent even when it is
// 0, and the Fuel follows them: Bank and then Decision, each as two
// words, the low 32 bits first.
//
// From ChairsLayout on, each chair's fingerprint follows the fuel, by
// chair number: the 32 bytes of its SHA-256 as eight words, all zero for
// a chair with none (SeatState.Fingerprint ""). An earlier layout sends
// no fingerprint, so its bytes are what they were before there were any.
func EncodeState(b []byte, s sdk.State, randGen uint32, layout int) (int, error) {
	if layout < BaseLayout || layout > StateLayout {
		return 0, fmt.Errorf("abi: State layout %d; this package writes %d to %d", layout, BaseLayout, StateLayout)
	}
	n := 4 * (head + 3*len(s.Seats) + 5*len(s.History))
	if layout >= FuelLayout {
		n += 4 * fuelWords
	}
	var chairs []byte
	if layout >= ChairsLayout {
		n += 4 * chairWords * len(s.Seats)
		for i, x := range s.Seats {
			f, err := fingerprintBytes(x.Fingerprint)
			if err != nil {
				return 0, fmt.Errorf("abi: chair %d: %w", i, err)
			}
			chairs = append(chairs, f[:]...)
		}
	}
	ended := s.Ended
	for len(ended) > 0 && n+4*endedWords(ended) > len(b) {
		ended = ended[1:] // the oldest go first; only a hand of thousands of moves needs it
	}
	count := len(ended) > 0 || layout >= FuelLayout
	if count {
		n += 4 * endedWords(ended)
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
	w = append(w, int32(s.Pot), bool32(s.Legal.Fold), bool32(s.Legal.Check), int32(s.Legal.Call), int32(s.Legal.MinTo), int32(s.Legal.MaxTo),
		int32(s.BigBlind), int32(s.Button), int32(len(s.Seats)), int32(len(s.History)), int32(randGen))
	for _, x := range s.Seats {
		w = append(w, int32(x.Stack), int32(x.InRound), bool32(x.Folded))
	}
	w = appendEvents(w, s.History)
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
				w = append(w, bool32(x.Shown), int32(x.Cards[0]), int32(x.Cards[1]), int32(x.Won))
			}
			w = appendEvents(w, h.History)
		}
	}
	if layout >= FuelLayout {
		w = appendInt64(w, s.Fuel.Bank)
		w = appendInt64(w, s.Fuel.Decision)
	}
	for i, x := range w {
		binary.LittleEndian.PutUint32(b[4*i:], uint32(x))
	}
	copy(b[4*len(w):], chairs)
	return n, nil
}

// fingerprintBytes is a fingerprint's 32 bytes: "" is all zero, and
// anything else must be 64 lowercase hex digits.
func fingerprintBytes(f string) (b [32]byte, err error) {
	if f == "" {
		return b, nil
	}
	if len(f) != 2*len(b) || strings.ToLower(f) != f {
		return b, fmt.Errorf("a fingerprint of other than 64 lowercase hex digits: %q", f)
	}
	if _, err := hex.Decode(b[:], []byte(f)); err != nil {
		return b, fmt.Errorf("a fingerprint of other than 64 lowercase hex digits: %q", f)
	}
	if b == ([32]byte{}) {
		return b, errors.New("a fingerprint of all zeros, which says there is none")
	}
	return b, nil
}

// DecodeState is EncodeState's inverse, for a State of any layout; the
// State's Rand is left nil. Stack and InRound are the seat's own from
// Seats, and with two seats OppStack and OppInRound the other's. Its Fuel
// is zero unless the State has it (FuelLayout or later), each seat's
// Fingerprint is "" unless the State has them (ChairsLayout or later),
// and the words that a layout later than StateLayout adds are left unread.
func DecodeState(b []byte) (s sdk.State, randGen uint32, err error) {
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
	s.History, o = events(at, o, nh), o+5*nh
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
		if o+endHead > words {
			return bad("a short hand")
		}
		h := sdk.HandEnd{Hand: at(o), Button: at(o + 1), Hole: [2]sdk.Card{sdk.Card(at(o + 2)), sdk.Card(at(o + 3))}}
		nb, hs, he := at(o+4), at(o+10), at(o+11)
		if nb < 0 || nb > 5 || hs < 2 || hs > maxSeats || he < 0 || o+endHead+4*hs+5*he > words {
			return bad(fmt.Sprintf("hand %d of %d board cards, %d seats and %d events", h.Hand, nb, hs, he))
		}
		h.Board = make([]sdk.Card, nb)
		for j := range nb {
			h.Board[j] = sdk.Card(at(o + 5 + j))
		}
		o += endHead
		h.Seats = make([]sdk.SeatEnd, hs)
		for j := range hs {
			h.Seats[j] = sdk.SeatEnd{Shown: at(o) != 0, Cards: [2]sdk.Card{sdk.Card(at(o + 1)), sdk.Card(at(o + 2))}, Won: at(o + 3)}
			o += 4
		}
		h.History, o = events(at, o, he), o+5*he
		s.Ended[i] = h
	}
	// Then FuelLayout's fuel, ChairsLayout's fingerprints, and then
	// whatever later layouts add, which this package does not know and
	// leaves alone: a guest sent a later layout than it asked for reads
	// what it knows of it.
	switch rest := words - o; {
	case rest == 0 && m == 0:
		return bad("0 hands and no fuel") // a count of 0 is sent only with the fuel
	case rest == 0:
		return s, randGen, nil
	case rest < fuelWords:
		return s, 0, fmt.Errorf("abi: the fuel: %d words of %d in %d bytes", rest, fuelWords, len(b))
	}
	u := func(i int) uint64 { return uint64(binary.LittleEndian.Uint32(b[4*i:])) }
	s.Fuel = sdk.Fuel{Bank: int64(u(o) | u(o+1)<<32), Decision: int64(u(o+2) | u(o+3)<<32)}
	o += fuelWords
	switch rest := words - o; {
	case rest == 0:
	case rest < chairWords*ns:
		return s, 0, fmt.Errorf("abi: the chairs' fingerprints: %d words of %d in %d bytes", rest, chairWords*ns, len(b))
	default:
		for i := range s.Seats {
			f := b[4*o : 4*(o+chairWords)]
			if [32]byte(f) != ([32]byte{}) {
				s.Seats[i].Fingerprint = hex.EncodeToString(f)
			}
			o += chairWords
		}
	}
	return s, randGen, nil
}

// endHead is the words of an ended hand before its seats: Hand, Button,
// the two hole cards, the board's length and five board words, the
// number of seats and the number of events.
const endHead = 12

// endedWords is the words the ended hands take: a count, then each hand.
func endedWords(hs []sdk.HandEnd) int {
	n := 1
	for _, h := range hs {
		n += endHead + 4*len(h.Seats) + 5*len(h.History)
	}
	return n
}

// appendInt64 appends x as two words, the low 32 bits first.
func appendInt64(w []int32, x int64) []int32 {
	return append(w, int32(uint32(x)), int32(uint32(uint64(x)>>32)))
}

func appendEvents(w []int32, es []sdk.Event) []int32 {
	for _, e := range es {
		w = append(w, int32(e.Seat), int32(e.Round), int32(e.Kind), int32(e.To), int32(e.Cost))
	}
	return w
}

// events reads n events from word o on.
func events(at func(int) int, o, n int) []sdk.Event {
	es := make([]sdk.Event, n)
	for i := range n {
		p := o + 5*i
		es[i] = sdk.Event{Seat: at(p), Round: sdk.Round(at(p + 1)), Kind: sdk.Kind(at(p + 2)), To: at(p + 3), Cost: at(p + 4)}
	}
	return es
}

// ErrBit marks a Reply as an error.
const ErrBit = uint64(1) << 63

// PackAction is an Action as a Reply: its Kind in the high 32 bits, its To
// in the low 32.
func PackAction(a sdk.Action) uint64 {
	return uint64(uint32(int32(a.Kind)))<<32 | uint64(uint32(int32(a.To)))
}

// UnpackAction is PackAction's inverse, for a Reply without ErrBit.
func UnpackAction(r uint64) sdk.Action {
	return sdk.Action{Kind: sdk.Kind(int32(r >> 32)), To: int(int32(uint32(r)))}
}

// PackError is an error Reply for a message of n bytes in the buffer.
func PackError(n int) uint64 { return ErrBit | uint64(uint32(n)) }

// ErrorLen is the message length of an error Reply.
func ErrorLen(r uint64) int { return int(uint32(r)) }

func bool32(b bool) int32 {
	if b {
		return 1
	}
	return 0
}

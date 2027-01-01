package abi

import (
	"bytes"
	"encoding/hex"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/open-bot-poker-league/botpoker/sdk"
)

// docs/abi.md is the contract for a bot written in another language: its
// numbers and its State table must say what this package does.
func TestTheContractDocSaysWhatTheHostDoes(t *testing.T) {
	raw, err := os.ReadFile("../../../docs/abi.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := strings.Join(strings.Fields(string(raw)), " ")
	for _, want := range []string{
		"returns the contract's version: `" + strconv.Itoa(Version) + "`",
		"The buffer is the 65,536 bytes (64 KiB)",
		"It may be at most 65,536 bytes",
		"| `" + ExportABI + "` | `() -> i32` |",
		"| `" + ExportBuffer + "` | `() -> i32` |",
		"| `" + ExportStart + "` | `() -> i64` |",
		"| `" + ExportAct + "` | `(i32) -> i64` |",
		"`" + ImportModule + "." + ImportRand + "`, of type `(i32, i32) -> i32`",
		"22 words, then 3 for each seat, then 5 for each event",
		"Kinds: 0 fold, 1 check, 2 call, 3 raise",
		"three words: its chips behind (`Stack`), its chips put in during this betting round, blinds included (`InRound`), and 1 if it has folded",
		"five words: the chair that moved, the round, the kind (0 to 3, as in replies), `To`",
		"suit 0 clubs, 1 diamonds, 2 hearts, 3 spades",
		"`0 <= n <= " + strconv.Itoa(MaxRand) + "`",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("docs/abi.md does not say %q", want)
		}
	}
	if BufferSize != 65536 || head != 22 || ErrBit != 1<<63 {
		t.Fatal("a constant the doc spells out changed: reword docs/abi.md")
	}
	if sdk.Fold != 0 || sdk.Check != 1 || sdk.Call != 2 || sdk.Raise != 3 || sdk.Preflop != 0 || sdk.River != 3 {
		t.Fatal("a kind or round number the doc spells out changed: reword docs/abi.md")
	}
	if c, _ := sdk.ParseCard("2c"); c != 0 {
		t.Fatal("the two of clubs is not card 0")
	}
	for i, suit := range "cdhs" {
		if c, _ := sdk.ParseCard("A" + string(suit)); c != sdk.Card(12*4+i) {
			t.Fatalf("A%c is card %d, not rank*4 + suit %d", suit, c, i)
		}
	}

	// Each row of the State table names a field; encode a State whose
	// fields all differ and check each row's words hold its field.
	s := sdk.State{
		Hand: 1001, Seat: 4, Round: sdk.Turn, Hole: [2]sdk.Card{47, 46}, Board: []sdk.Card{40, 41, 42, 43},
		Pot: 1011, Legal: sdk.Legal{Fold: true, Check: false, Call: 1014, MinTo: 1015, MaxTo: 1016},
		BigBlind: 1017, Button: 5,
		Seats:   []sdk.SeatState{{}, {}, {}, {}, {Stack: 4100, InRound: 4200, Folded: true}, {}},
		History: []sdk.Event{{Seat: 3, Round: sdk.Flop, Kind: sdk.Raise, To: 300, Cost: 250}},
	}
	b := make([]byte, BufferSize)
	n, err := EncodeState(b, s, 1021, BaseLayout)
	if err != nil {
		t.Fatal(err)
	}
	words := make([]int, n/4)
	for i := range words {
		words[i] = int(int32(uint32(b[4*i]) | uint32(b[4*i+1])<<8 | uint32(b[4*i+2])<<16 | uint32(b[4*i+3])<<24))
	}
	fields := []struct {
		label string
		want  []int
	}{
		{"`Hand`", []int{1001}},
		{"`Seat`", []int{4}},
		{"`Round`", []int{2}},
		{"your first hole card", []int{47}},
		{"your second hole card", []int{46}},
		{"how many board cards", []int{4}},
		{"the board's cards", []int{40, 41, 42, 43, 0}},
		{"`Pot`", []int{1011}},
		{"`Legal.Fold`", []int{1}},
		{"`Legal.Check`", []int{0}},
		{"`Legal.Call`", []int{1014}},
		{"`Legal.MinTo`", []int{1015}},
		{"`Legal.MaxTo`", []int{1016}},
		{"`BigBlind`", []int{1017}},
		{"`Button`", []int{5}},
		{"how many seats", []int{6}},
		{"how many events", []int{1}},
		{"the random generation", []int{1021}},
	}
	row := regexp.MustCompile("(?m)^\\| ([0-9]+)(?: to ([0-9]+))? \\| (.*) \\|$")
	state, ended, ok := strings.Cut(string(raw), "### The ended hands")
	if !ok {
		t.Fatal("docs/abi.md has no section on the ended hands")
	}
	ended, layouts, ok := strings.Cut(ended, "### State layouts")
	if !ok {
		t.Fatal("docs/abi.md has no section on the State layouts")
	}
	seen := make([]bool, head)
	for _, m := range row.FindAllStringSubmatch(state, -1) {
		from, _ := strconv.Atoi(m[1])
		to := from
		if m[2] != "" {
			to, _ = strconv.Atoi(m[2])
		}
		var want []int
		for _, f := range fields {
			if strings.HasPrefix(m[3], f.label) {
				want = f.want
			}
		}
		if want == nil {
			t.Errorf("docs/abi.md row %q names no field this test knows", m[0])
			continue
		}
		if got := words[from : to+1]; !slices.Equal(got, want) {
			t.Errorf("docs/abi.md row %q: words %v hold %v", m[0], got, want)
		}
		for w := from; w <= to; w++ {
			if seen[w] {
				t.Errorf("docs/abi.md names word %d twice", w)
			}
			seen[w] = true
		}
	}
	if i := slices.Index(seen, false); i >= 0 {
		t.Errorf("docs/abi.md's State table does not name word %d", i)
	}

	// The seat and event words, in the order the doc lists them.
	if got, want := words[head+3*4:head+3*5], []int{4100, 4200, 1}; !slices.Equal(got, want) {
		t.Errorf("chair 4's words are %v, want Stack, InRound, Folded %v", got, want)
	}
	if got, want := words[head+3*6:], []int{3, 1, 3, 300, 250}; !slices.Equal(got, want) {
		t.Errorf("the event's words are %v, want chair, round, kind, To, Cost %v", got, want)
	}

	// The ended hands: a count, then each hand's twelve words as its table
	// says, four for each seat and five for each event.
	for _, want := range []string{
		"Then one word, how many hands, and each hand, oldest first: twelve words, then 4 for each seat, then 5 for each event.",
		"four words: 1 if it showed its cards, else 0; its two hole cards if it showed them, else 0 and 0; and the chips it won",
		"the contract's version is still `2`",
		"When there are none, nothing follows the events",
	} {
		if !strings.Contains(strings.Join(strings.Fields(ended), " "), want) {
			t.Errorf("docs/abi.md's ended hands do not say %q", want)
		}
	}
	if endHead != 12 || Version != 2 {
		t.Fatal("the ended hands' layout the doc spells out changed: reword docs/abi.md")
	}
	s.Ended = []sdk.HandEnd{{Hand: 2001, Button: 2, Hole: [2]sdk.Card{30, 31}, Board: []sdk.Card{20, 21, 22},
		Seats:   []sdk.SeatEnd{{}, {}, {Shown: true, Cards: [2]sdk.Card{44, 45}, Won: 2300}, {}, {}, {}},
		History: []sdk.Event{{Seat: 5, Round: sdk.Flop, Kind: sdk.Call, To: 400, Cost: 400}}}}
	n, err = EncodeState(b, s, 1021, BaseLayout)
	if err != nil {
		t.Fatal(err)
	}
	words = make([]int, n/4)
	for i := range words {
		words[i] = int(int32(uint32(b[4*i]) | uint32(b[4*i+1])<<8 | uint32(b[4*i+2])<<16 | uint32(b[4*i+3])<<24))
	}
	o := head + 3*6 + 5
	if words[o] != 1 {
		t.Fatalf("the count of ended hands is %d", words[o])
	}
	hw := words[o+1:]
	endRow := regexp.MustCompile("(?m)^\\| ([0-9]+)(?: (?:to|and) ([0-9]+))? \\| (.*) \\|$")
	endFields := []struct {
		label string
		want  []int
	}{
		{"`Hand`", []int{2001}},
		{"`Button`", []int{2}},
		{"your hole cards", []int{30, 31}},
		{"how many board cards", []int{3}},
		{"the board's cards", []int{20, 21, 22, 0, 0}},
		{"how many seats", []int{6}},
		{"how many events", []int{1}},
	}
	seen = make([]bool, endHead)
	for _, m := range endRow.FindAllStringSubmatch(ended, -1) {
		from, _ := strconv.Atoi(m[1])
		to := from
		if m[2] != "" {
			to, _ = strconv.Atoi(m[2])
		}
		var want []int
		for _, f := range endFields {
			if strings.HasPrefix(m[3], f.label) {
				want = f.want
			}
		}
		if want == nil {
			t.Errorf("docs/abi.md row %q names no field this test knows", m[0])
			continue
		}
		if got := hw[from : to+1]; !slices.Equal(got, want) {
			t.Errorf("docs/abi.md row %q: words %v hold %v", m[0], got, want)
		}
		for w := from; w <= to; w++ {
			seen[w] = true
		}
	}
	if i := slices.Index(seen, false); i >= 0 {
		t.Errorf("docs/abi.md's ended-hand table does not name word %d", i)
	}
	if got, want := hw[endHead+4*2:endHead+4*3], []int{1, 44, 45, 2300}; !slices.Equal(got, want) {
		t.Errorf("chair 2's words are %v, want shown, two cards, won %v", got, want)
	}
	if got, want := hw[endHead+4*6:], []int{5, 1, 2, 400, 400}; !slices.Equal(got, want) {
		t.Errorf("the ended hand's event words are %v, want %v", got, want)
	}

	// The layouts: the export, the numbers, and the fuel's words as its
	// table says, after a count of 0 ended hands.
	for _, want := range []string{
		"| `" + ExportStateLayout + "` | `() -> i32` |",
		"`" + ExportStateLayout + "`, once, if the module exports it",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("docs/abi.md does not say %q", want)
		}
	}
	lay := strings.Join(strings.Fields(layouts), " ")
	for _, want := range []string{
		"but no less than " + strconv.Itoa(BaseLayout) + " and no more than the host's own highest, " + strconv.Itoa(StateLayout) + " today",
		"Layout " + strconv.Itoa(FuelLayout) + " adds the fuel.",
		"return `" + strconv.Itoa(ChairsLayout) + "`",
		"Layout " + strconv.Itoa(ChairsLayout) + " adds the chairs' fingerprints. After the fuel come eight words for each chair from 0",
		"so the first byte is the low byte of the first word. All 0 means the host doesn't know the bot",
		"the count of ended hands is sent even when there are none (a 0)",
		"Then four words:",
	} {
		if !strings.Contains(lay, want) {
			t.Errorf("docs/abi.md's State layouts do not say %q", want)
		}
	}
	s.Ended = nil
	s.Fuel = sdk.Fuel{Bank: 7<<32 + 1031, Decision: 9<<32 + 1033}
	n, err = EncodeState(b, s, 1021, FuelLayout)
	if err != nil {
		t.Fatal(err)
	}
	words = make([]int, n/4)
	for i := range words {
		words[i] = int(int32(uint32(b[4*i]) | uint32(b[4*i+1])<<8 | uint32(b[4*i+2])<<16 | uint32(b[4*i+3])<<24))
	}
	if words[o] != 0 {
		t.Fatalf("the count of ended hands is %d", words[o])
	}
	fw := words[o+1:]
	fuelFields := []struct {
		label string
		want  []int
	}{
		{"`Fuel.Bank`", []int{1031, 7}},
		{"`Fuel.Decision`", []int{1033, 9}},
	}
	seen = make([]bool, fuelWords)
	for _, m := range endRow.FindAllStringSubmatch(layouts, -1) {
		from, _ := strconv.Atoi(m[1])
		to := from
		if m[2] != "" {
			to, _ = strconv.Atoi(m[2])
		}
		var want []int
		for _, f := range fuelFields {
			if strings.HasPrefix(m[3], f.label) {
				want = f.want
			}
		}
		if want == nil {
			t.Errorf("docs/abi.md row %q names no field this test knows", m[0])
			continue
		}
		if to >= len(fw) || !slices.Equal(fw[from:to+1], want) {
			t.Errorf("docs/abi.md row %q: the words after the count do not hold %v", m[0], want)
			continue
		}
		for w := from; w <= to; w++ {
			seen[w] = true
		}
	}
	if i := slices.Index(seen, false); i >= 0 || len(fw) != fuelWords {
		t.Errorf("docs/abi.md's fuel table does not name word %d, or the fuel is not its last %d words", i, fuelWords)
	}

	// The fingerprints, after the fuel, as the doc says: eight words a
	// chair, the bytes in their hex order, the first the low byte of the
	// first word; and all 0 for a chair with none.
	s.Seats = append([]sdk.SeatState(nil), s.Seats...)
	s.Seats[0].Fingerprint = "00112233445566778899aabbccddeeff0123456789abcdeffedcba9876543210"
	s.Seats[1].Fingerprint = ""
	m, err := EncodeState(b, s, 1021, ChairsLayout)
	if err != nil {
		t.Fatal(err)
	}
	chairs := b[n:m]
	if len(chairs) != 4*8*len(s.Seats) {
		t.Fatalf("the fingerprints take %d bytes for %d chairs, not eight words each", len(chairs), len(s.Seats))
	}
	if first := uint32(chairs[0]) | uint32(chairs[1])<<8 | uint32(chairs[2])<<16 | uint32(chairs[3])<<24; first != 0x33221100 {
		t.Errorf("chair 0's first word is %#x, want its first byte, 0x00, lowest: 0x33221100", first)
	}
	if got := hex.EncodeToString(chairs[:32]); got != s.Seats[0].Fingerprint {
		t.Errorf("chair 0's bytes are %s, want %s", got, s.Seats[0].Fingerprint)
	}
	if !bytes.Equal(chairs[32:64], make([]byte, 32)) {
		t.Errorf("chair 1, with no fingerprint, is %x", chairs[32:64])
	}
}

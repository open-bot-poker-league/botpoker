package arena

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/open-bot-poker-league/botpoker/sdk"
	"github.com/open-bot-poker-league/botpoker/sdk/wasmbot/abi"
)

// layoutState is a State to send a guest.
func layoutState(hand int) sdk.State {
	return sdk.State{
		Hand: hand, Seat: 1, Button: 0, Round: sdk.Preflop, Hole: [2]sdk.Card{50, 51},
		Seats: []sdk.SeatState{
			{Stack: 9900, InRound: 100, Fingerprint: "6a0c11b24ef3d6e5a7c8b9d0e1f2a3b4c5d6e7f8091a2b3c4d5e6f708192a3b4"},
			{Stack: 9900, InRound: 100, Fingerprint: "0f1e2d3c4b5a69788796a5b4c3d2e1f000112233445566778899aabbccddeeff"},
			{Stack: 10000}, // a stand-in's chair
		},
		Legal:    sdk.Legal{Check: true, MinTo: 200, MaxTo: 10000},
		History:  []sdk.Event{{Seat: 2, Kind: sdk.Fold}},
		BigBlind: 100, Stack: 9900, InRound: 100,
	}
}

// A guest is sent the State layout it asks for in bot_state_layout, as
// far as this host knows layouts, and one that does not ask is sent
// abi.BaseLayout: the bytes a host sent before there were layouts.
func TestStateLayoutAsked(t *testing.T) {
	lim := DefaultLimits()
	first := sdk.Fuel{Bank: int64(lim.DecisionFuel + lim.FuelPerDecision), Decision: int64(lim.DecisionFuel)}
	for name, c := range map[string]struct {
		export string
		want   int
	}{
		"no export": {"", abi.BaseLayout},
		"0":         {"0", abi.BaseLayout},
		"2":         {"2", abi.BaseLayout},
		"3":         {"3", abi.FuelLayout},
		"4":         {"4", abi.ChairsLayout},
		"99":        {"99", abi.StateLayout},
	} {
		t.Run(name, func(t *testing.T) {
			extra := ""
			if c.export != "" {
				extra = `(func (export "bot_state_layout") (result i32) (i32.const ` + c.export + `))`
			}
			p, err := Compile(watModule(t, 2, 0, checkReply, extra))
			if err != nil {
				t.Fatal(err)
			}
			b, err := p.Start(Config{})
			if err != nil {
				t.Fatal(err)
			}
			defer b.Close()
			if got := b.StateLayout(); got != c.want {
				t.Fatalf("layout %d, want %d", got, c.want)
			}
			s := layoutState(1)
			if a := b.Act(s); a.Kind != sdk.Check || b.Report().Played != 1 {
				t.Fatalf("played %v: %+v", a, b.Report())
			}
			s.Fuel = first
			want := make([]byte, abi.BufferSize)
			n, err := abi.EncodeState(want, s, 0, c.want) // no Rand: generation 0
			if err != nil {
				t.Fatal(err)
			}
			got := b.box.mem.UnsafeData(b.store)[b.buf : b.buf+abi.BufferSize]
			if !bytes.Equal(got[:n], want[:n]) || !bytes.Equal(got[n:n+64], make([]byte, 64)) {
				i := 0
				for got[i] == want[i] {
					i++
				}
				t.Fatalf("the guest's buffer differs from the %d bytes of layout %d at byte %d", n, c.want, i)
			}
		})
	}
}

// bot_state_layout is checked as the other exports are: a module that
// exports it as another type is refused, and one whose bot_state_layout
// traps fails to load.
func TestStateLayoutExportBroken(t *testing.T) {
	_, err := Compile(watModule(t, 2, 0, checkReply, `(func (export "bot_state_layout") (result i64) (i64.const 3))`))
	if err == nil || !strings.Contains(err.Error(), "exports bot_state_layout as () -> (i64), want () -> (i32)") {
		t.Fatalf("bot_state_layout as () -> (i64): %v", err)
	}
	p, err := Compile(watModule(t, 2, 0, checkReply, `(func (export "bot_state_layout") (result i32) unreachable)`))
	if err != nil {
		t.Fatal(err)
	}
	b, err := p.Start(Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if f := b.Fault(); f == nil || f.Kind != FaultTrap || f.Decision != 0 {
		t.Fatalf("a trapping bot_state_layout: %v", f)
	}
}

// A wasmbot guest asks for the fuel, and at each decision its State.Fuel
// is the host's own count: the match budget with the decision's share
// added, and the most the decision may spend, the smaller of that and
// the ceiling. The guest spends little in hand 1 and more than a
// decision adds from hand 2 on, so its budget falls below the ceiling.
func TestFuelInState(t *testing.T) {
	var out bytes.Buffer
	var used []uint64
	lim := DefaultLimits()
	b, err := guest(t, "fuelstate").Start(Config{Output: &out, DecisionFuelUsed: func(u uint64) { used = append(used, u) }})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if b.StateLayout() != abi.StateLayout {
		t.Fatalf("a wasmbot guest asks for layout %d", b.StateLayout())
	}
	hands := []int{1, 1, 1, 2, 2, 2, 2, 3, 3}
	for _, h := range hands {
		b.Act(layoutState(h))
	}
	if r := b.Report(); r.Played != len(hands) || r.Fault != nil {
		t.Fatalf("%+v", r)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != len(hands) || len(used) != len(hands) {
		t.Fatalf("%d lines and %d decisions' fuel for %d decisions:\n%s", len(lines), len(used), len(hands), out.String())
	}
	bank, capped := lim.DecisionFuel, false
	for i, h := range hands {
		bank += lim.FuelPerDecision
		given := min(bank, lim.DecisionFuel)
		if want := fmt.Sprint(h, bank, given); lines[i] != want {
			t.Errorf("decision %d (hand %d): the guest says %q, the host counts %q", i+1, h, lines[i], want)
		}
		capped = capped || given < lim.DecisionFuel
		bank -= used[i]
	}
	if !capped {
		t.Error("no decision was limited by the budget rather than the ceiling")
	}
}

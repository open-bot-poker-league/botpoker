package search

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/session"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
	"github.com/open-bot-poker-league/botpoker/sdk"
)

type replayCaller struct{}

func (replayCaller) Act(s sdk.State) sdk.Action { return s.CheckOrCall() }

// The same local six-seat fixture exercises deterministic iteration and
// actual guest-fuel budgets. It has no pool, network, or external data.
func TestStockReplay(t *testing.T) {
	testtier.Push(t)
	t.Run("native", func(t *testing.T) {
		cfg := Default()
		cfg.Iterations = 96
		checkReplay(t, "native", NewWithHooks(cfg, Hooks{}))
	})
	t.Run("wasm", func(t *testing.T) {
		wasm, err := arena.Build("..", "-trimpath", "-buildvcs=false")
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "stock.wasm")
		if err := os.WriteFile(path, wasm, 0600); err != nil {
			t.Fatal(err)
		}
		m, err := session.Load(t.Context(), "Archerfish", path, "")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(m.Forget)
		var fuel uint64
		var calls int
		b, err := m.StartSeat(true, nil, func(n uint64) { fuel += n; calls++ }, arena.Limits{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := b.Close(); err != nil {
				t.Error(err)
			}
		})
		checkReplay(t, "wasm", b)
		if fuel == 0 || calls == 0 {
			t.Fatal("no guest fuel measurements")
		}
		t.Logf("guest fuel %d across %d calls", fuel, calls)
	})
}

func checkReplay(t *testing.T, name string, hero sdk.Bot) {
	t.Helper()
	const hands = 120
	var out bytes.Buffer
	var heroStreets [4]int
	cfg := session.Config{Seed: 23, HandCap: hands, Challenger: 0,
		Players: []sdk.Bot{hero, replayCaller{}, sdk.Random{}, replayCaller{}, sdk.Random{}, replayCaller{}},
		OnHand: func(h session.HandRecord) {
			fmt.Fprintf(&out, "%d/%d %v", h.Hand, h.Button, h.Net)
			for _, e := range session.Events(h.Ring) {
				fmt.Fprintf(&out, " %d:%d:%s:%d", e.Round, e.Seat, e.Kind, e.To)
				if e.Seat == 0 {
					heroStreets[e.Round]++
				}
			}
			fmt.Fprintln(&out)
		},
	}
	res, err := session.Play(cfg)
	if err != nil || res.Hands != hands {
		t.Fatalf("played %d/%d: %v", res.Hands, hands, err)
	}
	for _, e := range res.Entries {
		if e.Fault != nil {
			t.Fatalf("chair %d fault: %v", e.Chair, e.Fault)
		}
	}
	for street, n := range heroStreets {
		if n == 0 {
			t.Fatalf("no hero actions on street %d", street)
		}
	}
	t.Logf("hero action counts by street: %v", heroStreets)
	path := filepath.Join("testdata", name+"-seed23.txt")
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(want, out.Bytes()) {
		a, b := bytes.Split(want, []byte("\n")), bytes.Split(out.Bytes(), []byte("\n"))
		for i := range min(len(a), len(b)) {
			if !bytes.Equal(a[i], b[i]) {
				t.Fatalf("hand %d differs\nwant %s\n got %s", i+1, a[i], b[i])
			}
		}
		t.Fatalf("trace lengths differ: %d vs %d lines", len(a), len(b))
	}
}

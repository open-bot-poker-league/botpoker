package play

import (
	"syscall"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/testtier"
)

// The coach's bot, killed at a table and started again in the same run, is
// told every hand again: none is in the figures twice, nor is any decision. The
// same in a run that goes on with the table from its log.
func TestFiguresAfterARestart(t *testing.T) {
	if testtier.Apart(t) {
		return
	}
	seats := perches(t, "")
	seats[0] = Seat{Label: "x", Fingerprint: fp("x"), WasmPath: bot(t, "", says+waits), Own: true}
	g := newGame(t, Spec{Table: 1, Seed: 5, Hands: 60, Seats: seats})
	want := newGame(t, g.specs...).again(t)
	if want.err != nil || want.done[1].Hands != 60 || want.done[1].Figures.Fuel.Summary().Decisions < 10 {
		t.Fatalf("%v: %+v", want.err, want.done[1])
	}
	for _, name := range []string{"at once", "gone on with"} {
		kills := 0
		got := g.play(t, t.Context(), TablesOptions{}, whenItWrites(func() error {
			if kills++; kills == 1 {
				return syscall.Kill(children(t)[0], syscall.SIGKILL) // x's, the first one started
			}
			return nil
		}), nil)
		if got.err != nil || kills != 2 {
			t.Fatalf("%s: %d kills, %v", name, kills, got.err)
		}
		same(t, name, 1, got, want)
		figuresOK(t, name, g.path, got.Result)
		cutLog(t, g.path, 1, len(logOf(t, g.path, 1))-1)
	}
}

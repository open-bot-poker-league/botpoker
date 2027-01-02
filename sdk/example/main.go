// Command example is a six-seat bot to start from: myBot, below. In wasm it
// registers myBot (wasm.go); run natively, it prints how to build it and
// play it. From this folder:
//
//	GOOS=wasip1 GOARCH=wasm go build -trimpath -buildvcs=false -ldflags=-buildid= -buildmode=c-shared -o mybot.wasm .
//
// then play it against the Starter Bots with botpoker starter.
package main

import (
	"fmt"

	"github.com/open-bot-poker-league/botpoker/sdk"
)

// myBot is yours to change. It plays pairs, aces and two big cards
// before the flop, and any pair after it.
type myBot struct{}

func (myBot) Act(s sdk.State) sdk.Action {
	if s.Round == sdk.Preflop {
		hi := max(s.Hole[0].Rank(), s.Hole[1].Rank())
		lo := min(s.Hole[0].Rank(), s.Hole[1].Rank())
		switch {
		case s.Made() == sdk.Pair || hi == sdk.Ace || lo >= sdk.Ten:
			if s.Facing() && s.InRound > s.BigBlind {
				return s.CheckOrCall() // we raised and were raised back: just call
			}
			return s.RaisePot(1) // a pot-sized raise
		default:
			return s.CheckOrFold()
		}
	}
	if s.Made() >= sdk.Pair {
		if s.Facing() {
			return s.CheckOrCall()
		}
		return s.RaisePot(0.5) // a half-pot bet
	}
	return s.CheckOrFold()
}

func main() {
	fmt.Print(`myBot is a six-seat bot. Build it as wasm, from this folder:

    GOOS=wasip1 GOARCH=wasm go build -trimpath -buildvcs=false -ldflags=-buildid= -buildmode=c-shared -o mybot.wasm .

and play it against the Starter Bots:

    botpoker starter mybot.wasm

docs/windows.md has the build command for PowerShell.
`)
}

// A bot that never returns from its tenth decision: it runs out of fuel
// there, and publish's table must refuse it.
package main

import (
	"github.com/open-bot-poker-league/botpoker/sdk"
	"github.com/open-bot-poker-league/botpoker/sdk/wasmbot"
)

func init() { wasmbot.Register(func() (sdk.Bot, error) { return &bot{}, nil }) }

type bot struct{ n int }

func (b *bot) Act(s sdk.State) sdk.Action {
	if b.n++; b.n == 10 {
		for {
			b.n++
		}
	}
	return s.CheckOrCall()
}

func main() {}

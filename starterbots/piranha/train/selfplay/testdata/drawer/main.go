// Checks or calls, always, as the arena's guest "caller" does, but draws from
// its Rand first.
package main

import (
	"github.com/open-bot-poker-league/botpoker/sdk"
	"github.com/open-bot-poker-league/botpoker/sdk/wasmbot"
)

func init() { wasmbot.Register(func() (sdk.Bot, error) { return bot{}, nil }) }

type bot struct{}

func (bot) Act(s sdk.State) sdk.Action {
	for range 3 {
		s.Rand.Uint64()
	}
	return s.CheckOrCall()
}

func main() {}

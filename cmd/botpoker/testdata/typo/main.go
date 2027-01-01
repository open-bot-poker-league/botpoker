// Panics on every decision after the flop, and checks or calls before it:
// a bot with a mistake in a path its coach has not tried.
package main

import (
	"github.com/open-bot-poker-league/botpoker/sdk"
	"github.com/open-bot-poker-league/botpoker/sdk/wasmbot"
)

func init() { wasmbot.Register(func() (sdk.Bot, error) { return bot{}, nil }) }

type bot struct{}

func (bot) Act(s sdk.State) sdk.Action {
	if len(s.Board) > 0 {
		panic("name 'pto' is not defined")
	}
	return s.CheckOrCall()
}

func main() {}

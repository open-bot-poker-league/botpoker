// Prints the fuel its State says it has at each decision, as "hand bank
// decision", and from hand 2 on burns about 300 million, more than a
// decision adds to the match budget.
package main

import (
	"fmt"

	"github.com/open-bot-poker-league/botpoker/sdk"
	"github.com/open-bot-poker-league/botpoker/sdk/wasmbot"
)

func init() { wasmbot.Register(func() (sdk.Bot, error) { return bot{}, nil }) }

var sink int

type bot struct{}

func (bot) Act(s sdk.State) sdk.Action {
	fmt.Println(s.Hand, s.Fuel.Bank, s.Fuel.Decision)
	if s.Hand >= 2 {
		x := sink
		for i := range 15_000_000 {
			x = x*31 + i
		}
		sink = x
	}
	return s.CheckOrCall()
}

func main() {}

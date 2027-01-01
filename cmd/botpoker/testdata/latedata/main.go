// Command latedata is a bot that reads its file at each decision and not
// before, saying so first, and exits if it is missing or empty.
package main

import (
	"os"

	"github.com/open-bot-poker-league/botpoker/sdk"
	"github.com/open-bot-poker-league/botpoker/sdk/wasmbot"
)

type bot struct{}

func (bot) Act(s sdk.State) sdk.Action {
	println("reading")
	if b, err := os.ReadFile("/data/name.txt"); err != nil || len(b) == 0 {
		os.Exit(3)
	}
	return s.CheckOrCall()
}

func init() { wasmbot.Register(func() (sdk.Bot, error) { return bot{}, nil }) }

func main() {}

// A rules bot whose book plays but warns: its fold rules have no hand
// condition and blend into the rules they were meant to complete. It
// writes the warnings when it loads.
package main

import (
	_ "embed"

	"github.com/open-bot-poker-league/botpoker/sdk"
	"github.com/open-bot-poker-league/botpoker/sdk/rules"
	"github.com/open-bot-poker-league/botpoker/sdk/wasmbot"
)

//go:embed chart.yaml
var book []byte

func init() {
	wasmbot.Register(func() (sdk.Bot, error) {
		b, err := rules.Parse("chart.yaml", book)
		if err != nil {
			return nil, err
		}
		return rules.New(b), nil
	})
}

func main() {}

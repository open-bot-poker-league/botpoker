// Its constructor never returns.
package main

import (
	"github.com/open-bot-poker-league/botpoker/sdk"
	"github.com/open-bot-poker-league/botpoker/sdk/wasmbot"
)

var sink int

func init() {
	wasmbot.Register(func() (sdk.Bot, error) {
		for {
			sink++
		}
	})
}

func main() {}

// Command perchstyle is Archerfish with the optional sample rollout.
package main

import (
	"github.com/open-bot-poker-league/botpoker/sdk"
	"github.com/open-bot-poker-league/botpoker/sdk/wasmbot"
	"github.com/open-bot-poker-league/botpoker/starterbots/archerfish/search"
)

func init() {
	wasmbot.Register(func() (sdk.Bot, error) {
		return search.NewWithHooks(search.Default(), search.Hooks{Rollout: search.PerchStyleRollout}), nil
	})
}

func main() {}

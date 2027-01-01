// Archerfish, a six-max bot that searches: Monte Carlo tree search from
// every decision to the showdown (package search).
package main

import (
	"github.com/open-bot-poker-league/botpoker/sdk"
	"github.com/open-bot-poker-league/botpoker/sdk/wasmbot"
	"github.com/open-bot-poker-league/botpoker/starterbots/archerfish/search"
)

func init() {
	wasmbot.Register(func() (sdk.Bot, error) { return search.New(search.Default()), nil })
}

func main() {}

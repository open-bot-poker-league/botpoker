//go:build wasip1

package main

import (
	"github.com/open-bot-poker-league/botpoker/sdk"
	"github.com/open-bot-poker-league/botpoker/sdk/wasmbot"
)

// In wasm, the bot plays the embedded book.
func init() { wasmbot.Register(func() (sdk.Bot, error) { return load() }) }

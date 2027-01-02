//go:build wasip1

package main

import (
	"github.com/open-bot-poker-league/botpoker/sdk"
	"github.com/open-bot-poker-league/botpoker/sdk/wasmbot"
)

// In wasm, the bot is Perch:
//
//	GOOS=wasip1 GOARCH=wasm go build -trimpath -buildvcs=false -ldflags=-buildid= -buildmode=c-shared -o perch.wasm ./starterbots/perch
func init() { wasmbot.Register(func() (sdk.Bot, error) { return Perch{}, nil }) }

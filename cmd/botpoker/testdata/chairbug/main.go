// Has a mistake tied to its chair: it panics on every decision in chair 1
// or, if its data has a file named exit or memory, exits or runs out of
// memory in chair 5 instead. Otherwise it checks or calls.
package main

import (
	"os"

	"github.com/open-bot-poker-league/botpoker/sdk"
	"github.com/open-bot-poker-league/botpoker/sdk/wasmbot"
)

func init() {
	wasmbot.Register(func() (sdk.Bot, error) { return bot{exits: has("exit"), grows: has("memory")}, nil })
}

func has(name string) bool {
	_, err := os.Stat("/data/" + name)
	return err == nil
}

type bot struct{ exits, grows bool }

var keep [][]byte

func (b bot) Act(s sdk.State) sdk.Action {
	switch {
	case b.exits && s.Seat == 5:
		os.Exit(3)
	case b.grows && s.Seat == 5:
		for {
			block := make([]byte, 64<<20)
			block[len(block)-1] = 1
			keep = append(keep, block)
		}
	case !b.exits && !b.grows && s.Seat == 1:
		panic("no such chair")
	}
	return s.CheckOrCall()
}

func main() {}

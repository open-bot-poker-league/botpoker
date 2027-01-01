// Command needsdata is a bot that reads a file as it loads, and won't start
// if it is missing, empty or not text.
package main

import (
	"errors"
	"os"

	"github.com/open-bot-poker-league/botpoker/sdk"
	"github.com/open-bot-poker-league/botpoker/sdk/wasmbot"
)

type bot struct{}

func (bot) Act(s sdk.State) sdk.Action { return s.CheckOrCall() }

func init() {
	wasmbot.Register(func() (sdk.Bot, error) {
		b, err := os.ReadFile("/data/name.txt")
		if err == nil && (len(b) == 0 || b[0] == 0) {
			err = errors.New("bad data")
		}
		return bot{}, err
	})
}

func main() {}

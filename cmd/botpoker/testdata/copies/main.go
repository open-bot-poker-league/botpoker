// Plays only if every chair's State names a bot, and no two the same: the
// table publish's check seats, each copy of the bot under a fingerprint of
// its own. Anything else stops it.
package main

import (
	"fmt"
	"os"

	"github.com/open-bot-poker-league/botpoker/sdk"
	"github.com/open-bot-poker-league/botpoker/sdk/wasmbot"
)

func init() { wasmbot.Register(func() (sdk.Bot, error) { return bot{}, nil }) }

type bot struct{}

func (bot) Act(s sdk.State) sdk.Action {
	named := map[string]bool{"": true}
	for i, x := range s.Seats {
		if named[x.Fingerprint] {
			fmt.Fprintf(os.Stderr, "chair %d named %q\n", i, x.Fingerprint)
			os.Exit(1)
		}
		named[x.Fingerprint] = true
	}
	return s.CheckOrCall()
}

func main() {}

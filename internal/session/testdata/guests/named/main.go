// Plays only if every chair's State names the bots as Measure seats them
// for the tests: chair 0 by 64 "a"s, and every other by a fingerprint no
// other chair has. Anything else stops it.
package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/open-bot-poker-league/botpoker/sdk"
	"github.com/open-bot-poker-league/botpoker/sdk/wasmbot"
)

func init() { wasmbot.Register(func() (sdk.Bot, error) { return bot{}, nil }) }

type bot struct{}

func (bot) Act(s sdk.State) sdk.Action {
	named := map[string]bool{"": true}
	for i, x := range s.Seats {
		if named[x.Fingerprint] || i == 0 && x.Fingerprint != strings.Repeat("a", 64) {
			fmt.Fprintf(os.Stderr, "chair %d named %q\n", i, x.Fingerprint)
			os.Exit(1) // a stop, not an error reply, which the table would play past
		}
		named[x.Fingerprint] = true
	}
	return s.CheckOrCall()
}

func main() {}

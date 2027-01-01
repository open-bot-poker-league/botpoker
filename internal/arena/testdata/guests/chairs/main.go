// Writes, at its first decision of each hand, the fingerprint of the bot
// in each chair ("-" for none), and checks or calls.
package main

import (
	"fmt"
	"strings"

	"github.com/open-bot-poker-league/botpoker/sdk"
	"github.com/open-bot-poker-league/botpoker/sdk/wasmbot"
)

func init() { wasmbot.Register(func() (sdk.Bot, error) { return &bot{}, nil }) }

type bot struct{ hand int }

func (b *bot) Act(s sdk.State) sdk.Action {
	if s.Hand != b.hand {
		b.hand = s.Hand
		chairs := make([]string, len(s.Seats))
		for i, x := range s.Seats {
			chairs[i] = x.Fingerprint
			if chairs[i] == "" {
				chairs[i] = "-"
			}
		}
		fmt.Printf("hand %d: %s\n", s.Hand, strings.Join(chairs, " "))
	}
	return s.CheckOrCall()
}

func main() {}

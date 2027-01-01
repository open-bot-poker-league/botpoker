//go:build wasip1

package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"github.com/open-bot-poker-league/botpoker/sdk"
	"github.com/open-bot-poker-league/botpoker/sdk/wasmbot"
	"github.com/open-bot-poker-league/botpoker/starterbots/stickleback/strategy"
)

//go:embed genome.json
var genome []byte

func init() {
	wasmbot.Register(func() (sdk.Bot, error) {
		var g strategy.Genome
		if len(genome) == 0 {
			return nil, fmt.Errorf("no selected genome")
		}
		if err := json.Unmarshal(genome, &g); err != nil {
			return nil, err
		}
		return strategy.New(g), nil
	})
}

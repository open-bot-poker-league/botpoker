// Command piranha is Piranha, a six-seat neural-net bot (package nn). It
// reads its weights from piranha.bin in its data folder.
package main

import (
	"os"

	"github.com/open-bot-poker-league/botpoker/sdk"
	"github.com/open-bot-poker-league/botpoker/sdk/wasmbot"
	"github.com/open-bot-poker-league/botpoker/starterbots/piranha/nn"
)

const weightsSHA = "76d0869f683de9d58d9384141405135477e3621e872f2a4691f843ca73e53af6"

func load(path string) (sdk.Bot, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	net, err := nn.Load(data, weightsSHA)
	if err != nil {
		return nil, err
	}
	return nn.New(net), nil
}

func init() {
	wasmbot.Register(func() (sdk.Bot, error) { return load("/data/piranha.bin") })
}

func main() {}

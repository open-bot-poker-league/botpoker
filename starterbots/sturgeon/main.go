// Command sturgeon is Sturgeon, the blueprint bot (package cfr6), as a
// wasm bot. Its blueprint is its data file: the data folder holds cfr6.bp.
//
//	GOOS=wasip1 GOARCH=wasm go build -trimpath -buildvcs=false -ldflags=-buildid= -buildmode=c-shared -o sturgeon.wasm ./starterbots/sturgeon
//
// Natively, `go run ./starterbots/sturgeon FILE` checks a blueprint file.
package main

import (
	"fmt"
	"os"

	"github.com/open-bot-poker-league/botpoker/starterbots/sturgeon/cfr6"
)

// load reads and checks the blueprint at path.
func load(path string) (*cfr6.Bot, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	bp, err := cfr6.ParseBlueprint(data)
	if err != nil {
		return nil, err
	}
	return cfr6.NewBot(bp), nil
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: bot BLUEPRINT")
		os.Exit(2)
	}
	b, err := load(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("%s: %d infosets, %d iterations\n", os.Args[1], b.BP.Header.Infosets, b.BP.Header.Iterations)
}

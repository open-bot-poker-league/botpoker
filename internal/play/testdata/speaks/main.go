package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/open-bot-poker-league/botpoker/sdk"
	"github.com/open-bot-poker-league/botpoker/sdk/wasmbot"
)

type speaker struct {
	mode  string
	spoke bool
}

func (b *speaker) Act(s sdk.State) sdk.Action {
	if b.mode == "panic" {
		panic("private decision marker")
	}
	if !b.spoke {
		b.spoke = true
		fmt.Fprint(os.Stdout, "decision ", b.mode, " ", strings.Repeat("x", 70<<10), "\n")
		fmt.Fprintln(os.Stderr, "decision stderr", b.mode)
	}
	return s.CheckOrCall()
}

func init() {
	wasmbot.Register(func() (sdk.Bot, error) {
		input, err := os.ReadFile("/data/mode")
		if err != nil {
			return nil, err
		}
		mode := string(input)
		fmt.Fprintln(os.Stdout, "startup", mode)
		if mode == "abort" {
			fmt.Fprintln(os.Stderr, "panic: private marker")
			os.Exit(9)
		}
		if mode == "start-error" {
			return nil, fmt.Errorf("private startup marker")
		}
		return &speaker{mode: mode}, nil
	})
}
func main() {}

package main

import (
	"os"
	"strings"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
	"github.com/open-bot-poker-league/botpoker/starterbots/internal/fishpool"
)

// TestMain compiles each guest once across test processes and runs.
func TestMain(m *testing.M) {
	arena.CacheCompiles(testtier.CompileCache())
	os.Exit(m.Run())
}

// The default opponents don't need Perch: the league can stop marking it as
// an opponent.
func TestDefaultOpponents(t *testing.T) {
	var marked []fishpool.Fish
	for _, n := range []string{"Archerfish", "Bass", "Piranha", "Stickleback", "Sturgeon"} {
		marked = append(marked, fishpool.Fish{Name: n})
	}
	if _, err := fishpool.Pick(marked, strings.Split(DefaultOpponents, ",")); err != nil {
		t.Error(err)
	}
}

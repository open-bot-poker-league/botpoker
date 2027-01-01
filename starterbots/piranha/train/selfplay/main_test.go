package main

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
)

// TestMain compiles each guest once across test processes and runs.
func TestMain(m *testing.M) {
	arena.CacheCompiles(testtier.CompileCache())
	os.Exit(m.Run())
}

// train.py prints what is wrong with a round, and that can name a file of
// somebody else's run folder: it has none of a terminal's codes.
func TestARoundsErrorIsPrintable(t *testing.T) {
	in := strings.NewReader(`{"weights":"no\u001b[2J.bin","samples":1,"out":"x"}` + "\n")
	var out, log bytes.Buffer
	code := run([]string{"--learners", "6", "--snapshots", "0", "--opponents", ""}, in, &out, &log, func(string) string { return "" })
	if code != 0 || !strings.Contains(out.String(), `no\\x1b[2J.bin`) || strings.Contains(out.String(), `\u001b`) {
		t.Errorf("exit %d: %s%s", code, &out, &log)
	}
}

package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-bot-poker-league/botpoker/starterbots/piranha/nn"
)

func TestWeightsRequired(t *testing.T) {
	path := filepath.Join(t.TempDir(), "piranha.bin")
	if bot, err := load(path); bot != nil || !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing weights: bot %T, err %v", bot, err)
	}
	data := make([]byte, nn.Size)
	copy(data, nn.WeightsMagic)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if bot, err := load(path); bot != nil || err == nil || !strings.Contains(err.Error(), "weights sha256") {
		t.Fatalf("unrecognized weights: bot %T, err %v", bot, err)
	}
}

// The weights' sha256 the bot loads is the one data.sha256 lists, which
// the Starter Bots' build stages the file by: a file that matches one
// matches the other.
func TestWeightsSHAIsTheListed(t *testing.T) {
	list, err := os.ReadFile("data.sha256")
	if err != nil {
		t.Fatal(err)
	}
	if want := weightsSHA + "  piranha.bin\n"; string(list) != want {
		t.Fatalf("data.sha256 is %q, want %q", list, want)
	}
}

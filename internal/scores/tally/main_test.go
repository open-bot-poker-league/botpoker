package tally

import (
	"os"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/testsqlite"
)

func TestMain(m *testing.M) {
	testsqlite.Unflushed()
	os.Exit(m.Run())
}

package report

import (
	"os"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/testsqlite"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
)

func TestMain(m *testing.M) {
	testsqlite.Unflushed()
	testtier.MemoryTemp()
	os.Exit(m.Run())
}

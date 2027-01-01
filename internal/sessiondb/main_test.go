package sessiondb

import (
	"os"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/testtier"
)

func TestMain(m *testing.M) {
	testtier.MemoryTemp()
	os.Exit(m.Run())
}

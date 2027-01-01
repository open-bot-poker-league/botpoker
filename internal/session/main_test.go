package session

import (
	"os"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
)

// TestMain compiles each guest once across test processes and runs.
func TestMain(m *testing.M) {
	arena.CacheCompiles(testtier.CompileCache())
	os.Exit(testtier.Main(m))
}

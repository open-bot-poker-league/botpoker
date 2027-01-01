package state

import (
	"os"
	"path/filepath"

	"github.com/open-bot-poker-league/botpoker/internal/cachework"
	"github.com/open-bot-poker-league/botpoker/internal/sessiondb"
)

// LockRun claims home until the returned function is called or this process
// exits. League commands use the mode that status can see as league activity.
// Under ownership, try to clear abandoned cache work before doing any new work.
func LockRun(home string, league bool) (func() error, error) {
	if err := os.MkdirAll(home, 0o700); err != nil {
		return nil, err
	}
	lock := sessiondb.LockOther
	if league {
		lock = sessiondb.Lock
	}
	unlock, err := lock(home)
	if err != nil {
		return nil, err
	}
	cachework.Recover(filepath.Join(home, "bots"))
	return unlock, nil
}

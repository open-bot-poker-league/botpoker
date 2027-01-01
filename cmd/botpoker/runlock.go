package main

import (
	"errors"

	"github.com/open-bot-poker-league/botpoker/internal/sessiondb"
	"github.com/open-bot-poker-league/botpoker/internal/state"
)

// beginRun is called only after parsing, so help never needs a home lock.
func beginRun(getenv func(string) string, league bool) (home string, unlock func() error, code int, err error) {
	home, err = state.Home(getenv)
	if err != nil {
		return "", nil, exitLocal, err
	}
	unlock, err = state.LockRun(home, league)
	if errors.Is(err, sessiondb.ErrLocked) {
		if league && sessiondb.LeagueLocked(home) {
			return "", nil, exitUsage, errors.New("botpoker is playing a league session on this computer already. Let it finish, or stop it there with Ctrl-C")
		}
		return "", nil, exitUsage, errors.New("another run is using this botpoker home. Let it finish, or stop it there with Ctrl-C")
	}
	if err != nil {
		return "", nil, exitLocal, err
	}
	return home, unlock, exitOK, nil
}

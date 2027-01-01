// Package state is botpoker's folder on the coach's computer: $BOTPOKER_HOME,
// or ~/.botpoker. It holds bots/, one folder per bot downloaded from the
// server or copied for a league session, and runs/, one folder per run:
//
//	bots/<fingerprint>/
//	runs/<UTC stamp>-<kind>/session.sqlite	(package sessiondb)
//	runs/<UTC stamp>-<kind>/results.json
//	runs/<UTC stamp>-<kind>/run.log
//	runs/<UTC stamp>-<kind>/output-tableN.txt
package state

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/fingerprint"
	"github.com/open-bot-poker-league/botpoker/internal/sessiondb"
)

// HomeEnv names the folder when set.
const HomeEnv = "BOTPOKER_HOME"

// Home is the state folder: $BOTPOKER_HOME if set (read through getenv),
// else .botpoker in the user's home folder.
func Home(getenv func(string) string) (string, error) {
	if h := getenv(HomeEnv); h != "" {
		return h, nil
	}
	u, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("no home folder (set %s): %w", HomeEnv, err)
	}
	return filepath.Join(u, ".botpoker"), nil
}

// Kinds of run, as results.json stores them. Beginner
// is botpoker starter's: the command was named beginner when the kinds
// were, and stored runs keep the name.
const (
	Beginner = "beginner"
	League   = "league"
	Table    = "table"
)

// Several is a report over several runs, which has a folder like a run's but
// is none.
const Several = "report"

// State is the state folder.
type State struct{ Dir string }

// Open is the state folder dir, made (private to the user) if it isn't there.
func Open(dir string) (*State, error) {
	for _, sub := range []string{"bots", "runs"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o700); err != nil {
			return nil, err
		}
	}
	return &State{Dir: dir}, nil
}

// BotDir is the folder a bot with fingerprint fp is kept in, bots/<fp>:
// one downloaded, or the copy of the coach's own that a league session
// plays. It names the folder only; whoever puts the bot there makes it.
// A fingerprint that isn't 64 lowercase hex digits is an error.
func (s *State) BotDir(fp string) (string, error) {
	if !fingerprint.Valid(fp) {
		return "", fmt.Errorf("%q is not a fingerprint", fp)
	}
	return filepath.Join(s.Dir, "bots", fp), nil
}

// RunDir is one run's folder and the files in it.
type RunDir struct {
	Dir     string
	DB      string // session.sqlite
	Results string // results.json
	Log     string // run.log
}

// CommandOf is the name of the command that makes runs of kind.
func CommandOf(kind string) string {
	if kind == Beginner {
		return "starter"
	}
	return kind
}

// NewRun makes the folder for a run of kind started at: runs/<stamp>-<kind>
// (-starter for Beginner), the stamp at's UTC time to the second
// (20261219T071600Z). A second run of the same kind in the same second
// gets -2, -3, ... after its kind.
func (s *State) NewRun(kind string, at time.Time) (RunDir, error) {
	if kind != Beginner && kind != Table && kind != Several {
		return RunDir{}, fmt.Errorf("no run kind %q", kind)
	}
	base := stamp(at) + CommandOf(kind)
	for n := 1; ; n++ {
		name := base
		if n > 1 {
			name = fmt.Sprintf("%s-%d", base, n)
		}
		dir := filepath.Join(s.Dir, "runs", name)
		err := os.Mkdir(dir, 0o700)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return RunDir{}, err
		}
		return RunIn(dir), nil
	}
}

func stamp(at time.Time) string { return at.UTC().Format("20060102T150405Z") + "-" }

// NewSession makes the folder for the league session id: runs/<stamp>-league-<id>,
// which package sessiondb finds it by. Every command for the session uses it.
func (s *State) NewSession(id string, at time.Time) (RunDir, error) {
	dir := filepath.Join(s.Dir, "runs", stamp(at)+League+"-"+id)
	return RunIn(dir), os.Mkdir(dir, 0o700)
}

// RunIn is the run in the folder dir.
func RunIn(dir string) RunDir {
	return RunDir{Dir: dir, DB: filepath.Join(dir, sessiondb.File), Results: filepath.Join(dir, "results.json"), Log: filepath.Join(dir, "run.log")}
}

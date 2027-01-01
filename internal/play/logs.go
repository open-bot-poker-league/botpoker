package play

import (
	"errors"
	"fmt"
	"strings"

	"github.com/open-bot-poker-league/botpoker/internal/session"
	"github.com/open-bot-poker-league/botpoker/internal/sessiondb"
	"github.com/open-bot-poker-league/botpoker/internal/tablelog"
)

// PlayFormat is the version of all that decides how a table plays: the rules,
// the sandbox with its fuel and limits, the stand-ins, what a bot is shown,
// and the table's log. A session is played on only by a botpoker of the
// same one. Raising it strands every table not finished, so lastWith is to
// name the botpoker that can still finish them.
const PlayFormat = 2

// lastWith is the last version of botpoker with each PlayFormat before this
// one.
var lastWith = map[int]string{
	1: "0.6.1", // then another Wasmtime, and fuel for listing a folder
}

// OtherFormat is why this botpoker can't play on a session of the given
// PlayFormat, "" if it can.
func OtherFormat(format int) string {
	if format == PlayFormat {
		return ""
	}
	if with := lastWith[format]; with != "" {
		return fmt.Sprintf("botpoker %s can finish it, and this version, which plays differently, can't", with)
	}
	return "a newer version of botpoker began it and can finish it, and this version, which plays differently, can't"
}

// noneToSpare is in the reason of a table that lost a try so. A table that
// lost one so in an earlier run may lack it: nothing else says it.
const noneToSpare = "At least once this computer had no memory or thread to spare for a bot"

// NoneToSpare is whether why, a TableResult's, says that this computer had too
// little memory, or too few threads, for a bot at the table.
func NoneToSpare(why string) bool { return strings.Contains(why, noneToSpare) }

// lost is why a table can never be finished after differed failed replays.
// last is how it ended the last time, if that is known, and noMemory whether
// this computer is known to have had too little memory for a bot at it.
func lost(differed int, last string, noMemory bool) string {
	if differed == tablelog.MaxReplays {
		why := "its saved hands came out differently each time they were played again"
		if last != "" {
			why += ", and the last time ended so: " + last
		}
		return why + ". Usually that is because a bot doesn't play the same way twice, though this computer can be the cause too"
	}
	why := "it has no tries left"
	if last != "" {
		why += ", and the last ended so: " + last
	}
	if noMemory {
		why += ". " + noneToSpare
	}
	return fmt.Sprintf("%s. A table has %d tries. It uses one up when botpoker or the computer is cut off while it plays, and when a bot's process has to be started again, except after that bot's first crash. Ctrl-C uses none, unless a bot's process has just stopped", why, tablelog.MaxTries)
}

// end gives t, which isn't Finished, its state as it ends, with why it stopped if
// that wasn't the run's end.
func (r *run) end(t *table, why error) {
	differs, stop := errors.Is(why, tablelog.ErrDiffers), errors.As(why, new(*session.Undecided))
	t.closeBots()
	if why != nil {
		var a asideError
		if errors.As(why, &a) {
			why = a.err
		}
		t.why = strings.TrimSuffix(why.Error(), ".")
		if differs && !stop { // which bot did is not known, only who acted last
			t.why = tablelog.ErrDiffers.Error()
		}
	}
	if t.log.Lost() {
		last, differed := t.why, t.log.FailedReplays()
		if differed == tablelog.MaxReplays && !(differs && stop) || errors.Is(why, tablelog.ErrNoTries) {
			last = ""
		}
		if r.setAside(t, lost(differed, last, t.tries.NoMemory)) {
			return
		}
	}
	next := "No bot is blamed, and another run can finish it."
	if stop { // t.why says already that no bot is blamed
		next = "Another run can finish it."
	}
	if n := t.saved(); t.why != "" && n > 0 {
		r.logf("table %d waits after hand %d: %s. %s\n", t.n, n, t.why, next)
	} else if t.why != "" {
		r.logf("table %d waits: %s. %s\n", t.n, t.why, next)
	}
}

// setAside ends t for good, as it can never be finished. It is false if that
// can't be saved.
func (r *run) setAside(t *table, why string) bool {
	if r.saved(r.db.PutAside(t.n, why)) != nil {
		return false
	}
	t.state, t.why = sessiondb.SetAside, why
	r.logf("table %d is set aside: %s. It can't be finished. The other tables aren't affected.\n", t.n, why)
	return true
}

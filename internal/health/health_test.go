package health

import (
	"strings"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
)

// Each kind of stop is counted apart and said for what it is: only the
// bot's own doing is put down to the bot.
func TestTextSaysWhoseDoing(t *testing.T) {
	var h Health
	h.Stop(1, string(arena.FaultTrap), "trap at decision 3 (hand 2): unreachable")
	h.Stop(2, string(arena.FaultDeadline), "deadline at decision 9 (hand 4): past the deadline")
	h.Stop(4, string(arena.FaultExit), "exit at decision 5 (hand 3): exit code 2")
	h.Stop(5, string(arena.FaultHost), "host at decision 1 (hand 1): host panic")
	h.Stop(6, kindNotLoaded, "gone")
	want := `Your bot stopped at 2 of 6 tables. After.
  First, at table 1: trap at decision 3 (hand 2): unreachable
Your bot could not be loaded at 1 of 6 tables. After.
  First, at table 6: gone
Your bot ran out of time and was stopped at 1 of 6 tables. After.
  First, at table 2: deadline at decision 9 (hand 4): past the deadline
  The time limit is wall-clock time, so a busy or sleeping computer can cause this too. Try again before you change your bot.
botpoker failed while running your bot at 1 of 6 tables. After.
  First, at table 5: host at decision 1 (hand 1): host panic
  This is a failure in botpoker, not in the bot. Please report it: botpoker feedback "what happened"
`
	if got := h.Text("Your bot", 6, "After."); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

// Failed decisions are counted over the tables, with their share and the
// first one's table and reason.
func TestFailedDecisions(t *testing.T) {
	var h Health
	h.Add(1, 1000, 0, 0, "")
	if got := h.Text("Your bot", 1, ""); got != "" {
		t.Errorf("a bot with no trouble: %q", got)
	}
	h.Add(2, 5000, 2000, 1, "decision 7 (hand 2): name 'pto' is not defined")
	h.Add(3, 4000, 500, 0, "later")
	want := `Your bot failed 2,501 of its 10,000 decisions (25.0%): 2,500 errors, 1 illegal move. A check or fold was played each time.
  First, at table 2: decision 7 (hand 2): name 'pto' is not defined
`
	if got := h.Text("Your bot", 3, ""); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	rare := Health{}
	rare.Add(1, 100000, 1, 0, "x")
	if got := rare.Failed(); !strings.Contains(got, "1 of its 100,000 decisions (under 0.1%): 1 error, 0 illegal moves") {
		t.Errorf("%s", got)
	}
}

// A bot's own words can't act on the terminal, break the lines or fill
// the results.
func TestReasonsAreTame(t *testing.T) {
	var h Health
	h.Add(1, 2, 1, 0, "a\x1b[2J\nb\xff"+strings.Repeat("x", 10*maxReason))
	if n := len([]rune(h.FirstFailed.Reason)); n > maxReason+1 {
		t.Errorf("%d characters kept", n)
	}
	got := h.Text("Your bot", 1, "")
	if strings.Contains(got, "\x1b") || strings.Count(got, "\n") != 2 {
		t.Errorf("%q", got)
	}
}

func TestCheck(t *testing.T) {
	for name, h := range map[string]Health{
		"more failed than asked": {Decisions: 1, Errors: 1, Illegal: 1},
		"a table past the last":  {Stops: []Event{{Table: 3}}},
		"a table twice":          {Stops: []Event{{Table: 1}, {Table: 1}}},
	} {
		if h.Check(2) == nil {
			t.Errorf("%s: no error", name)
		}
	}
	ok := Health{Decisions: 2, Errors: 1, Illegal: 1, Stops: []Event{{Table: 1}, {Table: 2}}}
	if err := ok.Check(2); err != nil {
		t.Error(err)
	}
}

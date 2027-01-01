package report

import (
	"bytes"
	"strings"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/health"
)

// both is r's summary and its full report.
func both(t *testing.T, r Results) map[string]string {
	t.Helper()
	got := map[string]string{}
	for name, print := range map[string]func(*bytes.Buffer) error{
		"summary": func(b *bytes.Buffer) error { return Summary(b, r) },
		"report":  func(b *bytes.Buffer) error { return Full(b, r) },
	} {
		var b bytes.Buffer
		if err := print(&b); err != nil {
			t.Fatal(err)
		}
		got[name] = b.String()
	}
	return got
}

// What broke opens the summary and the full report, and its reason is not
// said again below.
func TestABrokenBotIsSaidFirst(t *testing.T) {
	r := starterSample(runDir)
	r.Stopped, r.Seats[0].Fault = "fault", "exit at decision 9 (hand 4): exit code 2"
	h := &health.Health{}
	h.Add(1, 1000, 10, 0, "decision 3 (hand 1): boom")
	h.Stop(2, "exit", r.Seats[0].Fault)
	r.Seats[0].Health = h
	want := "Your bot stopped at 1 of 6 tables. The run ended there.\n" +
		"  First, at table 2: exit at decision 9 (hand 4): exit code 2\n" +
		"Your bot failed 10 of its 1,000 decisions (1.0%): 10 errors, 0 illegal moves. A check or fold was played each time.\n" +
		"  First, at table 1: decision 3 (hand 1): boom\n\n"
	for name, got := range both(t, r) {
		if !strings.HasPrefix(got, want) || strings.Contains(got, "Fault, ") {
			t.Errorf("%s:\n%s", name, got)
		}
	}
}

// An opponent that stops a run is named as the opponent, and nothing is
// said of the coach's bot; nor is it when Ctrl-C did.
func TestAnotherCauseIsNotYourBots(t *testing.T) {
	r := starterSample(runDir)
	r.Seats[0].Health = &health.Health{Decisions: 1000}
	r.Stopped, r.Seats[2].Fault = "fault", "deadline at decision 9 (hand 4): past the deadline"
	for name, got := range both(t, r) {
		if !strings.HasPrefix(got, "The run ended early because an opponent stopped, not your bot: bot c\n\n") ||
			!strings.Contains(got, "Fault, bot c: deadline at ") || strings.Contains(got, "Your bot stopped") {
			t.Errorf("%s:\n%s", name, got)
		}
	}
	r = starterSample(runDir)
	r.Seats[0].Health = &health.Health{Decisions: 1000}
	r.Stopped = "cancelled"
	for name, got := range both(t, r) {
		if strings.Contains(got, "Your bot stopped") || strings.Contains(got, "opponent stopped") || !strings.Contains(got, "Stopped early: cancelled\n") {
			t.Errorf("%s:\n%s", name, got)
		}
	}
}

// In a league session a stop ends only its table: tables never dealt
// (Ctrl-C) are not counted, and the stand-in is said.
func TestABrokenBotInASession(t *testing.T) {
	r := sessionSample(runDir)
	r.Tables = append(r.Tables, Table{Table: 3, Bots: r.Tables[0].Bots, Seed: 7, NotUploaded: "not played: stopped by Ctrl-C"})
	r.Scores.Tables = append(r.Scores.Tables, r.Scores.Tables[1])
	r.Scores.Tables[2].Table = 3
	h := &health.Health{}
	h.Stop(2, "deadline", "deadline at loading: past the deadline")
	r.Seats[0].Health, r.Stopped = h, "cancelled"
	for name, got := range both(t, r) {
		if !strings.HasPrefix(got, "Your bot ran out of time and was stopped at 1 of 2 tables. From there a stand-in checked or folded for it: ") ||
			!strings.Contains(got, "a busy or sleeping computer can cause this too") {
			t.Errorf("%s:\n%s", name, got)
		}
	}
}

// Of several of the coach's bots at a table, the one that broke is named.
func TestWhichOfYourBotsBroke(t *testing.T) {
	r := tableSample(runDir)
	r.Seats[0].Health = &health.Health{Decisions: 10}
	h := &health.Health{}
	h.Add(1, 10, 0, 1, "decision 1 (hand 1): not legal")
	r.Seats[2].Health = h
	for name, got := range both(t, r) {
		if !strings.HasPrefix(got, "Your bot bot c failed 1 of its 10 decisions (10.0%): 0 errors, 1 illegal move.") {
			t.Errorf("%s:\n%s", name, got)
		}
	}
}

// Results an older botpoker wrote, with a fault and no health, still say
// the fault, in the full report too.
func TestAnOlderRunsFault(t *testing.T) {
	r := starterSample(runDir)
	second := tableSample(runDir) // the second of the coach's bots broke
	r.Stopped, r.Seats[0].Fault = "fault", "trap at decision 1 (hand 1): x"
	second.Stopped, second.Seats[2].Fault = "fault", "trap at decision 1 (hand 1): x"
	for _, c := range []struct {
		r   Results
		bot string
	}{{r, "bot a"}, {second, "bot c"}} {
		for name, got := range both(t, c.r) {
			if !strings.Contains(got, "Fault, "+c.bot+": trap at decision 1") || strings.Contains(got, "an opponent stopped") {
				t.Errorf("%s:\n%s", name, got)
			}
		}
	}
}

// What broke is said the same whichever chair the coach's bot sits in.
func TestABrokenBotInAnotherChair(t *testing.T) {
	r := starterSample(runDir)
	for _, table := range r.Tables {
		table.Bots[0], table.Bots[4] = table.Bots[4], table.Bots[0]
	}
	h := &health.Health{}
	h.Stop(2, "exit", "exit at decision 9 (hand 4): exit code 2")
	r.Stopped, r.Seats[0].Fault, r.Seats[0].Health = "fault", h.Stops[0].Reason, h
	for name, got := range both(t, r) {
		if !strings.HasPrefix(got, "Your bot stopped at 1 of 6 tables. ") {
			t.Errorf("%s:\n%s", name, got)
		}
	}
	r.Seats[0].Fault, r.Seats[0].Health = "", &health.Health{Decisions: 9}
	r.Seats[2].Fault = "exit at decision 9 (hand 4): exit code 2"
	for name, got := range both(t, r) {
		if !strings.HasPrefix(got, "The run ended early because an opponent stopped, not your bot: bot c\n") || strings.Contains(got, "Your bot stopped") {
			t.Errorf("%s:\n%s", name, got)
		}
	}
}

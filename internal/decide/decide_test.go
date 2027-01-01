package decide

import "testing"

// when says of each step, by itself, all that must be so for it, where Next
// leans on the order of its cases.
var when = map[Step]func(f Facts) bool{
	NoAnswer: func(f Facts) bool { return !f.Answered },
	Settle:   func(f Facts) bool { return f.Answered && f.Closed },
	Start:    func(f Facts) bool { return looked(f) && f.Open == nil && fresh(f) },
	Over:     func(f Facts) bool { return looked(f) && f.Open == nil && !fresh(f) },
	IsOpen:   func(f Facts) bool { return looked(f) && f.Open != nil && fresh(f) },
	Send:     func(f Facts) bool { return works(f) && unsent(f) && !f.Did.Send },
	Play:     func(f Facts) bool { return works(f) && sent(f) && f.Command != Abandon && more(f) },
	Close: func(f Facts) bool {
		return works(f) && f.Command == Abandon && !unsent(f) && !f.Did.Close
	},
	StaysOpen: func(f Facts) bool {
		return works(f) && sent(f) && (f.Command != Abandon && !more(f) || f.Command == Abandon && (unsent(f) || f.Did.Close))
	},
}

func looked(f Facts) bool { return f.Answered && !f.Closed }
func fresh(f Facts) bool  { return f.Command == League && !f.Did.Start }
func works(f Facts) bool  { return looked(f) && f.Open != nil && !fresh(f) }
func unsent(f Facts) bool { return f.Open.Here == Saved && f.Open.Unsent }
func sent(f Facts) bool   { return !unsent(f) || f.Did.Send }
func more(f Facts) bool   { return f.Open.Here == Saved && f.Open.ToPlay && !f.Did.Play }

// every calls do with every combination of facts.
func every(do func(Facts)) {
	both := []bool{false, true}
	opens := []*Open{nil}
	for _, here := range []Here{Missing, Unreadable, Saved} {
		for _, unsent := range both {
			for _, play := range both {
				opens = append(opens, &Open{here, unsent, play})
			}
		}
	}
	for _, command := range []Command{League, Resume, Abandon} {
		for _, open := range opens {
			for bits := range 1 << 6 {
				bit := func(i int) bool { return bits>>i&1 == 1 }
				do(Facts{Command: command, Answered: bit(0), Closed: bit(1), Open: open,
					Did: Did{Send: bit(2), Start: bit(3), Play: bit(4), Close: bit(5)}})
			}
		}
	}
}

func TestEveryCombinationHasOneStep(t *testing.T) {
	seen := map[Step]bool{}
	every(func(f Facts) {
		got, on := Next(f), []Step{}
		for step, is := range when {
			if is(f) {
				on = append(on, step)
			}
		}
		if len(on) != 1 || on[0] != got {
			t.Fatalf("%+v, open %+v: %v by the conditions, and Next is %v", f, f.Open, on, got)
		}
		seen[got] = true
	})
	if len(seen) != len(when) || len(when) != int(StaysOpen) {
		t.Errorf("%d steps come up, of %d conditions and %d steps", len(seen), len(when), StaysOpen)
	}
}

// Whatever the server says meanwhile, a command that has tried a step doesn't
// try it again, so it ends.
func TestNoStepTwice(t *testing.T) {
	every(func(f Facts) {
		step := Next(f)
		if map[Step]bool{Send: f.Did.Send, Start: f.Did.Start, Play: f.Did.Play, Close: f.Did.Close}[step] {
			t.Fatalf("%+v, open %+v: %v again", f, f.Open, step)
		}
	})
}

// A command ends, even if nothing it tries ever comes to anything.
func TestEveryCommandEnds(t *testing.T) {
	every(func(f Facts) {
		f.Did = Did{}
		var took []Step
		for range 7 {
			step := Next(f)
			switch took = append(took, step); step {
			case Settle: // once for each session, by its fact
				f.Closed = false
			case Start, Send, Play, Close:
				f.Did.Take(step)
				if step == Start {
					f.Open = &Open{Saved, true, true}
				}
			default:
				return
			}
		}
		t.Fatalf("%+v, open %+v: %v, and no end", f, f.Open, took)
	})
}

// What an upload leaves unsent during play is sent even if something was sent
// before it, but only once.
func TestSendAfterPlay(t *testing.T) {
	f := Facts{Command: Resume, Answered: true, Open: &Open{Saved, true, true}}
	for _, want := range []Step{Send, Play, Send, StaysOpen} {
		step := Next(f)
		if step != want {
			t.Fatalf("%+v: %v, not %v", f.Did, step, want)
		}
		f.Did.Take(step)
	}
}

// Each step as a coach meets it.
func TestTheSteps(t *testing.T) {
	here := func(unsent, play bool) *Open { return &Open{Saved, unsent, play} }
	missing, damaged := &Open{}, &Open{Here: Unreadable}
	for _, c := range []struct {
		name string
		f    Facts // Answered, but in the first
		want Step
	}{
		{"no network", Facts{Command: Resume, Open: here(true, true)}, NoAnswer},

		{"league: a first session", Facts{}, Start},
		{"league: the last one ran out overnight", Facts{Closed: true}, Settle},
		{"league: and that is saved", Facts{}, Start},
		{"league after a crash", Facts{Open: here(true, true)}, IsOpen},
		{"league, started on the laptop", Facts{Open: missing}, IsOpen},
		{"league: just started", Facts{Open: here(false, true), Did: Did{Start: true}}, Play},
		{"league: an upload failed as it played", Facts{Open: here(true, false), Did: Did{Start: true, Play: true}}, Send},
		{"league: and fails again", Facts{Open: here(true, false), Did: Did{Start: true, Play: true, Send: true}}, StaysOpen},
		{"league: played to the end", Facts{Did: Did{Start: true, Play: true}}, Over},

		{"resume after a crash", Facts{Command: Resume, Open: here(true, true)}, Send},
		{"resume: those are sent", Facts{Command: Resume, Open: here(false, true), Did: Did{Send: true}}, Play},
		{"resume: one can't be sent now", Facts{Command: Resume, Open: here(true, true), Did: Did{Send: true}}, Play},
		{"resume: an upload failed as it played", Facts{Command: Resume, Open: here(true, false), Did: Did{Play: true}}, Send},
		{"resume: too little memory for the rest", Facts{Command: Resume, Open: here(false, true), Did: Did{Play: true}}, StaysOpen},
		{"resume: only tables set aside are left", Facts{Command: Resume, Open: here(false, false)}, StaysOpen},
		{"resume, started on the laptop", Facts{Command: Resume, Open: missing}, StaysOpen},
		{"resume, its database is damaged", Facts{Command: Resume, Open: damaged}, StaysOpen},
		{"resume, none open", Facts{Command: Resume}, Over},

		{"abandon with a table to send", Facts{Command: Abandon, Open: here(true, true)}, Send},
		{"abandon: it can't be sent now", Facts{Command: Abandon, Open: here(true, true), Did: Did{Send: true}}, StaysOpen},
		{"abandon: sent, or refused", Facts{Command: Abandon, Open: here(false, true), Did: Did{Send: true}}, Close},
		{"abandon, started on the laptop", Facts{Command: Abandon, Open: missing}, Close},
		{"abandon, its database is damaged", Facts{Command: Abandon, Open: damaged}, Close},
		{"abandon: closed, and still open", Facts{Command: Abandon, Open: here(false, true), Did: Did{Close: true}}, StaysOpen},
		{"abandon, none open", Facts{Command: Abandon}, Over},
	} {
		c.f.Answered = c.want != NoAnswer
		if got := Next(c.f); got != c.want {
			t.Errorf("%s: %v, not %v", c.name, got, c.want)
		}
	}
}

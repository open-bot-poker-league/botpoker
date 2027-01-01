// Package health is whether a coach's bot broke in a run: where it stopped
// and how many of its decisions failed. Text says it plainly, without
// blaming the bot for what may be this computer's or botpoker's doing.
package health

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/open-bot-poker-league/botpoker/internal/botlabel"
)

// Health is how one of the coach's bots held up over a run's tables.
type Health struct {
	Decisions   int     `json:"decisions"`    // decisions asked of it
	Errors      int     `json:"errors"`       // it returned an error or its code panicked: checked or folded for it
	Illegal     int     `json:"illegal"`      // its move was not legal: checked or folded for it
	FailedShare float64 `json:"failed_share"` // Errors and Illegal over Decisions, 0 to 1
	FirstFailed *Event  `json:"first_failed,omitempty"`
	Stops       []Event `json:"stops,omitempty"` // each table it stopped at, in table order
}

// Event is something that went wrong at a table.
type Event struct {
	Table  int    `json:"table"`          // from 1
	Kind   string `json:"kind,omitempty"` // a stop's: an arena.FaultKind, or play.FaultNotLoaded
	Reason string `json:"reason"`
}

// maxReason is the most of a reason that is kept and shown, in characters.
const maxReason = 500

// Add counts a table of decisions the bot was asked for there, of which
// errors and illegal failed, first being the first of those. Tables are
// added in order.
func (h *Health) Add(table, decisions, errors, illegal int, first string) {
	h.Decisions, h.Errors, h.Illegal = h.Decisions+decisions, h.Errors+errors, h.Illegal+illegal
	if h.Decisions > 0 {
		h.FailedShare = float64(h.Errors+h.Illegal) / float64(h.Decisions)
	}
	if errors+illegal > 0 && h.FirstFailed == nil {
		h.FirstFailed = &Event{Table: table, Reason: clip(first)}
	}
}

// Stop counts a table where the bot stopped, or was never loaded.
func (h *Health) Stop(table int, kind, reason string) {
	h.Stops = append(h.Stops, Event{Table: table, Kind: kind, Reason: clip(reason)})
}

// Check says what is wrong with h in a run of tables, if anything.
func (h *Health) Check(tables int) error {
	if h.Errors < 0 || h.Illegal < 0 || h.Errors+h.Illegal > h.Decisions {
		return fmt.Errorf("%d errors and %d illegal moves in %d decisions", h.Errors, h.Illegal, h.Decisions)
	}
	last := 0
	for _, s := range h.Stops {
		if s.Table <= last || s.Table > tables {
			return fmt.Errorf("a stop at table %d after table %d, of %d", s.Table, last, tables)
		}
		last = s.Table
	}
	return nil
}

// The fault kinds that may not be the bot's doing, and the one of a bot
// that never played. arena and play name them; the server's packages must
// not import arena, so they are repeated here and checked by a test.
const (
	kindDeadline  = "deadline"
	kindHost      = "host"
	kindCrash     = "crash"
	kindNotLoaded = "not loaded"
)

// Note is what to say after a fault of kind of the coach's own bot that may
// not be the bot's doing; "" for one that is.
func Note(kind string) string {
	if kind == kindDeadline {
		return outOfTime + " Try again before you change your bot."
	}
	return OpponentNote(kind)
}

const outOfTime = "The time limit is wall-clock time, so a busy or sleeping computer can cause this too."

// OpponentNote is Note for a bot that isn't the coach's to change.
func OpponentNote(kind string) string {
	switch kind {
	case kindDeadline:
		return outOfTime + " Try again."
	case kindCrash:
		return "No bot should be able to crash the process it runs in, so this is a bug in botpoker too. Please report it: botpoker feedback \"what happened\""
	case kindHost:
		return "This is a failure in botpoker, not in the bot. Please report it: botpoker feedback \"what happened\""
	}
	return ""
}

// Text says what went wrong, in whole lines, or "" if nothing did. who is
// the bot ("Your bot"), played how many tables dealt it a hand, and after
// what happened to a table once it stopped there.
func (h *Health) Text(who string, played int, after string) string {
	var b strings.Builder
	for _, g := range []struct{ kind, said string }{
		{"", who + " stopped at"},
		{kindNotLoaded, who + " could not be loaded at"},
		{kindDeadline, who + " ran out of time and was stopped at"},
		{kindCrash, who + " crashed the process it ran in at"},
		{kindHost, "botpoker failed while running " + lower(who) + " at"},
	} {
		var stops []Event
		for _, s := range h.Stops {
			if group(s.Kind) == g.kind {
				stops = append(stops, s)
			}
		}
		if len(stops) == 0 {
			continue
		}
		fmt.Fprintf(&b, "%s %d of %d %s. %s\n", g.said, len(stops), played, plural(played, "table"), after)
		fmt.Fprintf(&b, "  First, at table %d: %s\n", stops[0].Table, shown(stops[0].Reason))
		if note := Note(g.kind); note != "" {
			fmt.Fprintf(&b, "  %s\n", note)
		}
	}
	if failed := h.Failed(); failed != "" {
		fmt.Fprintf(&b, "%s %s\n", who, failed)
		if f := h.FirstFailed; f != nil {
			fmt.Fprintf(&b, "  First, at table %d: %s\n", f.Table, shown(f.Reason))
		}
	}
	return b.String()
}

// Failed says how many of the bot's decisions failed, as what follows its
// name, or "" if none did.
func (h *Health) Failed() string {
	n := h.Errors + h.Illegal
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("failed %s of its %s %s (%s): %s %s, %s illegal %s. A check or fold was played each time.",
		commas(n), commas(h.Decisions), plural(h.Decisions, "decision"), percent(h.FailedShare),
		commas(h.Errors), plural(h.Errors, "error"), commas(h.Illegal), plural(h.Illegal, "move"))
}

// group is the kinds Text counts together: every kind that is the bot's
// own doing is "".
func group(kind string) string {
	switch kind {
	case kindDeadline, kindHost, kindCrash, kindNotLoaded:
		return kind
	}
	return ""
}

// lower is "Your bot" within a sentence.
func lower(who string) string {
	if rest, ok := strings.CutPrefix(who, "Your"); ok {
		return "your" + rest
	}
	return who
}

// clip is s as it is kept: valid UTF-8, at most maxReason characters.
func clip(s string) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	if utf8.RuneCountInString(s) <= maxReason {
		return s
	}
	return string([]rune(s)[:maxReason]) + "…"
}

// shown is a reason on one line, with nothing a terminal would act on: a
// bot's own words are in it.
func shown(s string) string { return botlabel.Escape(strings.Join(strings.Fields(s), " ")) }

func plural(n int, word string) string {
	if n == 1 {
		return word
	}
	return word + "s"
}

// percent is a share above 0, never rounded down to nothing.
func percent(share float64) string {
	if share < 0.001 {
		return "under 0.1%"
	}
	return strconv.FormatFloat(100*share, 'f', 1, 64) + "%"
}

func commas(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

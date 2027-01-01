package main

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/botlabel"
	"github.com/open-bot-poker-league/botpoker/internal/client"
	"github.com/open-bot-poker-league/botpoker/internal/fingerprint"
	"github.com/open-bot-poker-league/botpoker/internal/play"
	"github.com/open-bot-poker-league/botpoker/internal/sessiondb"
)

// standing is how the open session stands: what status shows of it, and what
// package decide goes by.
type standing struct {
	Session    string     `json:"session"`
	Challenger string     `json:"challenger"`
	Name       string     `json:"name,omitempty"`
	Version    string     `json:"version,omitempty"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	Tables     int        `json:"tables"`
	Sent       int        `json:"sent"`
	// How the others stand here; null, not empty, if that isn't known.
	Unsent   []int  `json:"played_not_sent"`
	Left     []int  `json:"to_play"`
	SetAside []int  `json:"set_aside"`
	CantPlay string `json:"cant_play,omitempty"` // why this computer can't play the tables left
	Playing  bool   `json:"playing,omitempty"`   // a botpoker plays it here now

	canPlay  []int
	cantPlay string // CantPlay as people read it
}

// ended is a session that has closed.
type ended struct {
	Session  string    `json:"session"`
	ClosedAt time.Time `json:"closed_at"`
	Counted  int       `json:"counted"`
	Missing  int       `json:"missing"`
	cooldown time.Time
}

func endOf(word client.Session) *ended {
	e := &ended{Session: word.ID, ClosedAt: word.ClosedAt}
	for _, t := range word.Tables {
		if t.Status == "returned" {
			e.Counted++
		} else {
			e.Missing++
		}
	}
	return e
}

func (e *ended) counts() string {
	switch {
	case e.Missing == 0:
		return fmt.Sprintf("all %d tables count", e.Counted)
	case e.Counted == 0:
		return fmt.Sprintf("all %d tables are missing", e.Missing)
	}
	return fmt.Sprintf("%s, %d %s missing", tablesCount(e.Counted), e.Missing, isAre(e.Missing))
}

// standing is how v's open session stands.
func (s *sessionRun) standing(v view) *standing {
	o := v.open
	st := &standing{Session: o.ID, Challenger: o.Challenger, Tables: len(o.Tables)}
	if len(o.Bots) > 0 {
		st.Name, st.Version = o.Bots[0].Name, o.Bots[0].Version
	}
	if !o.ExpiresAt.IsZero() {
		st.ExpiresAt = &o.ExpiresAt
	}
	at := map[int]sessiondb.TableState{}
	known := v.here != nil && (v.here.Bad == nil || v.here.Tables != nil) // the file is here, and its tables were read
	if known {
		at = states(*v.here)
		st.Unsent, st.Left, st.SetAside = []int{}, []int{}, []int{}
	}
	var lost []lostTable
	for _, t := range o.Tables {
		switch {
		case t.Status == "returned":
			st.Sent++
		case !known:
		case at[t.N].State == sessiondb.Finished:
			st.Unsent = append(st.Unsent, t.N)
		case at[t.N].State == sessiondb.SetAside:
			st.SetAside = append(st.SetAside, t.N)
			lost = append(lost, lostTable{t.N, strings.TrimSuffix(at[t.N].Why, ".")})
		default:
			st.Left = append(st.Left, t.N)
		}
	}
	if st.CantPlay = s.cantPlay(v); st.CantPlay == "" {
		st.canPlay = st.Left
		var each []string
		for _, t := range lost {
			each = append(each, cantFinish(t.why, t.n))
		}
		st.CantPlay, st.cantPlay = strings.Join(each, "\n"), cantFinishAny(lost)
	} else {
		st.cantPlay = st.CantPlay
	}
	return st
}

// lostTable is a table that was set aside, and why.
type lostTable struct {
	n   int
	why string
}

// cantFinish says why table n can't be finished.
func cantFinish(why string, n int) string {
	return fmt.Sprintf("Table %d can't be finished: %s", n, why)
}

// cantFinishAny is what a coach reads of them all: tables with the same
// reason on one line, and what to do, once, if this computer is known to have
// been short of memory.
func cantFinishAny(lost []lostTable) string {
	var whys, lines []string
	by, short := map[string][]int{}, false
	for _, t := range lost {
		if by[t.why] == nil {
			whys = append(whys, t.why)
		}
		by[t.why] = append(by[t.why], t.n)
		short = short || play.NoneToSpare(t.why)
	}
	for _, why := range whys {
		if ns := by[why]; len(ns) > 1 {
			lines = append(lines, fmt.Sprintf("T%s can't be finished, each for this reason: %s", theTables(ns)[1:], why))
		} else {
			lines = append(lines, cantFinish(why, ns[0]))
		}
	}
	if short {
		lines = append(lines, "Close other programs before you play more.")
	}
	return strings.Join(lines, "\n")
}

// cantPlay is why this computer can play no table of v's open session, whatever
// is left of it, or "". Nothing else asks.
func (s *sessionRun) cantPlay(v view) string {
	switch {
	case v.here == nil:
		return "This session was started, but its database is missing. botpoker looked in\n" + s.runs() + ". Perhaps it's on another computer or in another folder."
	case v.here.Bad != nil:
		return fmt.Sprintf("This session's database is here, but it can't be read: %v", v.here.Bad)
	case v.here.PlayFormat != 0 && v.here.PlayFormat != play.PlayFormat:
		return "The tables left can't be played with this botpoker: " + play.OtherFormat(v.here.PlayFormat) + "."
	}
	if _, err := s.kept(v.open.Challenger); err != nil {
		return fmt.Sprintf("The copy of your bot that this session plays can't be used: %v", err)
	}
	return ""
}

// kept is botpoker's copy of the bot fp.
func (s *sessionRun) kept(fp string) (client.Bot, error) {
	dir, err := s.st.BotDir(fp)
	if err != nil {
		return client.Bot{}, err
	}
	return client.Kept(dir, fp)
}

// show writes how the coach stands, and what they can do next. It is what
// status prints, and every command that can't act.
func (s *sessionRun) show(ctx context.Context, v view) (st *standing, last *ended) {
	say := func(format string, a ...any) { fmt.Fprintf(s.log, format+"\n", a...) }
	if v.err != nil && v.err.code != exitLocal {
		say("The league couldn't be asked, so this is what is saved on this computer.")
		if s.account == "" {
			say("Whose session it is couldn't be checked either.")
		}
	}
	defer func() {
		if v.others > 0 {
			say("\nThis computer also has %s that you started with another sign-in or on another server.", sessionsOf(v.others))
		}
	}()
	if v.open == nil {
		if v.err != nil {
			say("No session saved here is known to be open.")
			return nil, nil
		}
		if last = s.last(ctx, v); last == nil {
			say("You have no session open.")
		} else {
			say("You have no session open. The last one ended on %s: %s.", day(last.ClosedAt), last.counts())
		}
		say("\nStart a new one:  %s", s.typed("league mybot.wasm"))
		return nil, last
	}
	st = s.standing(v)
	say("Session %s for %s", st.Session, st.bot())
	if st.Tables == 0 { // the server never answered the start, as far as is known
		say("It was asked for on this computer, but whether it started isn't known.")
		return st, nil
	}
	parts := []string{fmt.Sprintf("%d of %d tables sent", st.Sent, st.Tables)}
	for _, p := range []struct {
		ns   []int
		what string
	}{{st.Unsent, "played but not sent yet"}, {st.SetAside, "can't be finished"}, {st.Left, "left to play"}} {
		if len(p.ns) > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", len(p.ns), p.what))
		}
	}
	say("%s.", strings.Join(parts, ", "))
	if left := time.Until(*st.ExpiresAt); left > 0 {
		say("Open for another %s.", span(left))
	} else {
		say("Its time ran out %s ago.", span(-left))
	}
	if st.cantPlay != "" {
		say("%s", st.cantPlay)
	}
	if s.account == "" || v.unopened() { // what the others would do isn't known
		say("\nLook again:  %s", s.typed("status"))
		return st, nil
	}
	if s.name == "status" {
		if st.Playing = sessiondb.LeagueLocked(s.st.Dir); st.Playing {
			say("\nbotpoker is playing it on this computer now. Ctrl-C there stops it.")
			return st, nil
		}
	}
	resume, abandon := "Play the rest:", "Give it up:"
	switch {
	case v.here == nil:
		resume, abandon = "Where the database is:", "Give it up here:"
	case len(st.canPlay) == 0 && len(st.Unsent) > 0:
		resume = "Send what is played:"
	case len(st.canPlay) == 0:
		resume = ""
	}
	wide := max(len(resume), len(abandon))
	say("")
	if resume != "" {
		say("%-*s  %s", wide, resume, s.typed("resume"))
	}
	say("%-*s  %s    (%s)", wide, abandon, s.typed("abandon"), s.cost(v, st))
	return st, nil
}

// cost is what giving up the open session costs.
func (s *sessionRun) cost(v view, st *standing) string {
	gone := st.Tables - st.Sent - len(st.Unsent)
	means := ": 0 Finish\n Points each, a lower BB/100, and a 30-minute wait"
	switch {
	case v.here == nil:
		return fmt.Sprintf("%d tables would be missing, including any that are\n played there but not sent%s", gone, means)
	case gone == 0:
		return fmt.Sprintf("sends the %d", len(st.Unsent))
	case len(st.Unsent) > 0:
		return fmt.Sprintf("sends the %d, and the other %d would be missing%s", len(st.Unsent), gone, means)
	}
	return fmt.Sprintf("%d %s would be missing%s", gone, map[bool]string{true: "table", false: "tables"}[gone == 1], means)
}

// last is how the coach's last session here ended.
func (s *sessionRun) last(ctx context.Context, v view) *ended {
	if s.over != nil {
		return s.over
	}
	if n := len(v.closed); n > 0 {
		return endOf(v.closed[n-1].word)
	}
	for _, h := range slices.Backward(v.older) {
		if word, err := s.signed.OwnSession(ctx, h.ID); err == nil {
			return endOf(word)
		}
	}
	return nil
}

func (st *standing) bot() string {
	if st.Name == "" {
		return "the bot " + fingerprint.Short(st.Challenger)
	}
	return botlabel.Show(st.Name) + " " + botlabel.Show(st.Version)
}

// theTables names tables: "table 4", "tables 4 and 9".
func theTables(ns []int) string {
	words := make([]string, len(ns))
	for i, n := range ns {
		words[i] = strconv.Itoa(n)
	}
	if len(ns) == 1 {
		return "table " + words[0]
	}
	return "tables " + and(words)
}

func tablesCount(n int) string {
	if n == 1 {
		return "1 table counts"
	}
	return fmt.Sprintf("%d tables count", n)
}

func sessionsOf(n int) string {
	if n == 1 {
		return "a session"
	}
	return fmt.Sprintf("%d sessions", n)
}

func isAre(n int) string {
	if n == 1 {
		return "is"
	}
	return "are"
}

// span is d as people say it: "9 h 40 min".
func span(d time.Duration) string {
	m := int(d.Round(time.Minute).Minutes())
	if m < 60 {
		return fmt.Sprintf("%d min", m)
	}
	return fmt.Sprintf("%d h %d min", m/60, m%60)
}

// clock is t in the coach's zone, with its day if that isn't today.
func clock(t time.Time) string {
	t = t.Local()
	if t.Format(time.DateOnly) == time.Now().Format(time.DateOnly) {
		return t.Format("15:04")
	}
	return t.Format("15:04 on Monday, Jan 2")
}

// day is t in the coach's zone, with its day.
func day(t time.Time) string { return t.Local().Format("Monday, Jan 2, at 15:04") }

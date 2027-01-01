// Package tablelog keeps what one table of a league session has played, so
// that a table cut off can be dealt again, checked against what was saved
// and played on from there.
//
// Each line of a log is one thing that happened (lines.go). A line is only ever
// added at the end. Where the lines are kept is the caller's: package sessiondb
// has them.
//
// The caller tells the Log everything a table does, in order, whether it is
// played for the first time or again:
//
//	for each chair that plays: Load, then Loaded or LoadFailed
//	for each hand: Deal, then for each decision Ask, Fault if the bot
//	  stopped there, and Answer, and then End
//
// The Log compares what was saved, and saves what is new. It counts the
// table's tries itself, as the first call that may get a fresh time limit
// comes. So a caller cannot play on from a table that came out differently,
// and cannot forget to count a try.
//
// It can't notice a bot whose memory differs with no trace in its moves or
// fuel, or lines that somebody rewrote with checksums to match. A log that
// lacks its last lines looks like one in which they were never written.
package tablelog

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/open-bot-poker-league/botpoker/engine"
	"github.com/open-bot-poker-league/botpoker/sdk"
)

const (
	// MaxTries is how many tries a table has, the first time it is played
	// included.
	MaxTries = 3
	// MaxReplays is how many times a table may come out differently from
	// what was saved before it is lost.
	MaxReplays = 2
)

var (
	// ErrDamaged is a log that can't be trusted, or another table's, or this
	// one's with other bots, limits or rules.
	ErrDamaged = errors.New("the table's log is damaged")
	// ErrDiffers is a table that came out differently from what was saved.
	ErrDiffers = errors.New("the table played differently from what was saved")
	// ErrNoTries is a table with hands left to play and no try to play them.
	ErrNoTries = errors.New("the table has no tries left")
)

// Table is all that decides how a table plays. Its log's checksums start from
// it, so a log opens only for the same Table.
type Table struct {
	Table      int
	Seed       uint64
	Hands      int // the table's full length
	PlayFormat int // the version of the rules, the sandbox and its limits, and of the log
	Chairs     []Chair
}

// Chair is who sits in a chair.
type Chair struct {
	Fingerprint string
	Memory      int64 // the bot's memory limit, in bytes
	SitsOut     bool  // a stand-in plays the chair from the first hand
}

// Cost is what a call took from a bot and how it was answered, beside the
// move. A bot asked again must match it.
type Cost struct {
	Fuel    uint64
	Illegal bool // its move was illegal
	Error   bool // it replied with an error
}

// Fault is where a bot stopped for good, and why. Decision counts the
// chair's own decisions from 1; Hand and Decision are 0 for a load.
type Fault struct {
	Hand, Chair, Decision int
	Kind, Text            string
}

// Line is a line of a log, as it is kept.
type Line struct {
	Seq       int // from 1
	Text, Sum string
}

// Log is an open log, for one playing of its table. It is not safe for use
// by several goroutines, and nothing here stops two Logs of one table: the
// caller sees to that.
//
// After an error every later call returns it, and the table must not go on.
type Log struct {
	save func(l Line, hand bool) error
	seq  int
	sum  string // the last line's
	err  error

	saved state // what the lines say

	// This playing of the table.
	live    bool // it has used a try: what comes is new
	digest  digest
	ready   []bool // the chairs whose load is settled
	costs   []Cost // of the loads
	loading int    // the chair being loaded, or none
	hand    int    // the hand being played, or the last one played
	dealt   bool   // hand is being played
	asked   int    // the chair whose move is awaited, or none
	asks    []int  // each chair's decisions
	applied int    // how many of saved.faults have been applied
}

const none = -1

// Open is the log of t, to play t from its first hand, again or on from what
// lines hold: every line saved so far. save is to keep a line, and returns once
// a power cut doesn't take it back; a hand's may wait, to be kept with the
// hand. ErrDamaged means that the table can't be played on.
func Open(t Table, lines []Line, save func(l Line, hand bool) error) (*Log, error) {
	if len(t.Chairs) < 2 || t.Hands < 1 {
		return nil, fmt.Errorf("tablelog: a table of %d chairs and %d hands", len(t.Chairs), t.Hands)
	}
	head, err := json.Marshal(t)
	if err != nil {
		return nil, err
	}
	n := len(t.Chairs)
	l := &Log{save: save, sum: checksum("", string(head)), saved: newState(t), digest: newDigest(string(head)), ready: make([]bool, n), costs: make([]Cost, n),
		loading: none, asked: none, asks: make([]int, n)}
	for _, x := range lines {
		if x.Seq != l.seq+1 || x.Sum != checksum(l.sum, x.Text) {
			return nil, fmt.Errorf("%w: line %d doesn't match its checksum", ErrDamaged, x.Seq)
		}
		ln, err := parse(x.Text)
		if err == nil {
			err = l.saved.apply(ln)
		}
		if err != nil {
			return nil, fmt.Errorf("%w: line %d: %w", ErrDamaged, x.Seq, err)
		}
		l.seq, l.sum = x.Seq, x.Sum
	}
	switch s := &l.saved; {
	case s.differed == MaxReplays:
		l.err = ErrDiffers
	case s.noTries():
		l.err = ErrNoTries
	}
	return l, nil
}

// Tries is how many tries the table has used: those begun, less those a
// clean stop gave back.
func (l *Log) Tries() int { return l.saved.tries }

// FailedReplays is how many times the table came out differently from what
// was saved.
func (l *Log) FailedReplays() int { return l.saved.differed }

// Hands is how many hands are saved.
func (l *Log) Hands() int { return len(l.saved.hands) }

// Lost is whether the table can never be finished, once nobody plays it: it
// came out differently MaxReplays times, or it needs a try and has none. If
// only the last hand is missing and a bot stopped in it, a replay may end the
// table without a try. Whether it can shows as it is played, so Lost may turn
// true only then.
func (l *Log) Lost() bool {
	return l.saved.differed == MaxReplays || l.saved.noTries() || errors.Is(l.err, ErrNoTries)
}

// Live is whether what the table does now is new, so that a bot has its
// normal time limits. Until then it is a replay: a bot is only asked what it
// answered before, and being slow is not its fault.
func (l *Log) Live() bool { return l.live }

// Load comes before the bot in chair is loaded. loaded is whether it loaded
// before: then being slow to load now is not its fault. failed is how it
// failed to load before, if it did: then it is not loaded again.
func (l *Log) Load(chair int) (loaded bool, failed *Fault, err error) {
	if l.err != nil {
		return false, nil, l.err
	}
	if !l.saved.chair(chair) || l.ready[chair] || l.loading != none || l.hand > 0 {
		return false, nil, l.misused("load", chair)
	}
	switch l.saved.loads[chair] {
	case satOut:
		return false, nil, l.misused("load", chair)
	case loadFailed:
		l.ready[chair] = true
		f := l.saved.loadFaults[chair]
		return false, &f, nil
	case hasLoaded:
		loaded = true
	default:
		if err := l.begin(); err != nil {
			return false, nil, err
		}
	}
	l.loading = chair
	return loaded, nil, nil
}

// Loaded says that the bot in chair has loaded.
func (l *Log) Loaded(chair int, c Cost) error {
	if l.err != nil {
		return l.err
	}
	if l.loading != chair {
		return l.misused("loaded", chair)
	}
	l.loading, l.ready[chair], l.costs[chair] = none, true, c
	if l.saved.loads[chair] == hasLoaded {
		return nil
	}
	return l.add(line{kind: lineLoaded, chair: chair})
}

// LoadFailed says that the bot in chair failed to load, by its own fault. It
// is saved before LoadFailed returns.
func (l *Log) LoadFailed(chair int, kind, text string) error {
	if l.err != nil {
		return l.err
	}
	if l.loading != chair {
		return l.misused("load failed", chair)
	}
	if l.saved.loads[chair] == hasLoaded {
		return l.Differs()
	}
	l.loading, l.ready[chair] = none, true
	return l.add(line{kind: lineFault, digest: l.digest.sum(), fault: Fault{Chair: chair, Kind: kind, Text: text}})
}

// Deal begins a hand, from 1: its button, its cards in the order they are
// dealt, and each chair's chips.
func (l *Log) Deal(hand, button int, cards []engine.Card, stacks []int) error {
	if l.err != nil {
		return l.err
	}
	if l.dealt || hand != l.hand+1 || hand > l.saved.table.Hands || l.loading != none {
		return l.misused("deal", hand)
	}
	if hand == 1 {
		for i, how := range l.saved.loads {
			if !l.ready[i] && how != satOut {
				return l.misused("deal without loading", i)
			}
			l.digest.add('L', i, int(how))
			l.digest.cost(l.costs[i])
		}
	}
	if l.caughtUp() {
		if err := l.begin(); err != nil {
			return err
		}
	}
	l.hand, l.dealt = hand, true
	l.digest.add('D', hand, button)
	l.digest.add('C', ints(cards)...)
	l.digest.add('S', stacks...)
	return nil
}

// Ask comes before each decision, a stand-in's too. If it returns a Fault,
// the bot stopped here before: it isn't asked, and is out. The move played
// for it still goes to Answer.
func (l *Log) Ask(chair int) (*Fault, error) {
	if l.err != nil {
		return nil, l.err
	}
	if !l.dealt || l.asked != none || !l.saved.chair(chair) {
		return nil, l.misused("ask", chair)
	}
	l.asked = chair
	l.asks[chair]++
	if l.caughtUp() {
		return nil, l.begin()
	}
	if l.applied == len(l.saved.faults) {
		return nil, nil
	}
	f := l.saved.faults[l.applied]
	if f.Hand != l.hand || f.Chair != chair || f.Decision != l.asks[chair] {
		return nil, nil // End sees a fault that was never reached
	}
	if f.digest != l.digest.sum() {
		return nil, l.Differs()
	}
	l.applied++
	l.digest.stop(f.Fault)
	return &f.Fault, nil
}

// Fault says that the bot in chair, just asked, stopped for good, by its own
// fault. It is saved before Fault returns: only then may a stand-in act.
func (l *Log) Fault(chair int, kind, text string) error {
	if l.err != nil {
		return l.err
	}
	if l.asked != chair {
		return l.misused("fault", chair)
	}
	if !l.live {
		return l.Differs()
	}
	f := Fault{Hand: l.hand, Chair: chair, Decision: l.asks[chair], Kind: kind, Text: text}
	if err := l.add(line{kind: lineFault, digest: l.digest.sum(), fault: f}); err != nil {
		return err
	}
	l.applied++
	l.digest.stop(f)
	return nil
}

// Answer is the move played for chair, just asked, and what the call cost.
// The cost of a call that stopped the bot isn't kept, whatever c says: a
// replay doesn't make that call.
func (l *Log) Answer(chair int, a sdk.Action, c Cost) error {
	if l.err != nil {
		return l.err
	}
	if l.asked != chair {
		return l.misused("answer", chair)
	}
	if l.out(chair) {
		c = Cost{}
	}
	l.asked = none
	l.digest.add('A', chair, int(a.Kind), a.To)
	l.digest.cost(c)
	return nil
}

// out is whether a stand-in plays chair by now.
func (l *Log) out(chair int) bool {
	if how := l.saved.loads[chair]; how == satOut || how == loadFailed {
		return true
	}
	for _, f := range l.saved.faults[:l.applied] {
		if f.Chair == chair {
			return true
		}
	}
	return false
}

// End ends the hand with each chair's chips in play, and those moved off
// the table so far. A hand saved before must have come out the same; a new
// one is saved.
func (l *Log) End(stacks, off []int) error {
	if l.err != nil {
		return l.err
	}
	if !l.dealt || l.asked != none {
		return l.misused("end", l.hand)
	}
	l.digest.add('E', stacks...)
	l.digest.add('O', off...)
	l.dealt = false
	if l.applied < len(l.saved.faults) && l.saved.faults[l.applied].Hand <= l.hand {
		return l.Differs() // the table went past where a bot stopped
	}
	sum := l.digest.sum()
	if l.hand <= len(l.saved.hands) {
		if sum != l.saved.hands[l.hand-1] {
			return l.Differs()
		}
		return nil
	}
	return l.add(line{kind: lineHand, hand: l.hand, digest: sum})
}

// Restart comes before a bot that stopped is started again, to see whose
// doing that was. own is whether it crashed, trapped or exited, rather than
// being stopped from outside or standing still with the computer. The first
// such restart in a chair is free, once for the table's whole life; any
// other uses a try. A bot started again in a replay has no decision waiting:
// that is free, and for the caller to limit. A bot that wasn't being asked or
// loaded when it stopped costs nothing and doesn't come here.
func (l *Log) Restart(chair int, own bool) error {
	if l.err != nil {
		return l.err
	}
	if !l.saved.chair(chair) || l.loading != chair && l.asked != chair {
		return l.misused("restart", chair)
	}
	if !l.live {
		return nil
	}
	if own && !l.saved.judged[chair] {
		return l.add(line{kind: lineJudged, chair: chair})
	}
	return l.try()
}

// Stopped says that the table stops cleanly for now: before a deal, with
// everything it did saved. The try that this playing of it began with is
// given back, if it used one. The Log takes nothing more.
func (l *Log) Stopped() error {
	if l.err != nil {
		return l.err
	}
	if l.dealt || l.loading != none {
		return l.misused("stop", l.hand)
	}
	if l.live {
		if err := l.add(line{kind: lineStopped}); err != nil {
			return err
		}
	}
	l.err = errors.New("tablelog: the table was stopped")
	return nil
}

// Differs says that the table came out differently from what was saved, and
// saves that. The Log finds a difference in what it is told by itself; this
// is for one that the caller finds. It returns ErrDiffers, or why that
// couldn't be saved.
func (l *Log) Differs() error {
	if l.err != nil {
		return l.err
	}
	if l.live {
		return l.misused("differs", l.hand)
	}
	if err := l.add(line{kind: lineDiffered, hand: l.hand}); err != nil {
		return err
	}
	l.err = ErrDiffers
	return l.err
}

// caughtUp is whether everything saved has been played again.
func (l *Log) caughtUp() bool {
	played := l.hand
	if l.dealt {
		played--
	}
	return played >= len(l.saved.hands) && l.applied == len(l.saved.faults)
}

// begin uses a try, if this playing of the table hasn't yet.
func (l *Log) begin() error {
	if l.live {
		return nil
	}
	if err := l.try(); err != nil {
		return err
	}
	l.live = true
	return nil
}

// try uses a try.
func (l *Log) try() error {
	if l.saved.tries == MaxTries {
		l.err = ErrNoTries
		return l.err
	}
	return l.add(line{kind: lineTry})
}

// misused is a call out of order: a bug in the caller, whose table can't be
// trusted any more.
func (l *Log) misused(call string, n int) error {
	l.err = fmt.Errorf("tablelog: %s %d out of order, in hand %d", call, n, l.hand)
	return l.err
}

// add saves ln.
func (l *Log) add(ln line) error {
	if err := l.saved.apply(ln); err != nil {
		l.err = fmt.Errorf("tablelog: %w", err)
		return l.err
	}
	text := ln.String()
	l.seq, l.sum = l.seq+1, checksum(l.sum, text)
	l.err = l.save(Line{Seq: l.seq, Text: text, Sum: l.sum}, ln.kind == lineHand)
	return l.err
}

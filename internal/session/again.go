package session

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/room"
	"github.com/open-bot-poker-league/botpoker/internal/tablelog"
	"github.com/open-bot-poker-league/botpoker/sdk"
)

// A bot that stops may have done nothing wrong. A computer short of memory
// refuses a bot memory its limit allows, and the bot then traps or exits as
// it would for a bug of its own. The process it runs in may be stopped, or
// crash under another table's copy. Nothing the bot does or prints says
// which.
//
// But what a bot does depends only on what it is given, all but its
// deadlines. So a bot that stops is started again from nothing, alone, and
// asked everything again. If it stops in the same way at the same decision,
// with the computer able to give it all the memory it may ask for, the
// fault is its own. If it answers, the first stop was not its doing, and
// the table plays on with the bot started again, as if nothing had
// happened.
//
// If neither can be said, no bot is blamed: the table ends with an
// *Undecided.
//
// Each time a bot is started again it has a new time limit for the call it
// stopped in, so that is counted. A table has TableTries tries, its first
// play the first of them, and each bot one start more that is free, to see
// whether a stop was its own. Bots that stop as they load draw on the same
// count (Tries). A start that never got as far as that call gave no bot more
// time: the next one is not counted, but there are few of those too.
//
// A table with a log (Tries.Log) may be one that was cut off, which is
// played again up to where its log ends. There a bot is only asked what it
// answered before, so nothing it does is new: a bot that is slow, or whose
// process is lost, has done nothing wrong, and a start again gives it no new
// time and uses no try. If it does something else than it did, the table is
// not the one that was saved, and the log ends it.

// Repeater is a player whose stop can be checked by starting it again: a
// wasm bot.
type Repeater interface {
	sdk.Bot
	Faulter
	Answered() arena.Answer
	// Spare is whether the computer would now give the bot, where it runs,
	// all the memory it may still ask for.
	Spare() bool
	// Memory is the most memory the bot may use, in bytes.
	Memory() uint64
	SetDecisionTimeout(time.Duration)
	Close() error // gives back its memory; its Fault and Answered stay
}

// Undecided is a table given up because a bot stopped there and this
// computer could not show whether that was the bot's fault. It is not a
// fault of the bot's.
type Undecided struct {
	Entry int          // the entry it stopped as (0 for a load)
	Fault *arena.Fault // how it stopped
	Why   string       // "" if Err alone says it
	Err   error        // why it couldn't be started again, by Tries or this computer
}

func (u *Undecided) Error() string {
	why := u.Why
	if u.Err != nil {
		if why != "" {
			why += ", and "
		}
		why += u.Err.Error()
	}
	return fmt.Sprintf("it stopped, but %s, so it isn't blamed", why)
}

func (u *Undecided) Unwrap() error { return u.Err }

// Why an Undecided could not say whose fault a stop was.
const (
	shortOfMemory = "this computer doesn't have the memory the bot may use"
	hostFailed    = "botpoker itself failed while running it"
	dataUnread    = "this computer could not read its data"
	playsApart    = "it played differently when it was started again"
	wasLost       = "the process it ran in was stopped from outside or gave no answer"
	stoodStill    = "botpoker stood still for a while as it was thinking"
	tooOften      = "too many bots had to be started again at its table"
	slowReplay    = "this computer took too long to play its saved hands again"
)

// RepeatTimeout is the deadline of each call to a bot started again, until
// it has caught up. Those calls were answered in time once, and a busy
// computer may be slower now.
const RepeatTimeout = time.Minute

// TableTries is how many tries a table has, its first play included. Each
// start of a bot again uses one, but for the one that is free for each bot
// (Tries).
const TableTries = tablelog.MaxTries

// ErrNoTries is a table that has used them all.
var ErrNoTries = tablelog.ErrNoTries

// Tries counts the times a table's bots are started again, as they load
// (Settle) and as they play (Config.Tries). The zero value is a table that is
// on its first try.
type Tries struct {
	// Count, if set, keeps the count of tries in place of this one, on disk
	// say. It is asked before a bot is started again where that may give it
	// more time for a call, and refuses one that is too many with an error,
	// which ends the table with an *Undecided. own is whether the bot of
	// entry e crashed, trapped or exited, rather than being stopped from
	// outside or by botpoker, or failed by this computer.
	Count func(e int, own bool) error

	// Log, if set, is the table's: it counts the tries, in place of Count
	// too, and is told all that the table does. The caller asks its Load
	// before it calls Settle for a bot; Settle and Play do the rest. Each
	// entry that is a bot is then the first of its chair.
	Log *tablelog.Log

	// LoadStop, if set, is asked about a bot that stopped as it loaded, once
	// the stop has come again or was a timeout, and before it is saved: its
	// error is why that isn't the bot's doing, and ends the table.
	LoadStop func(e int, f *arena.Fault) error

	// NoMemory is whether, at any time so far, a bot stopped or couldn't be
	// started again as this computer had too little memory for it. A log
	// doesn't keep it, so it says nothing of an earlier run.
	NoMemory bool

	again     int // tries used after the first
	judged    map[int]bool
	uncounted int // how many bots were started again without asking (decide)
}

func (t *Tries) restart(e int, own bool) error {
	if t.Log != nil {
		return t.Log.Restart(e, own)
	}
	if t.Count != nil {
		return t.Count(e, own)
	}
	if own && !t.judged[e] {
		if t.judged == nil {
			t.judged = map[int]bool{}
		}
		t.judged[e] = true
		return nil
	}
	if 1+t.again >= TableTries {
		return ErrNoTries
	}
	t.again++
	return nil
}

// replaying is whether the table plays what its log holds already.
func (t *Tries) replaying() bool { return t.Log != nil && !t.Log.Live() }

// settled asks whose doing the load of entry e's bot p was, if it stopped, and
// tells the log how it ended.
func (t *Tries) settled(e int, p Repeater) error {
	f := p.Fault()
	if f != nil && t.LoadStop != nil {
		if err := t.LoadStop(e, f); err != nil {
			return err
		}
	}
	if t.Log == nil {
		return nil
	}
	if f == nil {
		return t.Log.Loaded(e, tablelog.Cost(p.Answered()))
	}
	if f.Kind == arena.FaultHost { // not the bot's, so nothing to save
		return &Undecided{Fault: f, Why: hostWhy(f)}
	}
	if err := t.Log.LoadFailed(e, string(f.Kind), f.Detail); err != nil {
		return unsaved(e, f, err)
	}
	return nil
}

// unsaved is f, the stop of entry e's bot, which the table's log did not
// take, for err: it is not the bot's then, but its coach is told of it.
func unsaved(e int, f *arena.Fault, err error) error {
	u := &Undecided{Entry: e, Fault: f, Err: err}
	if errors.Is(err, ErrDiffers) {
		u.Why = "it didn't when the table was played before"
	}
	return u
}

// hostWhy is why f, a FaultHost, is not the bot's.
func hostWhy(f *arena.Fault) string {
	if f.Unread {
		return dataUnread
	}
	return hostFailed
}

// These end what Tries, or its Count, doesn't count.
const (
	// maxStarts is how many times one stop has a bot started again. It is
	// more than a table's tries and the free start allow.
	maxStarts = TableTries + 1
	// maxUncounted is how many uncounted starts a table has, loads and play
	// together: one for each chair, as a process that ends takes its bot from
	// every table, and a bot started again has its own.
	maxUncounted = 6
)

// pauses are the waits before each time a bot is started again, the last
// for any more: other tables may end and give back their memory.
var pauses = []time.Duration{0, 5 * time.Second, 30 * time.Second}

// atOnce is how many bots are started again at one time, in all tables: a
// helper that dies stops its bot at every table.
var atOnce = make(chan struct{}, room.Restarts)

// late is whether f is an ordinary timeout. It is the bot's, and isn't
// checked: it depends on the time a call took, not only on what the bot was
// given. One in a call during which the process stood still says nothing.
func late(f *arena.Fault) bool { return f.Kind == arena.FaultDeadline && !f.Stalled }

// stop is how a bot stopped: its fault, and what the call cost.
type stop struct {
	fault  *arena.Fault
	answer arena.Answer
}

// same is whether two stops are one, and one that can count: what stopped
// the bot, where, and its call's fuel. The Kind may differ, as it depends
// on how much memory the bot held.
func (s stop) same(o stop) bool {
	f, g := s.fault, o.fault
	return f != nil && g != nil && f.Kind != arena.FaultLost && f.Kind != arena.FaultDeadline && f.Cause == g.Cause && f.Decision == g.Decision && f.Hand == g.Hand && s.answer == o.answer
}

// counts is whether f, if it comes again, is the bot's fault: it crashed,
// trapped or exited, rather than being stopped from outside or failed by this
// computer.
func counts(f *arena.Fault) bool {
	return f != nil && f.Kind != arena.FaultLost && f.Kind != arena.FaultDeadline && f.Kind != arena.FaultHost
}

// decide finds whose doing first, a bot's stop, was. try starts the bot again
// and asks it everything again. It gives the bot, and ok if that was asked
// the call it had stopped in and answered as before up to there.
//
// restart is asked right before a try whether it may be made, and refuses with
// an error; own is whether the stop to be repeated is one that counts. A bot
// that never began on that call leaves what restart allowed unused, so the
// next try is made without asking. So is every try in a replay. tries keeps
// count of those. memory is the most the bot may use.
//
// decide returns nil once it is settled: the last bot tried plays on, or
// has the Fault that is its own. A bot tried that settles nothing is
// closed.
//
// A FaultHost that comes again is settled too, but is never the bot's: it is
// botpoker's own failure. A load keeps it, by that name; a table it comes
// at is given up (again).
func decide(ctx context.Context, first stop, memory uint64, tries *Tries, restart func(own bool) error, try func() (p Repeater, ok bool, err error)) error {
	last, why := first, ""
	tries.NoMemory = tries.NoMemory || first.fault.NoMemory
	replay := tries.replaying()
	if replay && late(first.fault) {
		return &Undecided{Fault: first.fault, Why: slowReplay}
	}
	counted := replay || first.fault.Unasked // the time for the call under way is counted, and no bot has used it
	for i := 0; i < maxStarts; i++ {
		if counted && tries.uncounted == maxUncounted {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pauses[min(i, len(pauses)-1)]):
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case atOnce <- struct{}{}:
		}
		if ctx.Err() != nil { // a wait that was over too may have been picked
			<-atOnce
			return ctx.Err()
		}
		// Not before the waits: a run stopped in them has started nothing.
		if counted {
			tries.uncounted++
		} else if err := restart(counts(last.fault)); err != nil {
			<-atOnce
			if errors.As(err, new(*Undecided)) {
				return err
			}
			return &Undecided{Fault: first.fault, Why: why, Err: err}
		}
		room := arena.Spare(memory) // before it starts: a bot that has died can't be asked
		p, ok, err := try()
		<-atOnce
		if err != nil {
			tries.NoMemory = tries.NoMemory || arena.Refused(err)
			return err
		}
		if ok && (p.Fault() == nil || late(p.Fault()) && !replay) {
			return nil
		}
		spare := p.Spare() && room
		now := stop{p.Fault(), p.Answered()}
		tries.NoMemory = tries.NoMemory || !spare || now.fault != nil && now.fault.NoMemory
		counted = replay || !ok || now.fault.Unasked
		if ok && spare && now.same(last) {
			return nil
		}
		p.Close()
		switch {
		case replay && now.fault != nil && late(now.fault):
			return &Undecided{Fault: now.fault, Why: slowReplay}
		case !spare:
			why = shortOfMemory
		case now.fault != nil && now.fault.Unread:
			why = dataUnread
		case now.fault != nil && now.fault.Kind == arena.FaultLost:
			why = wasLost
		case now.fault != nil && now.fault.Stalled:
			why = stoodStill
		default:
			why = playsApart
			// now is the one to repeat if last was nobody's, or was the end of
			// a process that copies at other tables shared.
			if ok && now.fault != nil && (!counts(last.fault) || counts(now.fault) && last.fault.Kind == arena.FaultCrash) {
				last = now
			}
		}
	}
	return &Undecided{Fault: first.fault, Why: cmp.Or(why, tooOften)}
}

// Settle starts a bot, and again if it stops as it loads, until that is its
// own fault, or it isn't: the bot returned plays, or has the Fault that is
// its own. start starts it, again saying that it is not the first time: it
// is then to be alone, with RepeatTimeout for each call. tries counts that,
// for the table it is to be entry e of, and saves how the load ended if they
// have a Log. The error is start's, ctx's, the log's, or an *Undecided, which
// with a Log a FaultHost is too.
func Settle[P Repeater](ctx context.Context, tries *Tries, e int, start func(again bool) (P, error)) (P, error) {
	p, err := start(false)
	if err != nil {
		tries.NoMemory = tries.NoMemory || arena.Refused(err)
		return p, err
	}
	if p.Fault() == nil || late(p.Fault()) && !tries.replaying() {
		return logged(tries, e, p)
	}
	p.Close()
	err = decide(ctx, stop{p.Fault(), p.Answered()}, p.Memory(), tries, func(own bool) error { return tries.restart(e, own) }, func() (Repeater, bool, error) {
		if p, err = start(true); err == nil {
			p.SetDecisionTimeout(Limits().Filled().DecisionTimeout)
		}
		return p, true, err
	})
	if err != nil {
		return p, err
	}
	return logged(tries, e, p)
}

// logged is p, once its load is in the table's log. It is closed if it can't
// be.
func logged[P Repeater](tries *Tries, e int, p P) (P, error) {
	err := tries.settled(e, p)
	if err != nil {
		p.Close()
	}
	return p, err
}

// move is one decision of a table: the action played, and what the call
// cost the bot and whether it stopped there.
type move struct {
	action sdk.Action
	answer arena.Answer
	fault  *arena.Fault
}

// changed is Config.Changed for the player in seat.
func (t *table) changed(seat int) string {
	if t.cfg.Changed == nil {
		return ""
	}
	return t.cfg.Changed(t.chair[seat])
}

// record keeps the decision of the player in seat, for again.
func (t *table) record(seat int, a sdk.Action) {
	p := t.entry(seat).Player
	m := move{action: a, fault: faulted(p)}
	if r, ok := p.(Repeater); ok {
		m.answer = r.Answered()
	}
	t.moves = append(t.moves, m)
}

// again decides whose fault the stop of the player in seat was. It is
// asked with the bot still to act, a being the check or fold played for
// it. If the stop was the bot's own, a stands. If not, the player started
// again takes the seat, and its action is played.
func (t *table) again(seat int, a sdk.Action) (sdk.Action, error) {
	e := t.chair[seat]
	old, ok := t.entry(seat).Player.(Repeater)
	if !ok {
		return a, nil
	}
	old.Close()
	var b sdk.Action
	var r *table
	unchanged := func() error {
		if what := t.changed(seat); what != "" {
			return &Undecided{Fault: old.Fault(), Why: what}
		}
		return nil
	}
	restart := func(own bool) error {
		if err := unchanged(); err != nil { // it won't be started, which uses no try
			return err
		}
		return t.cfg.Tries.restart(e, own)
	}
	err := decide(t.cfg.ctx(), stop{old.Fault(), old.Answered()}, old.Memory(), t.cfg.Tries, restart, func() (p Repeater, ok bool, err error) {
		if err := unchanged(); err != nil {
			return nil, false, err
		}
		if p, err = t.cfg.Again(e); err != nil {
			return nil, false, err
		}
		t.entry(seat).Player = p
		if p.Fault() == nil && !p.Spare() {
			t.cfg.Tries.NoMemory = true
			return p, false, nil // it would prove nothing
		}
		b, r, ok, err = t.catchUp(e, p)
		return p, ok, err
	})
	if g := faulted(t.entry(seat).Player); err == nil && g != nil && g.Kind == arena.FaultHost {
		err = &Undecided{Fault: old.Fault(), Why: hostWhy(g)}
	}
	if err != nil {
		t.unsure = append(t.unsure, e)
		if u := (*Undecided)(nil); errors.As(err, &u) {
			u.Entry = e
		}
		return a, err
	}
	if faulted(t.entry(seat).Player) == nil {
		t.rands[seat] = r.rands[seat]
		return b, nil
	}
	return a, nil
}

// catchUp deals the table again, up to the decision it has reached, with
// the actions played, and asks p, entry e's player started again, each of
// that entry's decisions. ok is false if an answer differs from the one
// it gave before; else a is its action at the last decision, the one the
// table has yet to play. again is the table dealt.
func (t *table) catchUp(e int, p Repeater) (a sdk.Action, again *table, ok bool, err error) {
	if p.Fault() != nil || p.Answered() != t.loads[e] {
		return a, nil, false, nil
	}
	cfg := t.cfg
	cfg.Again, cfg.Stop, cfg.OnHand, cfg.Retire, cfg.Tries = nil, nil, nil, nil, nil
	seated := func(e int) sdk.Bot { return &ghost{t.res.Entries[e].Player, nil} }
	cfg.Players = make([]sdk.Bot, len(t.cfg.Players))
	for i := range cfg.Players {
		cfg.Players[i] = seated(i)
	}
	cfg.Replace = func(k int) (sdk.Bot, error) { return seated(len(cfg.Players) + k - 1), nil }
	r, err := newTable(cfg)
	if err != nil {
		return a, nil, false, err
	}
	for i := 0; ; i++ {
		if err := t.cfg.ctx().Err(); err != nil {
			return a, nil, false, err
		}
		for r.hand == nil || r.hand.Over() {
			if err := r.between(); err != nil {
				return a, nil, false, err
			}
			if r.done {
				return a, nil, false, fmt.Errorf("session: a table dealt again ended (%s) before hand %d", r.res.Stopped, t.k)
			}
		}
		seat := r.hand.ToAct()
		mine := r.chair[seat] == e
		if mine {
			if i == len(t.moves) && !t.cfg.Tries.replaying() { // it has caught up: this one is live
				p.SetDecisionTimeout(Limits().Filled().DecisionTimeout)
			}
			a = p.Act(r.state(seat))
		}
		if i == len(t.moves) {
			return a, r, mine, nil
		}
		m := t.moves[i]
		if mine && (p.Fault() != nil || a != m.action || p.Answered() != m.answer) {
			return a, nil, false, nil
		}
		if m.fault != nil {
			r.entry(seat).Player.(*ghost).stopped = m.fault
		}
		if err := r.play(m.action); err != nil {
			return a, nil, false, err
		}
	}
}

// ghost sits for a player at a table dealt again: it has the player's
// fingerprint, stops where it stopped, and is never asked to act before. Once
// it has stopped it checks or folds, as the player did.
type ghost struct {
	of      sdk.Bot
	stopped *arena.Fault
}

func (g *ghost) Act(s sdk.State) sdk.Action {
	if g.stopped != nil {
		return s.CheckOrFold()
	}
	panic("session: a player of a table dealt again was asked to act")
}

func (g *ghost) Fault() *arena.Fault {
	if f := faulted(g.of); f != nil && f.Decision == 0 { // it never loaded
		return f
	}
	return g.stopped
}

func (g *ghost) Fingerprint() string {
	if f, ok := g.of.(Fingerprinted); ok {
		return f.Fingerprint()
	}
	return ""
}

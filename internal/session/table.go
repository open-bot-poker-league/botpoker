// Package session plays tables of bots with real stacks, each table
// dealing a deterministic order of hands until a hand cap or a cutoff that
// is only ever applied between hands.
//
// Amounts are integers in hundredths of a big blind. The table's blinds are
// 50/100, so one unit is one chip and 100 units are a big blind.
package session

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/open-bot-poker-league/botpoker/engine"
	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/limits"
	"github.com/open-bot-poker-league/botpoker/internal/tablelog"
	"github.com/open-bot-poker-league/botpoker/sdk"
)

// The table's blinds and buy-in, in hundredths of a big blind (chips).
const (
	SmallBlind = BigBlind / 2
	BigBlind   = limits.BigBlind
	BuyIn      = 200 * BigBlind
	// Cap is the most chips a seat has in play: between hands, before the
	// deal, a seat with more moves the excess off the table (Entry.Off).
	Cap = limits.SeatChips
)

// Faulter is a player that can stop for good, as a wasm bot does
// (arena.Bot): once Fault is not nil it is out, and the table stands it up
// at the end of the hand.
type Faulter interface {
	Fault() *arena.Fault
}

// Fingerprinted is a player that has a fingerprint, which every chair's
// State shows for the chair it sits in (sdk.SeatState.Fingerprint). A
// player that is not, such as a stand-in that checks or folds, shows "".
type Fingerprinted interface {
	Fingerprint() string
}

// Named is a wasm bot with its fingerprint, which every chair's State
// shows for the chair it sits in.
type Named struct {
	*arena.Bot
	fingerprint string
}

// Name is b with fingerprint fp.
func Name(b *arena.Bot, fp string) Named { return Named{b, fp} }

func (n Named) Fingerprint() string { return n.fingerprint }

// NoChallenger is Config.Challenger for a table that is for no one bot:
// every chair is a defender.
const NoChallenger = -1

// Config is one table.
type Config struct {
	Seed    uint64
	Players []sdk.Bot // 2 to 9; a seat's index is its chair
	// Challenger is the chair of the bot the table is for, or NoChallenger.
	// If it faults the table ends after that hand, unless
	// ChallengerStandsUp; every other seat is a defender, and a defender
	// that faults stands up and Replace fills its chair.
	Challenger int
	// ChallengerStandsUp: a challenger that faults stands up and Replace
	// fills its chair, as a defender's is filled, and the table plays on.
	// Its replacement is not the challenger.
	ChallengerStandsUp bool
	// Replace is the kth replacement defender, from 1. It should depend only
	// on k (and the table's seed), so that a replay seats the same bots. A
	// table whose defenders may fault, or that replaces the busted, needs it.
	Replace func(k int) (sdk.Bot, error)
	// Retire, if set, is given each player that stands up, once it has
	// played its last hand and before anything takes its chair: whatever
	// it holds (a sandbox's memory) can go before its replacement starts.
	Retire func(sdk.Bot)
	// ReplaceBusted: a defender left with no chips stands up and Replace
	// fills its chair. Without it every seat with no chips rebuys in place.
	ReplaceBusted bool
	// HandCap is the most hands the table plays.
	HandCap int
	// Stop, if set, is asked before every hand after the first whether to
	// stop now: the only place a table can be cut off, so a hand once
	// started is always finished. played is the hands played so far.
	Stop func(played int) bool
	// OnHand, if set, is called after every hand.
	OnHand func(HandRecord)
	// EndOnOutgrowth: a seat, the challenger's or a defender's, that has
	// outgrown its memory (a memory fault) ends the table before the next
	// hand, Stopped "outgrowth", instead of standing up for a replacement.
	// The hand it outgrew in is played out, its seat checking or folding,
	// and counts.
	EndOnOutgrowth bool
	// Again, if set, starts the bot of entry e again from nothing, as it
	// was first started, once it has stopped and been closed, with
	// RepeatTimeout for each call. The table then asks it everything it
	// asked before, and only a bot that stops again in the same way is at
	// fault (again.go). Without Again the first stop stands.
	Again func(e int) (Repeater, error)
	// Tries, with Again, counts the times a bot is started again. nil is a
	// count of the table's own; a table whose bots had to be loaded gives the
	// one that Settle was given.
	//
	// If it has a Log, the table is played again up to where that ends, and
	// from there on for the first time. Play returns no error only if the
	// table did what the log holds, and all of it is saved. ErrDiffers is a
	// table that did something else. An *Undecided, or ErrLongReplay, in a
	// replay is this computer's trouble, and the log is as good as before. A
	// table Stopped "stop" may be played again, and is given back its try if
	// it was stopped between hands. Replacements must be stand-ins, not bots
	// that can stop.
	Tries *Tries
	// Changed, if set (with Again), says how what entry e's bot was given to
	// play with, its files, has changed since, "" if it hasn't. A bot that
	// stops, on its deadline too, isn't at fault once that has changed: the
	// table ends with an *Undecided.
	Changed func(e int) string
	// Context, if set, ends a wait for memory before a bot is started
	// again: the table is then Stopped "stop".
	Context context.Context
}

func (c Config) ctx() context.Context {
	if c.Context == nil {
		return context.Background()
	}
	return c.Context
}

// HandRecord is a finished hand.
type HandRecord struct {
	Hand   int
	Button int
	Ring   *engine.RingHand // the hand itself: its log, board and holes
	Net    []int            // each chair's result in the hand
	Stacks []int            // each chair's chips after it, before any rebuy
	Off    []int            // each chair's entry's chips off the table as it was played (Entry.Off)
	Seated []int            // each chair's entry: an index into Result.Entries
}

// Entry is one bot's time in a chair: from the hand it sat down for to the
// last it played, with what it bought and what it left with. A seat that
// stands up takes its chips with it, those off the table included.
type Entry struct {
	Chair      int
	Player     sdk.Bot
	Challenger bool
	From, To   int // hands; To < From if it never played one
	Stack      int // chips at the end, or when it stood up
	Bought     int // the first buy-in and every rebuy
	Rebuys     int
	// Off is the chips moved off the table: a seat holding more than Cap
	// between hands keeps Cap in play and moves the rest here, where no pot
	// can reach it. It counts in Net; it never comes back into play.
	Off   int
	Net   int          // Stack + Off - Bought
	Fault *arena.Fault // why it stood up, if it did
}

// Result is how a table went.
type Result struct {
	Hands int
	// Stopped is why no more hands were played: "cap", "stop", "fault"
	// (the challenger faulted, without ChallengerStandsUp), "outgrowth" (a seat outgrew its memory:
	// Config.EndOnOutgrowth), or "error" (a move a player was asked for
	// could not be played, or the table could not seat or deal; Play
	// returns the error, and the hand it stopped in is not counted). A
	// challenger that faults in the hand that reaches the cap leaves
	// "cap"; its Entry has the Fault. A table that could not tell a bot's
	// fault from this computer's is an "error" too, and its error an
	// *Undecided.
	Stopped string
	Entries []Entry // every bot that sat at the table, in the order it sat down
}

// Deck is the cards of hand k at a table with this seed: drawn from its
// own stream (seeds.go), so no hand's cards depend on how many hands came
// before.
func Deck(seed uint64, hand, seats int) []engine.Card {
	p := deckStream(seed, uint64(hand)).Perm(52)
	cs := make([]engine.Card, engine.RingCards(seats))
	for i := range cs {
		cs[i] = engine.Card(p[i])
	}
	return cs
}

// maxReplace is how many replacements in a row may fail to load before the
// table gives up: a pool that cannot seat a bot is the host's problem.
const maxReplace = 10

// ErrDiffers is a table with a log that did something else than was saved.
var ErrDiffers = tablelog.ErrDiffers

// ErrLongReplay is a table that this computer was too slow to play again
// (ReplayTimeout).
var ErrLongReplay = errors.New("this computer took too long to play the table's saved hands again")

// ReplayTimeout is the most time a table's saved hands may take to be played
// again: at 600 hands 48 seconds a hand, or nine decisions that take their
// full 5 seconds each. (A var for the tests.)
var ReplayTimeout = 8 * time.Hour

// Play plays a table to its end. The caller keeps the players, the
// replacements included (Result.Entries), and closes them.
func Play(cfg Config) (Result, error) {
	t, err := newTable(cfg)
	if err != nil {
		return Result{}, err
	}
	for !t.done {
		if err := t.advance(); err != nil {
			return t.result(), err
		}
	}
	return t.result(), nil
}

// table is a table being played, a hand at a time (advance).
type table struct {
	cfg      Config
	res      Result
	chair    []int        // each chair's entry
	rands    []*rand.Rand // each chair's Rand: its entry's
	entries  int          // the entries sat so far: the next one's number, which names its Rand
	replaced int
	button   int              // of the next hand
	k        int              // the current hand's number; 0 before the first
	hand     *engine.RingHand // the current hand, or the last one
	stacks   []int            // each chair's chips as the current hand began
	// For State.Ended: the hands that ended and some chair's bot has not yet
	// been shown, by number; and for each chair, the first of them its bot
	// is shown at its next decision (unseen), and what it is shown in hand
	// shownIn.
	over    map[int]*engine.RingHand
	unseen  []int
	shown   [][]sdk.HandEnd
	shownIn []int
	// fingerprints is each chair's bot's, for its State (Fingerprinted).
	fingerprints []string
	done         bool
	err          error // a table that failed stays failed
	// moves is every decision so far, and loads each entry's load, for a
	// bot that is started again (Config.Again only).
	moves []move
	loads []arena.Answer
	// unsure is the entry whose stop could not be said to be its own, or
	// that the log didn't take, if that ended the table.
	unsure []int
	// replay is whether the table plays what its log holds, since began: its
	// bots have RepeatTimeout for a decision until it is over.
	replay bool
	began  time.Time
}

// newTable seats a table's players and places its button, if cfg can be
// a table. No hand is dealt until the first advance.
func newTable(cfg Config) (*table, error) {
	n := len(cfg.Players)
	if n < 2 || n > 9 {
		return nil, fmt.Errorf("session: a table has 2 to 9 seats, not %d", n)
	}
	if cfg.HandCap < 1 {
		return nil, fmt.Errorf("session: hand cap %d", cfg.HandCap)
	}
	if cfg.Challenger != NoChallenger && (cfg.Challenger < 0 || cfg.Challenger >= n) {
		return nil, fmt.Errorf("session: challenger chair %d of %d", cfg.Challenger, n)
	}
	if cfg.ReplaceBusted && cfg.Replace == nil {
		return nil, fmt.Errorf("session: a table that replaces the busted needs Replace")
	}
	if cfg.Tries == nil {
		cfg.Tries = new(Tries)
	}
	if cfg.Tries.Log != nil && (cfg.Again == nil || cfg.ReplaceBusted || cfg.EndOnOutgrowth) {
		return nil, fmt.Errorf("session: a table with a log starts bots again, and doesn't replace the busted or end on outgrowth")
	}
	t := &table{cfg: cfg, chair: make([]int, n), rands: make([]*rand.Rand, n),
		over: map[int]*engine.RingHand{}, unseen: make([]int, n), shown: make([][]sdk.HandEnd, n), shownIn: make([]int, n),
		fingerprints: make([]string, n)}
	t.res.Stopped = "cap"
	for i, p := range cfg.Players {
		t.sit(i, p)
	}
	t.challenger()
	t.button = stream(cfg.Seed, "button", 0).IntN(len(cfg.Players))
	if cfg.Tries.replaying() {
		t.replay, t.began = true, time.Now()
		t.setTimeouts(RepeatTimeout)
	}
	return t, nil
}

// setTimeouts gives every bot at the table d for a decision.
func (t *table) setTimeouts(d time.Duration) {
	for i := range t.chair {
		if r, ok := t.entry(i).Player.(Repeater); ok {
			r.SetDecisionTimeout(d)
		}
	}
}

// caughtUp ends the replay, if the log says that what comes now is new.
func (t *table) caughtUp() {
	if t.replay && !t.cfg.Tries.replaying() {
		t.replay = false
		t.setTimeouts(Limits().Filled().DecisionTimeout)
	}
}

// challenger marks the challenger's entry, if the table has one.
func (t *table) challenger() {
	if t.cfg.Challenger != NoChallenger {
		t.res.Entries[t.chair[t.cfg.Challenger]].Challenger = true
	}
}

// advance plays the table forward: with no hand in progress it starts the
// next one (or ends the table: done), then plays the hand to its end. An
// error ends the table for good.
func (t *table) advance() error {
	if t.err != nil || t.done {
		return t.err
	}
	if t.hand == nil || t.hand.Over() {
		if err := t.between(); err != nil {
			return t.fail(err)
		}
		if t.done {
			return nil
		}
	}
	for !t.hand.Over() {
		seat := t.hand.ToAct()
		if err := t.ask(seat); err != nil {
			return t.fail(err)
		}
		p := t.entry(seat).Player
		sound := faulted(p) == nil
		a := p.Act(t.state(seat))
		if t.cfg.Again != nil {
			if f := faulted(p); sound && f != nil && (!late(f) || t.replay || t.changed(seat) != "") {
				b, err := t.again(seat, a)
				if err != nil && t.cfg.ctx().Err() != nil {
					t.res.Stopped, t.done = "stop", true
					return nil
				}
				if err != nil {
					return t.fail(err)
				}
				a = b
			}
			t.record(seat, a)
		}
		if err := t.answered(seat, sound, a); err != nil {
			return t.fail(err)
		}
		if err := t.play(a); err != nil {
			return t.fail(fmt.Errorf("session: hand %d, seat %d (%T): %w", t.k, seat, p, err))
		}
	}
	return nil
}

// ask tells the log that the player in seat is to act. If its bot stopped
// here when the hand was played before, it is stopped now, without being
// asked.
func (t *table) ask(seat int) error {
	log := t.cfg.Tries.Log
	if log == nil {
		return nil
	}
	f, err := log.Ask(seat)
	if err != nil {
		return err
	}
	t.caughtUp()
	if f == nil {
		return nil
	}
	e := t.entry(seat)
	if r, ok := e.Player.(Repeater); ok {
		r.Close()
	}
	e.Player = &ghost{e.Player, &arena.Fault{Kind: arena.FaultKind(f.Kind), Decision: f.Decision, Hand: f.Hand, Detail: f.Text}}
	return nil
}

// answered tells the log what the player in seat did: a, and, if it was
// sound before, whether it has stopped, which is then its own fault.
func (t *table) answered(seat int, sound bool, a sdk.Action) error {
	log := t.cfg.Tries.Log
	if log == nil {
		return nil
	}
	p := t.entry(seat).Player
	if f := faulted(p); sound && f != nil {
		if err := log.Fault(seat, string(f.Kind), f.Detail); err != nil { // not saved, so not held against it
			t.unsure = append(t.unsure, t.chair[seat])
			return unsaved(t.chair[seat], f, err)
		}
	}
	var c tablelog.Cost
	if r, ok := p.(Repeater); ok {
		c = tablelog.Cost(r.Answered())
	}
	return log.Answer(seat, a, c)
}

// state is what the player in seat, to act, is shown.
func (t *table) state(seat int) sdk.State {
	s := sdk.RingState(t.hand, t.k, seat, BigBlind, t.rands[seat])
	for i := range s.Seats {
		s.Seats[i].Fingerprint = t.fingerprints[i]
	}
	s.Ended = t.ended(seat)
	return s
}

// fail ends the table with err: done, Stopped "error", and every later
// advance returns err.
func (t *table) fail(err error) error {
	t.err, t.done, t.res.Stopped = err, true, "error"
	return err
}

// between runs the table between hands: the hand cap ends it; then a
// faulted challenger; then the cutoff; then busted defenders stand up and
// are replaced, if the table replaces the busted, and then faulted ones
// (a replacement that faulted at load included); every seat with no chips
// left rebuys, every seat with more than Cap moves the excess off the
// table, and the next hand is dealt.
func (t *table) between() error {
	k, log := t.k+1, t.cfg.Tries.Log
	if k > t.cfg.HandCap {
		t.done = true
		return nil
	}
	if t.cfg.Tries.replaying() && time.Since(t.began) > ReplayTimeout {
		return ErrLongReplay
	}
	if t.cfg.EndOnOutgrowth {
		for i := range t.chair {
			if e := t.entry(i); outgrew(e.Player) {
				e.Fault = faulted(e.Player)
				t.res.Stopped, t.done = "outgrowth", true
				return nil
			}
		}
	}
	if t.cfg.Challenger != NoChallenger && !t.cfg.ChallengerStandsUp {
		if c := t.entry(t.cfg.Challenger); faulted(c.Player) != nil {
			c.Fault = faulted(c.Player)
			t.res.Stopped, t.done = "fault", true
			return nil
		}
	}
	if k > 1 && t.cfg.Stop != nil && t.cfg.Stop(k-1) {
		if log != nil {
			if err := log.Stopped(); err != nil {
				return err
			}
		}
		t.res.Stopped, t.done = "stop", true
		return nil
	}
	// The busted first, so that a replacement that faulted at load is stood
	// up by standUp's bounded check, like any other, before the deal.
	if err := t.replaceBusted(); err != nil {
		return err
	}
	if err := t.standUp(k); err != nil {
		return err
	}
	n := len(t.chair)
	t.stacks = make([]int, n)
	for i := range t.stacks { // rebuy in place, or move chips off, between hands
		e := t.entry(i)
		if e.Stack == 0 {
			e.Stack = BuyIn
			e.Bought += BuyIn
			e.Rebuys++
		}
		if e.Stack > Cap {
			e.Off += e.Stack - Cap
			e.Stack = Cap
		}
		t.stacks[i] = e.Stack
	}
	deck := Deck(t.cfg.Seed, k, n)
	h, err := engine.NewRingHand(t.stacks, t.button, SmallBlind, BigBlind, deck)
	if err != nil {
		return err
	}
	if log != nil {
		if err := log.Deal(k, t.button, deck, t.stacks); err != nil {
			return err
		}
	}
	t.hand, t.k = h, k
	return nil
}

// play plays a on the current hand, and settles the hand if that ends it.
func (t *table) play(a sdk.Action) error {
	if err := sdk.PlayRing(t.hand, a); err != nil {
		return err
	}
	if !t.hand.Over() {
		return nil
	}
	n := len(t.chair)
	rec := HandRecord{Hand: t.k, Button: t.hand.Button, Ring: t.hand, Net: make([]int, n), Stacks: make([]int, n),
		Off: make([]int, n), Seated: append([]int(nil), t.chair...)}
	for i, s := range t.hand.Seats {
		rec.Stacks[i], rec.Net[i], rec.Off[i] = s.Stack, s.Stack-t.stacks[i], t.entry(i).Off
	}
	if log := t.cfg.Tries.Log; log != nil {
		if err := log.End(rec.Stacks, rec.Off); err != nil {
			return err
		}
	}
	for i := range t.chair {
		e := t.entry(i)
		e.Stack, e.To = rec.Stacks[i], t.k
	}
	t.res.Hands = t.k
	t.over[t.k] = t.hand
	if t.cfg.OnHand != nil {
		t.cfg.OnHand(rec)
	}
	t.button = (t.button + 1) % n
	return nil
}

func (t *table) entry(chair int) *Entry { return &t.res.Entries[t.chair[chair]] }

// sit seats p in the chair with a buy-in, from the next hand, as the
// table's next entry: its Rand is the "entry" stream of its number.
func (t *table) sit(chair int, p sdk.Bot) {
	t.res.Entries = append(t.res.Entries, Entry{Chair: chair, Player: p, From: t.res.Hands + 1, To: t.res.Hands,
		Stack: BuyIn, Bought: BuyIn})
	t.chair[chair] = len(t.res.Entries) - 1
	if t.cfg.Again != nil {
		var load arena.Answer
		if r, ok := p.(Repeater); ok {
			load = r.Answered()
		}
		t.loads = append(t.loads, load)
	}
	t.rands[chair] = EntryRand(t.cfg.Seed, t.entries)
	t.entries++
	t.unseen[chair], t.shown[chair], t.shownIn[chair] = t.res.Hands+1, nil, 0
	t.fingerprints[chair] = ""
	if f, ok := p.(Fingerprinted); ok {
		t.fingerprints[chair] = f.Fingerprint()
	}
}

// ended is State.Ended for chair's decision in the current hand: the
// hands that ended since its bot's last decision in an earlier hand, or
// since it sat down. A bot is shown each hand once, in the next hand it
// has a decision in, at every decision of that hand.
func (t *table) ended(chair int) []sdk.HandEnd {
	if t.shownIn[chair] != t.k {
		var es []sdk.HandEnd
		for k := t.unseen[chair]; k < t.k; k++ {
			if h := t.over[k]; h != nil { // a hand dealt over (every seat all-in from the blinds) is not one
				es = append(es, sdk.RingEnd(h, k, chair))
			}
		}
		t.shown[chair], t.shownIn[chair], t.unseen[chair] = es, t.k, t.k
		t.forget()
	}
	return t.shown[chair]
}

// forget drops the ended hands no chair's bot will be shown again.
func (t *table) forget() {
	keep := t.k
	for _, k := range t.unseen {
		keep = min(keep, k)
	}
	for k := range t.over {
		if k < keep {
			delete(t.over, k)
		}
	}
}

// standUp, before hand k, stands up every seat that has faulted (the
// challenger only with ChallengerStandsUp: otherwise its fault has already
// ended the table) and seats a replacement, until each chair's bot has
// not faulted.
func (t *table) standUp(k int) error {
	for i := range t.chair {
		for tries := 0; ; tries++ {
			e := t.entry(i)
			if e.Fault = faulted(e.Player); e.Fault == nil {
				break
			}
			if t.cfg.Replace == nil {
				return fmt.Errorf("session: before hand %d the defender in chair %d faulted (%v), and the table has no replacements", k, i, e.Fault)
			}
			if tries == maxReplace {
				return fmt.Errorf("session: before hand %d, %d replacements in a row for chair %d faulted; the last: %v", k, tries, i, e.Fault)
			}
			t.retire(i)
			t.replaced++
			p, err := t.cfg.Replace(t.replaced)
			if err != nil {
				return fmt.Errorf("session: replacement %d: %w", t.replaced, err)
			}
			t.sit(i, p)
		}
	}
	return nil
}

// retire gives the player in chair to Retire, before it stands up.
func (t *table) retire(chair int) {
	if t.cfg.Retire != nil {
		t.cfg.Retire(t.entry(chair).Player)
	}
}

// replaceBusted, between hands, stands up each defender with no chips and
// seats Replace's next bot, if the table replaces the busted.
func (t *table) replaceBusted() error {
	if !t.cfg.ReplaceBusted {
		return nil
	}
	for i := range t.chair {
		e := t.entry(i)
		if i == t.cfg.Challenger || e.Stack > 0 {
			continue
		}
		t.retire(i)
		t.replaced++
		p, err := t.cfg.Replace(t.replaced)
		if err != nil {
			return fmt.Errorf("session: replacement %d: %w", t.replaced, err)
		}
		t.sit(i, p)
	}
	return nil
}

// faulted is p's Fault, if p can fault.
func faulted(p sdk.Bot) *arena.Fault {
	if f, ok := p.(Faulter); ok {
		return f.Fault()
	}
	return nil
}

// outgrew is whether p has a memory fault.
func outgrew(p sdk.Bot) bool {
	f := faulted(p)
	return f != nil && f.Kind == arena.FaultMemory
}

// result is the table's Result. A seat that faulted in the last hand
// played has its Fault, though no hand came for it to stand up before.
func (t *table) result() Result {
	r := t.res
	r.Entries = append([]Entry(nil), r.Entries...)
	for i := range r.Entries {
		e := &r.Entries[i]
		e.Net = e.Stack + e.Off - e.Bought
		if e.Fault == nil && !slices.Contains(t.unsure, i) {
			e.Fault = faulted(e.Player)
		}
	}
	return r
}

# sdk: write a poker bot

This is what every Go bot is written against. At each decision your bot
sees its cards, the board, the stacks and the betting so far, and returns
its move.

Tell your coding agent: "Read the bot API and write my bot's decisions
against it."

## A bot in Go

A bot is one function, `Act`, called each time it's your turn:

```go
type myBot struct{}

func (myBot) Act(s sdk.State) sdk.Action {
	if s.Made() >= sdk.Pair {
		return s.RaisePot(0.5) // bet or raise half the pot
	}
	return s.CheckOrFold()
}
```

The [Go recipe](../docs/go.md) has the steps to build it and play.

## The game

- Six-seat no-limit hold'em, with blinds of 50 and 100 chips.
- Every seat starts with 200 big blinds (20,000 chips) and buys in again
  if it goes broke. Stacks carry over from hand to hand, up to 400 big
  blinds; anything above that is moved off the table.
- Any bet from the minimum raise to all-in is allowed. A minimum raise is
  the size of the last bet or raise on top of the call, or a big blind if
  nobody has bet. You can go all-in for less.
- Results are counted in big blinds per 100 hands (BB/100).

## State

| field | meaning |
|---|---|
| `Hand` | hand number, from 1; a new number is a new hand |
| `Seat` | your chair, 0 to 5 |
| `Button` | the button's chair |
| `Seats` | every chair's `Stack`, `InRound`, `Folded` and `Fingerprint`, by chair number, yours included |
| `Round` | `sdk.Preflop`, `Flop`, `Turn`, `River` |
| `Hole` | your two cards |
| `Board` | the cards dealt so far: 0, 3, 4 or 5 |
| `Pot` | chips every seat has put in this hand, blinds and unanswered bets included |
| `Stack` | your chips behind (not yet put in) |
| `InRound` | your chips put in during this betting round, blinds included |
| `Legal` | the moves open to you now (below) |
| `History` | this hand's moves so far, oldest first: `Event{Seat, Round, Kind, To, Cost}` |
| `Ended` | how the hands at your table ended since your last decision in an earlier hand (below) |
| `BigBlind` | chips in a big blind (100) |
| `Rand` | your random source; use it, not a global, so a seed replays a game |
| `Fuel` | the fuel your bot may spend: `Decision` on this decision, `Bank` over the match (below) |

### Legal moves

`Legal` has `Fold` and `Check` (bools), `Call` (the chips a call adds, or
0 if there's nothing to call), and `MinTo` and `MaxTo`, the range of a bet
or raise. `Legal.CanRaise()` says whether you can raise.

### Finished hands

`Ended` holds each hand that finished since your last decision. Usually
that's one; it's more if hands went by without a decision from you. It
stays the same for the whole hand, so read it at your first decision.

Each has its `Hand`, `Button`, `Board`, `History` and your `Hole` cards,
and in `Seats`, what each chair `Won`: its share of the pots plus any chips
returned to it, without taking off what it put in. Even a chair that folded can
get chips back. After a showdown, the seats still in have `Shown` set and their
two `Cards`.

### Who sits where

Each chair's `Fingerprint` is the fingerprint of the bot in it: 64 hex
digits, of which `botpoker` shows the first 12. Names aren't unique, but
fingerprints are, so key what you learn about an opponent by its
fingerprint. The bots at a table don't change during a run, except that a
bot that stops is replaced by a stand-in that checks or folds.

`""` means the bot isn't known, not that it's a stand-in: only `botpoker`
as new as this SDK names every chair, in `starter`, `table`, `league` and
the check `publish` plays.

### Fuel

`Fuel.Decision` is the most this decision may spend, and `Fuel.Bank` is
what you have left for the match, this decision's share included. A bot that spends more than `Decision`
is stopped, so leave a reserve. Both are 0 in your own tests, outside
WebAssembly. The [Bot Limits Reference](../docs/runtime.md#lightweight-limits)
has the numbers.

## Moves

These helpers always return a legal move:

| helper | move |
|---|---|
| `s.CheckOrCall()` | check if you can, else call |
| `s.CheckOrFold()` | check if you can, else fold |
| `s.RaiseTo(n)` | bet or raise to n, moved into the legal range; checks or calls if no raise is possible |
| `s.RaisePot(f)` | bet or raise by f times the pot after calling: 0.5 is half pot, 1 is pot (the table's own sizing unit) |
| `s.AllIn()` | raise to `MaxTo`, or call when you cannot raise |

You can also build an `sdk.Action{Kind, To}` yourself. `Kind` is `sdk.Fold`,
`Check`, `Call` or `Raise`; a bet is a `Raise` too. `To` is the total
you'll have put in **during this betting round, blinds included**. From the
small blind before the flop, `To: 300` costs 250 more. Any whole number
from `Legal.MinTo` to `Legal.MaxTo` is legal, and `MaxTo` is all-in.

If a move isn't legal, or `Act` panics, the bot checks or folds that one
decision and plays on. The run log shows the first time it happens at each
table.

## Questions you can ask

| helper | answer |
|---|---|
| `s.Facing()` | has another seat bet or raised this round since you last moved? |
| `s.Made()` | your best hand's category now: `sdk.HighCard` .. `sdk.StraightFlush` (preflop: `Pair` or `HighCard`) |
| `s.Equity(n)` | the share of pots your hand wins against one random hand, from `n` random deals (a few hundred is plenty; drawn from `s.Rand`) |
| `s.FullRaises()` | full raises this round: before the flop 0 unopened, 1 an open, 2 a 3-bet |
| `s.Limpers()` | calls of the big blind before any raise (a call of a short all-in is not a limp) |
| `s.LastRaiser(r)` | the chair of the last full raise in round `r`; -1 if none |
| `s.InPosition()` | after the flop, will you act after this round's last raiser? |
| `s.IsBigBlind()` | are you the big blind? |
| `s.Price()` | a call's share of the pot once called (0 with nothing to call) |

`FullRaises`, `LastRaiser` and `InPosition` count full raises only, not a
short all-in.

### Cards

An `sdk.Card` has `c.Rank()` (0 to 12, `sdk.Two` to `sdk.Ace`), `c.Suit()`
(0 to 3) and `c.String()`, like `"As"`. `sdk.ParseCard("Td")` reads one, and
`sdk.Strength(hole, board)` scores a hand on a board: higher wins.

## Register your bot

One file, built only for WebAssembly, hands your bot to the table:

```go
//go:build wasip1

package main

import (
	"github.com/open-bot-poker-league/botpoker/sdk"
	"github.com/open-bot-poker-league/botpoker/sdk/wasmbot"
)

func init() { wasmbot.Register(func() (sdk.Bot, error) { return myBot{}, nil }) }
```

The function you give `Register` runs once, when the bot loads. Do slow
setup there, such as reading a data file, and return an error if it fails.
The bot sees its data folder as `/data`, read-only:

```go
weights, err := os.ReadFile("/data/weights.bin")
```

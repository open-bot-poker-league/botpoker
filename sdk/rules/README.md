# rules: a poker bot you write as rules

The rules engine lets you write a bot as a list of readable rules, each
saying "in this spot, play this mix", instead of code. You write what you
believe, play it, see which rules made each decision, and change them.
Bass, one of the Starter Bots, is built on it.

Tell your coding agent: "Write my bot as a rule file with the rules
engine, starting from Bass's book, and show me the trace of a few
decisions."

## Start from Bass

[Copy Bass](../../docs/go.md#start-from-a-starter-bot) and edit its rule
book, `book.yaml`. `go run .` in your copy checks the book and names every
mistake with its line. Then [build and play](../../docs/go.md#build-and-play).

## A rule file

```yaml
labels:                       # your words for kinds of opponent
  station: {vpip: "> 40% min 30"}
rules:
  - name: open UTG
    when: {street: preflop, position: UTG, action: unopened, hand: top 16%}
    play: raise 2.25bb
  - name: UTG folds the rest
    when: {street: preflop, position: UTG, action: unopened, hand: not top 16%}
    play: fold
  - name: BB defends vs the button
    when: {street: preflop, position: BB, action: open, opener: BTN}
    play: [call 66%, raise 3x 17%, fold]
  - name: raise small cbets more
    kind: modifier
    when: {street: flop, action: cbet, bet: small}
    adjust: {raise: x1.5}
  - name: never bluff a station
    kind: override
    when: {villain: station, hand: air}
    play: [check, fold]
```

A rule has:

- `name`: unique, so you can find it in the trace.
- `kind`: `base` (the default), `modifier` or `override`.
- `when`: conditions that must all hold. Leave one out and it means "any".
- `play` (base and override): what to do, as one row or a list of rows.
- `adjust` (modifier): what to multiply, such as
  `{raise: x1.5, fold: x0.5, size: x1.2}`. `bet` and `raise` are one action.
- `weight`: how much the rule counts when it blends with others. The
  default is its number of conditions, so a narrower rule counts for more.
- `note`: anything you want to remember about it.

### Rows

A row is an action, a size for a bet or raise, and how often to play it:
`fold`, `check`, `call 60%`, `raise 3x 30%`, `allin`. Rows without a share
split what the others leave, so `[raise 3x 30%, call]` calls 70%.

| size | means |
|---|---|
| `2.5bb` | to 2.5 big blinds in this round |
| `3x` | to three times the bet faced (unopened before the flop: the big blind; after the flop with no bet faced it is nothing, so the smallest bet: use a pot share there) |
| `60% pot`, `1/3 pot`, `pot` | the bet or raise adds that share of the pot after calling |
| `min` | the smallest legal raise |
| `+1bb/limper`, `+1bb/caller`, `+1x/caller` | added to the size: `3bb +1bb/limper` |
| `+1bb`, `-1bb` | added or taken away once: `pot +1bb` |

A size outside the legal range is moved into it, and the trace says so.

## How rules combine

1. Every rule whose conditions hold takes part. Order doesn't matter.
2. If any overrides hold, only they decide, blended by weight.
3. Otherwise the bases blend by weight. Then each modifier
   multiplies its actions, and the mix is scaled back to 100%.
4. If no base holds, the bot plays the odds: it checks if it can, calls
   when its equity against a random hand is at least the price, and folds
   otherwise. Modifiers apply here too. It never bluffs unless a rule says
   so.
5. A move that isn't legal becomes the nearest one: a fold becomes a check
   when checking is free, and a raise becomes a call when you can't raise.

### There is no "otherwise"

No rule means "everything else". A rule with no `hand` condition holds for
every hand, so it blends in wherever its other conditions hold. This fold
rule was meant to catch the hands the open doesn't:

```yaml
  - name: open UTG
    when: {street: preflop, position: UTG, action: unopened, hand: top 16%}
    play: raise 2.25bb
  - name: UTG folds
    when: {street: preflop, position: UTG, action: unopened}
    play: fold
```

KK at UTG gets both:

```
#1 preflop UTG KdKc | unopened | KK top 1% | pot 1.5bb spr 66.7 price 0.40
  base     "open UTG"               w4  57%  raise 2.25bb 100%
  base     "UTG folds"              w3  43%  fold 100%
  => raise 2.25bb 57%, fold 43% -> fold
```

To fold only the rest, turn the other rule's range around:
`hand: not top 16%`, as in the rule file above. The engine warns about this
mistake when the bot loads:

```
chart.yaml:5:5: warning: rule "UTG folds": it has no hand condition, so it holds for every hand of "open UTG" (line 2) and blends with it there; ...
```

To blend on purpose, write `hand: any`, and the warning goes.

## The trace

The trace explains a decision: the spot, each rule that took part, and the
result.

```
#1 flop BTN (in position) AhTh on Td7h2h | bet cbet, bet 31% pot, villain CO | top_pair top kicker, nut_flush_draw, flush_draw, overcard, nut_flush_blocker, flush_blocker, top_pair_blocker (9 outs) | two_tone wet high | pot 8.5bb spr 11.5 price 0.19
  base     "value top pair+"        w2  40%  raise 2/3 pot 70%, call 30%
  base     "semibluff draws"        w3  60%  raise 3x 60%, call 40%
  modifier "raise small cbets more" raise x1.5
  => raise 2/3 pot 32%, call 27%, raise 3x 41% -> raise to 600
```

Each base or override shows its weight, its share of the blend and its
play. To print the trace of every decision, set `OnDecision` in your bot's
Go code:

```go
bot.OnDecision = func(d *rules.Decision) { fmt.Println(d) }
```

It goes to `output-tableN.txt` in the
[run's folder](../../docs/results.md#a-runs-folder). `bot.CountsText()` says
how often each rule took part.

## Conditions

| condition | values |
|---|---|
| `street` | preflop, flop, turn, river |
| `position` | UTG, HJ, CO, BTN, SB, BB |
| `in_position` | true or false, on every street: you act after the villain in the order after the flop (with no villain, after every seat still in). Before the flop too, so a button that opens is in position against the blinds |
| `players`, `multiway` | seats still in the hand; multiway is 3 or more |
| `action` | before the flop the betting you face: unopened, limped, open, 3bet, 4bet, 5bet. After it: unopened, bet, raise, reraise, and the lines cbet (the bet came from the previous street's last raiser), donk (from someone else), check_raise, checked_to |
| `limpers`, `callers` | numbers: calls of the big blind before any raise; calls of the bet you face |
| `opener`, `villain_position` | positions: the first raiser before the flop; the villain |
| `hero_was` | your last move before the flop: limper, opener, caller, 3bettor, 4bettor, none |
| `aggressor` | after the flop, the last raiser of the previous street: hero, villain, none |
| `prev` | the previous street: checked_through (no bet; on the flop, a limped preflop pot), hero_checked, hero_called, hero_bet |
| `line` | each finished street after the flop: hero_checked_flop, hero_called_flop, hero_bet_flop (a bet or raise), checked_through_flop, and the same for the turn. `line: "hero_bet_flop and hero_bet_turn"` is two barrels |
| `pot_type` | how the pot was raised before the flop: limped, single_raised, 3bet, 4bet (or more) |
| `board` | paired, trips, rainbow, two_tone, monotone, connected, wet, dry, high (top card T+), low (9 or lower), ace_high; the latest card: new_overcard, new_flush_card, new_straight_card, new_pairs_board, new_blank |
| `hand` | see below |
| `bet` | the bet you face as a share of the pot before it: small (under 40%), medium (40-75%), large (75-110%), overbet; or a number |
| `flop_bet`, `turn_bet` | a finished street's first bet as a share of the pot that street began with, in the same bands or a number; no bet, no value |
| numbers | `pot`, `call`, `effective`, `size` (in big blinds), `spr`, `price`, `mdf`, `implied`, `equity`, `outs`, `players`, `limpers`, `callers`, `flop_bet`, `turn_bet` |
| `villain`, `behind`, `utg` ... `bb` | a label, `any` or `none`, for the villain, every player behind you, or the player in a position: see Opponents |
| `villain.<stat>`, `behind.<stat>`, `bb.<stat>` ... | `"> 40% min 30"`: see Opponents |

A value can be a list, meaning any of them: `position: [CO, BTN]`. Join
words with `and` and negate them with `not`:
`hand: "top 20% and not pair"`. So `board: [low, connected]` is a low board
or a connected one, and `board: low and connected` is both.

Before the flop, these match nothing, with `not` or without: `board`, `line`,
`prev`, `aggressor`, `outs`, `flop_bet`, `turn_bet`, and the `action` words bet,
raise, reraise, cbet, donk, check_raise and checked_to. Nor does a number
compared with `outs`, `flop_bet` or `turn_bet`, such as `equity: "> outs"`. For
a raise before the flop, write `action: open`, `3bet`, `4bet` or `5bet`; for any
of them, `action: not unopened and not limped` with `street: preflop`.

Numbers compare with `<`, `<=`, `>`, `>=`, `=` and `!=`, against a number
(`0.3`, `30%`, `12bb`) or another number: `equity: "> price"`. A number with
no value in a spot, such as `bet` with nothing to call, fails every
comparison. `price` is 0 then: for a cheap call but not a free check, write
`price: "> 0 and < 0.3"`.

- `price`: call / (pot + call), the equity a call needs.
- `mdf`: (pot - call) / pot, the share of hands a defender must continue with.
- `equity`: your share of pots against **one random hand**. It ignores the
  betting; your rules carry that.
- `effective`: the chips behind that can still be matched, in big blinds.
- `spr`: effective / pot. `implied`: effective / call.
- `outs`: unseen cards that give you a straight or better.

To check-raise, write `action: bet` with `in_position: false`: you checked,
and the bet came after you. `action: check_raise` is one made against you.

### Hand words

`any` is every hand, before and after the flop.

Before the flop:

- `top 16%`: the best 16% of all starting holdings (counted in combos:
  a pair is 6, a suited hand 4, an offsuit hand 12), by this package's
  ranking: equity against one random hand. Pairs and big cards rank
  high and suited connectors low, so `top 16%` won't be the same hands as
  a pro's 16% chart. To match a chart, write its hands as ranges or groups.
- `5-20%`: a band of that ranking.
- Ranges as pros print them: `AKs`, `77`, `AK` (suited and offsuit),
  `55+`, `A2s+`, `K9o+`, `22-66`, `A2s-A5s`, and lists `"QQ+, AKs, AKo"`.
- Groups: pair, small_pair (22-66), medium_pair (77-TT), big_pair (JJ+),
  premium (QQ+, AK), suited, offsuit, suited_ace, suited_king, ace_x,
  broadway, suited_broadway, offsuit_broadway, connector, suited_connector,
  suited_gapper (one gap: 97s), one_gapper and two_gapper (either suit:
  97, 96), king_x.

After the flop, what your hole cards make (a pair on the board is not
yours). These words match no hand before the flop, with `not` or without:
`not made` can only match from the flop on.

- Made hands: straight_flush, quads, full_house, flush, straight, set,
  trips, two_pair, overpair, top_pair (`top_pair_top_kicker`,
  `top_pair_good_kicker`, `top_pair_weak_kicker`: the best kicker left,
  the next two, or lower), middle_pair, weak_pair, high_card. Groups:
  one_pair, made (a pair or better), strong (two pair or better).
  underpair (a pocket pair below every board card), nut_flush (a flush
  with the best card of its suit not on the board), ace_high (no pair,
  holding an ace).
- Draws (flop and turn): flush_draw, nut_flush_draw, oesd, gutshot,
  straight_draw, combo_draw (flush and straight draw), draw (any of them),
  backdoor_flush, backdoor_straight, backdoor.
- overcards (both hole cards above the board), overcard (one), air (no
  pair and no draw).
- Blockers: flush_blocker and nut_flush_blocker (a card of the suit with
  the most board cards, when it has two or more; the best one missing from
  the board), top_pair_blocker.

## Opponents

The villain is the last other player still in the hand who bet or raised. If
you made the last bet or raise and only one opponent is left, it's that
opponent. The engine counts what each chair does, out of the chances it had:

| stat | counts |
|---|---|
| vpip, pfr | put chips in by choice / raised before the flop, of hands seen |
| limp | called the big blind before anyone raised |
| 3bet, 4bet, fold_to_3bet | re-raised an open; re-raised a 3-bet; folded an open to a 3-bet |
| cbet, fold_to_cbet, check_raise | on the flop |
| barrel, fold_to_barrel | bet the turn after the flop's last bet or raise, when first to bet; folded to that turn bet |
| fold_to_4bet | folded a 3-bet to a 4-bet |
| fold_to_river_bet | folded to the river's first bet |
| aggression | bets and raises among bets, raises and calls after the flop |
| hands | hands the chair was seen in (no minimum needed) |

A stat condition needs a minimum number of chances:
`villain.fold_to_3bet: "> 60% min 30"` holds only after 30. A label names a
set of them, `nit: {vpip: "< 15% min 50", pfr: "< 10% min 50"}`, and then you
can write `villain: nit`.

The same stats and labels work for other players:

- `behind` is every player still to act after you on this street.
  `behind: nit` holds when every one of them is a nit. `not` is about the
  group as a whole: `behind: not nit` holds when at least one of them isn't.
  A stat must hold for every one.
- A position in lower case, such as `bb` or `btn`, is the player there, if
  that isn't you: `bb.3bet: "< 8% min 30"`.

If there's no such player, or no villain, `none` matches, and `any`, a label
or a stat doesn't. `not` turns that around, for words but not for stats:
`btn: not nit` also matches when there's no such player, or too few chances
to tell. `btn: any and not nit` needs a player there.

A bot is shown how each hand ended, every move in it, at its next
decision, and the counts cover every hand it is shown, those it folded
early in or had no decision in included. A host can leave out the oldest
ended hands when there are too many to send, and a hand left out counts
only from what the bot saw of it, if at all. A chair keeps its counts when
a new player sits in it.

## A rule book you can edit without rebuilding

Bass's book is built into the bot. To keep yours in the data folder
instead, register the bot like this:

```go
func init() { wasmbot.Register(func() (sdk.Bot, error) { return rules.Load("/data/book.yaml") }) }
```

Put `book.yaml` in a folder and give `botpoker` that folder with `--data`.
Now you can edit the book and play again without rebuilding. It's still a
new bot when you publish it.

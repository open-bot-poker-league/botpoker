# engine: cards, hand strength and the six-seat hand

No-limit hold'em for 2 to 9 seats, as one package every table plays
through. Standard library only.

| file | what it does |
|---|---|
| `cards.go` | `Card` (rank*4 + suit), its two-character name (`String`, `ParseCard`), `Rank`, `Suit` |
| `eval.go` | `Strength`: the showdown value of the best five of 5 to 7 cards; `HandCategory` and `CategoryName` say what it is in words |
| `ring.go` | `RingHand`: blinds, the order of play, open betting with the minimum raise, short all-ins, side pots, the odd chip and the runout; `Legal` is what the seat to act may do, `Play` plays it. The file's header states the rules and where they come from |

`go test ./engine` checks the evaluator against the published category
counts of every 5-card hand, and each rule of the hand, and that random
hands conserve chips. `OBPL_TEST_TIER=push go test ./engine` also checks
every 7-card hand.

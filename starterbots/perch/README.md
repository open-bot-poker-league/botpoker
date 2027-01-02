# Perch

Perch is the simplest Starter Bot: eleven plain rules, read top to
bottom, and the first that fits the spot makes the move. Before the flop
it plays a tight, aggressive range by position; after it, it bets hands
that are usually best and calls when the price is right. It is written to
be read and copied, not to win, which makes it a good first bot if you
want your strategy in ordinary code. A Python version plays the same
moves.

Tell your coding agent: "Copy Perch into a bot of my own, walk me through
its rules, and change the ones I pick."

## How it plays

Plain Go, no rule engine: eleven rules read top to bottom in `Decide` (`perch.go`), and the first that fits the spot makes the move. Before the flop it plays a tight, aggressive range by position (open, raise limpers, 3-bet, call, shove); after the flop it bets hands that win often against a random hand and calls when the price is right. It is written to be copied, not to win.

## Build

From the repository root:

```sh
GOOS=wasip1 GOARCH=wasm go build -trimpath -buildvcs=false -ldflags=-buildid= -buildmode=c-shared -o perch.wasm ./starterbots/perch
```

[The Starter Bots' README](../README.md) says how to build all six.

## Modify it

Work in a copy of your own: from the SDK's folder, `go run ./starterbots/copy perch ../mybot` makes one that builds its own code, so what you change is what plays ([the recipe](../../docs/go.md#start-from-a-starter-bot)).

Each rule is one commented block in `Decide`; `classify` below it reads the spot (street, the betting so far, position, hand strength, the price of a call). Knobs worth trying first:

- **How many hands it plays.** Each preflop rule compares `x.top`, the hand's band (0.03 is the top 3% of starting hands), against a share: `0.18` to open, `0.05` to 3-bet, `0.12` to call. The bands are 0.03, 0.05, 0.06, 0.12, 0.18 and 0.25, and any other hand is 1. To play looser, raise a share to a higher band; one in between changes nothing.
- **When it bets after the flop.** Rule 10 bets two-thirds of the pot when `x.equity > 0.65`. Lower it to bet more hands; change `2.0 / 3` for another size.

In your copy's folder, `go test .` checks each rule's move in a spot built for it, so you see it there when a rule no longer makes its move in that spot.

## Data

Perch reads no data file.

## In Python

`sdk/python/perch` is Perch in Python: same rules, same moves, slower. [`docs/python.md`](../../docs/python.md) says how to play it.

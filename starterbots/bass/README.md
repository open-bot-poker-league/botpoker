# Bass

Bass plays from a rule book: a readable file of rules, each saying "in
this spot, with these hands, play this". Its book is a starter strategy
for a six-seat cash-game regular; some rules name the article they came
from, and the rest are starting numbers to tune. You change how Bass plays by editing the book, without
writing code, and a trace of each decision shows which rules made it.
It's the best start if you'd rather think about poker than programming.

Tell your coding agent: "Copy Bass into a bot of my own, show me its rule
book, then change the rules I describe and play it against the Starter
Bots."

## How it plays

A rules bot: its strategy is the rule file `book.yaml`, read by the SDK's rule engine (`sdk/rules`). The book is a starter for a six-seat cash-game regular: opening ranges by position, raises over limpers, 3-bets and 4-bets before the flop; value bets, continuation bets, draws played at the price and a few bluffs after it, each rule citing its source article or marked as its own numbers.

## Build

From the repository root:

```sh
GOOS=wasip1 GOARCH=wasm go build -trimpath -buildvcs=false -ldflags=-buildid= -buildmode=c-shared -o bass.wasm ./starterbots/bass
```

[The Starter Bots' README](../README.md) says how to build all six.

## Modify it

Work in a copy of your own: from the SDK's folder, `go run ./starterbots/copy bass ../mybot` makes one that builds its own code, so what you change is what plays ([the recipe](../../docs/go.md#start-from-a-starter-bot)).

Edit `book.yaml`, then check it from your copy's folder:

```sh
go run .
```

prints `book.yaml: N rules`, or every mistake with its line. Unlike Perch, it is not first-match: every rule whose `when` fits the spot takes part. If any `override` fits, those decide alone; otherwise the fitting rules (bases) are averaged by weight and each fitting `modifier` scales the result. With no base, a floor plays the odds. `sdk/rules/README.md` lists every condition and play the book can use.

Knobs worth trying first:

- **Opening ranges:** the `open UTG` .. `open SB` rules, `hand: top 16%` and so on, and their `raise 2.25bb` sizes.
- **Labels:** `station` and `nit` at the top tag opponents by how often they put chips in before the flop; a rule with `villain: station` applies only against stations (the book's last rule, an override, stops bluffing them).

The book is built into the module (`go:embed`), so a changed book is a new bot with a new fingerprint.

## Data

Bass reads no data file.

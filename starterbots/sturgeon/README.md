# Sturgeon

Sturgeon plays from a blueprint: a large table of strategies worked out
ahead of time by a game-theory method, counterfactual regret
minimisation, over a simplified version of six-seat hold'em. At each
decision it looks up its spot and plays the mix of moves the table gives.
Its training was stopped early on purpose, so it is beatable, with habits
a longer run could train out. You can train a blueprint of your own with
the trainer that made it.

Tell your coding agent: "Explain how Sturgeon's blueprint works, then
train a longer blueprint with its trainer and play it against the
published Sturgeon."

## How it plays

A blueprint bot: it plays from a strategy table computed offline by counterfactual regret minimisation (CFR) over an abstraction of six-seat hold'em (`cfr6/`). It groups hands into buckets by strength and draws and keeps four moves at each decision (fold, check or call, one raise, all in); the blueprint gives each spot a mix of the four, and the bot samples from it. A spot the blueprint never trained falls back to a plain rule (`Fallback` in `cfr6/bot.go`).

## Build

From the repository root:

```sh
GOOS=wasip1 GOARCH=wasm go build -trimpath -buildvcs=false -ldflags=-buildid= -buildmode=c-shared -o sturgeon.wasm ./starterbots/sturgeon
```

[The Starter Bots' README](../README.md) says how to build all six, and how to run one with data from the pool.

## Modify it

Work in a copy of your own: from the SDK's folder, `go run ./starterbots/copy sturgeon ../mybot` makes one that builds its own code, so what you change is what plays ([the recipe](../../docs/go.md#start-from-a-starter-bot)).

One part changes without the blueprint:

- **The fallback:** `Fallback` in `cfr6/bot.go`, for the spots the blueprint has nothing for.

Everything that decides which spot a state belongs to must match the blueprint exactly: the buckets in `cfr6/buckets.go`, the raise caps and the key in `cfr6/key.go`, and the raise sizes in `cfr6/act.go`. Change any of it and you must train a new blueprint ([the trainer](#train-a-blueprint)); otherwise the bot can miss the table and fall back, or look up the wrong spot's strategy.

In your copy's folder, `go run . FILE` checks a blueprint file and prints how many spots it holds, and `go test ./...` checks parts of the abstraction, but not whether it still matches the blueprint.

## Data

It reads one data file, `cfr6.bp` (66,862,280 bytes, sha256 in `data.sha256`): the blueprint. It is not in this repository but published with the bot in the pool ([where `botpoker` keeps it](../README.md#data-from-the-pool)).

## Train a blueprint

The trainer in `train/` made Sturgeon's blueprint. From the SDK's folder:

```sh
go run ./starterbots/sturgeon/train --out runs/first --iterations 2000000
```

That takes about a minute, enough to see it work but not to play well.
Sturgeon's own run was 40 million iterations: 5 and a half minutes with 12
workers on a fast desktop, and 2.7 GB of memory. Leave out `--iterations`
to train that long.

To train the same run further, raise the total:

```sh
go run ./starterbots/sturgeon/train --resume runs/first --iterations 4000000
```

The run saves every 10 million iterations and at the end. If you stop it
with Ctrl-C, `--resume` carries on from the last save. If the table fills
up, it stops and tells you how to continue with a bigger one.

### How the training works

1. Each iteration deals one hand and picks one seat to learn from it.
2. At that seat's decisions, it tries every move and adds up its regret:
   how much better each move would have done than its current mix. The
   other seats just play their current mix.
3. From then on, it plays the moves with positive regret, each in proportion
   to it, so moves that would have done better get played more.
4. The blueprint is the average of every mix it played along the way.

This is counterfactual regret minimization (CFR), the kind called external
sampling. The trainer is written in Go, not Python, because it's a walk
through a game tree with a few sums at each step, and it uses the bot's own
code. `go run ./starterbots/sturgeon/train -h` lists the settings.

### Play what you trained

```sh
GOOS=wasip1 GOARCH=wasm go build -trimpath -buildvcs=false -ldflags=-buildid= -buildmode=c-shared -o sturgeon.wasm ./starterbots/sturgeon
mkdir mine
cp runs/first/cfr6.bp mine/
botpoker starter sturgeon.wasm --data mine
```

### Pick up where Sturgeon stopped

We stopped Sturgeon's training early on purpose, so that a beginner can
beat it. Its clearest bad habit is going all-in too often before the flop.
Longer training makes that rarer, and you can continue from its last save
(a 555 MB download):

```sh
mkdir -p runs && mkdir runs/sturgeon &&
curl -fLo runs/sturgeon/state.bin https://openbotpokerleague.org/files/sturgeon-state.bin &&
echo "566bc3bbc7f180f57ec073736610ee8e1b657e3450804949bfe2c43f4d9ea6ac  runs/sturgeon/state.bin" | sha256sum -c &&
go run ./starterbots/sturgeon/train --resume runs/sturgeon --iterations 80000000
```

On macOS, use `shasum -a 256 -c` in place of `sha256sum -c`. If the
download fails, try again with a new folder name in place of
`runs/sturgeon`.

### Change what it sees

If you change how the bot groups hands and spots, also change
`AbstractionID` in `cfr6/blueprint.go` and train from scratch. Old
blueprints and saves won't load after that.

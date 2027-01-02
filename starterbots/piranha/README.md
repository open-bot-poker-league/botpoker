# Piranha

Piranha is a neural-network bot: a small network trained by playing
poker against other bots. At each decision it turns what its seat sees
into numbers, runs the network, and picks one of thirteen moves from what
the network suggests: fold, check or call, a range of bet sizes, or all
in. You can change how it chooses from the network's suggestions without
retraining, or train the network further with the trainer next to it.

Tell your coding agent: "Copy Piranha into a bot of my own and explain how
it picks a move; then help me decide whether to tune how it chooses or to
train it further."

## How it plays

A neural-net bot: it encodes what its seat sees (`nn/encode.go`), runs a residual MLP of width 512 and depth 4 (`nn/mlp.go`), and samples its move from the net's distribution over a 13-entry action menu (`nn/menu.go`): fold, check or call, four preflop open sizes, six raises sized as fractions of the pot, and all-in. It caps other seats' stacks at its own, as the net was trained with equal stacks.

## Build

From the repository root:

```sh
GOOS=wasip1 GOARCH=wasm go build -trimpath -buildvcs=false -ldflags=-buildid= -buildmode=c-shared -o piranha.wasm ./starterbots/piranha
```

[The Starter Bots' README](../README.md) says how to build all six, and how to run one with data from the pool.

## Modify it

Work in a copy of your own: from the SDK's folder, `go run ./starterbots/copy piranha ../mybot` makes one that builds its own code, so what you change is what plays ([the recipe](../../docs/go.md#start-from-a-starter-bot)).

The weights fix the net's size and menu: changing `Width`, `Depth`, `openBB` or `raiseFrac` invalidates them. Without retraining you can change how a move is chosen from the net's output:

- **Sample or take the best.** `pick` in `nn/menu.go` draws a move in proportion to the net's probabilities. Returning `best` (the most likely legal move) instead makes it play each spot the same way every time.

In your copy's folder, `go test ./...` checks parts of the encoding, the draw and the forward pass.

## Data

It reads one data file, `piranha.bin` (18,833,468 bytes, sha256 in `data.sha256`): the net's weights, an early checkpoint of a network trained by self-play after imitation. The bot refuses to start without the matching file at the root of its data folder. The file is not in this repository: it is published with the bot in the pool ([where `botpoker` keeps it](../README.md#data-from-the-pool)).

An older weights file (starting `OBGLNN01`, not `BOTNN001`) fails with `nn: weights sha256 ..., want ...`. Run `botpoker starter` to fetch the current file, or fix the header of the one you have:

```sh
{ printf BOTNN001; tail -c +9 old-piranha.bin; } > piranha.bin
```

## Train it further

Piranha learned in Python and plays in Go.
[Train in Python, play in Go](../../docs/training.md) shows how that works
and trains these weights further.

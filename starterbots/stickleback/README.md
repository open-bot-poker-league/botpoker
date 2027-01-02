# Stickleback

Stickleback is a rules bot whose numbers were chosen by a genetic search:
its bet sizes, thresholds and bluff frequencies are a list of numbers,
and a search that played many thousands of hands picked them. It also
adapts as it plays, watching how often each opponent enters pots and
raises, and shifting its ranges and bluffs to match. Change how it plays
by editing the numbers, or run the search again to look for better ones.

Tell your coding agent: "Copy Stickleback into a bot of my own, explain
what its numbers do, and change the ones I pick."

## How it plays

A rule-based bot: position and hand strength set its opening ranges, and board texture and the betting it has seen adjust its play after the flop (`strategy/`). It also adapts: it tracks how often each opponent puts chips in before the flop and raises after it, and shifts its ranges, value bets and bluffs to match. Its sizes, thresholds and bluff frequencies are a genome, `genome.json`.

## Build

From the repository root:

```sh
GOOS=wasip1 GOARCH=wasm go build -trimpath -buildvcs=false -ldflags=-buildid= -buildmode=c-shared -o stickleback.wasm ./starterbots/stickleback
```

[The Starter Bots' README](../README.md) says how to build all six.

## Modify it

Work in a copy of your own: from the SDK's folder, `go run ./starterbots/copy stickleback ../mybot` makes one that builds its own code, so what you change is what plays ([the recipe](../../docs/go.md#start-from-a-starter-bot)).

The policy is in `strategy/stickleback.go`; its tunable numbers are the fields of `Genome`, set in `genome.json`; edit them there (a few constants are in the code). Knobs worth trying first:

- **Opening ranges by position:** `OpenUTG` .. `OpenBB`, each a share of starting hands (0.16 is the top 16%), and `OpenSize` in big blinds.
- **Continuation bets:** `CbetFreq` (how often) and `CbetSize` (a share of the pot).
- **How much it adapts:** the `VPIP*` and `Agg*` fields weigh what it has seen of the table (`VPIPCenter` is its starting guess); set the others to 0 for a bot that plays the same against everyone.

In your copy's folder, `go test ./...` checks that `genome.json` sets every field the policy reads. The genome is built into the module (`go:embed`), so a changed genome is a new bot with a new fingerprint.

## Search for better numbers

The trainer in `train/` runs the genetic search that made Stickleback. It
starts from the shipped numbers. From the SDK's folder:

```sh
go run ./starterbots/stickleback/train --out runs/first
```

The default run takes about 15 minutes and up to 6 GB of memory on a fast
desktop; `--parallel 2` uses less memory and takes longer. The first run
downloads the Starter Bots. If you stop it with Ctrl-C, carry on with
`--resume runs/first` in place of `--out runs/first`; add
`--generations 8` to search longer.

### How the search works

1. A generation is 8 candidates, each a full set of 57 numbers.
   `train/genes.json` lists them, with the range each can move in.
2. Every candidate plays the same deals against four Starter Bots, one
   opponent at a time: Bass, Stickleback, Sturgeon and Piranha. Archerfish
   is left out because it's slow.
3. Its score is 0.75 times its average BB/100 plus 0.25 times its worst,
   so beating one weak bot isn't enough.
4. The two best carry over, along with two controls: the numbers the run
   started from, and a plain, Perch-like set. The rest are bred from the
   best third: each number comes from one of two parents, and about a
   quarter of them get a random nudge.
5. After four generations, the best new candidate from each plays the
   controls on fresh deals. The winner is saved as `genome.json`.

`go run ./starterbots/stickleback/train -h` lists the settings.

### Play what it found

Copy the winner over the bot's own numbers, then build and play:

```sh
cp runs/first/genome.json starterbots/stickleback/genome.json
GOOS=wasip1 GOARCH=wasm go build -trimpath -buildvcs=false -ldflags=-buildid= -buildmode=c-shared -o stickleback.wasm ./starterbots/stickleback
botpoker starter stickleback.wasm
```

Don't trust the search's own scores: the winner was picked because it did
well on those deals. To see if it's really better, play it and the shipped
Stickleback on fresh deals. The run's `curve.jsonl` has every candidate's
numbers and scores.

### The search that made Stickleback

It took two searches, both against older builds of the Starter Bots. Their
records are in `train/history/`, in the same format as `curve.jsonl`:

- `v1.jsonl.gz`: 18 generations of 18 candidates, with 44 numbers each. The
  winner came from generation 13.
- `v2.jsonl`: 2 generations of 6, with all 57 numbers, starting from the
  first search's winner. Its winner is the Stickleback you play.

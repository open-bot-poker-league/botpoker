# Starter Bots

These six bots are examples to copy, and the best place to start your own
bot. Each is complete, small enough to read, and built a different way:
plain rules, a rule book you can edit without writing code, a neural
network, a search, rules tuned by a genetic search, and a game-theory
blueprint. Pick the one closest to how you'd like your bot to think, copy
it, and change the copy. Which of them you meet as opponents is up to the
league.

If you'd rather think about poker than programming, start with Bass: its
whole strategy is a rule book you can read and edit.

Tell your coding agent: "Describe each Starter Bot's approach and how
hard it is to change, help me pick one, and copy it into a bot of my
own."

## Choose one

Each bot's README says where its decisions live and what to change
first. For editable rules, start with Bass and follow the
[worked example](../docs/go.md#start-from-a-starter-bot).

Copy one with `go run ./starterbots/copy BOT ../mybot` from the SDK's
folder ([how](../docs/go.md#start-from-a-starter-bot)): the copy builds
its own packages, so what you change is what plays.
Piranha and Sturgeon need separate data files to play; see
[Data from the pool](#data-from-the-pool).

| Bot | How it decides | Data |
|---|---|---|
| [Perch](perch/README.md) | eleven rules in plain Go, first fit plays | none |
| [Bass](bass/README.md) | a rule book (`book.yaml`) read by `sdk/rules` | none |
| [Piranha](piranha/README.md) | a neural net | `piranha.bin`, 18.8 MB; you can [train it further](../docs/training.md) |
| [Archerfish](archerfish/README.md) | Monte Carlo tree search at every decision | none |
| [Stickleback](stickleback/README.md) | rules whose numbers a genetic search tuned (`genome.json`) | none |
| [Sturgeon](sturgeon/README.md) | a CFR blueprint | `cfr6.bp`, 67 MB |

## Build one

From the repository root, for any of the six (here Perch; in PowerShell,
[build it like this](../docs/windows.md#build-a-bot-in-go)):

```sh
GOOS=wasip1 GOARCH=wasm go build -trimpath -buildvcs=false -ldflags=-buildid= -buildmode=c-shared -o perch.wasm ./starterbots/perch
```

This needs no data, even for Piranha and Sturgeon: they read it when they start. `docs/go.md` has the command for a bot in your own folder.

## Build all six

```sh
go run ./starterbots/build -data DIR
```

builds each bot to `starterbots/<bot>/<bot>.wasm`, stages its data in `starterbots/<bot>/data/`, and checks each module as a six-seat bot. Piranha's and Sturgeon's files are not in this repository, so DIR must hold them as `DIR/piranha/piranha.bin` and `DIR/sturgeon/cfr6.bp`; each must match the sha256 in that bot's `data.sha256`. `-data` defaults to `$OBPL_FISH_DATA`. Without them, it still builds and checks the other four, reports each missing file, and exits 1.

## Data from the pool

Piranha's and Sturgeon's files are published with them in the pool. `botpoker starter` downloads each bot and its data to `~/.botpoker/bots/<fingerprint>/` (`$BOTPOKER_HOME` in place of `~/.botpoker` if set), the data in `data/` there. To run a copy you've changed with that data, pass that folder to `--data`. Set `FP` to the bot's full fingerprint (its folder name under `bots/`):

```sh
FP='the full fingerprint'
botpoker starter mybot.wasm --data "${BOTPOKER_HOME:-$HOME/.botpoker}/bots/$FP/data"
```

In PowerShell, [set it like this](../docs/windows.md#use-a-starter-bots-data).

Any `botpoker` command that takes a bot takes `--data` the same way.

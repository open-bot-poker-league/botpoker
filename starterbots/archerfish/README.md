# Archerfish

Archerfish thinks at the table. At every decision it plays out many
possible hands from the current spot, guessing its opponents' cards from
how they have bet, and uses those simulations to choose its move. That makes it the
slowest Starter Bot. You can change how it searches, and what it
assumes about opponents, through a few hooks, without rewriting the
search.

Tell your coding agent: "Explain how Archerfish searches and what its
hooks change; then build a version of it with the change I describe and
compare the two."

## How it plays

A search bot: at every decision it runs Monte Carlo tree search from the current spot to the showdown (`search/`). It considers up to five moves for its own seat (fold, check or call, half pot, pot, all-in) and plays out sampled deals; the other seats play from a model of how often each has folded, called and raised, with cards that fit their moves. It pays for the search from its own fuel bank and keeps the rest.

## Build

From the repository root:

```sh
GOOS=wasip1 GOARCH=wasm go build -trimpath -buildvcs=false -ldflags=-buildid= -buildmode=c-shared -o archerfish.wasm ./starterbots/archerfish
```

[The Starter Bots' README](../README.md) says how to build all six.

## Change a policy

Work in a copy of your own: from the SDK's folder, `go run ./starterbots/copy archerfish ../mybot` makes one that builds its own code, so what you change is what plays ([the recipe](../../docs/go.md#start-from-a-starter-bot)).

You change how it searches by giving it hooks. Replace `init` in `main.go`
with this one. Any hook you leave out works as it always did:

```go
func init() {
	wasmbot.Register(func() (sdk.Bot, error) {
		return search.NewWithHooks(search.Default(), search.Hooks{Rollout: search.PerchStyleRollout}), nil
	})
}
```

| Hook | What it decides | Without it |
|---|---|---|
| `Rollout` | how your seat plays the rest of an imagined hand | checks or calls to the end |
| `Opponent` | how likely each opponent is to fold, call or raise | counts what each one has done so far |
| `RaiseSizes` | up to three raise sizes to consider, as total chips in this round | half pot, pot and all-in |
| `Budget` | how much fuel to spend on a decision | more in bigger pots |

**Start with `Rollout`.** `PerchStyleRollout`, used above, calls small bets
with a pair instead of calling everything. Its rules are in
`search/rollout_perch.go`; copy them and write your own. A rollout runs
many times in every decision, so keep it cheap, and don't let it learn from
hands that never happened.

Then change one thing at a time and compare: play both versions with
`botpoker table` over a few seeds.

### What the fuel buys

More fuel means more imagined hands. Archerfish uses about 70 million a
decision on average and up to about 900 million in its biggest pots, close
to the [most one decision can spend](../../docs/runtime.md#lightweight-limits).
More raise sizes or a slower rollout leave fewer hands for each move.
`botpoker report` shows how much your version used.

## Data

Archerfish reads no data file.

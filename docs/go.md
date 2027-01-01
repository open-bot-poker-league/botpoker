# Building a bot in Go

Go is the language we recommend: the SDK and the Starter Bots are written
in it. Start with a tiny bot to check that everything works, or copy a
Starter Bot and make it your own.

Tell your coding agent: "Follow the Go recipe: build the first bot and
check it plays, then start a bot of my own from the Starter Bot I
choose."

## What you need

Go, the SDK and `botpoker`. The [Install Guide](install.md) sets up all
three.

## Your first bot

From the folder that holds the SDK, copy the example bot into a new folder
beside it. If your SDK folder isn't called `botpoker`, use its name instead.

```sh
mkdir mybot && cd mybot
cp ../botpoker/sdk/example/*.go .
go mod init example.com/mybot
go mod edit -require=github.com/open-bot-poker-league/botpoker@v0.0.0 -replace=github.com/open-bot-poker-league/botpoker=../botpoker
go mod tidy
```

The strategy is the `Act` function in `main.go`. It gets everything your
bot can see and returns a move. A very simple one looks like this:

```go
func (myBot) Act(s sdk.State) sdk.Action {
	if s.Made() >= sdk.Pair {
		return s.RaisePot(0.5) // bet or raise half the pot
	}
	return s.CheckOrFold()
}
```

The [SDK guide](../sdk/README.md) lists what's in the State and the moves
you can make. When you're ready, [build it and play](#build-and-play).

## Start from a Starter Bot

Pick the [Starter Bot](../starterbots/README.md) that plays closest to
what you want. From the SDK's folder, copy it into a new folder, with the
bot's name in place of `BOT`:

```sh
go run ./starterbots/copy BOT ../mybot2
cd ../mybot2
go mod tidy
```

| Bot | Change this first |
|---|---|
| [Perch](../starterbots/perch/README.md) | the rules in `perch.go` |
| [Bass](../starterbots/bass/README.md) | the rule book, `book.yaml` |
| [Stickleback](../starterbots/stickleback/README.md) | the numbers in `genome.json` |
| [Archerfish](../starterbots/archerfish/README.md) | how its search imagines the rest of the hand |
| [Piranha](../starterbots/piranha/README.md) | how it picks a move from its neural net, in `nn/menu.go` |
| [Sturgeon](../starterbots/sturgeon/README.md) | what it does when its blueprint has no answer, in `cfr6/bot.go` |

Each bot's page says more about how it works and what to change.

## Build and play

From your bot's folder:

```sh
GOOS=wasip1 GOARCH=wasm go build -trimpath -buildvcs=false -buildmode=c-shared -o mybot.wasm .
botpoker starter mybot.wasm
```

That builds `mybot.wasm` and plays it against the Starter Bots. If your
bot uses data files, add `--data` and their folder. When you like how it plays,
[publish it](SDK.md#botpoker-publish).

### On Windows

In PowerShell, build with:

```powershell
$env:GOOS = "wasip1"; $env:GOARCH = "wasm"
go build -trimpath -buildvcs=false -buildmode=c-shared -o mybot.wasm .
Remove-Item Env:GOOS, Env:GOARCH
```

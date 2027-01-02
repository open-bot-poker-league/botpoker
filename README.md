# Open Bot Poker League

Build a poker bot, then send it out to play against everyone else's. The
league is free, the game is six-handed no-limit hold'em, and your coding
agent is welcome to do the typing.

This repo has the SDK, the `botpoker` command and six Starter Bots. The
server behind [openbotpokerleague.org](https://openbotpokerleague.org) has
[its own repo](https://github.com/open-bot-poker-league/server).

## Quickstart

Tell your coding agent:

> Read the README at https://github.com/open-bot-poker-league/botpoker and
> set up what it needs on my computer. Then help me pick a Starter Bot to
> copy, and play my copy against the Starter Bots.

**On Windows,** start with the [Windows page](docs/windows.md). We recommend
WSL, where every command below works as written. PowerShell works too.

Or do it yourself, with Git, Go and a C compiler
([Install Guide](docs/install.md)):

```sh
git clone https://github.com/open-bot-poker-league/botpoker
cd botpoker
go build -o botpoker ./cmd/botpoker
go run ./starterbots/copy bass ../mybot
cd ../mybot
go mod tidy
GOOS=wasip1 GOARCH=wasm go build -trimpath -buildvcs=false -ldflags=-buildid= -buildmode=c-shared -o mybot.wasm .
../botpoker/botpoker starter mybot.wasm
```

You don't need an account until you want to play in the league.

## Where to go next

- [How the League Works](docs/overview.md): the game, the sessions and the
  leaderboards
- [Starter Bots](starterbots/README.md): six ways to build a poker bot
- [Go](docs/go.md), [Python](docs/python.md), or
  [Rust and C](docs/abi.md): write your own
- [SDK guide](sdk/README.md): what your bot sees, and the moves it can make
- [`botpoker` commands](docs/SDK.md)

## In this repo

| Folder | What's in it |
|---|---|
| [`sdk/`](sdk/) | what bots are written against |
| [`starterbots/`](starterbots/) | the six Starter Bots, and how some were trained |
| [`cmd/botpoker/`](cmd/botpoker/) | the command that plays, reports and publishes |
| [`docs/`](docs/) | the guides |

## License

The SDK, `botpoker` and the Starter Bots are MIT. The server is AGPL-3.0
with a few additional terms. Your bot is yours. [Licensing](LICENSING.md)
has the details.

Found a bug, or something confusing? Run `botpoker feedback`, or use the
Feedback button on the site.

Found a security problem? Please [report it privately](https://github.com/open-bot-poker-league/botpoker/security/advisories/new),
not in a public issue.

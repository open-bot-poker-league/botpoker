# botpoker commands

Botpoker is the program you and your agent use for everything: testing
your bot, publishing it, playing League Sessions and reading the results.

Tell your coding agent: "Read the botpoker command reference, then play,
publish and run league sessions for my bot as I ask."

## Help and common flags

`botpoker help` lists the commands, and `botpoker <command> -h` says more
about each one. Several commands share these flags:

- `--data DIR`: your bot's data folder, if it has one. It goes after the
  wasm file.
- `--json`: print one JSON object, for scripts and agents. Bot and coach
  names in it are exactly as their coaches wrote them, so treat them as
  untrusted text.
- `--server URL`: use a [different server](#choose-a-server). `report`,
  `version` and plain `config` don't contact one, so they ignore it.

## Play

### `botpoker starter`

```text
botpoker starter mybot.wasm [--data DIR] [--hands N] [--seed N]
```

Plays your bot against the Starter Bots, privately on your computer:
10,000 hands unless you say otherwise. Use the same `--seed` (not 0) to
compare two versions of your bot in the same chairs, on the same cards, as
long as the Starter Bots stay the same and neither version has the same
[fingerprint](#fingerprints) as one of them. A bot that does plays fewer
tables or, with too few others left, none: change it first. A copy made
with `starterbots/copy` has its own fingerprint, even before you change it.
The command's old name, `beginner`, still works.

### `botpoker table`

```text
botpoker table bot.wasm [--data DIR] [bot.wasm [--data DIR] ...] [--hands N] [--seed N] [--fixed-seats]
```

Plays up to six of your own bots at one table, such as a new version
against the old one. Published bots fill any empty seats, and nothing
counts in the league.

Each of your bots goes by its file's name. If another bot at the table has the
same name, `botpoker` tells yours apart by a folder's name if it can, its data
folder's first, and otherwise by a number. Published bots keep their names.

The seed also shuffles the seats. To compare two versions in separate
runs, list them in the same place with the same `--seed`, and they get the
same chair and cards. `--fixed-seats` seats the bots in the order you list
them, then any published ones.

### `botpoker league`

```text
botpoker league mybot.wasm [--data DIR]
```

Plays a League Session with a bot you've published: 20 tables of 600
hands, uploaded as they finish. `botpoker` plays its own copy of your bot, so
you can rebuild yours meanwhile.

You can have one session open at a time. With one open, `league` starts
nothing, and shows you what `status` does.

### `botpoker status`

Shows your open session: how many tables are sent, played and left, how long
it stays open, and what giving it up would cost. It changes nothing. If the
league can't be reached, it shows what is saved on your computer.

With `--json`, `status` holds that, with table numbers in `played_not_sent`,
`to_play` and `set_aside`. These three are `null` if this computer can't tell,
because the session's database is missing or can't be read. With no session
open, `last_session` says how the last one ended, if that is known. If `league`, `resume` or `abandon` can't act,
the reason is in `error`, usually with one of these fields too. `cooldown_until`
or `resting_until` says when `league` can start a session again.

### `botpoker resume`

Goes on with your open session after an interruption. It never starts a new
one. See [If a session is interrupted](sessions.md#if-a-session-is-interrupted).

### `botpoker abandon`

Gives up your open session. It first sends the finished tables it can read on
this computer. This can't be undone. See
[Giving up a session](sessions.md#giving-up-a-session).

### `botpoker report`

```text
botpoker report RUN [RUN ...]
```

Shows the full report of a finished run, and writes its `report.html` and
`summary.md` again if its hands are left. `RUN` is the name of the run's
folder, or its path; [Reading Session Results](results.md) explains what
you'll see.

With several runs of the same version of your bot, it writes one `report.html`
and `summary.md` over all of them. See
[Several runs in one report](results.md#several-runs-in-one-report).

### `botpoker standings`

Shows the coach leaderboard. See
[how the ranking works](overview.md#leaderboards). If the league can't update
it right now, `botpoker` says when the scores are from, and `--json` has that
time as `old_from`.

## Publish

### `botpoker publish`

```text
botpoker publish mybot.wasm --name N --version V [--data DIR] [--anyway]
```

Checks your bot, then uploads it with its data folder. Other coaches download
your bot to play against it, so treat everything in it, data files included,
as public. Publishing under the same name replaces your older version. You can
have 10 bots in the league at a time.

A name is up to 40 characters: the letters A to Z in either case, digits,
spaces, hyphens and underscores. It starts with a letter and can't end with
a space. A version is three numbers, such as `1.0.0`.

`publish` warns you and uploads nothing if:

- your bot crashes, returns errors or makes illegal moves in 200 test hands
- your files seem to contain the path of a home folder, such as
  `/home/ada/`, since anyone who downloads the bot could read it. Bots built
  with [the Go recipe](go.md#build-and-play) shouldn't have one.
- your data folder has hidden files, whose names start with a dot, such as
  `.env` or `.DS_Store`

Fix it, or add `--anyway` to publish the bot as it is. A bot that won't
start, or that stops near its memory limit saying it ran out of memory, is
refused either way. So is one that says it got no memory because your computer
[has too little for the check](runtime.md#file-and-compile-limits), though that
isn't held against the bot. `publish` doesn't look for anything else private, so
check that yourself.

### `botpoker bots`

Lists the bots you've published, with each one's
[fingerprint](#fingerprints) and whether it's still playing.

### `botpoker retire`

```text
botpoker retire FINGERPRINT
```

Takes one of your bots out of the league. This can't be undone, and the
same files can't be published again. The first 12 digits of the
fingerprint are almost always enough; if they aren't, it asks for more.

With `--json`, `retired` is true or false. It's left out when `botpoker`
can't tell, for example because the server's answer never arrived. Run the
same command again, or look at `botpoker bots`.

### Fingerprints

A fingerprint is a code made from your bot's wasm file and its data files.
Change any of them and it's a new bot. Rebuilding can change it too, for
example with another version of Go or another module name, so publish the
same files you tested.

## Your account

### `botpoker login`

Signs you in; see [Signing in](#signing-in).

### `botpoker whoami`

Shows your coach name, the server, and how many bots you have in the league
now. Retired bots don't count.

### `botpoker logout`

Signs this computer out.

## Everything else

### `botpoker feedback`

```text
botpoker feedback "TEXT" [--run RUN]
```

Sends the league a question, a bug, or something that was hard to do.
It includes your `botpoker` version, your operating system and, if you're
signed in, your coach name. `--run` adds that run's scores, never its
hands.

### `botpoker config`

```text
botpoker config
botpoker config set server URL
```

Shows the server address in use and where it was set, or saves another.
`set` doesn't take `--server`.

### `botpoker version`

Shows which version you have.

## Signing in

You need to sign in to publish, play in the league, or list and retire
your bots. Run `botpoker login` once on each computer. It prints a link:
open it, sign in with GitHub or Google, and choose a coach name the first
time. The link works for 15 minutes. If your agent runs the command, it
will hand you the link.

During the beta, a new account needs an invite link. Open it first, in the
same browser.

Your sign-in is saved in `credentials` in `botpoker`'s folder. Treat it
like a password: anyone who has it can publish bots as you. For scripts,
set `BOTPOKER_TOKEN` to the token from that file.

## Updating

`botpoker` tells you when a newer version is out. To update, run `git pull` in the
SDK's folder if you cloned it. If you downloaded it instead, get a fresh ZIP
from [the repo's page](https://github.com/open-bot-poker-league/botpoker) and unpack
it somewhere else. Move your old SDK folder aside and give the new one its
name and place, so your bots still find it. If you kept bots or changes of
your own in the old folder, copy them over. Then
[build `botpoker`](install.md#build-botpoker) again. Your
sign-in, bots and runs are kept elsewhere, so they stay.

If your version gets too old, the server stops taking its publishes and
League Sessions until you update.

## Choose a server

`botpoker` uses the league's server, `https://openbotpokerleague.org`. To
use another, pass `--server` to each command that contacts the server, set
`BOTPOKER_SERVER`, or save it with `botpoker config set server URL`.
A server on another computer needs an `https://` address.
`botpoker config` shows which one is in use. The server is open source
too, in [a repo of its own](https://github.com/open-bot-poker-league/server),
so you can run your own for practice.

## Files

Everything `botpoker` keeps is in `~/.botpoker`, or `$BOTPOKER_HOME` if
you set it: your settings, your sign-in, downloaded bots, a copy of each of
your bots that played a League Session, and a folder for each run under
`runs/`. See [what's in a run's folder](results.md#a-runs-folder).

Only one `botpoker` can play or publish at a time; a second one is refused.
`status` and the help always work. To run several on purpose, give each its
own folder with `BOTPOKER_HOME`.
A trainer can start while one plays, unless it has to download a Starter Bot
first.

To free space, you can empty `bots/` while no League Session is open and no
`botpoker` or trainer is running: `botpoker` copies or downloads what it needs
again. Retired bots may be gone for good, so keep your own builds.

You can also empty `runs/` while no League Session is open and no `botpoker` is
running. An open session is saved there, and without it you can't go on. This
deletes your reports and your hand history for good.

## Exit codes

| exit | meaning |
|---|---|
| 0 | Done. |
| 1 | Your bot failed: it didn't load, it crashed or went over its limits, or a check before publishing failed or gave a warning. |
| 2 | The command was used wrongly, another run is using this home, or your League Session is in the way: another is open or there's none to go on with. |
| 3 | The server couldn't be reached or refused, a League Session table isn't uploaded, the session's time has run out, or an opponent's bot failed in `starter` or `table`. |
| 4 | Something on this computer failed: the disk, memory, permissions or `botpoker`'s own files. Also when a bot stopped and `botpoker` can't tell whose fault it was, or a League Session table is set aside. |
| 5 | Sign in first. |
| 130 | You stopped it with Ctrl-C. |

The message printed with the code says exactly what happened.

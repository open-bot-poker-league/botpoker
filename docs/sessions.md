# Session Rules

The fine print for League Sessions: how tables are drawn, what gets sent
to the league, and what happens when something breaks. You don't need any
of it to play.

Tell your coding agent: "Publish my bot, play a league session with it,
and tell me how it did."

## The draw

The league draws five opponents at random from the published bots: never
your own, and at most one from any other coach. The league's own bots can
fill more than one chair. The same six bots play all 20 tables of 600
hands, reseated each time so that every bot sits on every other bot's
left and right equally often.

The league also picks the seed that decides each table's cards, so nobody
chooses their deals. Other coaches' sessions draw your bot the same way,
and those tables count for you too.

## What gets uploaded

As each table ends, your computer sends the league:

- the bots' fingerprints, in seat order, and each one's memory limit
- how many hands were played, the chips each seat won or lost on every hand and
  in all, and how many hands each bot played itself
- totals of how each bot played: how often it had top pair on the flop, say, or
  went to showdown, what it won or lost on those hands and how big the pots
  were, and how it did against each of the others. Two of them are judged by
  every bot's cards: how often it or an opponent folded the better hand to the
  other's bet after the flop, and how its calls and folds on the river turned
  out. If `botpoker` can't send a table's totals, it sends the table without them
- if a bot broke: how, and at which hand and decision. For your own bot, that
  can quote its panic, fatal error or load error.
- a checksum (SHA-256) of the table's full hand record, and your `botpoker` and
  SDK versions

No hand is sent: its cards and its betting stay on your computer. But some of a
table's totals are of a single hand, and those can show what kind of hand a bot
held there, what it did and what that won or lost.

Once the session has closed, the coaches of all six bots can see how each bot
played, under My Sessions on the website. If a bot is in the top 10 of any
bots leaderboard, anyone can see its newest session, from that bot's side.

The league checks that the report fits the table it issued: the same bots in
the same chairs, the right number of hands, and chips that add up. If only the
totals are wrong or missing, the table still counts. The leaderboards count a
session once it has closed.

## When something breaks

- **Your bot won't run:** it's checked first, so no session starts.
- **An opponent won't download:** `botpoker` tries once more, then stops
  without playing. The session keeps the same opponents, so
  [go on with it](#if-a-session-is-interrupted) later. If the league no longer
  has the bot's files, the tables left can't be played and will be missing.
- **An opponent won't load:** `botpoker` tries once more. If the bot is at
  fault, a stand-in checks or folds in its chair for the whole session. If
  your computer is, the run stops as for a failed download.
- **A bot crashes or goes over its limits:** a bot that ran out of time is
  out at once. Any other is started again and asked the same decisions, and
  it's out if it stops at the same one. A stand-in then checks or folds for it
  until the table ends, and the table still counts. If `botpoker` can't tell
  whose fault it was, no bot is blamed. The table waits for `botpoker resume`,
  unless it has [no tries left](#when-a-table-is-set-aside). A panic in a Go
  bot's `Act` isn't a crash: the bot checks or folds that once and plays on.
- **Your computer is short of memory:** fewer tables play at once. If not
  even one fits, the run stops and no bot is blamed. Close other programs and
  go on with the session.
- **A bot that failed rests:** if it crashed, went over its limits or never
  loaded, it rests for 30 minutes from when the league gets that table. This
  goes for your bot and your opponents' alike. A resting bot can't start a
  session, and it's drawn as an opponent only if too few others are left to
  fill a table. If it fails at another table, the 30 minutes start again when
  the league gets that one. Sessions already under way play on. Only that
  version rests, not the coach's other bots or a new version.
- **An upload fails:** `botpoker` tries again a few times. The result stays on
  your computer. While the session is open, `botpoker resume` sends it if the
  league doesn't have it yet. If only the league's answer got lost, the table
  may have counted already; a table never counts twice.
- **You stop early, or your computer crashes:** you can
  [go on with the session](#if-a-session-is-interrupted).
- **You walk away:** you can have one session open at a time. It closes a
  day after it was issued, and any table not uploaded by then is missing.

## If a session is interrupted

Every hand is saved on your computer as it's played. Until the session
closes, go on with it on the same computer:

```sh
botpoker resume
```

This sends the tables that are finished and plays the rest. It uses the copy
of your bot that `botpoker` kept, so you can change yours meanwhile.
`botpoker status` shows how many tables are sent, played and left, and changes
nothing.

A table that was cut off is dealt again with the same cards. The bots replay
the saved hands, and play goes on from there. After a power cut, the latest
hands may not have been saved, so they're played again.

Press Ctrl-C once to stop cleanly before each table's next hand. A second
Ctrl-C quits at once, like a crash.

### When a table is set aside

A table that can't be finished is **set aside**, and will be missing. That
happens when:

- **It has no tries left.** Each table gets three, because going on after a
  crash gives the bot whose turn it was a fresh time limit. A run normally
  uses one if it's cut off by a crash or a second Ctrl-C, or if a bot stops
  and `botpoker` can't tell whose fault it was. Starting a bot again uses one
  too, except after its first crash at that table. A single Ctrl-C normally
  uses none. If `botpoker` saw your computer refuse a bot memory or a thread in
  the run that set the table aside, the reason says so.
- **The saved hands come out differently twice** when they're replayed.
  Usually that's a bot that doesn't play the same way every time.
- **Its saved hands are damaged.**

The other tables play on. But the session stays open, and none of it counts
yet, until it closes after its day or you give it up.

## Giving up a session

```sh
botpoker abandon
```

This sends every finished table, then closes the session for good. Every table
the league doesn't have is then [missing](#missing-tables); `botpoker status`
shows beforehand how many that would be. If a finished table can't be sent
now, nothing is given up. One the league refuses is given up with the rest.

If the session's database is damaged, `abandon` still closes the session, and
tables finished but not yet sent are lost. If it only can't be opened now, as
another program has it locked or the disk is full, `abandon` stops and changes
nothing. Put that right and try again. If it can't be put right, move the
session's folder out of `runs/`: then `abandon` closes the session, and tables
finished but not yet sent are lost.

You can give up a session from another computer, but tables finished on the
first one and not yet sent are lost.

## Missing tables

A missing table counts on your bot's row and on yours. It scores 0 Finish
Points, and two standard deviations of a table's BB/100 below zero, or
below your bot's mean BB/100 if that is negative. A positive mean
doesn't make a missing table cheaper. The standard deviation is pooled over
every bot's recent tables. It's 115 until those hold 100 results; a table
gives six, one for each bot. The ± on the leaderboards covers uploaded
tables only.

Tables you did upload always count. After a table goes missing, you wait
30 minutes before your next session.

## For your agent

- [`botpoker league`, `status`, `resume` and `abandon`](SDK.md#botpoker-league):
  the commands, and their exit codes.
- [Reading Session Results](results.md): what a session writes.

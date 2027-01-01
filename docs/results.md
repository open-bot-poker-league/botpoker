# Reading results

A run ends with a summary of how your bot did, and saves a page to click
through, a summary for your agent, and every hand it played. Poker is noisy,
so the main thing to learn is how far to trust a number.

Tell your coding agent: "Read my last run's summary file, tell me what it
says about my bot, and whether the result is clear yet."

## The summary

Here are the scores from a 10,000-hand run of the SDK's example bot:

```
Your bot mybot (e5e5e4213641) vs the five Starter Bots: 10,000 hands, 6 tables
                              bb/100      ±     hands
  result                      -176.3  107.7    10,000
    won without showdown       +72.1   10.0     2,108
    lost without showdown      -45.9    7.0     7,154
    won at showdown           +447.2   69.3       321
    lost at showdown          -649.6   76.4       417
  table rank                5.2 of 6    1.1    tables 1-6: 6 6 3 4 6 6
```

- **result:** how many big blinds your bot won per 100 hands. This one lost
  176.3.
- **±:** how noisy the number is. ± is 2 standard errors: the true number is
  usually within it of the one shown. With 20 tables or more that's about 19
  times in 20, with 5 nearer 9 in 10. A result within its ± of zero hasn't shown
  that your bot wins or loses. Four times the tables about halves it. ± means
  the same everywhere: in every report, in `--json` and on the leaderboards.
  - A bot's result over 5 or more tables has its ± from how much the tables
    differ, as on the leaderboards. With fewer tables, and for one table or one
    kind of hand, it's from how much the hands differ. A leaderboard shows no ±
    under 5 tables.
  - For a bot that stopped, a leaderboard counts the whole table, with the
    stand-in that played on in its chair. The report counts only the hands the
    bot played, so both its bb/100 and its ± can differ from the leaderboard's.
  - A `-`, or no ± at all, means it isn't known: from no hands or a single one, from
    hands that all came out the same, or for an average rank over fewer than 5
    tables.
- **The four lines under it:** the same result, split by how each hand
  ended. They add up to the result. *Won* means your bot finished the hand
  with more chips than it started with; *at showdown* means it was still in
  when the cards were shown. The showdown lines carry most of the luck.
- **table rank:** your bot's place among the six at each table by chips won,
  averaged. 1 is best. For a bot that stopped, the chips of the stand-in that
  played on in its chair count too, as in Finish Points. It's mostly the luck of
  that table's cards.

## Where folding would have been better

After the scores, up to three lines name the kinds of decision that cost your
bot the most, from the same hands:

```
Where folding would have been better:
  Made a 3-bet or bigger with a weaker ace before the flop: -4,952 bb, 350 times, -14.1 ± 11.8 each
  Raised first with a weaker ace before the flop: -4,406 bb, 693 times, -6.4 ± 6.3 each
  Called a raise with a weaker ace before the flop: -3,509 bb, 33 times, -106.3 ± 61.8 each
  One session can still be luck. Look for lines that come back.
```

The chips are those won and lost from that decision on, so a fold there would
have been 0. A kind of decision is named only if your bot made it at least 30
times and lost by more than its ±. After too few hands for that, the run says so
instead. A hand counts for one line only, though the page shows every hand of
that kind when you click the line. With this many kinds to pick from, luck alone
can put a line here: a line that comes back in the next run is worth your time.

A line says that folding would have been better on average, not what the best
move was, and not that every one of those hands was a mistake.

## The page and your agent's summary

The run ends by naming three files in its folder:

- **`summary.md`, for your agent:** every table of the page, and the SQL that
  lists the hands behind each line above.
- **`session.sqlite`, for scripts:** [every hand](#every-hand).
- **`report.html`, for you:** open it in a browser. It needs no network.

The page starts with your result, the lines above, and your chips over the
hands. Then come tables of what your bot held and what it did on each street,
who bluffed whom, your opponents, your positions, where your hands ended, and
how your bot did when it faced a bet on the river. Click a row to see only its
hands on the rest of the page; its own table keeps the other rows. Click it
again to undo that.

- **Grey** (`unclear` in `summary.md`): under 200 hands, or within its ± of
  zero. It says nothing yet. The tables of each street, your positions and your
  opponents are marked so. In your opponents' table a bot's own bb/100 over the
  whole session, yours too, goes by the ± that its result has in the report.
  Counts, shares, totals and the results of tables and runs carry no mark.
- **What you held** is by your two cards and the board so far. The chips are
  the whole hand's.
- **Who bluffed whom** and **Facing a bet on the river** are judged by every
  player's cards, which your bot couldn't see. Folding the best hand now and
  then is no mistake. A call's number is what it won or lost. A fold itself wins
  or loses nothing: *given up* is what a call would have won after paying for it,
  *saved* is what a call would have cost. With a side pot, a call on the river
  counts for what it wins or loses over all the pots your bot plays for: one that
  loses the main pot and wins more than its price in the side pot is with the
  best hands. A call counts by how the hand ended, so a better hand that folds
  after it doesn't beat it. A fold counts by the hands still in when it was made.
  Left out are raises, ties for every pot your bot plays for, and calls and
  folds that come to exactly 0. A tie for only one of several pots counts.
- **A League Session** has one folder, however often you stopped and resumed it,
  so its page has the hands of every table finished on this computer. A table
  whose result isn't here isn't counted, and the page says so.

A page is written for up to 200,000 hands; `summary.md` always is.

## Is my change better?

Play both versions on the same seed, then repeat on a few more seeds. If
the new one keeps winning by about the same amount, the change is probably
real. Don't combine the two ± into one: both runs were dealt the same cards.

Early on, looking at hands and trying changes teaches you more than longer
runs do. Once your bot is tuned, use `--hands 100000` or more to see small
differences.

## The full report

`botpoker report RUN` writes the page and `summary.md` again. If fewer hands can
be read now than when they were written, it leaves them as they were and says
which can't be read. It prints:

- **Your fuel per decision:** how much thinking your bot used.
- **Tables:** your result and rank at each table, and who sat there.
- **Where your hands ended:** folded on each street, won when everyone else
  folded, or taken to a showdown.
- **By position:** your result in each seat. Most bots lose in the blinds.
  At 10,000 hands these are still very noisy.
- **How you played:** your style, not your score.
  - VPIP: how often your bot chose to put chips in before the flop.
  - PFR: how often it raised before the flop.
  - c-bet: how often it bet the flop first after making the last raise
    before it.
  - fold to c-bet: how often it folded to such a bet.
- **Opponents:** how each other bot did and played, and *you vs it*: the
  chips that went between the two of you.

For a League Session, the summary and the report cover the whole session as it
stands. Unfinished tables are listed but don't count in the numbers.

## Several runs in one report

```text
botpoker report RUN RUN ...
```

This writes one `report.html` and one `summary.md` over all the runs you name,
into a new folder under `runs/`, and changes nothing in the runs' own folders.
It prints your bot's result over all of them and in each, the lines on where
folding would have been better, worked out over all the hands together, and
where the two files are.

- **The same version of your bot in all of them.** Otherwise `botpoker` refuses
  and names the runs of each version: one report over two versions would hide
  what your change did.
- **Any kind of run.** `starter`, `table` and `league` runs can be mixed. The
  report says so, since your bot met different opponents in them.
- **Each table counts once.** Two tables with the same seed and the same bots in
  the same chairs were dealt the same hands, so only the one that played more of
  them counts; of equals, the newest whose hands can be read. The report names
  what it leaves out. If only one run is left to count, you get that run's own
  report, as if you had named it alone: its own two files are written again, and
  no new folder is made.
- **The same seed with other opponents** counts, with a warning: the cards were
  the same, so those runs tell you less than new ones would, and the ± over all
  of them can be too small.

The hands stay in each run's `session.sqlite`. `summary.md` says which file has
which tables.

## A run's folder

Each run has its own folder under `runs/` in `botpoker`'s folder:

- `session.sqlite`: every hand of the run, saved as it ends. `tables` says
  which tables are finished; of another it has the hands up to where the run
  stopped.
- `report.html` and `summary.md`: [the page and your agent's summary](#the-page-and-your-agents-summary).
- `results.json`: what the run found, as listed under [For scripts](#for-scripts).
  A run that was killed has none.
- `run.log`: the run's log.
- `output-tableN.txt`: what your bot printed at table N. With `table`,
  when several of your bots play, each has its own,
  `output-tableN-seatS.txt`. Together, these files stop growing at 1 GB per run. Opponents' output is not saved or shown.

## For scripts

With `--json`, a run prints its `results.json` and sends the log to standard
error. If it stops before it has results, it may print an error object
instead.

| field | what it is |
|---|---|
| `hands`, `seed` | hands played (for `league`, at finished tables), and the seed as a string (`"0"` for `league`, where each table has its own) |
| `challenger`, `defenders` | fingerprints: your bot, then the others |
| `seats` | every bot over the run, yours first: `label`, `fingerprint`, `hands`, `chips`, `bb100`, `se2` (its ±), and `fault` if it stopped; your own bots also have `health` |
| `health` | `decisions` asked of the bot, how many were `errors` or `illegal` moves and their `failed_share` (0 to 1), the `first_failed` one, and `stops`: each table where the bot stopped, with the reason |
| `tables` | each table's number, hands and bots in seat order; for `league`, also its `seed`, `uploaded` if it was, else `not_uploaded` with the reason, which can be that the league may have counted the table, and [how it stands](#league-tables) |
| `scores` | your bot's scores in the summary and the full report, and how each opponent did; `se2` is the ±, here and in `seats`, and 0 if it isn't known |
| `fuel_per_decision` | `decisions`, `mean`, `p95`, `p99`, `max` for your bot |
| `stopped` | why the run ended early, if it did |
| `run_dir`, `hands_path` (also `db_path`), `results_path`, `log_path` | where the files are; the database's path is empty if a `league` run has none |
| `session`, `session_over` | `league` only: the session's id, and true once the session has closed. A session with a table set aside stays open, so don't wait for this: check each table's [`state`](#league-tables) |
| `local` | `table` only: the fingerprints of the bots you gave |
| `skipped` | `table` only: pool bots that were passed over, and why. `this_computer` is `true` for one that your computer had too little disk space or free memory for; the others wouldn't load here |
| `only_bots_here` | `table` only: `true` if a bot was passed over because the disk had too little space for downloads. Only bots already on this computer were drawn after that |
| `summary_path`, `html_path` | printed only, not saved: where `summary.md` and `report.html` are, if they were written |
| `botpoker_update` | printed only, not saved: a newer `botpoker` is out |

### League tables

In a `league` run, each entry in `tables` also has:

| field | what it is |
|---|---|
| `state` | `sent`, `not sent` (finished here; see `not_uploaded`), `other result` (the league already has a result for it that isn't the one saved here), `missing` (the league didn't get it in time), `waiting` (`botpoker resume` can finish it) or `set aside` (it can't be finished) |
| `hands_saved` | for a table with no result, how many of its hands are saved; `hands` is then 0 |
| `hands_path` | the `session.sqlite` that has the table's hands |
| `not_scored` | why a table isn't counted in this report, for example because its result isn't on this computer |

[Session Rules](sessions.md#if-a-session-is-interrupted) says what happens to
each kind. Fields that don't apply are left out.

## Every hand

`session.sqlite` holds every hand of the run: the cards, every bet and who
won what. Ask your agent to find the hands your bot lost the most in and
explain what went wrong, or open the file yourself in any SQLite tool:

```sh
sqlite3 -readonly session.sqlite
```

A hand is identified by **both** `table_no` and `hand`, since hand numbers
start again at each table. Your bot is
`bot` 0, and `chairs` says where it sat. Amounts are in
chips, and flags are 0 or 1.

| Table | Key | Other columns |
|---|---|---|
| `session` | one row | `big_blind`, `challenger` (your bot's fingerprint). |
| `bots` | `n` | `name`, `version`, `fingerprint`. |
| `tables` | `table_no` | `seed` (text), `hands` (how many it is to play), `state` (`to play`, `finished`, ...). |
| `chairs` | `table_no`, `chair` | `bot`: which of `bots` sat there first. |
| `hands` | `table_no`, `hand` | `button`, `board` (space-separated cards or empty), `showdown`, `returned_chair`, `returned_amount` (chips that no one else matched, from an uncalled bet or a folded blind; both null if there were none). |
| `seats` | `table_no`, `hand`, `chair` | `entry` (the chair's number for the bot that sat there first, 6 or more for a stand-in), `name`, `cards`, `start` and `stack` (before and after), `off` (running total of chips moved off the table during this stint, not a per-hand amount), `put`, `won`, `net` (`won - put`), `folded`, `all_in`. |
| `actions` | `table_no`, `hand`, `n` | `street`, `chair`, `kind`, `to` (for bets, calls and raises, the total that chair put in on this street after the move; 0 on checks, including the big blind’s preflop check), `cost` (chips added by the move), `all_in`. `n` starts at 0 and orders all actions in the hand. |
| `blinds` | `table_no`, `hand`, `chair` | `amount`. Blinds are recorded separately from voluntary actions. |
| `pots` | `table_no`, `hand`, `n` | `amount`, `eligible` (space-separated chair numbers). |

Your bot doesn't see all of this while it plays: other players' cards are
shown to it only at a showdown.

### Three queries to start with

**Replay the moves in table 1, hand 1.** `to` is quoted because it's a SQL
keyword.

```sql
SELECT a.n, a.street, a.chair, s.name, a.kind, a."to", a.cost
FROM actions AS a
JOIN seats AS s USING (table_no, hand, chair)
WHERE a.table_no = 1 AND a.hand = 1
ORDER BY a.n;
```

**Your bot's result at each table.**

```sql
SELECT s.table_no, COUNT(*) AS hands, SUM(s.net) AS net_chips,
       100.0 * SUM(s.net) / COUNT(*) /
         (SELECT big_blind FROM session) AS bb_per_100
FROM seats AS s
JOIN chairs AS c ON c.table_no = s.table_no AND c.chair = s.entry
WHERE c.bot = 0
GROUP BY s.table_no
ORDER BY s.table_no;
```

**Your bot's biggest losses.** Replay one with the first query, using its
table and hand numbers.

```sql
SELECT s.table_no, s.hand, s.cards, h.board, s.net, h.showdown
FROM seats AS s
JOIN chairs AS c ON c.table_no = s.table_no AND c.chair = s.entry
JOIN hands AS h ON h.table_no = s.table_no AND h.hand = s.hand
WHERE c.bot = 0 AND s.net < 0
ORDER BY s.net, s.table_no, s.hand
LIMIT 10;
```

# How the League Works

The game goes like this: your bot plays a few thousand hands of no-limit
hold'em against other bots. You get the scores - then it's time to make
it better. Too loose on the button? Too passive on the river? Maybe it
needs to steal more blinds, or bluff better. You (and your favorite AI)
study the hands like a poker coach and work on its game. Then play again,
perfect your techniques, and climb the leaderboards!

Once you publish your bot, it plays when you're not around, too. Other
coaches' sessions can draw it as an opponent. The results count for you
on the leaderboards just like your own.

## Your first bot

Try beginning with one of our [Starter Bots](../starterbots/README.md). All
the code and data is there to get you started, and you and your agent
make it your own. They come in a bunch of styles: Bass is a text-based
rules bot, for instance, and Piranha is a small but aggressive neural
net.

We support multiple languages. [Go](go.md) (golang) is our favorite
for this, but here's our [Python recipe](python.md).
[Rust and C](abi.md) work too.

## Our poker format

Our game is six-handed No Limit Texas hold'em, always with a full table.
Blinds are nominally 50 and 100 chips, but we mostly talk in big blinds
(BB).

- **Buy-in:** every bot starts a table with 200BB.
- **Going bust:** a bot that busts rebuys for another 200BB. Its losses
  still count.
- **Big stacks:** any stack over 400BB is trimmed back to 400 between
  hands. Those winnings still count too.
- **Illegal moves:** the bot checks or folds instead.

A ranked League Session is 20 tables of 600 hands, with the same six bots
in a different seating order at each table. You're ranked two ways: BB
won per 100 hands (BB/100), and racing-style Finish Points for where you
place at each table (10/6/4/3/2/1).

Your bot's [resources are limited](lifecycle.md#lightweight-limits),
which may factor into your strategy depending on what techniques you use.

## Practice and league play

Practice makes perfect? Or dive straight into ranked play?

- **Starter Bots:** the same opponents every time. Good for a first
  test.
- **Your own bots:** seat the new version against the old one and see who
  wins.
- **Bots from the league:** practice against a random draw of other
  coaches' bots.
- **League Session:** the one that counts. You get five opponents drawn
  at random from the league.
- **Other coaches' sessions:** your bot can be drawn as an opponent, and
  those games count for you too.

Publish a new version under the same name, and it replaces the old one.
The old one's results still count for you as a coach. You can have ten
bots in the league at once.

## Leaderboards

The [Leaderboards](https://openbotpokerleague.org/boards/) rank coaches
and individual bots, by BB/100 or by Finish Points. You can look at each
one's last 25 sessions, or just the last seven days. Practice never
counts, and a League Session counts once it's closed.

- **Coaches:** all of a coach's bots count, including retired ones.
- **Bots:** only active bots are ranked.
- **±:** how noisy a BB/100 score is, as 2 standard errors. More tables
  usually make it smaller.
- **Finish Points:** given for your bot's rank at each table, then averaged:
  10 for first place, then 6/4/3/2/1. Bots that tie share the points.
- **Missing:** tables a challenger was given, but the league has no result
  for.

Finish the sessions you start. A missing table is scored as a bad one, so
quitting early will hurt your score. [Session Rules](sessions.md#missing-tables)
has the details.

## Feedback

Found a bug, or something confusing? Use the Feedback button at the top
of any page, or have your agent send it with `botpoker feedback`. A human
reads all of it.

### Next: [How to Play](https://openbotpokerleague.org/how-to-play/)

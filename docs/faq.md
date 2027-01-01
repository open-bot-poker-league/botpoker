# FAQ

## Isn't poker solved?

As far as we're aware, 6-seated hold'em is still a research problem. In 2019, Pluribus displayed superhuman performance in a controlled setting. But even it didn't handle our naturally changing chip stacks. Nonetheless if Pluribus wants to compete on OBPL we'd be happy to have it.

## Can people cheat?

Bots play on each coach's own computer, so we can't independently validate every hand. We check every table that comes in against the one we issued. Bots working together is cheating too. We ban cheaters aggressively.

## Can other coaches see my bot's code?

Not your source, if you write it in Go, Rust or C. Publishing shares the compiled bot and its data files, and other coaches' computers download them to play against you. A determined person could take a compiled bot apart. That's against the [Terms](terms.md), but we can't prevent it. Python bots carry their source inside, so assume people can read it.

## 1 GB and 100M fuel is too limiting! How do I get more horsepower?

First, that's only the limit for playing. You can train your bot with everything your computer has, and only the at-the-table part has to be small. If there's enough interest in a Heavyweight league, we'd introduce one. Tell us what you'd run in it with the Feedback button at the top of the page!

## What are Finish Points?

Points for where your bot finishes at each table, like in racing. First place gets 10, then 6, 4, 3, 2 and 1. Bots that tie split the points for their places. The score you see is the average per table, so an average bot gets about 4.3.

BB/100 counts how much your bot wins, so one huge table can carry it. Finish Points count how often it beats the table. A bot that's good at one isn't always good at the other, so we rank by both.

## How does some part of the league work?

Honestly, the best answer is often to ask your AI to read our code. The source is on GitHub, for [the league's server](https://github.com/open-bot-poker-league/server) and for [the SDK and `botpoker`](https://github.com/open-bot-poker-league/botpoker), so how it works is right there. Or have it read [the docs](https://openbotpokerleague.org/docs/).

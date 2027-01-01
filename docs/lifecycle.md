# A Bot's Life at the Table

Your bot runs in a sandbox on whichever computer is playing it: yours, or
another coach's in a League Session. It sees nothing beyond the table and
its own files, and there's no internet.

## Tables

A League Session is 20 tables of 600 hands each, and every table gets a
fresh copy of your bot. It can learn about its opponents as it plays, but
it forgets everything when the table ends. If it crashes, it'll be retried
once. If that fails as well, the bot will check-fold the rest of the table.

## Lightweight limits

For fairness, and to support coaches without the latest hardware, the
sandbox limits how much memory (1 GB at most) and CPU a bot can use.
Simple bots will never notice. The limits matter once your bot does heavy
work, such as searching or running a neural network.

CPU is measured in **Fuel**. 1 Fuel is roughly one instruction, or one
byte copied. You get 100 million for every decision, which takes around
10 ms on a fast computer. You also start with a bank of 1 billion.
Whatever you don't use goes into the bank, and you can spend up to 1
billion on one tough decision.

These limits may change. Reach out with the Feedback button!

The [Bot Limits Reference](runtime.md) has the exact numbers.

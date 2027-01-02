# A bot in Python

You can write a bot in Python, and it plays and publishes like any other.
Python bots are much slower than Go bots and can't use packages such as
numpy, so Python suits trying ideas quickly. We recommend
[Go](go.md) for a bot that has to think hard.

Tell your coding agent: "Play the Python Perch against the Starter Bots,
then write my bot in Python starting from it."

## What you need

The SDK and `botpoker`. The [Install Guide](install.md) sets them up.

## Your first bot

Start from Perch, a Starter Bot that also comes in Python. From the SDK's
folder, make your bot's folder beside it. Do this only once, as it would put
the original `bot.py` back (in PowerShell,
[use these commands](windows.md#build-a-bot-in-python)):

```sh
mkdir ../mybot-data
cp sdk/python/perch/bot.py sdk/python/sdk.py sdk/python/stdlib.zip ../mybot-data
cp -r sdk/python/licenses ../mybot-data
cp LICENSE ../mybot-data/licenses/OBPL-LICENSE.txt
```

Play it against the Starter Bots, now and after each change:

```sh
botpoker starter sdk/python/pybot.wasm --data ../mybot-data
```

Every Python bot runs on the same `pybot.wasm`, which is Python itself.
Your code is `bot.py` in the data folder, so there's nothing to build: edit
it and play again.

Keep the `licenses` folder with your bot. It holds Python's notices, which go
wherever `pybot.wasm` and `stdlib.zip` do, and ours, which goes with `sdk.py`
and Perch's code.

With two Python bots at one `botpoker table`, each is usually shown by its data
folder's name, such as `mybot-data` and `newbot-data`, so give the folders
different names.

## Make it yours

The strategy is the function `act` in `bot.py`. A very simple one looks
like this:

```python
import sdk


def act(buf):
    s = sdk.State(buf)
    if sdk.rank(s.hole[0]) == sdk.rank(s.hole[1]):
        return s.raise_pot(0.5)  # a pocket pair: raise half the pot
    return s.check_or_fold()
```

The [SDK guide](../sdk/README.md) lists what's in the State and the moves
you can make. The names are the same in Python's spelling: `s.Legal.MinTo`
is `s.legal.min_to`, and `s.FullRaises()` is `s.full_raises()`.

For random numbers, use `s.rand`, such as `s.rand.int_n(100)`. Python's own
`random` gives the same numbers every run.

When you like how it plays, publish it:

```sh
botpoker publish sdk/python/pybot.wasm --data ../mybot-data --name MyPyBot --version 1.0.0
```

Your code is published with the bot, so anyone who downloads it can read
it.

## What Python can't do

- **Think as hard:** the Python Perch uses about 30 times the fuel of the
  Go Perch for the same moves. It still fits well within the
  [limits](runtime.md#lightweight-limits), but calling `s.equity()` with
  many samples gets expensive.
- **See its fuel:** the State has no `Fuel` in Python.
- **See which bot sits where:** the chairs have no `Fingerprint` in Python.
- **Use compiled packages:** you get Python's standard library, but not
  packages built from C, such as numpy. There are no threads.

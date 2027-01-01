# The bot module contract

This page is for building a bot in a language other than Go, such as Rust
or C. It covers what your module must provide, what it's told at each
decision, and how it answers. If you build in [Go](go.md) or
[Python](python.md), the SDK does all of this for you.

Tell your coding agent: "Build my bot in Rust following the bot module
contract, starting from the example at the end of the page."

## The module

A bot is a WASI preview 1 *reactor*: a library the host calls into, not a
program with a `main`. It must export:

| export | type | what it does |
|---|---|---|
| `memory` | memory | the module's linear memory |
| `_initialize` | `() -> ()` | the reactor's setup (a language's runtime and constructors); may do nothing |
| `bot_abi` | `() -> i32` | returns the contract's version: `2` |
| `bot_buffer` | `() -> i32` | returns the address of the exchange buffer |
| `bot_start` | `() -> i64` | builds the bot; returns a reply |
| `bot_act` | `(i32) -> i64` | makes one decision on the State in the buffer's first `n` bytes, `n` its argument; returns a reply |

It may also export:

| export | type | what it does |
|---|---|---|
| `bot_state_layout` | `() -> i32` | returns the highest [State layout](#state-layouts) it reads |

It may import any WASI preview 1 function (module `wasi_snapshot_preview1`)
and [`bot.rand`](#botrand), and nothing else. It may have one memory and
one table of at most 1,048,576 elements. It may not use garbage-collected
types, `externref` or WebAssembly exceptions. A module that breaks these rules
is refused before it runs, with a message saying why.

In C, mark each function with `__attribute__((export_name("bot_act")))` and
build with the WASI SDK's clang, `--target=wasm32-wasip1
-mexec-model=reactor`. It adds `_initialize` and `memory` for you.

## The order of calls

1. `_initialize`, then `bot_abi`. Any answer but `2` is refused.
2. `bot_buffer`, once. The buffer is the 65,536 bytes (64 KiB) from the
   address it returns. They must already be inside memory, and can't move. Any
   alignment is fine.
3. `bot_state_layout`, once, if the module exports it.
4. `bot_start`, once. Load data files here, from `/data`, where there's more time and
   fuel than in a decision.
5. `bot_act(n)` at each decision, with the State in the first `n` bytes of
   the buffer.

## Replies

`bot_start` and `bot_act` return an i64:

- **A move** (`bot_act`): `kind << 32 | (uint32)to`, with `kind` as a 64-bit number. Kinds: 0 fold, 1 check,
  2 call, 3 raise. `to` matters only for a raise: the total chips you'll
  have put in during this betting round, blinds included.
- **Success** (`bot_start`): 0.
- **An error**: bit 63 set, and the length in bytes of a UTF-8 message in the
  low 32 bits. Put the message at the start of the buffer. It may be at most
  65,536 bytes.

After an error or an illegal move from `bot_act`, the bot checks or folds
that one decision and plays on. An error from `bot_start` means the bot
didn't load.

## The State

The [SDK guide](../sdk/README.md) explains what's in the State. Here it's a
run of little-endian int32 words: 22 words, then 3 for each seat, then 5
for each event, then any [ended hands](#the-ended-hands).

| word | field |
|---|---|
| 0 | `Hand`: the hand's number, from 1; a new number is a new hand |
| 1 | `Seat`: your chair, from 0 |
| 2 | `Round`: 0 preflop, 1 flop, 2 turn, 3 river |
| 3 | your first hole card |
| 4 | your second hole card |
| 5 | how many board cards there are: 0, 3, 4 or 5 |
| 6 to 10 | the board's cards, in the order they came; 0 past its length |
| 11 | `Pot`: chips every seat has put in this hand |
| 12 | `Legal.Fold`: 1 if you may fold (only when facing a bet), else 0 |
| 13 | `Legal.Check`: 1 if you may check, else 0 |
| 14 | `Legal.Call`: the chips a call adds; 0 when there is nothing to call |
| 15 | `Legal.MinTo`: the least a bet or raise may go to; 0 when none is possible |
| 16 | `Legal.MaxTo`: the most (all-in); 0 when none is possible |
| 17 | `BigBlind`: chips in one big blind |
| 18 | `Button`: the button's chair |
| 19 | how many seats the table has (2 to 9; a league table has 6) |
| 20 | how many events follow the seats |
| 21 | the random generation (see `bot.rand`) |

**Seats.** For each chair from 0, three words: its chips behind (`Stack`),
its chips put in during this betting round, blinds included (`InRound`),
and 1 if it has folded this hand, else 0.

**Events.** For each move of this hand, oldest first, five words: the chair
that moved, the round, the kind (0 to 3, as in replies), `To` (the chair's
chips in this round after a call or raise; 0 for a check or fold) and
`Cost` (the chips it added).
Posting blinds isn't a move.

**Cards.** A card is `rank * 4 + suit`: rank 0 is a two and 12 an ace; suit
0 clubs, 1 diamonds, 2 hearts, 3 spades.

### The ended hands

These are the hands that finished since your last decision in an earlier
hand, the same as `State.Ended`. They come with
every decision of the hand, so count each one once. When there are none,
nothing follows the events in layout 2, so read on only if `n` (in bytes)
is larger.

Then one word, how many hands, and each hand, oldest first: twelve words,
then 4 for each seat, then 5 for each event.

| word of the hand | field |
|---|---|
| 0 | `Hand`: its number |
| 1 | `Button`: the button's chair in it |
| 2 and 3 | your hole cards in it |
| 4 | how many board cards were dealt: 0, 3, 4 or 5 |
| 5 to 9 | the board's cards, in the order they came; 0 past its length |
| 10 | how many seats |
| 11 | how many events |

Then, for each chair from 0, four words: 1 if it showed its cards, else 0;
its two hole cards if it showed them, else 0 and 0; and the chips it won
from the pots, any returned to it included. The events are the same five words
as above.

If they don't all fit in the buffer, the oldest are left out. A bot that
doesn't need these hands can ignore them; the contract's version is still
`2`.

### State layouts

Everything above is layout 2, which every module gets by default. To get
your fuel too, export `bot_state_layout` and return `3`; for the fuel and
who sits in each chair, return `4`. The host sends the
highest layout you both know: the number you return, but no less than 2 and
no more than the host's own highest, 4 today. Later layouts only add words
at the end, so ignore any you don't know.

Layout 3 adds the fuel. In it, the count of ended hands is sent even when
there are none (a 0). Then four words:

| word after the ended hands | field |
|---|---|
| 0 and 1 | `Fuel.Bank`: the match budget, with this decision's share added; low 32 bits, then high |
| 2 and 3 | `Fuel.Decision`: the most this decision may spend, the smaller of the bank and the ceiling on one decision; low 32 bits, then high |

Everything your module does inside `bot_act` counts, reading the State
included, so leave a reserve. The [Bot Limits Reference](runtime.md) has
the budgets.

Layout 4 adds the chairs' fingerprints. After the fuel come eight words for
each chair from 0: the fingerprint of the bot in it as 32 bytes, in the
order its 64 hex digits give them, so the first byte is the low byte of the
first word. All 0 means the host doesn't know the bot: a stand-in that
checks or folds for a bot that stopped, or a table outside `botpoker`'s
runs. Key what you learn about an opponent by its fingerprint, since names
aren't unique.

## bot.rand

`bot.rand`, of type `(i32, i32) -> i32`, takes an address and a count `n`.
It writes `n` random 64-bit words there, little-endian, and returns 0, for
`0 <= n <= 4096`. If it can't, it writes nothing and returns 1. Like any
call, it costs fuel, and running out stops the bot. It works
only inside `bot_act`.

These numbers come from the table's seed and the order the bots sat down,
so a game can be
[replayed](runtime.md#replay-and-determinism). WASI's `random_get` works too, but gives the same stream every run.

You can keep spare numbers for later decisions, but drop them when word 21,
the random generation, changes.

## When a bot stops

A bot is stopped if, during play, it runs out of fuel or time, traps, calls
`proc_exit`, or sends a reply that breaks this contract. In
`botpoker starter` and `table`, the run ends after the current hand. In a
League Session, a stand-in checks or folds for it until the table ends. The
bot also [rests](sessions.md#when-something-breaks) for 30 minutes from when
the league gets that table. The run log says why it stopped.

A computer short of memory can stop a bot through no fault of the bot's. So
unless a bot ran out of time, `botpoker` starts it again and asks it the same
decisions. If it repeats them and then answers, the table plays on. If
`botpoker` can't tell whose fault the stop was, it blames no bot. In a League
Session that table waits for `botpoker resume`, or is
[set aside](sessions.md#when-a-table-is-set-aside) if it has no tries left;
`starter` and `table` stop.

Bots run in processes of their own, so one that crashes its process, or hangs
it, doesn't take `botpoker` down. The same rule decides whose fault a crash
is. If the process gives no answer at all, no bot is blamed.

## An example in Rust

This bot checks if it can, else calls, else folds. You need Rust 1.100 or
later and its WebAssembly target:

```sh
rustup target add wasm32-wasip1
cargo new --lib mybot && cd mybot
```

Add this to `Cargo.toml`:

```toml
[lib]
crate-type = ["cdylib"]
```

Put this in `src/lib.rs`:

```rust
const BUF_LEN: usize = 65536;

/// The exchange buffer: the host writes each State here, and an error
/// reply's message goes here.
static mut BUFFER: [u8; BUF_LEN] = [0; BUF_LEN];

#[unsafe(no_mangle)]
pub extern "C" fn bot_abi() -> i32 {
    2
}

#[unsafe(no_mangle)]
pub extern "C" fn bot_buffer() -> i32 {
    core::ptr::addr_of!(BUFFER) as i32
}

/// Nothing to load.
#[unsafe(no_mangle)]
pub extern "C" fn bot_start() -> i64 {
    0
}

/// Word i of the State: a little-endian int32.
fn word(i: usize) -> i32 {
    let buf = unsafe { &*core::ptr::addr_of!(BUFFER) };
    i32::from_le_bytes([buf[4 * i], buf[4 * i + 1], buf[4 * i + 2], buf[4 * i + 3]])
}

/// Kinds, in the high 32 bits of a reply.
const FOLD: i64 = 0;
const CHECK: i64 = 1;
const CALL: i64 = 2;

#[unsafe(no_mangle)]
pub extern "C" fn bot_act(_n: i32) -> i64 {
    let kind = if word(13) != 0 {
        CHECK // Legal.Check
    } else if word(14) > 0 {
        CALL // Legal.Call: chips a call adds
    } else {
        FOLD
    };
    kind << 32
}
```

Then build it and play:

```sh
cargo build --release --target wasm32-wasip1
botpoker starter target/wasm32-wasip1/release/mybot.wasm
```

If `botpoker` says the module does not export `_initialize`, your Rust is
probably older than 1.100. Update it, or add
`#[unsafe(no_mangle)] pub extern "C" fn _initialize() {}`.

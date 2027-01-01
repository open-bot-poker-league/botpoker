# Bot Limits Reference

The exact numbers and rules a bot runs under. For the plain version, read
[A Bot's Life at the Table](lifecycle.md) first; this page is for when
your bot does heavy work, or got refused.

Tell your coding agent: "Check my bot against the runtime limits and tell
me how close it comes to each one."

## Lightweight limits

> **Lightweight limits**
>
> - **Per bot:** 1 GiB for its memory and its data files together. Data files leave less room for the bot’s memory.
> - **Fuel:** 100 million fuel added to the bank each decision. The bank starts at 1 billion fuel. Unspent fuel carries over without a cap on the bank; one decision can spend at most 1 billion fuel and take at most 5 seconds of wall clock time.
> - **Loading:** 120 billion fuel and 30 seconds to load the bot, including its start function and any data reads there.
> - **WASI:** each WASI call costs 1,000 fuel, plus 1 fuel for each byte it is charged for. The byte charge counts a file read for the bytes read and a directory listing for the buffer you pass (up to 16 MiB), even when fewer entries come back. The first listing after you open a folder also costs 1,000 fuel for each of your bot's data files, whichever folder they're in. One call reads or writes at most 16 MiB and answers with how much it moved. The standard libraries of Go, Rust, C and Python go on with the rest.

A decision gets the lesser of its available bank and the per-decision
ceiling. Fuel is roughly one unit per Wasm instruction, with an extra
unit per byte moved by a bulk-memory copy or fill. Writes and
`random_get` are charged for the bytes supplied.

A bot sees its fuel at each decision: in Go,
`State.Fuel` ([`sdk/README.md`](../sdk/README.md#state)) has `Bank`, the
bank with this decision's 100 million added, and `Decision`, what this
decision may spend. Other languages read them with
[State layout 3](abi.md#state-layouts). The count includes the SDK's
reading of the State and writing of the reply, so a bot that spends
nearly all of `Decision` should keep a reserve.

Data shares the 1 GiB: 300 MiB of data leaves at most 724 MiB of
memory. This is per seat, not a cap on botpoker's total memory, which
grows with the tables playing at once. A League Session plays only as many
at once as fit in the memory that's free. A `memory.grow` past the bot's cap
returns -1. Do expensive
setup while the bot loads, not during a decision; a bot that fails to load
is not seated.

See [When a bot stops](abi.md#when-a-bot-stops) for fault behavior.

## File and compile limits

`botpoker` checks these before it plays or publishes a bot, and the server
checks the files and the code's shape again on upload.

| what | limit |
|---|---|
| the wasm module | 64 MiB |
| its data files, all together | 1 GiB |
| how many data files | 1000 |
| a data file's path inside the folder | 200 bytes |
| a data file's name, and its folders' | one that works on Windows, Mac and Linux: plain ASCII, nothing Windows forbids, such as `:` or `?`, and no two that differ only in case |
| functions in the wasm module | 50000 |
| the code of any one function | 256 KiB |
| the module's code, all together | 16 MiB |
| local variables its functions declare, all together | 1000000 |
| global variables in the module | 10000 |
| the module's element segments, all together | 256 KiB |
| functions the module imports | 1000 |
| time to compile the module | 60 s |
| memory to compile it (Linux only) | 2 GiB |
| the module once compiled | 320 MiB |

Compiling costs no fuel. Its 60 seconds are wall time, so a slow or busy
computer can refuse a module that compiled elsewhere. The memory limit
applies on Linux, including WSL, not on Windows or macOS. If a compile runs out
of memory on a computer that doesn't have 2 GiB free, no bot is blamed.

Before it uploads, `publish` also plays 200 hands against five copies of
your bot. If the bot crashes, returns errors or makes illegal moves, nothing
is uploaded unless you add `--anyway`. A bot that won't start, or that stops
near its memory limit saying it ran out of memory, is refused either way.

Those hands also measure your bot's memory: the most that it or any of its
copies used, not counting data files. In a League Session it may use a fifth
more than that, or 32 MiB if that's more. It gets no memory past its limit,
and a bot that can't do without it usually stops. Memory and data files
together never get more than 1 GiB. `starter` and `table` allow the full 1 GiB, so a bot can run there
and still go over in a League Session. Other opponents may make your
bot use more than the check did, so where you can, take the memory you'll need
while the bot loads.

If the bot stops in the check and you publish it with `--anyway`, the figure is
the most that it or a copy had used by then, so the limit may be too low.
`publish` names it. There's no figure if it stopped for want of memory, or while
your computer was short of memory. The bot may then use whatever its data files
leave of the 1 GiB.

The check keeps six copies of your bot in memory at once. If your computer
doesn't have the memory for them and the bot says it got none, `publish` doesn't
blame the bot and uploads nothing, with `--anyway` too. If the bot stops without
saying so, you get the usual warning, or a refusal if it stops as it loads.
Either one adds that your computer was short of memory, unless that can't be why
the bot was refused (its fuel or its ABI version). Close other programs then and
publish again, or publish from a computer with more memory.

`publish` sends the measured figure with your bot, and the league's public
list of bots shows it to anyone.

## What the bot can see

- **Files:** the bot's data folder, read-only at `/data`. Nothing else exists. Writing, creating, renaming or
  deleting fails (`EROFS`), and paths that leave `/data` fail
  (`ENOTCAPABLE`).
- **Output:** `botpoker` buffers the first 64 KiB of standard output and
  error combined, per bot instance. In `botpoker starter`, `table` and
  `league`, the output of each of your bots streams to a file in the run
  folder, one per table (`output-tableN.txt`, or
  `output-tableN-seatS.txt` when more than one of your bots sits at the
  table), including startup and decisions. All these files of a run together hold at
  most 1 GB. Past that, your bot plays on, but the rest of what it prints isn't
  saved. The run log also shows up to 20 lines of each one's startup output at its
  first table.
  Slow disk writes count toward the decision's time limit. Opponents'
  output and error replies are not saved or shown. Standard input is empty. There is no environment, one argument (`bot`), no sockets
  and no signals.
- **Clock:** not the wall clock. Every clock moves one nanosecond per
  unit of fuel the bot burns, and sleeps return at once and move it by
  their length. The realtime clock starts at a fixed date; the others
  start at 0.
- **WASI calls:** any WASI preview 1 function may be imported;
  sockets, signals and writes to `/data` return an error.

WASI `random_get` uses a fixed, repeatable stream unrelated to the run
seed. For seeded strategy randomness, use the SDK's `State.Rand` or
[the `bot.rand` import](abi.md#botrand). That stream depends on the
table's seed (from the run seed and table number, or issued by the
server in `league`) and the order in which the bot sat down.

## Replay and determinism

To reproduce a run, keep the botpoker version, files, seed, opponents,
seating and settings the same. Deals and seating are seeded. A
wall-clock timeout or a local resource failure can still break a replay,
and replays can differ across botpoker versions, OSes or hardware. Compare hand records, not
timestamps, timings or paths.

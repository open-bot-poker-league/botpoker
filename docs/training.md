# Train in Python, play in Go

You can train a neural network in Python with PyTorch and still have a
fast bot that plays in Go. Training happens on your computer, with any
tools and for as long as you like. What comes out is a file of weights,
and that file is all the bot needs at the table. Piranha, one of the
Starter Bots, works this way, so this page uses it as the example.

Tell your coding agent: "Read how training and playing are split, set up
the example trainer, and help me plan a neural net bot of my own."

## The split

| | Training | Playing |
|---|---|---|
| Where | your computer | the sandbox, on any coach's computer |
| Written in | Python and PyTorch | Go, built to WebAssembly |
| Limits | your time and hardware | [fuel and memory](runtime.md#lightweight-limits) |
| Makes | a weights file | moves |

Python never goes to the table. The bot reads the weights from its data
folder when it loads, then runs the network with a small piece of plain Go.

## What has to match

A trained network only works if both sides agree on three things:

- **What it sees:** how the cards, bets and stacks become numbers.
- **What its answers mean:** which output is a fold, a call or each raise.
- **The weights file:** its layout, and the network's shape.

The surest way to keep the first two the same is to write them once. In
the example, Python never deals a card. A Go program plays the training
hands with the bot's own code and hands Python the results to learn from:

```text
train.py (Python)                 selfplay (Go)
  writes the weights     ----->   plays hands with them, using the bot's code
  learns from the hands  <-----   writes down every decision and its result
  saves, and goes again
```

The network itself is written twice, once in PyTorch and once in Go, so
`check.py` gives both the same inputs and compares the answers. If you
build your own, write that check first.

## Run the example

You need what the [Install Guide](install.md) sets up, plus Python 3.11 or
later. You don't need a graphics card. From the SDK's folder:

```sh
cd starterbots/piranha/train
python3 -m venv .venv
.venv/bin/pip install -r requirements.txt --index-url https://download.pytorch.org/whl/cpu
.venv/bin/python check.py
```

On macOS, leave out `--index-url` and its address. On Windows, use [WSL](windows.md#wsl).

Then download a starting point, check it, and train:

```sh
curl -fLo piranha-checkpoint.pt https://openbotpokerleague.org/files/piranha-checkpoint.pt &&
echo "22a0c9eefb53c9e5e38f9f91f184bf8b3e0564618e528fdeca33be18fd744566  piranha-checkpoint.pt" | sha256sum -c &&
.venv/bin/python train.py --resume piranha-checkpoint.pt --run runs/first --rounds 20
```

On macOS, use `shasum -a 256 -c` in place of `sha256sum -c`.

The network plays earlier versions of itself and four Starter Bots: Bass,
Stickleback, Sturgeon and Piranha. Archerfish is left out because it's slow.
It learns after each round. A round takes a minute or two on 4 cores and
about 2 GB of memory. Each one prints a line; `learner_bb100` is how the
network did, but one round is too noisy to judge by.

It saves after every round. To carry on from there, up to round 100:

```sh
.venv/bin/python train.py --resume runs/first/ckpt.pt --run runs/first --rounds 100
```

`train.py --help` lists the settings.

## Play what you trained

Training leaves the new weights in `runs/first/piranha.bin` and prints
their SHA-256. The bot refuses weights it doesn't recognize, so put that
SHA-256 in two places: `weightsSHA` in `starterbots/piranha/main.go`, and
`starterbots/piranha/data.sha256`. Then, from the SDK's folder:

```sh
GOOS=wasip1 GOARCH=wasm go build -trimpath -buildvcs=false -ldflags=-buildid= -buildmode=c-shared -o mine.wasm ./starterbots/piranha
mkdir mine && cp starterbots/piranha/train/runs/first/piranha.bin mine/
botpoker starter mine.wasm --data mine
```

## Make your own

In `starterbots/piranha`:

| file | what it does |
|---|---|
| `nn/encode.go` | turns what the bot sees into numbers |
| `nn/menu.go` | turns the network's answers into a move |
| `nn/mlp.go` | runs the network in Go |
| `train/nets.py` | the same network in PyTorch, and the file layouts |
| `train/train.py` | the learning loop (PPO) |
| `train/selfplay/` | plays the training hands |
| `train/check.py` | checks that Python and Go agree |

If you change what the network sees, its answers or its shape, the old
weights no longer fit, and you train from scratch.

The network that learns during training can have help the bot won't. Here,
a second network, the critic, sees the other players' cards and judges how
well each hand went. It never leaves your computer; the one that plays
sees only its own seat.

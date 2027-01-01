"""Piranha's nets and the files train.py shares with Go.

The actor is the net the bot plays (starterbots/piranha/nn/mlp.go runs the
same layers in Go); the critic is a second net of the same shape that only
training uses. A weights file (piranha.bin) holds the actor; a batch file
holds one round of the learner's decisions, written by selfplay
(selfplay/record.go documents every field).
"""
import contextlib
import hashlib
import os
import pathlib
import tempfile

import numpy as np
import torch
import torch.nn as nn

# The encoding (nn/encode.go): NB binary features, given as the indices of
# the ones (at most MAX_ONES, padded with NONE), and R reals.
NB = 824
R = 144
MAX_ONES = 128
NONE = 0xFFFF
N_ACTIONS = 13  # the action menu (nn/menu.go)
N_OTHERS = 10  # two hole cards for each of the five other seats
WIDTH, DEPTH = 512, 4

ACTOR_IN = NB + R
# The critic also sees the other seats' cards and the chair's showdown
# equity against them: information the player never has, which a critic
# may use because it only scores training's decisions.
CRITIC_IN = NB + R + 5 * 52 + 1

WEIGHTS_MAGIC = b"BOTNN001"

# One record of a batch file, packed little endian (selfplay/record.go).
BATCH_MAGIC = b"PTB1"
BATCH_RECORD = np.dtype([
    ("ones", "<u2", (MAX_ONES,)),
    ("reals", "<f4", (R,)),
    ("others", "<u2", (N_OTHERS,)),
    ("entry", "u1"),
    ("street", "u1"),
    ("mask", "<u2"),
    ("logp", "<f4"),
    ("reward", "<f4"),
    ("equity", "<f4"),
])
assert BATCH_RECORD.itemsize == 868


class Block(nn.Module):
    """x + W2 gelu(W1 LayerNorm(x)): a pre-LayerNorm residual block."""

    def __init__(self, width):
        super().__init__()
        self.ln = nn.LayerNorm(width)
        self.ff = nn.Sequential(nn.Linear(width, 2 * width), nn.GELU(), nn.Linear(2 * width, width))

    def forward(self, x):
        return x + self.ff(self.ln(x))


class ResMLP(nn.Module):
    def __init__(self, inputs, outputs, width=WIDTH, depth=DEPTH):
        super().__init__()
        self.inp = nn.Linear(inputs, width)
        self.blocks = nn.Sequential(*[Block(width) for _ in range(depth)])
        self.ln = nn.LayerNorm(width)
        self.out = nn.Linear(width, outputs)
        nn.init.zeros_(self.out.weight)  # a fresh net starts uniform over the legal menu, and at value 0
        nn.init.zeros_(self.out.bias)

    def forward(self, x):
        return self.out(self.ln(self.blocks(self.inp(x))))


class Actor(ResMLP):
    """The player: the encoding in, a logit for each menu entry out."""

    def __init__(self):
        super().__init__(ACTOR_IN, N_ACTIONS)


class Critic(ResMLP):
    """The value of a decision's spot, in hundreds of big blinds."""

    def __init__(self):
        super().__init__(CRITIC_IN, 1)

    def forward(self, x):
        return super().forward(x).squeeze(-1)


def multihot(idx, width):
    """idx: (n, k) integer indices padded with NONE -> (n, width) of ones."""
    idx = torch.where(idx == NONE, torch.full_like(idx, width), idx)
    x = torch.zeros(idx.shape[0], width + 1, device=idx.device)
    x.scatter_(1, idx, 1.0)
    return x[:, :width]


def actor_input(b):
    return torch.cat([multihot(b["ones"], NB), b["reals"]], 1)


def critic_input(b):
    seat = torch.arange(N_OTHERS, device=b["others"].device).div(2, rounding_mode="floor") * 52
    cards = torch.where(b["others"] == NONE, b["others"], b["others"] + seat)
    return torch.cat([actor_input(b), multihot(cards, 5 * 52), b["equity"][:, None]], 1)


def masked_logits(logits, mask):
    """mask: (n,) with bit i set for a legal entry i."""
    bits = (mask[:, None] >> torch.arange(N_ACTIONS, device=logits.device)) & 1
    return logits.masked_fill(bits == 0, float("-inf"))


def read_batch(path):
    """A batch file as a numpy structured array of BATCH_RECORD."""
    with open(path, "rb") as f:
        head = f.read(16)
    if len(head) != 16 or head[:4] != BATCH_MAGIC:
        raise ValueError(f"{path}: not a batch file")
    size = int.from_bytes(head[4:8], "little")
    count = int.from_bytes(head[8:16], "little")
    if size != BATCH_RECORD.itemsize:
        raise ValueError(f"{path}: records of {size} bytes, this nets.py reads {BATCH_RECORD.itemsize}")
    want = 16 + count * BATCH_RECORD.itemsize
    if os.path.getsize(path) != want:
        raise ValueError(f"{path}: {os.path.getsize(path)} bytes; a header and {count} records are {want}")
    data = np.fromfile(path, dtype=BATCH_RECORD, offset=16)
    return data


def to_tensors(data, device):
    """A batch's fields as tensors on device (integers widened for indexing)."""
    t = lambda x, dt=None: torch.from_numpy(np.ascontiguousarray(x if dt is None else x.astype(dt))).to(device)
    return dict(ones=t(data["ones"], np.int64), reals=t(data["reals"]), others=t(data["others"], np.int64),
                entry=t(data["entry"], np.int64), mask=t(data["mask"], np.int64), logp=t(data["logp"]),
                reward=t(data["reward"]), equity=t(data["equity"]))


def _weights_layout(actor):
    """The actor's tensors in a weights file's order (nn/mlp.go Size)."""
    sd = actor.state_dict()
    parts = [sd["inp.weight"].T, sd["inp.bias"]]
    for d in range(DEPTH):
        p = f"blocks.{d}."
        parts += [sd[p + "ln.weight"], sd[p + "ln.bias"], sd[p + "ff.0.weight"], sd[p + "ff.0.bias"],
                  sd[p + "ff.2.weight"], sd[p + "ff.2.bias"]]
    return parts + [sd["ln.weight"], sd["ln.bias"], sd["out.weight"], sd["out.bias"]]


@contextlib.contextmanager
def replacing(path):
    """Gives a new file's path to write, and moves the file to path once it is
    written. It is made in a folder of its own beside path, so a link in a run
    folder from somebody else is replaced and never written through."""
    path = pathlib.Path(path)
    with tempfile.TemporaryDirectory(prefix=".new-", dir=path.parent) as d:
        new = pathlib.Path(d) / path.name
        yield new
        os.replace(new, path)


def save_weights(actor, path):
    """Writes actor as a weights file, the file the bot loads as piranha.bin.
    Returns its sha256 (hex), the one starterbots/piranha/main.go names."""
    data = WEIGHTS_MAGIC + b"".join(t.detach().cpu().contiguous().numpy().astype("<f4").tobytes()
                                    for t in _weights_layout(actor))
    with replacing(path) as new:
        new.write_bytes(data)
    return hashlib.sha256(data).hexdigest()


def load_weights(path):
    """An Actor holding the weights in a weights file."""
    actor = Actor()
    with open(path, "rb") as f:
        data = f.read()
    if data[:8] != WEIGHTS_MAGIC:
        raise ValueError(f"{path}: not a weights file")
    flat = np.frombuffer(data, dtype="<f4", offset=8)
    parts = _weights_layout(actor)
    want = sum(p.numel() for p in parts)
    if flat.size != want:
        raise ValueError(f"{path}: {flat.size} weights, an actor has {want}")
    sd, at = actor.state_dict(), 0
    names = ["inp.weight", "inp.bias"]
    for d in range(DEPTH):
        p = f"blocks.{d}."
        names += [p + "ln.weight", p + "ln.bias", p + "ff.0.weight", p + "ff.0.bias", p + "ff.2.weight", p + "ff.2.bias"]
    names += ["ln.weight", "ln.bias", "out.weight", "out.bias"]
    for name, part in zip(names, parts):
        x = torch.from_numpy(flat[at:at + part.numel()].copy()).view(part.shape)
        sd[name].copy_(x.T if name == "inp.weight" else x)
        at += part.numel()
    return actor

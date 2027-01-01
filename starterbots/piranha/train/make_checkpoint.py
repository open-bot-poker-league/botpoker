"""Writes a checkpoint from piranha.bin: its actor, unchanged, with a critic
warmed on it and the optimizers' state, for train.py --resume.

    python make_checkpoint.py PIRANHA_BIN OUT_FOLDER [train.py options]

Options after the folder go to train.py: --fish-dir, --server, --workers.
It sets --from, --run, --rounds and --warmup itself, and refuses them
there, and --resume.

The actor does not move (only the critic trains in a warm-up round), so
the checkpoint plays exactly what piranha.bin plays; its optimizer state
starts empty. Prints the file and its sha256.
"""
import argparse
import sys

import train

WARMUP_ROUNDS = 20

# What make_checkpoint gives train.py itself: an option for any of them
# after the folder would replace it (argparse keeps the last one).
OWN = {"from_weights": "--from", "resume": "--resume", "run": "--run", "rounds": "--rounds", "warmup": "--warmup"}


def given(rest):
    """The options of OWN that rest gives, as train.py's parser reads it
    (abbreviations and --opt=value included)."""
    unset = object()
    ns = train.parser().parse_args(rest, argparse.Namespace(**{dest: unset for dest in OWN}))
    return [opt for dest, opt in OWN.items() if getattr(ns, dest) is not unset]


def main():
    if len(sys.argv) < 3:
        sys.exit(__doc__)
    weights, out = sys.argv[1], sys.argv[2]
    if refused := given(sys.argv[3:]):
        sys.exit(f"make_checkpoint.py sets {', '.join(refused)} itself: leave {'it' if len(refused) == 1 else 'them'} out")
    train.main(["--from", weights, "--run", out, "--rounds", "0", "--warmup", str(WARMUP_ROUNDS)] + sys.argv[3:])
    path = f"{out}/ckpt.pt"
    print(f"{path}: sha256 {train.sha256(path)}")


if __name__ == "__main__":
    main()

"""Checks that PyTorch and Go agree on Piranha, from both sides.

1. The batch file: nets.py reads selfplay/testdata/record.bin (written by
   selfplay's own test) and finds the values Go put there.
2. The weights file: a random actor saved by nets.py and loaded back is the
   same net.
3. The forward pass: selfplay plays hands with that actor and writes, beside
   its batch, the logits Go computed for every decision; PyTorch's logits
   for the same inputs, and its log probability of each move drawn, must
   match Go's.
4. make_checkpoint.py refuses the options it gives train.py itself.
5. A checkpoint resumed trains at the learning rates given, not the
   ones its optimizers' state was saved with.
6. Checkpoints load as plain data (the published one too, with
   --checkpoint): one holding pickled code is refused.
7. A run folder from somebody else can't make a run write outside it, copy
   a file of the coach's into it, or print a terminal's codes.

    python check.py [--selfplay BINARY] [--weights PIRANHA_BIN] [--checkpoint CKPT]

Exit 0 when everything agrees. The SDK's tests run it when they find
PyTorch (OBPL_TRAIN_PYTHON).
"""
import argparse
import json
import os
import pathlib
import shlex
import shutil
import signal
import stat
import subprocess
import sys
import tempfile

import numpy as np
import torch
import torch.nn.functional as F

import nets
import train

HERE = pathlib.Path(__file__).resolve().parent
# Go accumulates in float64, PyTorch in float32. On random_actor's weights
# (logits spread 3.7) they agree to about 1e-5, on Piranha's to 2.4e-6; a
# GELU of the tanh form differs by 3.5e-3, a LayerNorm eps of 1e-6 by
# 2.8e-4, a residual scaled by 0.999 by 1.8e-2.
TOLERANCE = 5e-5


def check_record():
    data = nets.read_batch(HERE / "selfplay" / "testdata" / "record.bin")
    assert len(data) == 2, len(data)
    r = data[0]
    ones = [5, 300, 823] + [nets.NONE] * (nets.MAX_ONES - 3)
    assert list(r["ones"]) == ones, "ones"
    assert np.array_equal(r["reals"], np.arange(nets.R, dtype=np.float32) / 8), "reals"
    assert list(r["others"]) == [10, 11, 12, 13, 14, 15, 16, 17, nets.NONE, nets.NONE], "others"
    assert (r["entry"], r["street"], r["mask"]) == (4, 2, 0b1_0000_0001_0011), "entry, street, mask"
    assert (r["logp"], r["reward"], r["equity"]) == (np.float32(-1.25), np.float32(-3.5), np.float32(0.375)), "logp, reward, equity"
    assert data[1].tobytes() == r.tobytes(), "the second record"
    with tempfile.TemporaryDirectory() as d:  # a batch file one byte longer or shorter than its header says
        src = (HERE / "selfplay" / "testdata" / "record.bin").read_bytes()
        for bad in (src + b"\0", src[:-1]):
            p = pathlib.Path(d) / "bad.bin"
            p.write_bytes(bad)
            try:
                nets.read_batch(p)
            except ValueError:
                continue
            raise AssertionError(f"read_batch took a file of {len(bad)} bytes")
    print("batch file: nets.py reads what selfplay wrote")


def random_actor(seed):
    """An actor with random weights at the scale of a trained one: LayerNorm
    gains near 1, and logits that spread by a few units, as Piranha's do
    (2.7), so that a small difference in a layer shows in the output."""
    torch.manual_seed(seed)
    actor = nets.Actor()
    with torch.no_grad():
        for name, p in actor.named_parameters():
            if ".ln." in f".{name}" and name.endswith("weight"):
                p.normal_(1, 0.1)
            elif name.startswith("out."):
                p.normal_(0, 0.15)
            else:
                p.normal_(0, 0.05)
    return actor


def check_weights(actor, path):
    nets.save_weights(actor, path)
    back = nets.load_weights(path)
    for (k, a), (_, b) in zip(actor.state_dict().items(), back.state_dict().items()):
        assert torch.equal(a, b), f"{k} changed on the way through the weights file"
    print("weights file: saved and loaded back unchanged")


def check_forward(binary, weights, tmp):
    p = subprocess.Popen([str(binary), "--workers", "2", "--opponents", "", "--learners", "2", "--snapshots", "4"],
                         stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True)
    ready = json.loads(p.stdout.readline())
    assert ready.get("record_size") == nets.BATCH_RECORD.itemsize, ready
    out, logits_path = tmp / "batch.bin", tmp / "logits.bin"
    p.stdin.write(json.dumps(dict(weights=str(weights), samples=400, seed=3, out=str(out), logits=str(logits_path))) + "\n")
    p.stdin.flush()
    a = json.loads(p.stdout.readline())
    p.stdin.close()
    p.wait()
    assert not a.get("error"), a
    data = nets.read_batch(out)
    go_logits = np.fromfile(logits_path, dtype="<f4").reshape(-1, nets.N_ACTIONS)
    assert len(go_logits) == len(data) == a["samples"], (len(go_logits), len(data))
    actor = nets.load_weights(weights)
    b = nets.to_tensors(data, "cpu")
    with torch.no_grad():
        logits = actor(nets.actor_input(b))
        logp = F.log_softmax(nets.masked_logits(logits, b["mask"]), 1).gather(1, b["entry"][:, None]).squeeze(1)
    dl = (logits - torch.from_numpy(go_logits)).abs().max().item()
    dp = (logp - b["logp"]).abs().max().item()
    spread = torch.from_numpy(go_logits).std().item()
    print(f"forward pass: {len(data)} decisions, logits differ by at most {dl:.2e} (their spread {spread:.2f}), log probabilities by {dp:.2e}")
    assert spread > 1, f"the logits spread by only {spread:.2f}: the check would not see a small difference"
    assert dl < TOLERANCE, f"PyTorch's logits differ from Go's by {dl}"
    assert dp < TOLERANCE, f"PyTorch's log probabilities differ from Go's by {dp}"
    with torch.no_grad():  # the critic reads the same batch
        v = nets.Critic()(nets.critic_input(b))
    assert v.shape == (len(data),)


def check_resume_rates():
    saved = train.Learner(train.parse_args([])).state()
    learner = train.Learner(train.parse_args(["--lr", "5e-5", "--lr-critic", "1e-4"]))
    learner.load(saved)
    got = (learner.opt_actor.param_groups[0]["lr"], learner.opt_critic.param_groups[0]["lr"])
    assert got == (5e-5, 1e-4), f"--resume trains at learning rates {got}, want the ones given (5e-05, 0.0001)"
    print("--resume: trains at the learning rates given")


def check_run_folder(tmp):
    def refused(argv):
        try:
            train.open_run(train.parse_args(argv))
        except SystemExit as e:
            return str(e)
        return None
    mine = tmp / "runs" / "mine"
    assert refused(["--run", str(mine)]) is None and (mine / "snapshots").is_dir(), "a new --run folder was not made"
    (mine / "ckpt.pt").write_bytes(b"mine")
    for argv in (["--run", str(mine)], ["--run", str(mine), "--from", "w.bin"],
                 ["--run", str(mine), "--resume", str(tmp / "runs" / "other" / "ckpt.pt")]):
        msg = refused(argv)
        assert msg and "already exists" in msg, f"train.py {' '.join(argv[2:]) or '(no start)'} took an existing --run folder"
    assert refused(["--run", str(mine), "--resume", str(mine / "ckpt.pt")]) is None, "--resume of the run in its own --run folder was refused"
    assert (mine / "ckpt.pt").read_bytes() == b"mine"
    # Another run claims the folder between this one deciding it is new and making it.
    racy = tmp / "runs" / "racy"
    make = pathlib.Path.mkdir
    def raced(self, *a, **kw):
        if self == racy and not racy.exists():
            make(self, parents=True)
        return make(self, *a, **kw)
    pathlib.Path.mkdir = raced
    try:
        msg = refused(["--run", str(racy)])
    finally:
        pathlib.Path.mkdir = make
    assert msg and "already exists" in msg, "a run took a --run folder another run made at the same moment"
    spaced = tmp / "my run"
    spaced.mkdir()
    msg = refused(["--run", str(spaced)])
    assert msg and shlex.quote(str(spaced / "ckpt.pt")) in msg, "the refusal's --resume command doesn't paste for a folder with a space"
    print("--run: refuses an existing folder unless it is the run being resumed")


def check_checkpoint_load(tmp, path=None):
    learner = train.Learner(train.parse_args([]))
    for p in learner.critic.parameters():  # one step, so the optimizer has state to save
        p.grad = torch.zeros_like(p)
    learner.opt_critic.step()
    saved = tmp / "ckpt.pt"
    torch.save(learner.state(), saved)
    train.Learner(train.parse_args([])).load(train.load_checkpoint(saved))

    class Payload:
        def __reduce__(self):
            return (print, ("unpickled code ran",))
    bad = tmp / "bad.pt"
    torch.save({"actor": Payload()}, bad)
    try:
        train.load_checkpoint(bad)
    except Exception:
        pass
    else:
        raise AssertionError("load_checkpoint read a checkpoint holding pickled code")
    if path:
        ck = train.load_checkpoint(path)
        train.Learner(train.parse_args([])).load(ck)
        print(f"checkpoint {path}: loads as plain data, round {ck['round']}")
    print("checkpoints: load as plain data; pickled code is refused")


def check_links(tmp, binary):
    """A resumed round in a run folder from somebody else, where every other
    file the run writes is a link: none of them is written through. (A
    ckpt.pt that is a link isn't the run's own: --resume refuses it. Of a
    log.jsonl that is one, see check_log.)"""
    run, theirs = tmp / "theirs", tmp / "outside"
    (run / "snapshots").mkdir(parents=True)
    theirs.mkdir()
    learner = train.Learner(train.parse_args([]))
    learner.warmup_left = 0
    torch.save(learner.state(), run / "ckpt.pt")
    names = ["ckpt.part", "weights.bin", "batch.bin", "batch.bin.part", "piranha.bin", "snapshots/r00001.bin"]
    linked = {}
    for n in names:
        to = theirs / n.replace("/", "-")
        if n.startswith("snapshots/"):  # the round reads it
            nets.save_weights(learner.actor, to)
        else:
            to.write_bytes(b"{}\n")
        linked[to] = to.read_bytes()
        try:
            (run / n).symlink_to(to)
        except OSError as e:
            if os.name != "nt":
                raise
            print(f"links in a run folder: not checked, Windows made none ({e})")
            return
    (run / "log.jsonl").write_bytes(b"{}\n")
    built, real = theirs / "selfplay", subprocess.run
    built.write_bytes(b"mine")
    (run / "selfplay").symlink_to(built)
    # go build writes through a link if its temporary folder is on another
    # disk, which few computers can show: this stands in for it.
    subprocess.run = lambda cmd, **kw: pathlib.Path(cmd[cmd.index("-o") + 1]).write_bytes(b"selfplay")
    try:
        train.build_selfplay(run)
    finally:
        subprocess.run = real
    assert built.read_bytes() == b"mine", "selfplay was built through a link in the run folder"
    assert (run / "selfplay").read_bytes() == b"selfplay" and not (run / "selfplay").is_symlink(), "selfplay isn't in the run folder"
    start = subprocess.Popen  # the snapshots take the opponents' chairs, so no Starter Bot is needed
    subprocess.Popen = lambda cmd, **kw: start(cmd + ["--learners", "2", "--snapshots", "4"], **kw)
    try:
        train.main(["--run", str(run), "--resume", str(run / "ckpt.pt"), "--selfplay", str(binary), "--opponents", "", "--workers", "2",
                    "--rounds", "1", "--samples", "64", "--snapshot-every", "1"])
    finally:
        subprocess.Popen = start
    for to, was in linked.items():
        assert to.read_bytes() == was, f"a resumed run wrote through a link in its folder, to {to.name}"
    for n in names:
        if not n.endswith(".part"):
            assert (run / n).is_file() and not (run / n).is_symlink(), f"{n} is not a file of the run's own"
    lines = (run / "log.jsonl").read_text().splitlines()
    assert len(lines) == 2 and lines[0] == "{}", f"log.jsonl lost its earlier lines, or has more: {lines}"
    left = [p.name for p in run.rglob("*") if p.name.startswith(".")]
    assert not left, f"the run left {left} behind"
    for to in (theirs, tmp / "no\x1b[2Jwhere"):  # the snapshots' folder as a link, also to nothing
        shutil.rmtree(run / "snapshots") if not (run / "snapshots").is_symlink() else (run / "snapshots").unlink()
        (run / "snapshots").symlink_to(to, target_is_directory=True)
        try:
            train.open_run(train.parse_args(["--run", str(run), "--resume", str(run / "ckpt.pt")]))
        except SystemExit as e:
            assert "is a link to" in str(e) and "\x1b" not in str(e), repr(str(e))
        else:
            raise AssertionError("a run took a snapshots folder that is a link")
    print("links in a run folder: replaced, and never written through")


def check_log(tmp):
    """A log.jsonl that is a link, or a pipe, is refused before the run writes
    anything: the text it leads to is the coach's own, and mustn't end up in a
    folder that goes back to somebody else."""
    run, secret = tmp / "logged", tmp / "secret.txt"
    (run / "snapshots").mkdir(parents=True)
    secret.write_bytes(b"the coach's own\n")
    learner = train.Learner(train.parse_args([]))
    learner.warmup_left = 0
    torch.save(learner.state(), run / "ckpt.pt")
    log = run / "log.jsonl"
    argv = ["--run", str(run), "--resume", str(run / "ckpt.pt")]

    def files():
        return {str(p.relative_to(run)): (s.st_mode, s.st_ino, s.st_mtime_ns, p.read_bytes() if stat.S_ISREG(s.st_mode) else b"")
                for p in run.rglob("*") for s in [p.lstat()]}

    def late(*_):
        raise AssertionError("a run waited for a log.jsonl that is a pipe")
    kinds = {"a link": lambda: log.symlink_to(secret), "a link to nothing": lambda: log.symlink_to(tmp / "nothing")}
    if hasattr(os, "mkfifo"):
        kinds["a pipe"] = lambda: os.mkfifo(log)
    for kind, make in kinds.items():
        try:
            make()
        except OSError as e:
            if os.name != "nt":
                raise
            print(f"log.jsonl as {kind}: not checked, Windows made none ({e})")
            continue
        before = files()
        if kind == "a pipe":
            signal.signal(signal.SIGALRM, late)
            signal.alarm(30)
        try:
            train.main(argv + ["--selfplay", str(tmp / "never started")])
        except SystemExit as e:
            assert str(log) in str(e) and "is a link, or not a file at all" in str(e), e
        else:
            raise AssertionError(f"a run took a log.jsonl that is {kind}")
        finally:
            if kind == "a pipe":
                signal.alarm(0)
        assert files() == before, f"a run refused for a log.jsonl that is {kind} changed its folder"
        assert secret.read_bytes() == b"the coach's own\n" and not (tmp / "nothing").exists(), f"{kind}: written through"
        log.unlink()
    train.open_run(train.parse_args(argv))  # no log yet: the run starts one
    print("log.jsonl: a link or a pipe is refused, and nothing is written")


def check_shown(tmp):
    """Text from somebody else's checkpoint is printed without a terminal's
    codes."""
    assert train.shown("Bass é 1\x1b[2J\n\u202e\x9b") == "Bass é 1\\x1b[2J\\n\\u202e\\x9b", train.shown("Bass é 1\x1b[2J\n\u202e\x9b")
    learner = train.Learner(train.parse_args([]))
    good = learner.state()
    path = tmp / "codes.pt"
    for what, state in {"round": good | {"round": "1\x1b[2J"}, "a name in the actor": good | {"actor": good["actor"] | {"x\x1b[2J": torch.zeros(1)}}}.items():
        torch.save(state, path)
        try:
            train.resume(learner, path)
        except SystemExit as e:
            assert "\x1b" not in str(e) and "\\x1b[2J" in str(e), f"{what}: {str(e)!r}"
        else:
            raise AssertionError(f"train.py resumed a checkpoint with codes in {what}")
    print("checkpoints: what is wrong with one is printed without a terminal's codes")


def check_make_checkpoint():
    import make_checkpoint
    for rest, want in [(["--fish-dir", "f", "--workers", "4", "--server", "s", "--samples", "8"], []),
                       (["--rounds", "5"], ["--rounds"]), (["--round=5"], ["--rounds"]),
                       (["--resume", "c.pt"], ["--resume"]), (["--from", "w", "--run", "r", "--warm", "3"], ["--from", "--run", "--warmup"])]:
        got = make_checkpoint.given(rest)
        assert got == want, f"make_checkpoint.py: {rest} gives {got}, want {want}"
    print("make_checkpoint.py: refuses the options it sets")


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--selfplay", help="a selfplay binary (default: built from this SDK)")
    ap.add_argument("--weights", help="also check the forward pass on these weights (e.g. the bot's piranha.bin)")
    ap.add_argument("--checkpoint", help="also load this checkpoint as train.py --resume does (e.g. the published one)")
    args = ap.parse_args()
    check_record()
    check_make_checkpoint()
    check_resume_rates()
    with tempfile.TemporaryDirectory() as d:
        tmp = pathlib.Path(d).resolve()  # as train.py names a run: a Mac's temporary folder is behind a link
        weights = tmp / "w.bin"
        check_weights(random_actor(7), weights)
        # Built from a relative path, as train.py's documented --run is.
        binary = args.selfplay or train.build_selfplay(os.path.relpath(tmp))
        check_forward(binary, weights, tmp)
        check_checkpoint_load(tmp, args.checkpoint)
        check_run_folder(tmp)
        check_links(tmp, binary)
        check_log(tmp)
        check_shown(tmp)
        if args.weights:
            check_forward(binary, pathlib.Path(args.weights).resolve(), tmp)
    print("PyTorch and Go agree")


if __name__ == "__main__":
    try:
        main()
    except AssertionError as e:
        sys.exit(f"check.py: {e}")

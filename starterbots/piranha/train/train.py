"""Trains Piranha further: proximal policy optimisation (PPO) in PyTorch,
with the hands played in Go.

Each round, train.py writes the actor as a weights file, asks selfplay (Go,
started once and kept running) to play hands with it, reads back the batch
of the learner's decisions, and takes a few epochs of PPO steps on it. A
checkpoint (actor, critic and both optimizers) is saved after every round,
and the actor as piranha.bin, the file the bot plays. See docs/training.md.

    python train.py --from piranha.bin --run runs/first
"""
import argparse
import hashlib
import json
import os
import pathlib
import shlex
import shutil
import stat
import subprocess
import sys
import time

import numpy as np
import torch
import torch.nn.functional as F

import nets

HERE = pathlib.Path(__file__).resolve().parent
REPO = HERE.parents[2]  # the SDK's root: starterbots/piranha/train/../../..

def parse_args(argv=None):
    args = parser().parse_args(argv)
    if args.from_weights == PUBLISHED:
        args.from_weights = str(published_weights(os.environ))
    return args


# PUBLISHED, as --from, names the published Piranha's weights in botpoker's
# folder: the piranha.bin whose sha256 the SDK lists in data.sha256.
PUBLISHED = "published"


def published_weights(env):
    """The published Piranha's piranha.bin in botpoker's folder ($BOTPOKER_HOME,
    else .botpoker in the home folder), where botpoker starter keeps it: the
    one of bots/*/data/piranha.bin whose sha256 is the SDK's, whatever other
    Piranha-based bots that folder holds. Exits saying why when there is none."""
    want = None
    with open(REPO / "starterbots" / "piranha" / "data.sha256") as f:
        for line in f:
            sha, _, name = line.strip().partition("  ")
            if name == "piranha.bin":
                want = sha
    home = pathlib.Path(env.get("BOTPOKER_HOME") or pathlib.Path.home() / ".botpoker")
    for path in sorted(home.glob("bots/*/data/piranha.bin")):
        if sha256(path) == want:
            return path
    sys.exit(f"train.py: no published Piranha weights (piranha.bin, sha256 {want}) under {home / 'bots'}.\n"
             f"Run botpoker starter once to fetch them, or give --from a weights file.")


def parser():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    start = ap.add_mutually_exclusive_group()
    start.add_argument("--from", dest="from_weights", metavar="PIRANHA_BIN",
                       help="start from a weights file (the bot's piranha.bin): its actor, a fresh critic; "
                            "'published' finds the published Piranha's in botpoker's folder")
    start.add_argument("--resume", metavar="CKPT", help="continue from a checkpoint this script saved")
    ap.add_argument("--run", default="runs/piranha", help="folder for the checkpoint, weights and log")
    ap.add_argument("--rounds", type=int, default=100, help="PPO rounds to play (after any warm-up)")
    ap.add_argument("--samples", type=int, default=32768, help="learner decisions per round")
    ap.add_argument("--epochs", type=int, default=3, help="passes over each round's batch")
    ap.add_argument("--minibatch", type=int, default=4096)
    ap.add_argument("--lr", type=float, default=1e-4, help="the actor's learning rate")
    ap.add_argument("--lr-critic", type=float, default=3e-4)
    ap.add_argument("--clip", type=float, default=0.2, help="PPO's ratio clip")
    ap.add_argument("--dual-clip", type=float, default=3.0, help="the bound on a negative advantage's term")
    ap.add_argument("--entropy", type=float, default=0.01, help="the entropy bonus")
    ap.add_argument("--warmup", type=int, default=5,
                    help="rounds that train only a fresh critic before the actor moves (--from, or a new run)")
    ap.add_argument("--snapshot-every", type=int, default=10, help="keep the actor as an opponent every N rounds")
    ap.add_argument("--snapshots", type=int, default=8, help="the most recent snapshots opponents are drawn from")
    ap.add_argument("--workers", type=int, default=2, help="tables selfplay plays at once (about 0.4 GB of memory each)")
    ap.add_argument("--opponents", default="Bass,Stickleback,Sturgeon,Piranha",
                    help="the Starter Bots at the table, by name")
    ap.add_argument("--server", default="", help="the server whose Starter Bots to play (default: botpoker's)")
    ap.add_argument("--fish-dir", default="", help="play the Starter Bots built into this folder by go run ./starterbots/build, not the server's")
    ap.add_argument("--device", default="cpu", help="cpu, or cuda for a GPU (only the update runs there)")
    ap.add_argument("--seed", type=int, default=1)
    ap.add_argument("--selfplay", help="a selfplay binary (default: built from this SDK with go build)")
    return ap


def build_selfplay(run):
    """go build of selfplay, into the run folder. go runs from the SDK's
    root, so the path it is given is absolute."""
    out = pathlib.Path(run).resolve() / "selfplay"
    with nets.replacing(out) as new:  # go build -o can write through a link
        subprocess.run(["go", "build", "-o", str(new), "./starterbots/piranha/train/selfplay"],
                       cwd=REPO, check=True, env={**os.environ, "CGO_ENABLED": "1"})
    return out


class SelfPlay:
    """The selfplay process: started once, a JSON line per round each way."""

    def __init__(self, binary, args):
        cmd = [str(binary), "--workers", str(args.workers), "--opponents", args.opponents]
        if args.server:
            cmd += ["--server", args.server]
        if args.fish_dir:
            cmd += ["--fish-dir", args.fish_dir]
        self.p = subprocess.Popen(cmd, stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True, bufsize=1)
        ready = self._read()
        if not ready.get("ready"):
            raise RuntimeError(f"selfplay did not start: {ready}")
        if ready.get("record_size") != nets.BATCH_RECORD.itemsize:
            raise RuntimeError(f"selfplay writes {ready.get('record_size')}-byte records, nets.py reads {nets.BATCH_RECORD.itemsize}")

    def _read(self):
        line = self.p.stdout.readline()
        if not line:
            raise RuntimeError(f"selfplay exited ({self.p.wait()}); its error is above")
        return json.loads(line)

    def round(self, **req):
        self.p.stdin.write(json.dumps(req) + "\n")
        a = self._read()
        if a.get("error"):
            raise RuntimeError("selfplay: " + a["error"])
        return a

    def close(self):
        self.p.stdin.close()
        self.p.wait()


# Options naming files, folders or a server: a checkpoint keeps none of
# them, so it holds nothing of the computer that made it.
LOCAL_ARGS = {"from_weights", "resume", "run", "fish_dir", "selfplay", "server"}


def hyperparameters(args):
    """The options a checkpoint records: how it was trained, not where."""
    return {k: v for k, v in vars(args).items() if k not in LOCAL_ARGS}


def load_checkpoint(path, device="cpu"):
    """A checkpoint train.py saved. weights_only: tensors and plain values,
    never pickled code, so a downloaded checkpoint can't run anything as
    it loads."""
    return torch.load(path, map_location=device, weights_only=True)


class Learner:
    def __init__(self, args):
        self.args = args
        self.device = torch.device(args.device)
        self.actor = nets.Actor().to(self.device)
        self.critic = nets.Critic().to(self.device)
        self.opt_actor = torch.optim.AdamW(self.actor.parameters(), lr=args.lr, weight_decay=0.0)
        self.opt_critic = torch.optim.AdamW(self.critic.parameters(), lr=args.lr_critic, weight_decay=0.0)
        self.round = 0  # PPO rounds taken (warm-up rounds don't count)
        self.warmup_left = args.warmup

    def state(self):
        return dict(actor=self.actor.state_dict(), critic=self.critic.state_dict(),
                    opt_actor=self.opt_actor.state_dict(), opt_critic=self.opt_critic.state_dict(),
                    round=self.round, warmup_left=self.warmup_left, args=hyperparameters(self.args))

    def load(self, ckpt):
        self.actor.load_state_dict(ckpt["actor"])
        self.critic.load_state_dict(ckpt["critic"])
        self.opt_actor.load_state_dict(ckpt["opt_actor"])
        self.opt_critic.load_state_dict(ckpt["opt_critic"])
        # The optimizers' state carries the learning rates it was saved
        # with: train at the ones given now.
        for opt, lr in ((self.opt_actor, self.args.lr), (self.opt_critic, self.args.lr_critic)):
            for group in opt.param_groups:
                group["lr"] = lr
        self.round, self.warmup_left = int(ckpt["round"]), int(ckpt["warmup_left"])

    def update(self, data):
        """PPO on one batch; the critic alone while warming up."""
        a = self.args
        b = nets.to_tensors(data, self.device)
        n = len(data)
        ret = b["reward"] / 100  # the hand's result, in hundreds of big blinds
        with torch.no_grad():
            v_old = torch.cat([self.critic(nets.critic_input({k: x[i:i + 8192] for k, x in b.items()}))
                               for i in range(0, n, 8192)])
        adv = ret - v_old
        adv = (adv - adv.mean()) / (adv.std() + 1e-8)
        warmup = self.warmup_left > 0
        stats = dict(policy=0.0, value=0.0, entropy=0.0, kl=0.0, clipped=0.0)
        steps = 0
        for _ in range(a.epochs):
            perm = torch.randperm(n, device=self.device)
            for i in range(0, n, a.minibatch):
                idx = perm[i:i + a.minibatch]
                mb = {k: x[idx] for k, x in b.items()}
                logits = nets.masked_logits(self.actor(nets.actor_input(mb)), mb["mask"])
                logp_all = F.log_softmax(logits, 1)
                logp = logp_all.gather(1, mb["entry"][:, None]).squeeze(1)
                ratio = torch.exp(logp - mb["logp"])
                A = adv[idx]
                surr = torch.min(ratio * A, ratio.clamp(1 - a.clip, 1 + a.clip) * A)
                surr = torch.where(A < 0, torch.max(surr, a.dual_clip * A), surr)
                p = logp_all.exp()
                entropy = -(p * logp_all.clamp(min=-30)).sum(1).mean()
                policy_loss = -surr.mean() - a.entropy * entropy
                value_loss = F.mse_loss(self.critic(nets.critic_input(mb)), ret[idx])
                self.opt_actor.zero_grad(set_to_none=True)
                self.opt_critic.zero_grad(set_to_none=True)
                (value_loss if warmup else policy_loss + value_loss).backward()
                torch.nn.utils.clip_grad_norm_(self.critic.parameters(), 1.0)
                self.opt_critic.step()
                if not warmup:
                    torch.nn.utils.clip_grad_norm_(self.actor.parameters(), 1.0)
                    self.opt_actor.step()
                with torch.no_grad():
                    stats["policy"] += policy_loss.item()
                    stats["value"] += value_loss.item()
                    stats["entropy"] += entropy.item()
                    stats["kl"] += (mb["logp"] - logp).mean().item()
                    stats["clipped"] += ((ratio - 1).abs() > a.clip).float().mean().item()
                steps += 1
        if warmup:
            self.warmup_left -= 1
        else:
            self.round += 1
        return {k: round(v / max(steps, 1), 5) for k, v in stats.items()} | {"warmup": warmup}


def sha256(path):
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def open_run(args):
    """The run folder, made new. An existing one is refused, so a run never
    writes over another's checkpoint and snapshots, unless it is the run
    being resumed (--resume points into it). A new folder is claimed by one
    mkdir, so two runs started at once can't both get it."""
    run = pathlib.Path(args.run).resolve()  # relative to where train.py was started
    resuming = args.resume and pathlib.Path(args.resume).resolve().is_relative_to(run)
    if not (resuming and run.is_dir()):
        try:
            run.mkdir(parents=True)
        except FileExistsError:
            sys.exit(f"train.py: {run} already exists, and this run would write over its checkpoint and snapshots.\n"
                     f"Give --run a new folder, or continue that run with "
                     f"--resume {shlex.quote(str(run / 'ckpt.pt'))} --run {shlex.quote(args.run)}.")
    snapshots = run / "snapshots"
    if snapshots.resolve() != snapshots:
        sys.exit(f"train.py: {snapshots} is a link to {shown(snapshots.resolve())}, and this run would write there.\n"
                 f"Put a folder in its place, with the snapshots in it if you want to go on training against them.")
    log = run / "log.jsonl"
    # Asked without opening it: a pipe would wait for ever.
    if os.path.lexists(log) and not stat.S_ISREG(log.lstat().st_mode):
        sys.exit(f"train.py: {log} is a link, or not a file at all, and this run would write there.\n"
                 f"Put the run's own log.jsonl in its place, or remove it to start a new one, then resume again.")
    snapshots.mkdir(exist_ok=True)
    return run


def shown(text):
    """text safe to print: what a terminal could obey, or a reader not see, as
    an escape. For text that can come from somebody else's run folder."""
    return "".join(c if c.isprintable() else c.encode("unicode_escape").decode() for c in str(text))


def resume(learner, path):
    """learner as the checkpoint at path left it; exits saying why if it can't."""
    try:
        learner.load(load_checkpoint(path, learner.device))
    except Exception as e:
        sys.exit(f"train.py: {path} can't be resumed: {type(e).__name__}: {shown(e)}")


def main(argv=None):
    args = parse_args(argv)
    torch.manual_seed(args.seed)
    run = open_run(args)
    learner = Learner(args)
    if args.resume:
        resume(learner, args.resume)
        print(f"resumed from {args.resume}: round {learner.round}", flush=True)
    elif args.from_weights:
        learner.actor.load_state_dict(nets.load_weights(args.from_weights).state_dict())
        print(f"started from {args.from_weights}: a fresh critic warms up for {learner.warmup_left} rounds", flush=True)
    selfplay = SelfPlay(args.selfplay or build_selfplay(run), args)
    log = open(run / "log.jsonl", "a")
    rng = np.random.default_rng(args.seed + learner.round)
    try:
        while learner.round < args.rounds or learner.warmup_left > 0:
            t0 = time.time()
            weights = run / "weights.bin"
            nets.save_weights(learner.actor, weights)
            snaps = sorted((run / "snapshots").glob("*.bin"))[-args.snapshots:]
            a = selfplay.round(weights=str(weights.resolve()), snapshots=[str(s.resolve()) for s in snaps],
                               samples=args.samples, seed=int(rng.integers(1 << 62)), out=str(run / "batch.bin"))
            t1 = time.time()
            stats = learner.update(nets.read_batch(run / "batch.bin"))
            t2 = time.time()
            if not stats["warmup"] and learner.round % args.snapshot_every == 0:
                with nets.replacing(run / "snapshots" / f"r{learner.round:05d}.bin") as new:
                    shutil.copy(weights, new)
            with nets.replacing(run / "ckpt.pt") as new:
                torch.save(learner.state(), new)
            line = dict(round=learner.round, samples=a["samples"], hands=a["hands"],
                        learner_bb100=round(a["learner_bb100"], 1), selfplay_s=round(t1 - t0, 1),
                        update_s=round(t2 - t1, 1)) | stats
            print(json.dumps(line), flush=True)
            log.write(json.dumps(line) + "\n")
            log.flush()
    finally:
        selfplay.close()
        log.close()
    sha = nets.save_weights(learner.actor, run / "piranha.bin")
    print(f"{run / 'piranha.bin'}: sha256 {sha}", flush=True)


if __name__ == "__main__":
    main()

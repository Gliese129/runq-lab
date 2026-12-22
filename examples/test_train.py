"""Example training script for runq.

Flags come from the flow file's command ({{args}} or {{lr}}), so the same file
runs by hand without runq:

    python test_train.py --lr 0.01

A param without a flag of its own is still in ctx.params, with its default
written out here. Curves go to the dashboard, one result row to the table.
"""
import argparse
import json
import math
import random

import runq

ctx = runq.context()

p = argparse.ArgumentParser()
p.add_argument("--data", help="directory of the prep step")
p.add_argument("--optimizer", default=ctx.params.get("optimizer", "adam"))
p.add_argument("--lr", type=float, default=ctx.params.get("lr", 0.001))
p.add_argument("--batch_size", type=int, default=ctx.params.get("batch_size", 32))
p.add_argument("--num_workers", type=int, default=4)
p.add_argument("--epochs", type=int, default=ctx.params.get("epochs", 5))
args = p.parse_args()

rng = random.Random(ctx.seed)  # fixed per cell: running it again draws the same numbers
loss = 2.5
for epoch in range(1, args.epochs + 1):
    # A fake but well-behaved curve: lr and batch size shape the floor.
    floor = 0.3 + abs(math.log10(args.lr / 0.01)) * 0.1 + (32 / args.batch_size) * 0.05
    loss = max(floor, loss * 0.7 + rng.uniform(-0.02, 0.02))
    print(f"epoch {epoch}/{args.epochs} loss={loss:.4f}", flush=True)
    with runq.log_group("train"):
        runq.log({"loss": loss}, step=epoch)

if ctx.checkpoint_dir:
    (ctx.checkpoint_dir / "last.json").write_text(json.dumps({"loss": loss}))
runq.result({"final_loss": loss}, section="train")
print("done.")

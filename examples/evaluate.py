"""Reads the checkpoint of the train run it was given and records a result.

The row lands in the eval step's table, which also has the train run's params
as columns: there is no need to repeat them here."""
import argparse
import json
from pathlib import Path

import runq

p = argparse.ArgumentParser()
p.add_argument("--ckpt", required=True)
p.add_argument("--split", default="val")
args = p.parse_args()

runq.context()
loss = json.loads(Path(args.ckpt).read_text())["loss"]
accuracy = 1 / (1 + loss) - (0.02 if args.split == "test" else 0)
runq.result({"accuracy": accuracy}, section="eval")
print(f"{args.split} accuracy {accuracy:.3f}")

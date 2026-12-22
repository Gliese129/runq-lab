"""The flow's first step: writes what later steps read ({{@prep}}/outputs)."""
import argparse
import json
from pathlib import Path

p = argparse.ArgumentParser()
p.add_argument("--out", default=".")
args = p.parse_args()

out = Path(args.out)
(out / "data.json").write_text(json.dumps({"samples": 1000}))
print(f"wrote {out / 'data.json'}")

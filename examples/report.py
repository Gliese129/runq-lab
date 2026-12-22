"""Gets one directory per eval run ({{@eval[split=test]}}) and prints a table."""
import json
import sys

import runq

for d in sys.argv[1:]:
    run = runq.read_run(d)
    rows = [json.loads(line) for line in (run.task_dir / "results.jsonl").open()]
    p = run.params
    print(f"{p['optimizer']:5} lr={p['lr']} bs={p['batch_size']}  {rows[-1]['metrics']['accuracy']:.3f}")

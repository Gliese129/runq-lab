# runq Python SDK

In-task SDK for the [runq](../../README.md) GPU scheduler.

## Install

From the repo root:

```sh
pip install -e ./sdk/python
```

Optional extras:

```sh
pip install -e "./sdk/python[stats]"   # numpy, for runq.stats
pip install -e "./sdk/python[wandb]"   # optional W&B dependency
pip install -e "./sdk/python[dev]"     # for pytest
```

## Quick start

```python
import runq
from runq import stats                   # needs numpy; `import runq` does not

ctx = runq.context()
lr = ctx.params.get("lr", 1e-3)          # ablation values from the sweep

with runq.log_group("train"):
    runq.log({"loss": loss}, step=step)  # → train/loss in metrics.jsonl (and a linked W&B run)
runq.result({"acc": stats.est(per_problem)}, section="val")      # a result row: mean ± stderr
runq.result({"pass": stats.pass_at_k(correct)}, section="val")   # one row per k
```

`runq.log` is for training curves, `runq.result` for the rows a table shows.
`runq.report` / `runq.record` are their older names (DeprecationWarning).

Checkpoints go under `ctx.checkpoint_dir` (`<run dir>/checkpoints`). Running a
cell again makes a new run with its own directory, so to resume, pass the
earlier one in the flow file: `--resume_from {{@tk-5e6f7a8b}}/checkpoints/last`.
runq does not manage checkpoint lifecycle or early stopping — those belong to
your training script.

`runq.log()` writes a NaN or Inf as `null` (one warning per key on stderr);
the dashboard draws a gap there and says from which step.

## Two modes

Detected automatically at `runq.context()`:

- `task` — started by runq (`RUNQ_TASK_ID` set); every write is a file in the run's directory
- `manual` — running outside runq (no `RUNQ_TASK_ID`); useful for local debugging

`ctx.mode` exposes which mode is active. In a run, `ctx` also says where it is:
`run_id`, `flow_run_id`, `flow`, `step`, and for a table's run `experiment_id`,
`cell` (`"#3"`) and `version`; `shard` / `num_shards` when the step was split.
`ctx.seed` is fixed per cell.

## Scoring scripts: read other runs

```python
for d in sys.argv[1:]:                             # a flow step: python score.py {{@generate}}
    v = runq.read_run(d)
    v.result({"acc": stats.est(score(v.output_dir))}, section="math")

for cell in runq.experiment("ex-9d2796ad").cells:  # a table, where `runq ps` works
    v = cell.selected
    if v.status == "success" and v.local:
        v.result({"acc": stats.est(score(v.output_dir))}, section="math")
```

`v.result` is `runq.result` for that run, written to
`<run dir>/results.<producer>.jsonl` (producer = the script's name); runq
reads it like the run's own results. `v.local` is false for a run whose
directory is on another machine; score it there. See
[reading other runs](../../docs/sdk_reference.md#read-other-runs).

## Output and W&B directories

`ctx.output_dir` is `<run dir>/outputs` and `ctx.checkpoint_dir` is
`<run dir>/checkpoints`; `ctx.wandb_like_cfg["dir"]` uses `WANDB_DIR`, the run's
directory. W&B manages the `wandb` child itself. runq owns these directories:
setting `RUNQ_OUTPUT_DIR`, `RUNQ_CHECKPOINT_DIR` or `WANDB_DIR` in
`environment:` / `env:` is refused — move all run data with the target's
`data_path`.

```python
import wandb
run = wandb.init(**ctx.wandb_like_cfg)
runq.link("wandb", run)  # global rank 0; no URL (offline/disabled) = no-op
```

Once linked, `runq.log` forwards each call to `run.log(dict, step=)`; results
stay in runq, and the run's summary gets `runq` = where they are.

The SDK still works without W&B installed. Running a cell again gets a new
directory and a new W&B run (`kl=0.1 seed=2 v2`).
See the [directory contract](../../docs/sdk_reference.md#directories)
for artifact staging/cache/download paths and explicit clean behavior.

# Python SDK reference

`pip install runq-sdk`

The SDK has two halves. **Write this run** — inside your script: its params,
training curves, result rows, directories. **Read other runs** — in a scoring or
report script: `runq.read_run()` opens a run directory, `runq.experiment()` a whole
table, and both write results for the runs they read. Every write is a file in a
run's directory that runq reads later; only `runq.experiment()` needs the runq
service.

runq deliberately does **not** decide when training stops and does
**not** manage checkpoints. Early stopping and checkpoint retention
belong to your training script or framework.

## Modes

`runq.context()` reads `RUNQ_TASK_ID` (`ctx.mode`):

| Mode | When | Files |
|---|---|---|
| **task** | runq started the process | the run's directory; `metrics.jsonl`, `results.jsonl` and `links.json` are created by `context()` |
| **manual** | `RUNQ_TASK_ID` is unset | the current directory (`runq_metrics.jsonl`, …) — use it for local debugging |

In a run, `context()` also prints one warning to stderr for each filesystem
(of the run, checkpoint and output directories) with under 5% free space or
free inodes.

## Quick example

```python
import runq
from runq import stats

ctx = runq.context()
lr = ctx.params.get("lr", 0.001)        # the sweep value, or this explicit default

for step in range(1000):
    loss = train_step(model, cfg)
    with runq.log_group("train"):
        runq.log({"loss": loss}, step=step)        # → train/loss (and a linked W&B run)
    if step % 500 == 0:
        torch.save(model.state_dict(), ctx.checkpoint_dir / f"step{step}.pt")

correct = evaluate(model)                          # bool (problems, samples)
runq.result({"pass": stats.pass_at_k(correct)}, section="val")   # one row per k
```

## Context and parameters

```python
ctx = runq.context()             # call once, early
ctx.params                       # dict; ["kl"] = required (close-match hint), .get("kl", 0.0) = explicit default
ctx.output_dir, ctx.checkpoint_dir, ctx.task_dir
ctx.seed                         # fixed per cell, see below
ctx.run_id, ctx.flow_run_id      # tk-…, fr-…   (ctx.task_id is ctx.run_id)
ctx.flow, ctx.step, ctx.project  # names
ctx.experiment_id, ctx.cell, ctx.version   # its table ex-…, "#3", 2; "", "" and 0 for a step without into:
ctx.shard, ctx.num_shards        # 0-based; 0 and 1 unless the step was split with --shard
ctx.mode                         # "task" in a run, "manual" outside runq
```

`ctx.params.get("kl")` without a default raises: the default is what every run that
leaves the param out uses, so it is written in the code.

`ctx.seed` is an integer below 2³² derived from the table and cell — for a step without a
table, from the flow, the step and its params. The cell gets the same one when it runs
again, and in each of its shards, so shards can shuffle alike and take every n-th item;
add `ctx.shard` where they should draw different samples. Outside runq it is random
per process. (Up to 0.7 it was derived from the cell's name, so a cell has another seed
after upgrading; pass `seed` as a param where that matters.)

### W&B: `ctx.wandb_like_cfg` + `runq.link`

```python
import wandb
run = wandb.init(**ctx.wandb_like_cfg)      # override any key: {**ctx.wandb_like_cfg, "id": my_id}
runq.link("wandb", run)              # runq shows the run; runq.log forwards to it
```

`wandb_like_cfg` fills: `project` / `entity` / `tags` / `mode` from the
project's `wandb:` block (falling back to the runq project name), `id` =
the run id with `resume="allow"`, `name` = the params that tell the run from its step's
others (`kl=0.1 seed=2`; `… v2` when the cell runs again), `group` = the flow's name,
`config` = params.
Only rank 0 reports: when `RANK > 0` it sets `mode="disabled"`, so a
multi-GPU run is one W&B run (W&B's system monitor on rank 0 covers every GPU
on that node; multi-node runs only show the first node).

`runq.link(name, url_or_run)` records any external page for the run (last
write per name wins); it takes a URL or an object with `.url`, and does
nothing when there is no URL (offline or disabled runs). It works whatever
run id your script chooses. `ctx.link_wandb(run)` still works but is
deprecated (`DeprecationWarning`).

A W&B run object linked as `"wandb"` (anything with `.log`) is kept for the
process: every `runq.log` call is also `run.log(dict, step=)`, flattened — a
number as is, an est as `name` plus its shown error (`name_stderr`, `name_std`,
or `name_ci95_lo` / `name_ci95_hi`), a series as `name@k` and `name@k_stderr`.
`runq.result` is not mirrored; instead the run's summary gets `runq` = the
table's Results page (`RUNQ_RESULTS_URL`, which runq sets at submit when
it serves the dashboard) or, without one, its place in the table, `ex-…/#3@v2`.

## Curves

### `runq.log(metrics, step=None)`

Training curves — one `metrics.jsonl` row per key. Returns `None`. An explicit
`step` is written back to `ctx.current_step`; without it the current ctx
step (possibly `None`) is used. The step is the point's x on the Curves tab;
a point with no step is drawn at its position among that curve's points in
`metrics.jsonl` (0, 1, 2, … in write order) — pass `step` throughout a curve
so the two never mix on one axis. NaN / Inf are written as `null` and drawn
as a gap: the line breaks there and is never bridged or interpolated.
Values may be numbers, `stats.est(...)` (drawn with its band) or a series
(one curve `name@k` per index value, drawn as one chart). `runq.report` is the
older name (DeprecationWarning).

```python
runq.log({"loss": 0.42, "lr": sched.get_last_lr()[0]}, step=step)
runq.log({"reward": stats.est(rewards)}, step=step)
```

### `runq.log_group(name)`

Context manager (or decorator) that prefixes metric keys; nests with `/`:

```python
with runq.log_group("val"):
    runq.log({"loss": 0.35})   # key → "val/loss"
```

The table's Curves tab shows one collapsible section per prefix, sections
and curves in the order they were first logged — log the curves that answer
the study's question first. Any curve can be pinned there for the whole
project (a viewing preference, no code).

## Results

### `runq.result(values, *, section=None, **axes)`

Write an evaluation result or progress snapshot. `log` is for per-step curves;
`result` is for table cells. Every call remains in the run's `results.jsonl`;
the controller keeps the latest snapshot per source, section and axis identity.
There is no record-count cap. `step` orders snapshots within a source and is
excluded from identity and the automatic section signature. `runq.record` is
the older name (DeprecationWarning).

```python
runq.result({"correct": 91, "scored": 100, "total": 200},
            section="eval", dataset="mmlu", split="test", step=100)
runq.result({"准确率": stats.pass_at_k(correct, unit=stats.PCT)}, section="PolyMath high")
```

Omitting `section` derives `auto-<8 SHA1 hex>` from sorted axis and metric key
names. The first record freezes each source/section's keys (metrics in the order
it gives them; tables list them that way, and a later call may give them in any
order): supply the same keys
every time, using `None` for unknown values. Missing keys become null; new keys
are ignored with a warning. Axis names `cell`, `producer` and `param.<name>`
are runq's own (each record already carries its run's cell, scoring script
and params) and raise `ValueError`; name such an axis differently. Axis values
are strings, booleans, finite numbers or null; values are finite numbers, null, or `runq.stats` estimates. Across
sources, a view chooses the newest timestamp (then source ID), without adding
snapshots together. See [views and scoring scripts](views.md) for the full
contract and examples.

An est is stored as an object; a series writes one row per index value and
names its axis in `index`:

```json
{"ts":1700000000,"section":"PolyMath high","axes":{"k":4},"index":["k"],
 "metrics":{"pass":{"value":0.5598,"std":0.456,"stderr":0.0408,"n":125,
   "ci95":[0.48,0.64],"show":["STDERR"],"unit":"pct","better":"higher"}}}
```

All series in one call share one index (axis and values), and a call with
series holds series only — put plain values in a call of their own. A mix
raises `ValueError` naming the keys; nothing is filled or broadcast. runq
remembers each metric's kind (number / est), unit and better per section and
warns when a later row changes them.

## `runq.stats` (needs numpy)

`import runq` works without numpy; `from runq import stats` needs it.

| Call | Returns |
|---|---|
| `stats.est(x, *, show=None, unit=None, better=None, ci=stats.NORMAL)` | `Est`: mean of a 1-D array (one number per unit — problem, seed; NaN skipped, `n` = used) with `std` (ddof 1), `stderr`, `n`, `ci95` (lo, hi) |
| `stats.est(0.437, stderr=0.038, n=125)` | an estimate computed elsewhere (`std=` and `n=` give stderr); every number must be finite and std / stderr ≥ 0, else `ValueError` |
| `stats.pass_at_k(correct, k=None)` | `correct`: bool `(problems, samples)`; per problem `1 - C(n-c, k)/C(n, k)`, mean over problems, stderr across them. `k=None` → 1, 2, 4, …, plus n; a list → `Series` over k; an int → one `Est` |
| `stats.maj_at_k(answers, gold, k=None)` | majority-vote accuracy averaged over every k-subset of samples (exact up to 10 000 subsets, else 10 000 random ones with seed 0); a tie counts as the share of tied answers that are gold; `None` is an answer that is never correct |

Flags — four categories, and only `show` combines with `|`:

| Argument | Values | Meaning |
|---|---|---|
| `show` | `STD`, `STDERR`, `CI95`, `N` | what prints next to the value (default `STDERR`); one of STD / STDERR / CI95, since a cell has one ± and a chart one band |
| `unit` | `PCT`, `COUNT` | PCT: a fraction, shown ×100 with % |
| `better` | `HIGHER`, `LOWER` | the best cell is bold (pass@k / maj@k default to HIGHER) |
| `ci` | `NORMAL`, `BOOTSTRAP` | CI95 as value ± 1.96·stderr, or a percentile bootstrap of the mean (2000 resamples, seed 0) |

A `Series` reads like a dict: `s[4]`, `s.items()`, `list(s)` (the index values),
`s.axis`.

## Checkpoints

Write them under `ctx.checkpoint_dir`; each run has its own. Scripts own writing,
retention and selection. To continue from an earlier run, pass its directory in the flow
file: `--resume_from {{@tk-5e6f7a8b}}/checkpoints/last`.

## Read other runs

### `runq.read_run(directory, *, producer=None)`

Opens a run from its directory, which is what `{{@step}}` puts in a command. It reads files
only, so it works on compute nodes.

```python
# in the flow file:  command: python score.py {{@generate}}
for d in sys.argv[1:]:
    v = runq.read_run(d)
    v.id, v.status, v.params
    v.task_dir, v.output_dir, v.checkpoint_dir, v.started_at, v.finished_at
    v.result({"acc": stats.est(score(v.output_dir))}, section="math")
```

### `runq.experiment(ref=None, *, producer=None)`

Reads a table by its id from the runq service: use it where `runq ps` works (your machine,
or a login node connected with `runq target connect`). Inside a run and without an id it is
the run's own table.

```python
exp = runq.experiment("ex-9d2796ad")
exp.id, exp.name, exp.project, exp.flow, exp.section
for cell in exp.cells:           # cell.name "#3", cell.params
    v = cell.selected            # the run the table shows
    cell.versions                # every run of the cell, oldest first
    if v.status == "success" and v.local:
        v.result({"acc": stats.est(score(v.output_dir))}, section="math")
```

Runs read this way also have `flow_run_id`, `step`, `cell`, `version`, `selected`, `shard`,
`num_shards` and `target`. A cell split into shards shows several runs: go through
`cell.runs` (`cell.selected` raises there). The table is a snapshot; call it again to see
later runs.

### `.result(values, *, section=None, **axes)`

`runq.result` for that run: same validation, same frozen section keys. It appends to
`<run dir>/results.<producer>.jsonl`; `producer` defaults to the running script's file name
without `.py` (letters, digits, `_ . -`). No `runq.context()` is needed. The directory has to
be on this machine: `v.local` says so, and `.result` raises naming `v.target` otherwise.

The rows show in the scored run's own table, next to the run's own rows and marked with the
producer. While the target has something running, runq picks them up within a minute, for runs
that ended in the last two weeks; on an idle target, or for older runs, `runq ps fr-… --fresh`
reads them.

`runq.job()`, `exp.tasks` and `.record()` are older names of `runq.experiment()`, the cells'
selected runs and `.result()` (DeprecationWarning).

## Utilities

```python
with runq.utils.atomic_write("output.json") as f:
    json.dump(data, f)
# tmp + fsync + rename — no partial writes
```

## Files of a run

| File | Written by | Read by |
|---|---|---|
| `params.json` | runq (at submit) | SDK `context()` |
| `metrics.jsonl` | SDK `log` | dashboard Curves tab |
| `results.jsonl` | SDK `result` | `runq view --experiment`, dashboard |
| `results.<producer>.jsonl` | `.result()` of a run read by another script | `runq view --experiment`, dashboard |
| `links.json` | SDK `link` | `runq show tk-…`, dashboard |
| `status.json` | the run's wrapper | runq, `runq.read_run()` |
| `checkpoints/` | your training script | your resume code |

## Installation

```bash
pip install runq-sdk          # from PyPI
cd sdk/python && pip install -e .   # development
```

## Directories

| Purpose | Environment | Context | Default |
|---|---|---|---|
| Training outputs | `RUNQ_OUTPUT_DIR` | `ctx.output_dir` | `<run dir>/outputs` |
| Checkpoints | `RUNQ_CHECKPOINT_DIR` | `ctx.checkpoint_dir` | `<run dir>/checkpoints` |
| W&B run root | `WANDB_DIR` | `ctx.wandb_dir`, `wandb_like_cfg["dir"]` | `<run dir>` |

runq creates and checks these on the target before submitting, and refuses an
`environment:` or `env:` that sets them; to move all run data, set the target's
`data_path`. Commands still run in the project's code directory. Write products explicitly to `ctx.output_dir`.
W&B creates its own `wandb` child under its root; do not append another `wandb`
to the default `dir`.

`dir` controls W&B run files, not all artifact locations. Configure
`WANDB_DATA_DIR` for artifact staging and `WANDB_CACHE_DIR` for a target's shared
artifact cache; downloaded artifacts should use `artifact.download(root=...)`
when a destination per run is needed. W&B owns upload/sync; runq does not
upload checkpoints automatically or store credentials.

Call `runq.link("wandb", run)` immediately after `wandb.init`. It records the
run's actual URL, including custom run IDs, and nothing for a run without one.
Call it on global rank zero only: set `RANK` to the framework's global rank
(`LOCAL_RANK` is insufficient on multiple nodes) so `wandb_like_cfg` disables
the other ranks. For frameworks without `RANK`, also set `mode="disabled"` in
init kwargs for nonzero global ranks.

A cell that runs again gets a new run id, directory and W&B run; `ctx.seed` stays
the cell's. Reusing an earlier checkpoint or W&B run is an explicit choice in
your script. Offline bundles can be synced
with W&B's official `wandb sync`.

`runq clean --run tk-… --show` previews removal; `--yes` deletes the run's directory,
including outputs, checkpoints, W&B files and unsynced offline data, plus its
log. Paths outside that directory and shared caches are left in place.
Nothing deletes these files in the background.

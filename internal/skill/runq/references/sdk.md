# runq Python SDK (runq-sdk) — write a run's curves and results, read other runs

The SDK never imports wandb, never decides when training stops, and never
manages checkpoints. Everything works without runq too (manual mode writes
files to the current directory).

```python
import runq
from runq import stats                   # estimates with errors (needs numpy)

ctx = runq.context()                     # call once, early
# Shortcut for one-off ablations; code that ships parses flags (argparse + {{args}}).
lr = ctx.params.get("lr", 1e-3)          # sweep value, or this explicit default
config = ctx.params["config"]            # required: raises if the flow omits it
# ctx.params.get("lr") without a default raises — write the default out
seed = ctx.params["seed"]                # a swept seed; without one, ctx.seed is fixed per cell
ctx.output_dir, ctx.checkpoint_dir       # what other steps read as {{@step}}/outputs, …/checkpoints

with runq.log_group("train"):
    runq.log({"loss": loss, "reward": stats.est(rewards)}, step=step)  # curves (+ W&B)

runq.result({"acc": stats.est(per_problem_correct)}, section="math")   # a result row
runq.result({"pass": stats.pass_at_k(correct)}, section="math")        # one row per k
```

Two writers, two jobs:

- `runq.log(metrics, step=)` — training curves (`metrics.jsonl`): what someone
  will read as a line over steps. Shown on the table's Curves tab and
  forwarded to a W&B run linked with `runq.link("wandb", run)`. Which curves to
  log, and in what order: "Curves a person can read" below.
- `runq.result(values, section=, **axes)` — the rows a view shows (`results.jsonl`):
  evaluation results and progress snapshots. Not sent to W&B. Keep keys fixed per
  section; use null for unknown values. `step` orders snapshots but is not
  identity. The controller keeps the latest per source/section/axes; full history
  stays in `results.jsonl`. See `references/views.md`.
- `runq.report` / `runq.record` / `.record()` are the older names; they still work
  with a DeprecationWarning until the next release.
- Checkpoints: write under `ctx.checkpoint_dir`. Every run has its own directory; to
  resume from an earlier one, pass it: `--resume {{@tk-…}}/checkpoints/<name>`.
- `runq.utils.atomic_write(path)` — tmp + fsync + rename for any output file.

## Curves a person can read

The Curves tab draws one chart per key, every cell overlaid, in sections by
`log_group`, in the order the keys were first logged. A researcher opens it to
answer "is this run doing what the experiment is about?" — lay the curves out
for that:

- **Mainline first.** Before writing the logging code, name the 3–6 curves that
  answer the experiment's question (reward, the eval accuracy, the gap being
  closed) and log them first, in a group of their own (`log_group("main")`), so
  they open the page. Tell the researcher which they are and suggest pinning
  them: a pin holds for every table of the project and is the
  researcher's to set, on the Curves tab.
- **One chart answers one question.** A key is a chart: log a number when its
  curve is worth looking at, already aggregated (the mean over questions, as
  `stats.est(...)` so it carries its error band).
- **Per-question and per-sample values** go to `runq.result` (a row with axes,
  shown as a table) or a file under `ctx.output_dir`. They are data to query;
  as curves, hundreds of keys like `per_question/<id>` push the mainline off
  the page.
- **Diagnostics in groups of their own.** Throughput, memory, timings and alert
  counters under `log_group("perf")` / `log_group("memory")`, after the mainline.
- **`step=` on every `runq.log`, meaning the same in every cell** (e.g. the
  update number), so cells line up on one x-axis and `runq wait --until
  'step>=N'` has something to wait on.

## runq.stats — numbers with their error

Give an array with one number per unit (problem, seed); get an estimate that
knows its std, stderr, n and CI95 (NaN skipped):

```python
stats.est(x)                                   # mean ± stderr (the default show)
stats.est(x, show=stats.CI95 | stats.N, unit=stats.PCT, better=stats.HIGHER)
stats.est(0.437, stderr=0.038, n=125)          # computed elsewhere
stats.pass_at_k(correct)                       # bool (problems, samples) → k = 1, 2, 4, …, n
stats.pass_at_k(correct, k=[1, 8])             # chosen k; k=1 alone → one est
stats.maj_at_k(answers, gold)                  # majority vote over k-subsets
```

- `show` = `STD | STDERR | CI95 | N`, one of STD/STDERR/CI95 (a cell has one ±, a
  chart one band). `unit` = `PCT` (a fraction, shown ×100 %) or `COUNT`. `better` =
  `HIGHER` / `LOWER` (pass@k and maj@k default to HIGHER): the best cell is bold.
  `ci` = `NORMAL` (1.96·stderr) or `BOOTSTRAP` (2000 resamples, seed 0). Only
  `show` flags combine with `|`.
- pass@k: per problem the unbiased `1 - C(n-c, k)/C(n, k)`, averaged over problems;
  stderr across problems. maj@k: exact over all k-subsets up to 10 000 of them,
  else 10 000 random subsets with seed 0 (reruns agree); ties count as the share of
  tied answers that are gold.
- A series (pass@k, maj@k) given to `runq.result` writes one row per k with `k`
  as an axis marked `index` — the default view plots along it, no loop needed.
  Series in one call share one index, and series go in a call of their own
  (plain numbers in another): runq raises instead of filling or broadcasting.
- Put a condition such as language in the cell's params (`lang: ja`), not in the
  metric name; a rate over a filter is `stats.pass_at_k(correct & lang_ok)`.

## Read other runs, write results for them

A script that is not the run itself (a scorer, a report step, a one-off on the login
node) has two ways in. Both give the same object: `id`, `status`, `params`, `task_dir`,
`output_dir`, `checkpoint_dir`, `started_at`, `finished_at`, `local`, and `.result(...)`.

```python
# score.py — a step: `command: python score.py {{@generate}}`; needs only the directories
for d in sys.argv[1:]:
    v = runq.read_run(d)                                     # {{@step}} as it is, no subpath
    v.result({"acc": stats.est(score(v.output_dir))}, section="math")
```

```python
# by table, where `runq ps` works (your machine, a connected login node)
for cell in runq.experiment("ex-9d2796ad").cells:            # cell.name "#3", cell.params, cell.versions
    v = cell.selected                                        # the run the table shows
    if v.status == "success" and v.local:                    # local: its directory is on this machine
        v.result({"acc": stats.est(score(v.output_dir))}, section="math")
```

- `v.result` = `runq.result` for that run, appended to `results.<producer>.jsonl` in its
  directory (producer = the script's name, or `producer=`). The rows appear in the scored
  run's own table, marked with the producer, within a minute while the target has
  something running. On an idle target, and for runs that ended over two weeks ago, read
  them with `runq ps fr-… --fresh` once the script is done.
- Writing back suits a judge or a correction added to an existing table. When the scores
  are a table of their own, use a step with `into:` and plain `runq.result`
  (`references/views.md`, "Scoring").
- A cell split with `--shard` shows several runs: go through `cell.runs`.
- `AttributeError: … read_run` means an older SDK in the project's environment; upgrade it there.

## W&B

```python
import wandb
run = wandb.init(**ctx.wandb_like_cfg)          # or {**ctx.wandb_like_cfg, "id": my_id, ...}
runq.link("wandb", run)                  # runq shows the run; runq.log forwards to it
```

Once linked, every `runq.log` call is also `run.log(dict, step=)` — log once, not
twice. An est goes to W&B as `name` plus its shown error (`name_stderr`, `name_std`,
or `name_ci95_lo` / `name_ci95_hi`); a series as `name@k` and `name@k_stderr`.
`runq.result` stays out of W&B: the run's summary gets `runq` = the table's
results page (`RUNQ_RESULTS_URL`, set when runq serves the dashboard), else `ex-…/#3@v2`.

`wandb_like_cfg` = `project`/`entity`/`tags`/`mode` from the project's
`wandb:` block (fallback project = runq project name), `id` = run id (`tk-…`) with
`resume="allow"`, `name` = the params that tell the run from its step's others
(`kl=0.1 seed=2`, then `kl=0.1 seed=2 v2` when the cell runs again), `group` = the flow's name, `config` = params, and `mode="disabled"`
when `RANK > 0` (one W&B run per multi-GPU run; rank 0's system monitor covers
every GPU on its node). Every key is a default you can override.
`runq.link(name, url_or_run)` works with any run-id scheme; call it right after
init. No URL (offline/disabled run) = no-op.

## Gone from the SDK (use the replacements above)

`safe_save`, `best_checkpoint`, `latest_checkpoint`, `early_stop`, `Decision`,
`patience`, `threshold`, `convergence`, `runq.range`, `runq.loop`, `runq.epoch`,
`is_preempted` / `runq.preempted`, `RunqDiskFullError`, `TransportError`,
`ctx.job_tasks()`, `runq.params` / `runq.seed` (→ `ctx.params`), `latest_report_metrics`, and the `Context` / `ParamDict` / `get_ctx`
exports. `ctx.link_wandb(run)` still works with a DeprecationWarning (→
`runq.link("wandb", run)`). `runq.experiment()` takes a table's id; the experiment
directory with `job.json` is gone.

## Directories and identity

- `ctx.output_dir` / `RUNQ_OUTPUT_DIR`: the run's `outputs/`; write training outputs there explicitly.
- `ctx.checkpoint_dir` / `RUNQ_CHECKPOINT_DIR`: the run's `checkpoints/`.
- `ctx.run_id` (`tk-…`), `ctx.flow_run_id` (`fr-…`), `ctx.flow`, `ctx.step`; for a step with
  `into:` also `ctx.experiment_id` (`ex-…`), `ctx.cell` (`"#3"`) and `ctx.version`.
- `ctx.shard` (0-based) and `ctx.num_shards`; without the SDK `RUNQ_SHARD`, `RUNQ_NUM_SHARDS`.
- `ctx.seed` is derived from the cell: the same when it runs again, and in each of its
  shards (so they can shuffle alike and take every n-th item; add `ctx.shard` to draw
  different samples).
- `ctx.wandb_like_cfg["dir"]` = resolved `WANDB_DIR`, default the run's directory. W&B creates `wandb/` under it, so pass the root (the default) rather than `task_dir/wandb`.
- These directories always live in the run's directory (under the target's `data_path`); submit rejects `environment` / `env` entries that redirect them. Submission creates/checks them on the target. CWD stays the code directory.
- Set global `RANK` (not `LOCAL_RANK`) before W&B init. Without `RANK`, explicitly disable W&B on nonzero framework global ranks and call `runq.link` on rank 0 only.
- Call `runq.link("wandb", run)` after init. It records the run's actual URL, which stays correct for custom run ids. Core SDK does not import W&B.
- Running a cell again makes a new run id, directory and W&B run. Pass an old checkpoint or W&B id explicitly if reuse is needed. Offline bundles use W&B's official sync.
- Artifact staging (`WANDB_DATA_DIR`), shared cache (`WANDB_CACHE_DIR`) and download (`artifact.download(root=...)`) are independent of run dir. Runq doesn't upload checkpoints or manage W&B credentials.
- A run's files remain until `runq clean` deletes its directory (offline bundles, outputs and checkpoints included) and log; paths outside it and shared caches survive. Preview before deleting unsynced data.

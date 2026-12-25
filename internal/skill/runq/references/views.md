# Results tables and views: choose the shortest route

1. **Nothing to do**: write rows with `runq.result` (and `runq.stats` for errors). The
   table's Results tab and `runq view --experiment ex-…` lay them out.
2. **Another arrangement of the same numbers**: the researcher does it on the Results tab,
   where a line above the table sets the order of the grouping (drag), and shows or hides
   errors, best / second best and a heat colouring; a column's edge sets its width. The browser
   remembers it; files and exports stay as they are. Mention it rather than writing a view for it.
3. **Other content** (a mean over seeds, a pivot, a baseline, chosen columns, a chart, a
   LaTeX table): save a view. At later checks read `runq view <name>` instead of declaring it again.
4. **A presentation of your own** → "Custom presentation" at the end. A script source
   also takes the JSON of a summary script you already have.

A view that covers most needs — accuracy per setting and benchmark, averaged over seeds:

```yaml
# views/accuracy.yaml
view: accuracy
project: grpo
title: Accuracy by KL weight
tags: [eval]
section: accuracy                             # the section= of runq.result
rows: [param.kl, param.seed, param.bench]     # every axis, also those pivoted or averaged away
columns:
  - {name: acc, value: accuracy.acc, better: higher, format: pct1}
pivot: {axis: param.bench, order: [math, code]}
aggregate: {over: [param.seed], stat: mean_std}
highlight: {best: bold, second: underline}
charts:
  - {template: compare, x: param.kl, y: acc, color: param.bench}
```

```bash
runq view views/accuracy.yaml --experiment ex-…            # save and render
runq section move "reward shaping" --view accuracy         # file it with its study
runq view accuracy --experiment ex-… --format latex
```

```
param.kl  math/acc      code/acc
0         41.5% ± 2.8%  33.6% ± 3.8%
0.05      60.4% ± 1.0%  51.8% ± 4.0%
```

Name a view like a table: a `title:` of a few words saying what it shows, without what
its section already says, and `tags:` with the kind of table and the benchmark, reusing the
project's words (`runq tag ls <project>`). A view file without `tags:` keeps the ones it
has; `runq tag --view <name> <tag…>` changes them.

## Pick the SDK writer

`runq.log` = per-step training curves: training loss, reward by update (also sent
to a linked W&B run). `runq.result` = what a table shows: accuracy per benchmark,
scored/total by split.

```python
runq.log({"loss": loss}, step=step)
runq.result({"correct": correct, "scored": scored, "total": total},
            section="eval", split=split, condition=condition, step=scored)
```

## Default views (no YAML)

Each (scoring script, section) of a table gets a view laid out from the rows themselves:

- **One index axis** (a `runq.stats` series, e.g. `k` from `pass_at_k`): rows =
  metrics, columns = the index values, plus a chart along the index — one line per
  metric, or with several cells one small chart per metric, a line per cell.
- **No index axis**: a metric / value list, no chart.
- **Two or more index axes**: a plain table with the axes as row keys, no chart.

Several cells add one row key, `cell` (`#1`, `#2`, …; rows grouped by metric, then
cell). `#n` says little on its own: for a table the researcher reads, save the
spec and replace `cell` by the params that tell the rows apart,
`rows: [param.kl, param.seed]`. In tables moved from the older model the former
cell name is `param.cell`. Every value prints with its own `show` (± stderr, ± std, [CI95], n), `unit`
(pct) and `better` (the best cell per metric and column is bold): the value in
full, the error with two significant digits (`43.05% ± 2.3%`; hover shows it in
full). Metrics keep the order of the section's first call.
`runq view --experiment ex-… --spec` prints these views as view YAML — save one,
edit it (e.g. `format: pct2` on a column for fixed decimals), then `runq view <file>`.

**Keep the data contract stable.** Each source/section freezes its first axis and
metric keys. Send all keys on every call, using null for unknowns. Missing keys
become null; new keys warn and are ignored. A missing section is a hash of the
sorted key names. Prefer explicit names for long-lived views.

**Axes identify the cell; step orders snapshots.** Step is excluded from identity
and the section signature. Include split/condition/seed/shard when they differ.
The controller retains the latest snapshot per source/section/identity without a
10k cap; raw history stays on the source filesystem. Within a source use step,
then timestamp/file order. Across runs and tables use timestamp, then source ID;
a new run's step zero can replace an older run's step 1000. Never add repeated
snapshots together or silently merge old missing values into a new snapshot.

## Progress

```yaml
view: progress
project: example
section: eval
rows: [split, condition]
expect:
  split: [test, validation]
  condition: [base, tuned, control]
columns:
  - {name: Scored, value: scored, format: int}
  - {name: Total, value: total, format: int}
  - {name: Accuracy, value: correct / scored, format: pct1}
state:
  - {label: DONE, when: scored >= total and total > 0}
  - {label: PARTIAL, when: scored > 0}
  - {label: WAITING}
charts:
  - {template: progress, done: Scored, total: Total}
```

`runq view progress.yaml` saves/renders; `runq view progress --json` returns its
rows, values and sources (`--detail` adds chart specs, formats and per-cell statistics). `section:` in a view names the result group it reads (the `section=` of
`runq.result`), not where the view is filed.

File a view under the project section of the study it reports on:
`runq section move <section> --view <name>` (the researcher can also drag it there on
the dashboard; "unsorted" makes it project-level again). A filed view reads every
table in that section, so new tables and cells join it; list extra
`ex-…` ids in `jobs:` for a baseline from another section. A project-level view shows on
every section; name its tables in `jobs: [ex-…]`, or leave it out (the CLI then uses the
latest table) and pass `--experiment ex-…` (repeatable) to render for specific ones. A
table page's Results tab renders the views of its section and the project-level ones.
`--project` disambiguates names. `--wide` adds provenance.

Rows must cover every identity axis. `expect` must cover exactly every row axis;
empty expected cells remain `no data yet`. Null or division by zero displays `--`.
False/unknown column `when` hides the value. Type comparisons are strict.
Use `group: [generation, eval]` only when their axis schemas match; qualify
ambiguous metric names (`eval.scored`). No arbitrary functions in expressions.

For sharded counters use `extra: [{name: Generated, job: ex-9d2796ad,
value: 'metric:generated:sum', format: int}]`. The explicit sum combines each
source's latest value. An unqualified `metric:generated` selects the newest value.

## Paper table / plot

Add these to a view whose rows include method, dataset and seed (axes of
`runq.result`; a cell's param is `param.seed`, here and in `rows`):

```yaml
aggregate: {over: [seed], stat: mean_std}
pivot: {axis: dataset, order: [math, code]}
highlight: {best: bold, second: underline}
baseline: {method: base}
```

Set `better: higher|lower` per numeric column. Deduplication precedes seed
aggregation, then pivot/rank/baseline. Alternatives: mean_sem, mean_ci95, mean,
median. `runq view paper --format latex` uses booktabs/multirow;
`--latex-color` requires xcolor. CSV includes mean/std/n and an estimate's stderr / CI95 bounds. Percentage deltas are pp.

```yaml
charts:
  - {template: compare, x: method, y: Accuracy, color: method}
  - {template: curves, metric: loss, color: param.method, aggregate: mean_std}
```

Curves group only identical full step sequences; otherwise return separate actual
points, no interpolation. Other templates: sweep (x/y), heatmap (x/y/value),
tradeoff (x/y/color), progress (done/total). The dashboard page of a view
exports each chart as SVG / 300 dpi PNG / vector PDF and history as GIF/WebM —
point the researcher there (`runq view paper --open`) instead of writing a
plotting script; the table's Copy LaTeX matches `--format latex`.

Numbers print in full by default (seeds, step counts and learning rates are never
turned scientific on their own). Use `format: sci1` on a column or
`key_formats: { param.lr: sci0 }` for row keys when scientific notation reads better.

## Custom presentation

```yaml
view: custom
project: example
sources:
  extra: {from: script, run: 'python scripts/summary.py --json', every: 10m, timeout: 60s}
custom:
  html: summary.html
  latex: summary.tex
```

Paths are relative to the view YAML; save uploads their contents (≤256 KiB).
HTML is for frontend sandbox rendering, e.g.:

```html
<p v-if="data.extra.state === 'ok'">{{ data.extra.value.scored }} scored</p>
```

LaTeX template (interpolations escaped; triple braces explicitly raw):

```tex
Scored: {{ data.extra.value.scored }}
```

Backend templates support `{{#each rows}}…{{/each}}`, `{{#if path}}…{{/if}}`,
`{{ fmt path "pct1" }}`; they cannot execute code. Record sources return rendered
rows, report sources return series, script sources return their JSON unchanged.
Tables use `main` or the sole record source.

Scripts run on the project's default target in its working_dir/environment.
Only run short summaries on login nodes. Expired sources run on demand;
`--refresh` forces refresh. One execution per view at a time; stdout ≤2 MiB.
Failures retain the last good value/time and display the last 20 stderr lines.
Put expensive work in a step of the flow and write `runq.result` rows.

## Scoring

Scoring (an offline evaluator, an LLM judge) is a step that reads the runs it
scores and writes `runq.result`. Its results fill its own table, the scored runs'
params come along as columns, and what is scored once is not scored again:

```yaml
steps:
  generate:
    into: samples
    sweep: {model: [base, A1], lang: [ja, en]}
    command: python generate.py --model {{model}} --lang {{lang}}
  score:
    into: PolyMath high
    sweep: {run: "@generate[*]"}
    command: python score.py {{run}}/outputs/polymath_high.jsonl
```

```python
# score.py — 125 problems × 16 samples per run
import json, sys
import numpy as np
import runq
from runq import stats

runq.context()
rows = [json.loads(l) for l in open(sys.argv[1])]
correct = np.array([r["correct"] for r in rows], dtype=bool)   # (125, 16)
lang_ok = np.array([r["lang_ok"] for r in rows], dtype=bool)   # answer in the asked language
runq.result({"准确率": stats.pass_at_k(correct, unit=stats.PCT),
             "交付率": stats.pass_at_k(correct & lang_ok, unit=stats.PCT)},
            section="PolyMath high")
```

One call writes a row per k (1, 2, 4, 8, 16) with stderr across problems. The
Results tab then shows one table — rows 准确率 / 交付率 × the four cells, columns
k — and one chart per metric with a line and a stderr band per cell. The language is a
cell param, not part of a metric name. Diagnostics (token counts, format errors) go in
a section of their own, e.g. `section="diagnostics"`, so the main table stays the
one the researcher reads.

To score runs that exist already, add the step to their flow file and draft it: the
runs it reads are reused and only the scoring runs. From another flow, name them:
`{{@tk-…}}`. Scoring that is cheap and quick can go at the end of the script itself.
To add scores to the scored runs' own table instead, write them back with
`runq.read_run(dir).result(...)` (`references/sdk.md`).

## Errors → corrections

- Unknown/ambiguous field → read available fields; qualify the metric section.
- `pivot.axis must be a row dimension` → list the pivoted (and the averaged) axis in `rows` too.
- Rows missing identity / expect mismatch → include all axes in rows and expect.
- Section key warning → fix the writer to emit every key, null when unknown.
- No data yet → check the selected tables, section, expected axes; `runq ps fr-… --fresh` reads rows written back moments ago.
- Unconfirmed observation → report last observed time; inspect connection/source.
- Failed run → read the error, fix, then `runq draft --from fr-…`; there is no in-place retry.

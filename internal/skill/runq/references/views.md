# Views: choose the shortest route

Often no view is needed: write results with `runq.stats` and the experiment's
Results tab (and `runq view --experiment <ex…>`) lays each section out from what
the rows say. Declare a view when the researcher wants a different table.
Declare a view once. At later checks read `runq view <name>`; inspect source
freshness/attention, then fetch logs only for actionable IDs.

Name a view like an experiment: a `title:` of a few words saying what it shows,
without the round or study the section already says (filed under F-round:
`math-dev40 by update`, not `F round: math-dev40 by monitor update`), and
`tags:` with the kind of table and the benchmark (`tags: [eval, math-dev40]`),
reusing the project's words (`runq tag ls <project>`). A view file without
`tags:` keeps the ones it has; `runq tag --view <name> <tag…>` changes them.

1. Progress report → built-in table plus `progress` chart.
2. Paper table → aggregate/pivot/baseline and `--format latex`; paper plot →
   compare, sweep, heatmap, curves, progress or tradeoff.
3. A different presentation → custom template. Use record/report sources when
   runq already has the data; use a script source for other JSON data. An existing
   JSON summary script can be reused without rewriting it at every check.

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

Each (scoring script, section) gets a view laid out from the rows themselves:

- **One index axis** (a `runq.stats` series, e.g. `k` from `pass_at_k`): rows =
  metrics, columns = the index values, plus a chart along the index — one line per
  metric, or with several cells one small chart per metric, a line per cell.
- **No index axis**: a metric / value list, no chart.
- **Two or more index axes**: a plain table with the axes as row keys, no chart.

Several cells add one row key, `cell` (the cell's name; rows grouped by metric,
then cell). Params are not row keys in a default view — the name is the cell's
identity, so a short, telling cell name makes the table readable; for a column
per param, save the spec and write `rows: [param.<name>]`. Every value prints with its own `show` (± stderr, ± std, [CI95], n), `unit`
(pct) and `better` (the best cell per metric and column is bold): the value in
full, the error with two significant digits (`43.05% ± 2.3%`; hover shows it in
full). Metrics keep the order of the section's first call.
`runq view --experiment <ex…> --spec` prints these views as view YAML (with
`producer:` naming whose rows they read) — save one,
edit it (e.g. `format: pct2` on a column for fixed decimals), then `runq view <file>`.

**Keep the data contract stable.** Each source/section freezes its first axis and
metric keys. Send all keys on every call, using null for unknowns. Missing keys
become null; new keys warn and are ignored. A missing section is a hash of the
sorted key names. Prefer explicit names for long-lived views.

**Axes identify the cell; step orders snapshots.** Step is excluded from identity
and the section signature. Include split/condition/seed/shard when they differ.
The controller retains the latest snapshot per source/section/identity without a
10k cap; raw history stays on the source filesystem. Within a source use step,
then timestamp/file order. Across version/experiment sources use timestamp, then source ID;
a new version's step zero can replace an older version's step 1000. Never add repeated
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
experiment in that section, so new experiments and `--into` cells join it; list extra
ids in `jobs:` for a baseline from another section. A project-level view shows on every
section; leave `jobs` out (the CLI then uses the latest experiment) and pass
`--experiment <id>` (repeatable) to render for specific experiments. The experiment
page's Results tab renders the views of its section and the project-level ones.
`--project` disambiguates names. `--wide` adds provenance.

Rows must cover every identity axis. `expect` must cover exactly every row axis;
empty expected cells remain `no data yet`. Null or division by zero displays `--`.
False/unknown column `when` hides the value. Type comparisons are strict.
Use `group: [generation, eval]` only when their axis schemas match; qualify
ambiguous metric names (`eval.scored`). No arbitrary functions in expressions.

For sharded counters use `extra: [{name: Generated, experiment: ex123,
value: 'metric:generated:sum', format: int}]`. The explicit sum combines each
source's latest value. An unqualified `metric:generated` selects the newest value.

## Paper table / plot

Add these to a table whose rows include method, dataset and seed:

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
Put expensive work in a task or a scoring script and write `runq.result` rows.

## Scoring scripts (runq.experiment)

Scoring that is not part of training (an LLM judge, an offline evaluator) is a
plain script you start yourself where the experiment dir is readable — login node or a
CPU node in your own iqrsh/tmux; runq does not start, watch or stop it.

Worked example: cells [base, A1] × [ja, en] (params `model`, `lang`), 125 PolyMath
high problems × 16 samples each. The language is a cell param, not part of a
metric name; delivery rate is pass@k over answers that are correct *and* in the
asked language:

```python
import json
import numpy as np
import runq
from runq import stats

exp = runq.experiment("/gs/work/kl/ex123")          # the experiment dir (holds job.json)
for cell in exp.cells:                              # base-ja, base-en, A1-ja, A1-en
    v = cell.selected
    if v.status != "success":
        continue
    rows = [json.loads(l) for l in open(v.output_dir / "polymath_high.jsonl")]
    correct = np.array([r["correct"] for r in rows], dtype=bool)   # (125, 16)
    lang_ok = np.array([r["lang_ok"] for r in rows], dtype=bool)   # answer in cell.params["lang"]
    v.result({"准确率": stats.pass_at_k(correct, unit=stats.PCT),
              "交付率": stats.pass_at_k(correct & lang_ok, unit=stats.PCT)},
             section="PolyMath high")
```

One call writes a row per k (1, 2, 4, 8, 16) with stderr across problems. The
Results tab then shows one table — rows 准确率 / 交付率 × the four cells, columns
k — and one chart per metric with a line and a stderr band per cell. Diagnostics
(token counts, format errors) go in a section of their own, e.g.
`section="diagnostics"`, so the main table stays the one the researcher reads.

`v.result` is `runq.result` for that version, appended to
`<task_dir>/results.<producer>.jsonl` (producer = script name). runq ingests it
as source `<tk…>@<producer>` within 5 min (30 s while versions run) for experiments
unfinished or from the last 14 days; `--fresh` on a command ingests at once and
covers older experiments. The rows carry the version's
params, so `rows: [param.…]` lines scores up with the sweep. job.json is
rewritten when the experiment changes; a script waiting for versions re-reads
`runq.experiment(...)` and decides itself when to stop. Keep a list of scored versions in
the script's own output dir so a restart skips them.

## Errors → corrections

- Unknown/ambiguous field → read available fields; qualify the metric section.
- Rows missing identity / expect mismatch → include all axes in rows and expect.
- Section key warning → fix the writer to emit every key, null when unknown.
- No data yet → check selected experiments, section, expected axes; for a scoring script, that `results.<producer>.jsonl` exists in the task dirs (and `--fresh` for an old experiment).
- Unconfirmed observation → report last observed time; inspect connection/source.
- Failed version → read the error, fix, then `runq draft job.yaml --into <ex…>` with the same cell name (a new version); there is no in-place retry.

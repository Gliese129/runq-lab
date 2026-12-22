# Views

A view turns recorded facts into reusable progress reports and paper tables.
Write its YAML once, then read `runq view <name>` at each check.
The controller caches observed facts; disconnected sources remain visibly
unconfirmed. Complex diagnosis and recovery belong to the researcher or agent.

## Record contract

`runq.log` writes per-step training curves (loss, reward).
`runq.result` writes evaluation results or progress snapshots for tables (accuracy,
scored/total). Use stable axes such as split, condition and seed. `step` is an
ordering coordinate, excluded from identity and section signatures.

```python
runq.result({"correct": 91, "scored": 100, "total": 200},
            section="eval", split="test", condition="base", step=100)
```

Values may be `runq.stats` estimates — a mean that carries its std, stderr, n,
CI95 and how to show them — and series such as `stats.pass_at_k(correct)`, which
write one row per `k` and mark `k` as an index axis.

## Default views

Without a saved view, every (scoring script, section) gets a view laid out from
the rows, with nothing guessed from names:

| The rows have | Table | Chart |
|---|---|---|
| one index axis (a series, e.g. `k`) | rows = metrics, columns = the index values | x = the index, a line per metric with the shown error as a band; with several cells one small chart per metric, a line (colour) per cell |
| no index axis | a metric / value list | none |
| two or more index axes | a plain table, axes as row keys | none |

Several cells add one row key, `cell` (`#1`, `#2`, …), so rows group by
metric, then cell. To see the params instead, save the spec and write
`rows: [param.<name>, …]`; in tables moved from the older model the cell's former name
is `param.cell`. Each value prints with its own `show` (± std, ± stderr, [CI95], n),
`unit` (pct: ×100 with %, the decimal point moved in the digits) and `better`
(the best cell per metric and column in bold). The value prints in full
decimal and its error with two significant digits: `43.05% ± 2.3%`,
`1234.567 ± 23`; a CI's bounds go to the place of its half-width's second
digit (`43% [38.5%, 47.5%]`). Hovering the value (table cell or chart point)
shows the error in full. A column `format` (e.g. `pct1`) prints every number in
the cell its way. Metrics list in the order the writer first gave them. In the
dashboard (Results → By section) hovering a table cell marks the chart point and
the other way round; each block copies as LaTeX / Markdown (the same text as
the table) or CSV (every number in full, the error's parts in columns of their
own).

A default view reads one writer's rows: its spec says `producer: ""` (the
runs' own `runq.result`) or `producer: <script>`; a saved view without
`producer` reads every writer, the latest row per key winning.

`runq view --experiment ex-… --spec` prints these views as view YAML (one
document per section, `metric_rows: true` for the metric-row layout). Save one,
edit it — `format: pct2` on a column fixes the decimals — and `runq view <file>` saves and
renders it like any view.

An omitted section is `auto-<8 SHA1 hex>`, hashing the compact JSON pair of sorted
axis and metric key lists. Explicit names are easier to maintain in views.
The first record freezes the keys for each source/section (metrics in the order
it gives them, which tables keep). Always send all keys;
use null for unknown values. Missing keys become null; extra keys warn and are
ignored. A newer snapshot never borrows missing fields from an older snapshot.

The controller retains one record per source/section/axis identity. Within a
source, greater step wins, then timestamp and file order. Across runs and tables,
timestamp wins, then source ID. A new run can start at step zero.
Snapshots are never implicitly summed. Include shard/seed/condition axes when
those represent different cells. No 10,000-record cap applies; full history stays
on the run's filesystem. More than 50,000 identities produces a source warning.

## Progress table

```yaml
view: eval-progress
project: example
title: eval progress           # a few words; the section the view is filed under says the rest
tags: [eval]                   # optional: kind of table, benchmark; a file without tags: keeps the saved ones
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
legend: Accuracy uses scored samples only.
```

```bash
runq view eval.yaml
runq view eval-progress --project example
runq view eval-progress --experiment ex-9d2796ad --json
runq view ls --project example --json
runq view rm eval-progress --project example
```

A file invocation saves before rendering. `--project` overrides a missing project;
otherwise use project.yaml or an unambiguous saved name.

Which tables a view reads: the ones in `jobs: [ex-9d2796ad, ex-64ae7bba]`. A view filed under a
section (`runq section move <section> --view <name>`) reads every table of that section, new
ones included, plus those in `jobs:`. Without either it reads the project's latest table;
`--experiment ex-…` (repeatable) picks others for one render. In the dashboard a view also
renders on each table's Results tab. All tables must belong to the same project.

Rows must contain every section identity axis; `param.seed` adds a param of the run.
`expect` must cover exactly those row dimensions and expands their Cartesian
product. Missing cells stay visible as `no data yet`, without a DONE label.
Filters contain typed value lists, e.g. `filter: {split: [test]}`.
Use `group: [generation, eval]` to join sections with matching axis schemas;
qualify ambiguous metrics as `eval.scored`.

Expressions support arithmetic, comparisons, parentheses, `and`, `or`, `not` and
scalar literals. Column values also accept `{field}` templates. Division by zero
or missing values produces null (`--`). False/unknown `when` hides the cell.
State rules use the first true match. Unknown fields are errors when data exists;
a view can be saved before its data arrives. Formats: int, float1–4, pct0–2,
sci0–3, duration, ago. Values used with pct formats are fractions.

Numbers print in full unless a format says otherwise — a seed of 12345678 stays
12345678 and a learning rate of 1e-6 prints 0.000001. To show row keys in
scientific notation, ask for it: `key_formats: { param.lr: sci0 }` (tables, the
LaTeX/Markdown exports and chart labels; CSV keeps raw values).

`extra: [{name: Generated, job: ex-9d2796ad, value: 'metric:generated:sum', format: int}]`
uses each source's latest metric, then the explicit sum. Without `:sum`/`:min`/
`:max`/`:mean`, the newest timestamp wins. The table's status is available as `status`.

## Paper tables and charts

```yaml
aggregate: {over: [seed], stat: mean_std}
pivot: {axis: dataset, order: [math, code]}
highlight: {best: bold, second: underline}
baseline: {method: base}
```

Include seed in the original identity and `rows` (a cell's param is `param.seed`, in
`over`, `axis` and `baseline` as well). Deduplication happens before
seed aggregation, then pivot/rank/baseline. Stats: mean_std, mean_sem, mean_ci95,
mean, median. Numeric cells carry mean/std/n plus SEM or Student-t CI where
requested; one seed has no uncertainty estimate. Columns set `better: higher`
or `lower`; rankings compare matching n. Baseline percentage deltas use pp.

```bash
runq view paper --format latex
runq view paper --format markdown
runq view paper --format csv
runq view paper --wide
runq view paper --open
```

LaTeX uses booktabs, and multirow when pivoted; `--latex-color` requires xcolor.
CSV retains numeric values and mean/std/n, and for an estimate its
stderr and CI95 bounds (`.stderr`, `.ci95_lo`, `.ci95_hi`). Image export and `--open`'s
`/projects/<project>/views/<name>` page are frontend responsibilities.

Chart templates: compare (x/y/color), sweep (x/y), heatmap (x/y/value), progress
(done/total), tradeoff (x/y/color), curves (metric). Table charts use row/column
names. Curves color/facet use `param.<name>`; `aggregate` requests group statistics.
Curves only aggregate identical full step sequences; differing sequences return
per-run recorded points with `aligned: false`, without interpolation. Bounded
series and animation frames use a target-side prefix/tail pyramid of exact record
positions; averages are never substituted for progress snapshots.
Curves and animation frames read the view's scope: the same tables (the
`job` override included), the run each cell shows, the `filter` (on
`param.<name>` and `cell`; result-axis filters apply per frame row) and, for
frames, the `producer`. In the dashboard, curves refresh with the table while a
run is going.

### In the dashboard

Each view has a page (listed under its section on the project page):
the table in booktabs style with Copy LaTeX / Copy Markdown / CSV, and every
chart on a white "paper" at single- or double-column width (3.3in / 6.9in).
Charts export as SVG, 300 dpi PNG or vector PDF, and — except `curves` — as a
GIF or WebM of the view's history. Colours are Okabe–Ito with markers and dash
patterns, so figures survive grayscale printing; chart titles are left to the
paper's caption.

## Custom sources and templates

```yaml
sources:
  main: {from: record, section: eval}
  train: {from: report, metric: [loss, reward], points: 400}
  extra: {from: script, run: 'python scripts/summary.py --json', every: 10m, timeout: 60s}
custom:
  html: progress.html
  latex: progress.tex
  markdown: progress.md
```

Tables use `main` or the sole record source. Template paths resolve relative to
the view YAML. Contents are uploaded when saving, limited to 256 KiB each.
HTML is stored as opaque text for the frontend's sandbox renderer. Example:

```html
<div v-for="row in rows">{{ row.key.split }}: {{ row.cells[0].text }}</div>
```

LaTeX/Markdown support safe interpolation, `fmt`, `each`, `if` and explicit raw
triple braces. They do not execute code. Example LaTeX:

```tex
\begin{tabular}{lr}
{{#each rows}}{{ key.split }} & {{ cells.0.text }} \\
{{/each}}
\end{tabular}
```

A script runs on the project's default target, in working_dir with its configured
environment. It must emit one JSON value to stdout, at most 2 MiB. Timeout,
nonzero exit or invalid JSON marks the source error, retaining the last successful
value/time and stderr's last 20 lines. Scripts run only when a reader requests
an expired source; `--refresh` forces a refresh. Put expensive scoring in a step
of the flow (below) instead of a view script. Custom data appears under
`data.<name>.{state,updated_at,value,error}`. Record values are rendered rows;
report values are series; script values are the returned JSON.

## Scoring

Scoring (an LLM judge, an offline evaluator) is a step that reads the runs it scores and
writes `runq.result`. Its rows fill its own table, with the scored runs' params as columns,
and a run that has been scored is not scored again:

```yaml
  score:
    into: PolyMath high
    sweep: {run: "@generate[*]"}
    command: python score.py {{run}}/outputs/preds.jsonl
```

To put scores into the table of the scored runs instead, or to score from a script of your
own, write them back with `.result()` of a run read by `runq.read_run(dir)` or
`runq.experiment("ex-…")`: see [the SDK reference](sdk_reference.md#read-other-runs). Views
show such rows with the script's name as `producer`, and the scored run's params.

## API handoff

| Method/path (under `/api/v1`) | Contract |
|---|---|
| GET `/views`, GET `/projects/{p}/views` | Saved view summaries |
| PUT `/projects/{p}/views/{name}` | `{spec, templates, source_path}`; validates, saves |
| GET/DELETE `/projects/{p}/views/{name}` | Read spec/templates or delete |
| GET `/projects/{p}/views/{name}/render` | Rows/cells, sources, freshness, attention, chart metadata, custom data |
| GET `/projects/{p}/views/{name}/charts/{i}/series` | Curves; `points=2..2000`, repeatable `job` |
| GET `/projects/{p}/views/{name}/frames` | `chart`, `by=step|time`, `count=2..300`, repeatable `job`; exact rows per frame |

Render accepts repeated `job`, `refresh=true`, `format=json|text|latex|markdown|csv`,
`wide=true`, `latex_color=true`. Invalid specs return HTTP 400 `invalid_view`.

# Concepts

How runq thinks about studies, and what each piece does.

## The pieces

- **`runq` (CLI)** — what you or your agent type. Every command talks to
  the local runq service over a Unix socket.
- **The runq service (`runq serve -d`)** — runs on your own machine. It
  owns the database, expands flow files, routes runs to targets over SSH,
  watches them, and serves the dashboard. `runq serve status` shows where
  its files are.
- **Targets** — where runs execute: an HPC login node (SGE/UGE, Slurm, PBS via
  submit/status/kill templates) or a Linux GPU machine running **`runqd`**,
  the separately installed GPU executor. On a cluster you don't need runqd.

## Two layers

What you compare and what runs are kept apart.

```
what you compare                           what runs
project                                    flow run   fr-…   one submit
  └─ section      a part of the report        └─ run  tk-…   one execution
       └─ flow    one study, one file              └─ scheduler job
            └─ table   ex-…
                 └─ cell   #1, #2, …
```

A **project** is one code base with one Python environment (`project.yaml`).

A **flow** is one study, written in one flow file: steps, what each sweeps, what
it reads. It is known by its section and its name.

A **table** (`ex-…`; "experiment" in the API and the SDK) is what one step with
`into:` fills: the rows you will compare. Steps without `into:` (caches, conversions,
reports) run without one.

A **cell** is one combination of experiment params in a table. It has no name: its
params are what it is, and it is shown as `#n`. Params that only change how a cell
runs (`scope: infra`) or that only the scheduler reads (`scope: external`) are not
part of it.

A **flow run** (`fr-…`) is one submit: the runs it started, and the earlier ones it
reuses. A **run** (`tk-…`) is one execution, with its own directory, log, params and
results. It fills at most one cell. When a cell runs again its runs are versions, v1,
v2, …; the table shows the latest one, whatever its status, or those of the flow run
picked on its page.

## Dependencies

A step that names another one in its command, `{{@train}}`, reads that run's directory
and waits for it. Submitting resolves every reference to concrete runs and keeps
that: `runq show tk-… --inputs` says what a run read, for good.

A run starts when all the runs it waits for have succeeded. When one fails or is
killed, the runs behind it end as failed without starting, and say which one it was.

On a cluster whose submit template can express dependencies (the presets can), the
whole graph is queued at once and the scheduler holds it, so it moves on while runq's
computer is off. Otherwise, and for an upstream on another target, runq submits
each run once its upstreams are done.

## Reuse

Drafting a flow file again decides, run by run, what has to run. An earlier run stands
for a new one when it is the same cell (for a step without a table: the same step and
params), has the same command text and read the same runs, and it succeeded or is still
on its way. A failed or killed run, or one being cancelled, is run again, and so is
everything that reads a run that starts anew. Of a run split into shards only the shards
that failed run again, while the split stays the same (under another split the whole cell does); the cell's new version is made of
the new shards and the ones that stand.

So adding a value to a sweep runs only the new cells, and changing a walltime runs
nothing. Changing the command text or adding a param to the shared `params:` makes every
cell it touches run. runq does not look at your code: after a fix, name the runs it
concerns with `runq draft --from fr-… --run tk-…`, or start everything with `--all`.

## Status

A flow run that has ended is

- `killed` when someone stopped it, even if some of its runs had succeeded;
- `done` when no run failed;
- `failed` when some failed and none succeeded;
- `partial` when some succeeded and some failed.

A run's end can be a guess: the scheduler stopped listing it and it left no verdict. It is shown as
`inferred`, and as `provisional` as long as later evidence can still correct it, for up to a day.

It reads all of its runs, the reused ones included; killed ones are counted on their
own.

`runq kill fr-…` stops a flow run as a whole. Runs that another flow run needs as well
go on, and the output names them; `--shared` stops those too. The stopped flow run
shows `killed` at once, without waiting for the runs it left to the other one.

## Drafts

A draft (`dr-…`) is a plan held in the service's memory, the same expansion a submit
uses. It ends when it is submitted or discarded, after an hour without activity, or
when the service restarts; the file makes it again. How runs map to scheduler jobs is
set on the draft and not in the file: `--shard step=N` splits a run into N that together
stay one cell, `--pack step=N` puts N runs into one job, one after another. A shard number
in `sweep:` would make every shard a row of the table, so the draft warns about it.

## Targets

A **target** is where runs execute. runq supports two kinds:

- **local** — a `runqd` instance on a GPU machine (Unix socket).
- **HPC** — a cluster login node (SSH + submit/status/kill templates).

Targets are configured in `~/.runq/config.yaml`. A flow run goes to one target.

A project may declare one authoritative `target` and several allowed
`targets`. A submit to another than the source first mirrors the paths selected by
the project's `.rsync`; `!pattern` excludes paths from that whitelist.

## Where each setting comes from

| Setting | Order |
|---|---|
| Target | `-t` > the flow's `target:` > the project's |
| Command | the step > the project |
| GPUs, timeout | the step > the flow > the project's `defaults` |
| Environment | the step's `env:` over the flow's over the project's `environment:` |
| Param values | the step's `sweep:` > params brought by a swept reference > the step's `params:` > the flow's `params:`; defaults live in the code |

`project.yaml` is the source of truth for the project; register it once and
update it with `runq project <file>`.

## Sections

A project's flows are grouped into sections — the parts of your report. Sections are
organization only: they carry no config, and moving a flow changes nothing on disk.
Every project has `unsorted`. A new flow goes to the section named by `runq draft -s` or the file's `section:` (it
must exist), else to the first section whose rule matches its name or file path, else
to `unsorted`. A flow is its section plus its name: after moving one, set `section:` in
the file too.

## Names and tags

Flows, tables and views have short **names** (2–4 words) that tell them apart from their
neighbours, a `description:` for the full sentence, and **tags**: lower-case words for
what cuts across sections — the kind of run (`train`, `eval`, `probe`, `baseline`) and
the benchmark (`polymath`). A table takes its tags from its step, a view from its
file; `runq tag ex-… <tag…>` and `runq tag --view <name> <tag…>` replace them later, and
`runq tag ls <project>` lists the ones a project uses.

## Files of a run

A run lives in `<data>/<pj-…>/<fr-…>/<tk-…>/`, where `<data>` is the target's `data_path`
(or `<working_dir>/.runq` when unset):

```
params.json       — the run's params
metrics.jsonl     — curves (runq.log)
results.jsonl     — result rows (runq.result)
results.<name>.jsonl — rows another script wrote for it
links.json        — external pages (runq.link)
outputs/          — RUNQ_OUTPUT_DIR / ctx.output_dir
checkpoints/      — RUNQ_CHECKPOINT_DIR / ctx.checkpoint_dir
run.sh            — the generated wrapper script
status.json       — the status it reports itself
```

runq records which filesystem a run's directory is on (`ssh:user@host:port`, or this
machine). That, not the target's name, decides who reads its files: a config edit that
moves no file keeps every result readable. Runs moved from the older model keep the
directories they had.

## Secrets

Tokens and API keys go in `working_dir/.env`. This file is sourced at
each run's start but **never stored** in the database, logs, or any UI.
Do not put secrets in `command` or `environment:`.

## Dashboard

The web dashboard (asked for at install) shows the graph of a flow run with each step's
state, every run's log, curves and files, the tables with their results, saved views,
and the targets. From there you can review and submit a draft, change its shards and
packs, make a draft that runs something again, stop a flow run, sort flows into sections
and archive. Flow files, projects and targets are edited as files. Everything needed to
run a study is also in the CLI.

## The Python SDK

The SDK runs inside your script: it gives the params, writes curves and result rows, and
says where outputs and checkpoints go. Scripts that read other runs use
`runq.read_run()` and `runq.experiment()`. It works the same under a local runqd, on a
cluster (files only), or without runq at all (files go to the current directory and
`ctx.params` is empty). See [sdk_reference.md](./sdk_reference.md).

## Times

`elapsed_seconds` is script execution time, excluding queueing and environment
setup. `queue_seconds` measures scheduler waiting; `scheduler_seconds` measures
resource allocation when native timestamps are available. Unknown values stay
absent; a zero-second execution is valid. An `≈` marks estimates.
`runq show tk-… --detail` includes the evidence for each timestamp and where it came
from. A scheduler requeue keeps the history and begins a fresh execution interval.

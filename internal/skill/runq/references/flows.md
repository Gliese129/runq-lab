# flow.yaml: planning, fields, refs, reuse, grouping, parameters

Read this before writing a project.yaml or flow.yaml, or when a draft wants to run
more (or less) than you expected.

## Plan the tables first

Picture what the researcher will compare — e.g. [A1, base] × [Hard, Mid bench] — and
make that one table: a step with `into:` whose sweep is the rows and columns. Then
add the steps that lead to it.

1. **In a table** (`into:`): what the researcher reads as a row or a number.
2. **In no table** (no `into:`): caches, votes, conversions, reports, scheduler checks.
   They run, log and can be read by other steps all the same.
3. **The same study grows** (another seed, a missing baseline, a second benchmark, a
   补评 or 续评, a retry): edit the same flow file and draft it again. What has
   succeeded is reused.
4. **Another question**: another flow file, in the section of its study.
5. **A study the researcher reports on its own**: a new section
   (`runq section create <project> <name>`). You may create one yourself and say so;
   keep them few — with five sections of your own in a project, ask first.

A step per stage (prepare → train → eval → report) in one flow replaces submitting
the next stage by hand: the whole chain goes to the scheduler at once. What happens
*inside* one scheduler job (a file-level pipeline) stays in your script.

## Every field

```yaml
project: math-rl          # required; -p overrides it
section: kl               # must exist; default: the project's rules, else unsorted
name: kl                  # default: the file's name without .yaml
description: …            # for the researcher: what it tests, which checkpoint
target: tsubame           # default: the project's; one target for the whole flow
params: {…}               # shared by every step
env: {OMP_NUM_THREADS: "8"}
gpus: 1                   # per run; default: the project's defaults
timeout: 4h
steps:
  train:
    command: …            # default: the project's command
    into: train           # the table; unique within the flow
    description: …        # the table's
    tags: [train]         # the table's
    baseline: {kl: 0}     # params that name one cell; default: the first cell
    params: {…}           # over the shared ones
    sweep: {…}            # over both
    after: ["@ready"]     # wait without reading
    env: {…}              # these three override the flow's
    gpus: 4
    timeout: 8h
  ready:
    wait: ["@cache", "@train"]   # a join: only wait:, runs nothing
```

A misspelt or unknown field is an error. Put a command that contains `: ` or ` #`
in quotes or a `|` block.

**Sweep.** A mapping is a grid: the product of its axes. A list of mappings is
several grids side by side; write one per row when rows do not form a grid:

```yaml
sweep:
  - {recipe: [original]}                     # a row
  - {recipe: [A1], kl: [0.1], lr: [2.0e-6]}  # another row, with params of its own
```

Two combinations with the same params are an error.

**Refs.**

| Write | Means |
|---|---|
| `{{@train}}` | the directory of each run of step train |
| `{{@train[kl=0.1, seed=[1,2]]}}` | only those runs |
| `{{@train[seed={{seed}}]}}` | the runs with this cell's own `seed` |
| `ckpt: "@train[*]"` in `sweep:` | one cell per train run; `{{ckpt}}` is its directory, and its experiment params become columns here too |
| `{{@tk-5e6f7a8b}}` | a run this project already has, from any flow |
| `after: ["@ready"]`, `wait: ["@train"]` | wait without reading; quote the `@` |

- The directory holds `outputs/`, `checkpoints/`, `params.json`, `metrics.jsonl`, `results.jsonl`.
- Several runs are several directories with spaces between them, so
  `{{@train}}/outputs` fits a ref that picks one unsharded run. For more, pass the
  directories as they are and let the script add the subpath.
- A param that a swept ref brings along can not be an axis of the same step as
  well; rename one.
- To restart or score from a step of training that is still going on (a checkpoint
  at step 119), use `runq wait`, then draft: refs wait for the whole run.
- When an upstream fails or is killed, the runs that read it never start and end
  as failed. Refs stay within one project.

## What is reused

`runq draft` marks every run `run` or `reuse`, with the reason. A run is reused when
the flow (same section and name) already ran

- the same cell: same table and same experiment params (for a step without `into:`,
  same step name and params),
- with the same command template (the text in `command:`),
- reading the same upstream runs,

and that run succeeded or is still running or queued. Failed and killed ones run again.

| You change | What runs |
|---|---|
| a value or row added to a sweep, a new step | the new runs, and what reads them |
| the text of `command:` | that whole step and everything after it |
| a param added to shared `params:`, or its value | every cell that gets it: it is now a different cell |
| `infra` / `external` params, `gpus`, `timeout`, `env`, the code itself | nothing by itself; new runs use it |
| `name:`, `section:`, `into:` | everything: another flow or table, without history |

So:

- To let a table grow new params later, pass them with `{{args}}`: a new row may then
  carry `lr` while the command text, and the rows before it, stay as they are. Add the
  param to that row's `sweep:` entry rather than to `params:`.
- After a code fix, name the runs whose results it changes:
  `runq draft --from fr-… --run tk-… --run tk-…` (failed ones are included anyway;
  `--all` starts everything). The ids are those of that flow run, also when its cells have
  run again since.
  To change the file as well, follow with `runq draft edit dr-… -f flow.yaml`; the
  named runs still run again.
- `runq section move` moves a flow; set `section:` in the file to match.

## Reading a draft

Read the output before submitting — "N to run, M reused", target, section, each step's
cells and reasons, one sample command per step, jobs, checks — and tell the user the
arithmetic (`kl(2) × seed(3) = 6 train, × bench(2) = 12 eval; 10 reused`).
`runq show dr-… --preview` prints the submit line and run.sh of the first run. Hand the
researcher the `review` link when they should look before it runs; they can change the
grouping there and submit. A draft lasts an hour without activity; drafting the file again
makes a new one.

Submit with the revision you read, `runq submit dr-… --rev N`. A submit plans once more: more
reuse than you saw is fine, but when it would start more runs, read other upstream runs, or
use changed project or target settings (an upstream failed meanwhile, say), it submits nothing,
updates the draft and gives it a new rev. Read it with `runq show dr-…`; submit the new rev when
the change is what you want, and tell the researcher when it costs clearly more.

The checks (preflight) run on every draft and submit and only warn about
deterministic problems: a missing entry script or interpreter, an environment that does
not activate in a non-interactive shell, an unwritable or nearly full data dir, an
uncached `hf:` repo, a run.sh syntax error. Fix what they name before submitting. They
do not tell you the experiment works; a short run on an interactive node does.

Say why in the submit's `--note` (`"OOM at step 3k: timeout 2h → 4h"`): it shows next to
the flow run everywhere.

## Shards and packs

How runs map to scheduler jobs is set on the draft, never in the file:

```bash
runq draft flows/votes.yaml --shard votes=8 --pack score=2
runq draft edit dr-8f2b0a1c --pack eval=2      # 1 undoes it
```

- `--shard step=N` splits each run of the step into N runs. The script takes its slice
  from `RUNQ_SHARD` (0-based) and `RUNQ_NUM_SHARDS`, and one cell holds them all.
  `{{@votes}}` then gives N directories, so `{{@votes}}/outputs` no longer fits. For
  long runs and work that splits by item.
- `--pack step=N` puts N runs into one scheduler job, one after another: for many short
  runs. Set the time limit (`h_rt`, walltime) for all N together; they must ask for the
  same resources. One failing does not stop the next. Packing is new: it has passed
  tests with a stand-in scheduler and has not yet run on a real cluster, so start with
  a small pack, look at how it went, and tell the researcher that you are using it.

**Merging shards.** Each shard writes its part to its own `outputs/`; a step after them
reads all the parts and writes the row:

```yaml
steps:
  votes:                                     # no into: → the parts are in no table
    sweep: {recipe: [original, A1]}
    command: python votes.py --recipe {{recipe}}   # items[RUNQ_SHARD::RUNQ_NUM_SHARDS] → outputs/part.jsonl
  score:
    into: votes                              # one row per recipe
    sweep: {parts: "@votes[*]"}              # recipe comes along
    command: python score.py {{parts}}       # dir1 dir2 … → concatenate, then runq.result
```

`runq draft flows/votes.yaml --shard votes=8` runs 2 × 8 shards and 2 scores. The file is
the same with 1 shard or 16. Let `votes.py` fall back to shard 0 of 1 when the variables
are not set, and let `score.py` check that it got as many items as it expects.

A cell whose shards all succeeded (or are on their way) is reused, whatever `--shard` says now.
When some shards fail, `runq draft --from fr-…` (or drafting the file again with the same
`--shard`) runs only those; the others stand, and `{{@votes}}` names the new ones and the
ones that stand. With another number of shards, or without the flag, the slices differ, so
that cell runs again as a whole ("the shard count changed"). The
same holds after a code fix: the shards that stand came from the old code, so when the fix
changes their output, start them again with `--all` or name them with `--run`.

Compute a mean over the merged items, not over the shards' means: shards differ in size.

A rerun (`--from`) keeps the grouping of the flow run it repeats; drafting the file again
needs the flags again (`runq export fr-…` prints them).

## Parameters

Every value goes in `params:` / `sweep:` and lands in the run's `params.json`.
How the code receives it is a choice; decide it per parameter:

- **Command-line flag (the default).** If the parameter belongs to code that will
  ship with the research — a released training script, anything another person
  will run without runq — keep normal engineering practice: the script parses it
  with argparse (or its existing config system), and the flow passes it with
  `{{x}}`, or `{{args}}` for all of them. Then the code runs the same with or
  without runq, and nothing has to be cleaned out before release.
- **`ctx.params` (a shortcut for one-off ablations).** If the researcher says it is
  a temporary test ("just try kl=0.1 for now", "quick ablation"), reading
  `ctx.params.get("kl", 0.0)` directly saves adding a flag. Write the default out:
  it is what every run that leaves the param out uses, and what a hand run
  uses. A bare `ctx.params.get("kl")` raises, so behaviour never silently depends
  on `None`; `ctx.params["kl"]` raises with the available names when a required
  value is missing. When such a parameter turns out to stay, move it to a flag.
- When it is unclear which applies, prefer the flag, or ask the researcher
  whether the parameter is part of what gets released.

Give every `{{x}}` a command names a value; otherwise the draft reports
`command names unknown param(s)`. `{{args}}` writes the rest as `--key=value`, a
swept ref's directory included.

Give each param a scope in project.yaml: `experiment` (the default) makes the cell;
`infra` reaches your code but only changes how it runs (`{ name: server_dp, scope: infra }`:
parallelism, memory fraction, a time budget), so the cell stays the same cell when it
changes; `external` is read only by the scheduler (`{ name: h_rt, scope: external }`;
params the target's `submit_template` uses count as external by themselves). Wrap a flag
that only some runs need in `[[...]]` in the template (e.g. `[[-ar {{param.ar_id}}]]` for a
reservation). `choices`, when present, are enforced. Target precedence: `-t` > the
flow's `target:` > the project's.

## Projects

A **project** is a code base and how it runs (`project.yaml`, registered once), with an
immutable id (`pj-…`) and a renamable name (`runq rename`); commands take either:
`project_name`, `target` (where the code lives), optional `targets` (where it may run),
`working_dir`, default `command`, `environment`, `defaults{gpus_per_task, timeout}`,
`preflight`, `python_env`, `wandb`, `params`. runq reads the file only when you run
`runq project <file>`; run it again after editing (`runq draft` warns when it changed).

Create a separate project when the code base or its Python environment genuinely
differs; a reservation, a resume or a smoke check is part of the study it belongs to.
One directory can hold several projects — e.g. training and evaluation with different
`python_env` — each with its own file (`train.project.yaml`, `eval.project.yaml`) and the
same `working_dir`. Refs do not cross projects; a step that reads another project's run
takes its path as a param.

**Storage** belongs to runq and the researcher: a run lives in
`<data>/<pj-…>/<fr-…>/<tk-…>/`, where `<data>` is the target's `data_path`, or
`<working_dir>/.runq` when unset. Your code takes its paths from runq —
`ctx.output_dir` / `ctx.checkpoint_dir`, or `--output_dir $RUNQ_OUTPUT_DIR` for scripts
without the SDK — so data follows `data_path` instead of landing in the repo. Leave
`RUNQ_OUTPUT_DIR`, `RUNQ_CHECKPOINT_DIR` and `WANDB_DIR` out of `environment` / `env`
(submit rejects them).

## Check content, not just counts

Counts show the loop ran; content shows it ran on the right thing. A real run once
reported throughput for ten hours while the engine served uninitialized weights —
the "first 128 rows done" check counted rows and never read one. Build these habits:

1. Before reporting a rate or widening a run, look at a few actual outputs (decode
   2–3 generations, print a batch, confirm the loss is finite and moving) and confirm
   what was loaded — the load line in the log, the checkpoint path, the parameter
   count or checksum.
2. Give smoke checks content checks: parse rate, expected language, non-empty answers,
   a known-answer sample.
3. Grow in steps: run small, check the outputs, then widen (more questions, cells,
   training steps). When the first batch looks wrong, stop and fix it there.

## Keep the repository easy to read

Each file you add is one more thing the researcher reads or cleans up later. Good defaults:

- Keep flow files together, following the repo's existing layout and AGENTS.md (for
  example `flows/`), one file per study, committed. The file's name is the flow's name
  unless `name:` says otherwise.
- Prefer editing or parametrizing an existing flow or script (a param plus a flag, or
  `ctx.params` for a one-off test) over copying it into a `-v2` / `-fixed` variant; git
  and the flow runs keep the history.
- Use the researcher's words. Cells have no names, so param names and values are what
  their table shows: `recipe: [original, A1]` reads better than a path or four
  hyperparameters. When rows differ in many params, add one param that says what the row
  is, in the words they would write on it. When nothing they said fits, propose a
  word in the draft and let them confirm it there.
- Name flows and tables with 2–4 words that tell them apart from their neighbours; leave
  out what is said around them (project, section) and what runq records (target, date,
  attempt, the bug a retry fixed). The full sentence goes in `description:`, written for
  the researcher.
- Give each table 1–3 `tags:` for what cuts across sections: the kind of run (`train`,
  `eval`, `probe`, `baseline`) and the benchmark (`polymath`). Reuse the words from
  `runq tag ls <project>`; a round or study name is a section, not a tag.
- Bring a submitted plan back into the repo with `runq export fr-… -o flow.yaml`.
- Let runq be the run record — params, logs, results, links, plus the git commit. Write
  a separate handoff or status document when the researcher asks for one.
- Write outputs to `ctx.output_dir` and scratch files inside the run directory, so
  `runq clean` and the dashboard find them.
- Look for an existing helper before writing a new script, and extend it.

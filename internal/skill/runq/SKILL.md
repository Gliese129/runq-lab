---
name: runq
description: >
  Operate runq (runq-lab) — the experiment runner that submits ablation studies
  to HPC schedulers (SGE/UGE, Slurm, PBS) and local GPU executors, runs steps in
  dependency order, tracks every run, and serves a dashboard. Use when the user
  asks for runq, or wants experiments queued on a scheduler, chained (train →
  eval → report), split into shards, packed several to a job, tracked or
  compared as cells of an ablation table; when you write project.yaml /
  flow.yaml or runq targets; or when you read, debug, kill or clean runq runs,
  logs and results. A quick one-off run or a smoke check in the shell you
  already have (an interactive node, a laptop) runs directly.
---

# runq — guide for agents

You drive runq through its CLI; the researcher watches the dashboard. A study is
one flow file plus plain training code. runq handles the order of the steps, the
environment, directories, code sync and bookkeeping. This page is what every
session needs; the references hold the detail.

If you remember `job.yaml`, `--into`, `cells:` or `jb…` ids, that is the model before
0.8; `references/migration.md` shows how each piece is written now.

## Is this a runq run?

- **Through runq**: it goes to a scheduler as part of a study, its result is a cell the
  researcher will compare, or they asked for runq.
- **In your own shell**: a quick one-off or a smoke check. An interactive or free node
  answers faster than the queue. Give runq a smoke check when the scheduler environment
  is what you are testing (node type, reservation, multi-GPU launch), as a step without
  `into:`, so it stays out of every table.

## Start by orienting

```bash
runq --version; runq serve status        # service up? data dir, socket, logs
runq target show                         # targets, and which is the default
runq project ls                          # registered projects
runq ps                                  # recent flow runs
ls project.yaml flows/*.yaml .rsync 2>/dev/null
```

"stopped" → `runq serve -d`. A socket error (`dial unix …`, `connection refused`) is
about this local service, so fix that before looking at the cluster.

## The loop

Edit the flow file → `runq draft` → read what would run → `runq submit`.

```yaml
# flows/kl.yaml — does a KL penalty help, and at what strength?
project: math-rl
section: kl                                  # an existing section; may be left out
params: {group: tga-lab, h_rt: "4:00:00"}    # shared by every step
steps:
  cache:                                     # no into: → in no table
    command: python build_cache.py
  train:
    into: train                              # the table its cells fill
    sweep: {kl: [0, 0.1], seed: [1, 2]}      # 4 cells
    command: python train.py --cache {{@cache}}/outputs --kl {{kl}} --seed {{seed}}
  eval:
    into: eval
    params: {h_rt: "1:00:00"}                # overrides the shared value
    sweep:
      ckpt: "@train[*]"                      # one cell per train run …
      bench: [math, code]                    # … × bench = 8; kl and seed come along
    command: python eval.py --ckpt {{ckpt}}/checkpoints/last --bench {{bench}}
  report:
    command: python report.py {{@eval[bench=math]}}
```

- `{{kl}}` is a param. `{{@cache}}` is the directory of that step's run, and also the
  dependency: a run starts once every run it reads has succeeded.
- `{{@eval[bench=math]}}` picks runs by param; several become several directories
  separated by spaces. `{{@tk-…}}` reads a run the project already has.
- To wait without reading: `after: ["@train"]`, or a join step that has only `wait: [...]`.

**The same file grows with the study.** A missing cell, another seed, one more evaluation
or a retry is this file drafted again: what succeeded or is on its way is reused, the
rest runs. A different question is a new flow file.

**Compare "N to run" with what you meant to add** before you submit, and submit the revision
you read (`--rev N`, printed with the draft). More than that means
the command text, an upstream or a shared param changed → `references/flows.md`, "What
is reused". The same file explains how to plan the tables, and every field.

## One run too long, or many short ones

By default a run is one scheduler job. When that does not fit, regroup on the draft; the
flow file stays about the experiment.

| Situation | Do |
|---|---|
| A run exceeds the time limit, or its items could go in parallel (generation, votes, scoring) | `--shard votes=8`: each run of `votes` becomes 8 runs, one job each, and stays **one cell** |
| Many runs of a few minutes, each waiting in the queue | `--pack eval=4`: 4 runs share one job, one after another; the time limit covers all 4 |

```bash
runq draft flows/votes.yaml --shard votes=8
runq draft edit dr-8f2b0a1c --pack eval=4      # or on a draft you have; 1 undoes it
```

- The script takes its slice from `RUNQ_SHARD` (0-based) and `RUNQ_NUM_SHARDS`:
  `items[shard::num_shards]`. A next step merges the parts: `{{@votes}}` there is all 8
  directories.
- Keep the shard number out of `sweep:` and out of a `for` loop in `command:`. As a param
  it turns every shard into a row of the researcher's table (the draft warns).
- Packing is new on real clusters: start with a small pack, and say that you use it.

A worked example with the merge → `references/flows.md`, "Shards and packs".

## Commands

| Goal | Command |
|---|---|
| Plan (submits nothing) | `runq draft flow.yaml` → `dr-…`: the graph, what runs or is reused and why, checks |
| Submit | `runq submit dr-… --rev N --note "<why>" --json` → `flow_run_id`, `new_runs`, `reused`, `tables`, `url` (repeat-safe) |
| Change a draft | edit the file and draft again, or `runq draft edit dr-… -f flow.yaml` |
| Failed part again | `runq draft --from fr-…`: the failed and killed runs and what reads them, with the file as submitted (of a split run, the failed shards). `--run tk-…` adds a run that succeeded; `--all` takes everything |
| Flow runs / the runs of one | `runq ps` · `runq ps fr-… --json` (`--fresh` looks at the cluster first, `--all` unfolds) |
| One thing by id | `runq show fr-…` (graph, failures) · `ex-…` (table) · `tk-…` (run) · `dr-…` · `pj-…` |
| Where a run's number comes from | `runq show tk-… --inputs` (what it read) · `--detail` (JSON: params, command, directory, scheduler) |
| A run by its place in a table | `'ex-…/#3'`, older: `'ex-…/#3@v2'` (quote the `#`), in `show` and `logs` |
| Wait for a point | `runq wait fr-… --until 'tk-….step>=119' --max 8h --json` |
| Log | `runq logs tk-… -n 200` · `--grep '^step' -n 20` (extended regex) · `fr-…` takes its running or failed run |
| Result rows | `runq view --experiment ex-…` (`--spec` for editable YAML, `--format csv`) |
| Stop | `runq kill fr-…`: the whole flow run; runs another flow run needs go on, and are named |
| The flow file back | `runq export fr-… -o flow.yaml` |
| Sections | `runq section ls <project>` · `runq section create <project> <name>` · `runq section move <section> fr-…` |
| Tags | `runq tag ls <project>` first, then `tags:` on the step · on an existing table: `runq tag ex-… <tag…>` |
| Project / targets / service | `runq project project.yaml` (again after each edit) · `runq target check <name>` · `runq serve restart` |
| Hide / delete | `runq archive fr-…` · `runq clean --run tk-… --show`, then `--yes` |

Any unique prefix of an id works; `ps`, `show` and `logs` also take the name of a flow or
project. `--json` is a compact summary, `--detail` the full payload. From a tool call
`runq logs` prints the tail and returns.

## The model in one screen

| | Id | Is |
|---|---|---|
| project | `pj-…` | a code base with one Python environment (`project.yaml`) |
| section | name | a part of the researcher's report; holds flows |
| flow | section + name | one study, one flow file |
| table ("experiment") | `ex-…` | what one step with `into:` fills |
| cell | `#1`, `#2` | one combination of experiment params. It has no name: its params are the row the researcher reads |
| draft | `dr-…` | a plan in the service's memory; gone after a submit, an hour idle, or a service restart. The file makes it again |
| flow run | `fr-…` | one submit: the runs it started plus the ones it reuses |
| run | `tk-…` | one execution with its own directory, log and results. A cell run again gets v2, v3; the table shows the latest |

## Know what is true

- **`ps`, `show` and `wait` read what the service last saw.** It looks at a cluster about
  every two minutes for starts and ends, and about every five for curves and `step`. So a
  short run can be over while it still says `pending`. `--fresh` looks now; use it when
  the answer matters, and once.
- When runq and the scheduler disagree, or a probe fails, report **unconfirmed** with
  both observations and their times.
- A flow run ends as `done` (no run failed), `partial` (some succeeded, some failed),
  `failed` (none succeeded) or `killed` (someone stopped it, whatever had succeeded). A run
  that ends with `上游失败：tk-…` (upstream failed) never started: go to the run it names.
- `inferred` next to a status is runq's guess: the scheduler no longer lists the run and it left
  no verdict. `provisional` (`"provisional": true` in `--json`) means later evidence can still
  correct it, for up to a day. Look at the log, and report it as unconfirmed, before you rerun
  something expensive.
- A pending run with something under `WAITS ON` waits for that run; with nothing there it is
  queued, by the cluster or by runq at `max_inflight`.
- Take times from `queue_seconds` and `elapsed_seconds`; a missing value is unknown.
- **"success" means exit 0.** To judge the experiment, read content: decode a few
  generations, check the loss is finite, confirm which checkpoint was loaded. Run small,
  check, then widen (`references/flows.md`, "Check content, not just counts").

## Reporting to the researcher

They read your reports between other work, so keep them to 3–5 lines.

1. First line: the conclusion, a state or a number
   (`fr-3e2b91c0 kl: 6/8 done, 1 failed (OOM at step 3k)`).
2. Then the evidence: the id, the cell by its params (`kl=0.1 seed=2`, plus `eval #7` if it
   helps), the dashboard `url` from `--json`, a log line with its time. A small table or
   `latency 100→60 ms, accuracy 90→89%` says more than a paragraph.
3. Say what is **confirmed**, what is **unconfirmed** and why, and the next step if there
   is one. When the cause is unknown, name what would reveal it.
4. Nothing changed since the last check: one line. Reasoning, background and full logs
   wait until they ask.

## Working agreements

1. Submit when the draft matches what you meant: it queues real cluster jobs.
2. Give the dashboard link next to the id when you report a draft to review, a submit, a
   finish or a failure (without a `url` field there is no UI; the id is enough).
3. Let runq carry order, sync, status and setup, and let the scheduler place the work: set
   `gpus:`, read the visible GPUs at runtime, bind ports dynamically.
4. Before `runq kill fr-…`, look at what else it has going: it stops all of it. Ask the
   researcher before `--shared`, which also takes runs from another flow run. To change one
   queued run, weigh letting the rest finish first; what you stop loses its place in the queue.
5. Preview `runq clean` with `--show` and confirm with the researcher: deletion is final,
   and later flow runs may reuse or read those runs. runq keeps the runs that unfinished work
   still reads or reuses, and names what uses them.
6. Leave runq's own files (status.json, run.sh, the database) to runq, and keep secrets in
   `<working_dir>/.env`.
7. Look things up in this order: `runq <cmd> --help`, the references, runq's source.

## Waiting and long runs

Work that only needs a run to *finish* can be a step of the flow: it starts by itself, also
while you and runq's computer are away. For a point in the middle, or to hear about the end,
wait with one call instead of a sleep loop:

```bash
runq wait fr-3e2b91c0 --until 'tk-63b36ff5.step>=119' --until 'report.status==success' --max 8h --json
```

- It returns when a condition holds, a run fails or is killed, everything has ended, or
  `--max` passes (default 30m); without `--until`, also at any status change. `outcome` is the
  main reason (`failed` > `until` > `finished` > `changed` > `timeout`), `runs` the runs behind it.
- Conditions use `step` (the last `runq.log(..., step=)`) and `status`: of one run
  (`tk-63b3.step>=119`), of a flow step that has a single run (`report.status==success`),
  or of any watched run (`step>=119`). For a file the run writes, wait on the step that
  writes it.
- Expect it a few minutes after the fact (see "Know what is true"). `last_refresh` is when the
  service last reached the cluster; `null` means unknown, so treat the answer as unconfirmed.
- Run it in the background where your tool can (Claude Code: `run_in_background`);
  otherwise pick a `--max` below your command timeout and call again after a `timeout`. It
  retries a lost service until `--max`, then exits 1.

### While the researcher is away

Agree on these once, before a long unattended stretch, and keep the answers with the
live state (the project's notes, or the flow file's `description:`):

- **Goal and stop**: what counts as done, the deadline, whether healthy runs go on after it.
- **Exploration**: whether you may go beyond the plan (extra cells, other hyperparameters,
  more resources). Without a yes, stay on the plan and keep the ideas for the report.
- **Failed artifacts**: keep everything, small files only, or one report. That answer is the
  confirmation `runq clean` needs for failed runs in this stretch.

Then work by priority. **Compute first**: allocated GPUs and reservation hours are paid for
whether they work or idle, so submit approved follow-ups ahead of time as steps, and plan
saves and evaluation before the walltime ends. **The researcher's attention next**: notify on
completion, a fault fixed, a deviation to decide, or compute you cannot keep busy. **Tokens
last**: a quiet check is one `runq wait` or `runq ps fr-… --json`.

- **Fault** — the plan cannot run as written (crash, OOM, quota, wrong weights, corrupted
  outputs, a bug in the code or the evaluation). Fix it without asking: its own commit, a
  small run to check, then draft again, resuming from the last clean checkpoint where the
  code can. Stop a flow run that only burns hours. Record cause and evidence. If the same
  fix fails twice, notify with what you tried.
- **Deviation** — the run would answer a different question (recipe, data, model, metrics,
  stop rule, other resources). Report and wait; meanwhile keep compute on what is approved. A
  scientific stop rule that triggers is neither: stop as it says, and report.
- **After a transition, read content.** After a checkpoint save, a resume, an eval switch or
  a new stage, decode 2–3 samples and check language, reward and loss; counts alone let a
  broken stage run on unnoticed.
- **Keep your own commands bounded.** Hand long work (verification, statistics, data prep) to
  a step, or to a detached command that writes a log. Where the site has free interactive
  nodes, use their detached form (on TSUBAME: `iqrsh` with a command).
- **Keep the service outside your shell.** On `connection refused`, run `runq serve -d` once; if
  it does not stay up (sandboxes may reap it), ask the researcher to start it from a terminal.

## Curves and results

- `runq.log(..., step=)` writes training curves; `runq.result(...)` writes the rows a table
  shows, into the table of the step that ran it. Scoring is a step with `into:` that reads the
  runs it scores.
- Log the 3–6 curves that answer the experiment's question first; per-sample values go to
  `runq.result` or a file, diagnostics to a `log_group` of their own → `references/sdk.md`.
- On the dashboard the researcher arranges a results table themselves: the order of the
  grouping, column widths, errors, best values, a heat colouring. Save a view when the *content*
  should differ (a mean over seeds, a pivot, a baseline, a LaTeX table) → `references/views.md`.

## References

`runq skill show references/<file>` prints any of them.

- `flows.md` — plan the tables, every field, refs, reuse, shards and packs, parameters, repository habits
- `setup.md` — wrapper scripts → runq config, code freshness and `.rsync`
- `hpc.md` — targets, templates, SSH, reservations
- `views.md` — results tables, saved views, paper tables, charts, scoring
- `sdk.md` — params, `runq.log`, `runq.result`, `runq.stats`, directories, W&B
- `troubleshooting.md` — error message → what to do
- `migration.md` — job.yaml → flow.yaml, older command names, tables moved from the older model

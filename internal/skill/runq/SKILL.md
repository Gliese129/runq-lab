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

# runq — guide for agents (two-layer model: flow.yaml, fr-, tk-, ex-)

You drive runq through its CLI; the researcher watches the dashboard. A study is
one flow file (`flow.yaml`) plus plain training code; runq handles the order of
the steps, the environment, directories, code sync and bookkeeping. This page is
what every session needs; the references hold the detail.

You remember `job.yaml`, `--into`, `cells:` or `jb…` ids? That is the earlier
model; `references/migration.md` shows how each piece is written now.

## Is this a runq run?

Use runq when the run goes through a scheduler (qsub/sbatch, a reservation) as part
of a study, when its result is a cell the researcher will compare, or when they
asked for runq. Run directly in your shell for a quick one-off and for smoke
checks: an interactive or free node answers faster than the queue. Give runq a
smoke check when the scheduler environment itself is in question (node type,
reservation, multi-GPU launch), as a step without `into:`, so it stays out of
every table.

## Start by orienting

```bash
runq --version; runq serve status        # service up? data dir, socket, logs
runq target show                         # targets + which is default
runq project ls                          # registered projects
runq ps                                  # recent flow runs
ls project.yaml flows/*.yaml .rsync 2>/dev/null
```

If `runq serve status` says "stopped", run `runq serve -d`. A socket error
(`dial unix … no such file`, `connection refused`) points at the local service, so
start or restart it before looking at the cluster. When you look after a run
while the researcher is away, read "Waiting and long runs" below first.

## A flow file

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

- `{{kl}}` is a param. `{{@cache}}` is the directory of that step's run. A ref is
  also the dependency: the run starts once every run it reads has succeeded.
- `{{@eval[bench=math]}}` picks runs by param; several become several directories
  separated by spaces. `{{@tk-…}}` reads a run the project already has.
- `ready: {wait: ["@cache", "@train"]}` is a join: a step with no command that
  others wait on. `after: ["@ready"]` waits without reading; keep it for the few
  cases where the command names no directory of the upstream.

Planning the tables, every field, reuse rules → `references/flows.md`.

## Split a long run, pack short ones

By default every run is one scheduler job. When that does not fit, regroup on the
draft; the flow file stays about the experiment:

| Situation | Do |
|---|---|
| One run is too long for the time limit, or could go in parallel (generation, votes, scoring many items) | `--shard votes=8`: each run of `votes` becomes 8 runs, one job each, and stays **one cell** |
| Many runs of a few minutes, each waiting in the queue | `--pack eval=4`: 4 runs share one job, one after another; the time limit covers all 4. New: start with a small pack |

```bash
runq draft flows/votes.yaml --shard votes=8
runq draft edit dr-8f2b0a1c --pack eval=4      # or on a draft you have; 1 undoes it
```

The script takes its slice from `RUNQ_SHARD` (0-based) and `RUNQ_NUM_SHARDS`:
`items[shard::num_shards]`. runq keeps the shards' outputs side by side and does not
add up their numbers, so a next step merges them: `{{@votes}}` there is all 8
directories, separated by spaces. An example with the merge → `references/flows.md`,
"Shards and packs".

Leave the shard number out of `sweep:` and out of a `for` loop inside `command:`. As a
param it makes every shard a row of the researcher's table; the draft warns when it
sees `shard`, `shard_id` or `shard_index` there.

## Commands

| Goal | Command |
|---|---|
| Plan (submits nothing) | `runq draft flow.yaml` → `dr-…`: the graph, each run marked run or reuse with the reason, checks |
| Submit the draft | `runq submit dr-… --note "<why>" --json` → `flow_run_id`, `new_runs`, `reused`, `tables`, `url` (repeat-safe) |
| Change a draft | edit the file and draft again, or `runq draft edit dr-… -f flow.yaml` · drop one: `runq draft discard dr-…` |
| Add cells or steps | edit flow.yaml, `runq draft flow.yaml`: what already succeeded or is on its way is reused |
| Run again | `runq draft --from fr-…`: only the failed and killed runs (of a split run, the failed shards) and what reads them · `--run tk-…`: that run too, although it succeeded · `--all`: everything. Uses the file as submitted; after editing flow.yaml, draft the file, which runs failed cells again as well |
| Split a long run / pack short ones | on the draft: `--shard step=N` / `--pack step=N` (section above) |
| Flow runs / the runs of one | `runq ps` · `runq ps fr-… --json` (`--fresh` probes the scheduler first, `--all` unfolds) |
| One thing by id | `runq show fr-…` (graph, failures) · `ex-…` (table) · `tk-…` (run) · `dr-…` · `pj-…`; `--json` on any of them |
| What a run read | `runq show tk-… --inputs` |
| Params, command, directory, scheduler fields | `runq show tk-… --detail` (JSON) |
| A run by its place in a table | `'ex-…/#3'`, older: `'ex-…/#3@v2'` (quote the `#`), in `show` and `logs` |
| Wait for a point (instead of sleep loops) | `runq wait fr-… --until 'tk-….step>=119' --max 8h --json` |
| Log tail / matching lines | `runq logs tk-… -n 200` · `runq logs tk-… --grep '^step' -n 20` (extended regex) |
| Result rows | `runq view --experiment ex-…` (`--spec` for editable YAML, `--json`, `--format csv`) |
| Stop | `runq kill fr-…`: the whole flow run. Runs another flow run needs too go on; the output names them and who needs them (`--shared` stops those as well) |
| The flow file back | `runq export fr-… -o flow.yaml` |
| Sections | `runq section ls <project>` · `runq section create <project> <name>` · `runq section move <section> fr-…` |
| Tags of a table | `runq tag ls <project>` first, then `tags:` on the step · existing: `runq tag ex-… <tag…>` |
| Register / update a project | `runq project project.yaml` (run it again after editing the file) |
| Targets / service | `runq target show [name]` · `runq target check <name>` · `runq serve -d` · `runq serve restart` |
| Hide / delete | `runq archive fr-…` · `runq clean --run tk-… --show`, then `--yes` |

Any unique prefix of an id works, and `ps`, `show` and `logs` also take the name of a
flow or project (`runq ps 10431`). `--json` is a compact summary; add `--detail`
for the full payload. `runq logs` follows only at a terminal; from a tool call it
prints the tail (add `--timeout 2m` for a bounded follow).

## The model in one screen

What the researcher reads:

- **project** (`pj-…`) = a code base and its one Python environment (`project.yaml`).
- **section** = a part of the researcher's report; it holds flows.
- **flow** = one study = one flow file, known by its section and name.
- **table** (`ex-…`, "experiment") = what one step with `into:` fills.
- **cell** (`#1`, `#2`, …) = one combination of experiment params. It has no name:
  its params are its identity, so they are the row the researcher reads.

What runs:

- **flow run** (`fr-…`) = one submit: the runs it started plus the earlier ones it reuses.
- **run** (`tk-…`) = one execution with its own directory, log and results. A cell
  run again gets a new version (v2, v3), and the table shows the latest run.
- **draft** (`dr-…`) = a plan in the service's memory. Submitting or discarding ends
  it, and so does an hour without activity or a service restart; make it again from the file.

The loop is always the same: edit the file → `runq draft` → read which runs start
and which are reused → `runq submit`. A missing cell, another seed, one more
evaluation or a retry is the same flow file drafted again; a different question
is a new flow file. Before you submit, compare "N to run" with what you meant
to add: more than that means a command, an upstream or a shared param changed
(`references/flows.md`, "What is reused").

## Know what is true

- `runq ps` is a cached snapshot with observation times; `--fresh` probes once.
  When runq and the scheduler disagree, or a probe fails, report the result as
  **unconfirmed** with both observations and their times.
- A flow run that has ended is `done` (no run failed), `partial` (some succeeded,
  some failed), `failed` (none succeeded) or `killed` (someone stopped it, whatever had
  succeeded by then). A run whose upstream failed ends as `failed` with
  `上游失败：tk-…` (upstream failed): go to the run it names.
- `WAITS ON` in `runq ps fr-…` says which upstream a pending run waits for; a pending run
  with nothing there is queued (by the cluster, or by runq at `max_inflight`).
- Times: `queue_seconds`, `elapsed_seconds` (and `scheduler_seconds` under
  `--detail`); treat a missing value as unknown rather than reading file mtimes
  or W&B runtime.
- "success" means exit 0. To judge the experiment, read the output the researcher
  cares about (`runq logs --grep`, the result file) — and look at content, not only
  counts: decode a few generations, check the loss is finite, confirm the loaded
  checkpoint. Grow in steps: run small, check, then widen (`references/flows.md`
  has the checks that catch silent failures).

## Reporting to the researcher

The researcher reads your reports between other work, so keep them short.

1. Make the first line the conclusion: a state or a number
   (`fr-3e2b91c0 kl: 6/8 done, 1 failed (OOM at step 3k)`).
2. Follow with the evidence in a few lines — usually 3–5 lines in all: the flow run
   or run id, the cell by its params (`kl=0.1 seed=2`, plus `eval #7` if it helps),
   the dashboard `url` from `--json`, a log line with its time.
3. Prefer a small table or `conditions → metric → value` to a paragraph; give
   tradeoffs as tradeoffs (`latency 100→60 ms, accuracy 90→89%`).
4. Mark what is **confirmed**, what is **unconfirmed** (and why), and the **next
   step** in one line when there is one.
5. When the cause is unknown, say so and name what would reveal it; express
   uncertainty through its source ("probe failed at 14:02").
6. When nothing changed since the last check, send one line.
7. Keep your reasoning, background and the full log for when the researcher asks.

## Working agreements

1. Draft first; submit when the plan matches what you meant — `runq submit dr-…` queues real cluster jobs.
2. Check state when there is a reason (one `runq ps fr-… --json`); the researcher follows progress on the dashboard.
3. Put the dashboard link next to the id when you report a draft to review, a submit, a finish or a failure (no `url` field means no UI; the id alone is fine).
4. Use runq's built-ins for order, sync, status and setup, so there is one source of truth.
5. Let runq and the scheduler place work: set `gpus:`, read visible GPUs at runtime, bind ports dynamically.
6. Before `runq kill fr-…`, look at what else that flow run has going: it stops all of it, except runs that another flow run needs too. Read which ones it kept, and ask the researcher before `--shared`: the other flow run loses them. To change one queued run, weigh letting the rest finish first; after a kill, `runq draft --from fr-…` picks up the rest (queue time restarts); runs still being cancelled already count as killed.
7. Leave runq's files (status.json, run.sh, the database) to runq.
8. Look things up in this order: `runq <cmd> --help`, `runq skill show references/<file>`, then runq's source.
9. Keep secrets in `<working_dir>/.env`.
10. Preview `runq clean` with `--show` and confirm with the researcher; deletion is irreversible, and later flow runs may reuse or read those runs.

## Waiting and long runs

When the next step depends on a run reaching a point — a step, a checkpoint, the
end — wait with one call:

```bash
runq wait fr-3e2b91c0 --until 'tk-63b36ff5.step>=119' --until 'report.status==success' --max 8h --json
```

Work that only needs a run to *finish* can be a step of the flow instead: it
starts by itself, also while you and runq's computer are away. Use `runq wait` for a
point in the middle (an eval at step 119) and to hear about the end.

It prints the main reason it returned (`outcome`, by priority `failed`,
`until`, `finished`, `changed`, `timeout`), every run behind any reason
in that round with its status and training step, the conditions that hold
(`matched`), and counts by status. Without `--until` it also returns at any status
change. It reads the local runq service, so more waiters add no SSH and your
context gets a few lines. `last_refresh` is when the service last reached the
scheduler; `null` means unknown — treat the answer as unconfirmed.

- Write conditions on `step` (the training step) and `status`: for one run
  (`tk-63b3.step>=119`), for a flow step that has a single run
  (`report.status==success`), or for any watched run (`step>=119`). When you wait
  for a file the run writes, wait on the training step that produces it. `step` is
  the last `runq.log(..., step=)`; a script that logs no step can start doing so.
- A run that fails or is killed during the wait always ends it, so you can
  wait on the mainline run and still hear about the others.
- A dropped connection to the service (a VPN blip on a login node) is retried
  until `--max` (default 30m); only if the service stays unreachable to the end
  does it exit 1 with the time it was last reached.
- Run it in the background where your tool can (Claude Code: `run_in_background`,
  which wakes you when it exits); otherwise pick a `--max` below your command
  timeout and call again after a `timeout`. Each call costs one short reply.

### While the researcher is away

Agree on these once, before a long unattended stretch, and keep the answers
with the live state (a slotledger version, or the flow file's `description:`):

- **Goal and stop**: what counts as done, the deadline (reservation end, date),
  and whether healthy runs keep going after it.
- **Exploration**: whether you may go beyond the plan (extra cells, other
  hyperparameters, more resources). Without a yes, stay on the plan and keep the
  ideas for the report.
- **Failed artifacts**: keep everything, small files only (log, params, config,
  metrics, status, a few samples), or one report file. That answer is the
  confirmation `runq clean` needs for failed runs in this stretch.

Then work by priority. **Compute first**: allocated GPUs and reservation hours are
paid for whether they work or idle, so submit the approved follow-ups as steps of
the flow ahead of time, and plan saves and evaluation before the walltime ends.
**The researcher's attention next**: notify on completion, a fault fixed,
a deviation that needs a decision, or compute you cannot keep busy; stay quiet
otherwise. **Tokens last**: a quiet check is one `runq wait` or `runq ps fr-… --json`.

- **Fault** — the plan cannot run as written (crash, OOM, quota, wrong weights,
  corrupted outputs, a bug in the driver or the evaluation). Fix it without asking:
  fix in its own commit, check on a small run, then draft the flow again
  (`--from fr-…`; resume from the last clean checkpoint where the code can),
  and record cause and evidence. Stop a flow run that only burns hours. If the
  same fix fails twice, notify with what you tried.
- **Deviation** — the run would answer a different question (recipe, data, model,
  metrics, stop rule, other resources, unapproved exploration). Report and wait;
  meanwhile keep compute on what is approved. A scientific stop rule that triggers
  is neither: stop as the rule says and report.
- **After a transition, read content.** Right after a checkpoint save, a resume, an
  eval switch or a new stage, decode 2–3 samples and check language, reward and
  loss; counts and log tails alone let a broken step run on unnoticed.
- **Keep commands bounded.** Hand long work (verification, statistics, data prep)
  to a step of the flow or a detached command that writes a log, then read the
  result later. Where the site has a free interactive node, use its detached form
  (TSUBAME: `iqrsh` with a command; others: `references/hpc.md`).
- **Keep the runq service outside your shell.** On `connection refused`, run
  `runq serve -d` once; if it does not stay up (sandboxes may reap background
  children), ask the researcher to start it from a terminal.

## Curves and results

Use `runq.log` for training curves and `runq.result` for the rows a table shows;
`runq.link("wandb", run)` right after `wandb.init(**ctx.wandb_like_cfg)`. A result
lands in the table of the step that wrote it, so scoring is a step with `into:`
that reads the runs it scores. Declare a view once, then read `runq view <name>`
at each check.

Curves are read by a person, so choose them like figures: decide the 3–6
mainline curves that answer the experiment's question and log them first (the
Curves tab keeps first-logged order), then suggest them to the researcher as
pins. One chart answers one question; per-question and per-sample values go to
`runq.result` or a file; diagnostics (perf, memory) get a `log_group` of their
own; every `runq.log` carries `step=` with the same meaning in every cell.
Details → `references/sdk.md`.

## References

- flow.yaml: planning the tables, every field, refs, reuse, shards and packs, parameters, repository habits → `references/flows.md`
- Setup: wrapper lines → runq config, code freshness and `.rsync` → `references/setup.md`
- HPC targets, templates, SSH, reservations → `references/hpc.md`
- Views, paper tables, charts, scoring → `references/views.md`
- SDK: params, `runq.log`, `runq.result`, `runq.stats`, directories, W&B → `references/sdk.md`
- Error message → what to do → `references/troubleshooting.md`
- job.yaml → flow.yaml, older command names, tables moved from the old model → `references/migration.md`

(`runq skill show references/hpc.md` prints any of them.)

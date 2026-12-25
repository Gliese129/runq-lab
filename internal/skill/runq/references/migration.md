# From job.yaml to flow.yaml, and older command names

Read this when a job.yaml has to run on today's runq, when a command or term you
remember is refused, or before adding to a table that was moved from the older model.

## Rewriting a job.yaml

Before, three files submitted by hand, one after another:

```yaml
# votes.job.yaml                        # train.job.yaml
project: math-rl                        project: math-rl
name: screening votes                   name: KL penalty
command: python votes.py                command: python train.py --cache {{cache}} {{args}}
fixed_params: {h_rt: "1:00:00"}         fixed_params: {h_rt: "4:00:00", cache: /gs/…/tk12ab/outputs}
                                        cells:
                                          - {cell: base, kl: 0}
                                          - {cell: A1, kl: 0.1, lr: 2.0e-6}
# eval.job.yaml: the same cells again, ckpt: /gs/…/tk34cd/checkpoints/last typed in per cell
```

Now one flow file:

```yaml
# flows/kl-penalty.yaml
project: math-rl
params: {h_rt: "1:00:00"}
steps:
  votes:                                # was a job; nobody compares it → no into:
    command: python votes.py
  train:
    into: KL penalty                    # was name:
    params: {h_rt: "4:00:00"}           # was fixed_params:
    sweep:                              # was cells:; the name becomes a param
      - {recipe: [base], kl: [0]}
      - {recipe: [A1], kl: [0.1], lr: [2.0e-6]}
    baseline: {recipe: base}
    command: python train.py --cache {{@votes}}/outputs {{args}}   # the path became a ref
  eval:
    into: KL penalty eval
    sweep: {ckpt: "@train[*]", bench: [math, code]}
    command: python eval.py --ckpt {{ckpt}}/checkpoints/last --bench {{bench}}
```

`{{args}}` passes every param the command does not name, so `--recipe=base` reaches
train.py; write the flags out when the script refuses an extra one.

| job.yaml | flow.yaml |
|---|---|
| `name:` | `into:` (the table); the study is the file |
| `fixed_params:` | `params:`, shared or on the step |
| `cells:` / `cell: A1` | a list under `sweep:`, one mapping per row; the name becomes a param of your choice |
| `sweep:` `grid` blocks | one mapping: `sweep: {kl: [0, 0.1], seed: [1, 2]}` |
| `sweep:` `list` blocks (zip) | a list of mappings, one per row |
| `overrides: {gpus_per_task, timeout, env}` | `gpus:`, `timeout:`, `env:` on the flow or a step |
| `baseline: <cell>` | `baseline: {recipe: base}` on the step |
| `note:` | `runq submit dr-… --note "…"` |
| `needs_code:` | none; say it in the report |
| `--into ex… `, `--rerun <cell>` | draft the same file again; `runq draft --from fr-… --run tk-…` |
| a run directory typed into a command | `{{@step}}`, `{{@tk-…}}` |

## Commands

| Before | Now |
|---|---|
| `draft job.yaml --into ex…` | edit flow.yaml, `runq draft flow.yaml` |
| `draft ps`, `draft expire` | none: a draft lives an hour; `runq draft flow.yaml` makes it again |
| `ps ex…`, `wait ex…`, `kill ex…`, `export ex…` | the same with the flow run, `fr-…` |
| `kill tk…` | `runq kill fr-…` (whole flow runs; shared runs go on unless `--shared`) |
| `logs ex…/<cell>@v2`, `show ex…/<cell>` | `runq logs 'ex-…/#3@v2'`, or the `tk-…` |
| `rename ex…` | `into:` in the file names the table; a new name is a new table |
| `section move <section> ex…` | `runq section move <section> fr-…` (moves the flow) |
| `clean --experiment ex…` | `runq clean --flow-run fr-… --show`, or `--run tk-…` |
| ids without a hyphen (`ex57139a4d`) | `ex-57139a4d`; directories on disk keep their old names |
| `daemon`, `sweep`, `run`, `status`, `best`, `collect`, `results`, `consumer`, `task`, `job` | `runq serve`, `runq draft`, `runq ps`, `runq view`, `runq show` |

## SDK

| Before | Now |
|---|---|
| `runq.report`, `runq.record`, `.record()` | `runq.log`, `runq.result`, `.result()` (the old names still work, with a DeprecationWarning) |
| `ctx.link_wandb(run)`, `ctx.job_id`, `runq.job()` | `runq.link("wandb", run)`, `ctx.experiment_id`, `runq.experiment()` (same) |
| `runq.params`, `runq.seed`, `get_ctx`, `Context`, `ParamDict` | `ctx = runq.context()`, then `ctx.params`, `ctx.seed` |
| `runq.experiment("<experiment dir>")`, `ctx.job_tasks()` | `runq.experiment("ex-…")`, or `runq.read_run(dir)` for a run's directory |
| `safe_save` | `runq.utils.atomic_write(path)` |
| `best_checkpoint`, `latest_checkpoint`, `latest_report_metrics` | read `{{@step}}/checkpoints/…`, or the run's `metrics.jsonl` |
| `early_stop`, `Decision`, `patience`, `threshold`, `convergence`, `is_preempted`, `runq.preempted` | in the training code |
| `runq.range`, `runq.loop`, `runq.epoch` | plain Python loops with `runq.log(..., step=)` |

## Moving the database

runq 0.8 does not open a database of the older model; it says so when the service starts.
Stop the service, move the old file away and let `runq-migrate` (a release asset) write the new
one. Old runs keep their directories; the old file is never changed.

```bash
runq serve stop                                    # runq serve status prints the data dir
mkdir -p ~/runq-0.7 && mv ~/.local/share/runq/runq.db* ~/runq-0.7/
runq-migrate -from ~/runq-0.7/runq.db -to ~/.local/share/runq/runq.db
runq serve -d
```

This is the researcher's data: agree on it with them first, best while nothing is running.

## Adding to a table moved from the older model

Those cells carry their former name as an experiment param, `cell`. It is part of
what the cell is, so a row needs it too, or it counts as another cell:

1. `runq show ex-…` lists the cells and the flow runs that wrote them.
2. `runq export fr-… -o flows/<name>.yaml` writes the flow file of the latest one (some
   archived ones have none: write the file by hand, with the same `section:`, `name:`,
   `into:` and `command:`).
3. Add the row with every param the others have, `cell:` included:

   ```yaml
   sweep:
     - {cell: [original], model: [qwen3-8b]}
     - {cell: [A1], model: [/gs/…/a1]}
     - {cell: [A1 seed 2], model: [/gs/…/a1-s2]}    # new
   ```

   When the file had a single cell, `cell:` sits in the step's `params:`: move it to
   `sweep:` together with what differs.
4. `runq draft` should reuse the old rows and run only the new one. If it wants
   to run the old ones, a param or the command text differs; compare with
   `runq show tk-… --detail`.

With `{{args}}` in the command, the script receives `--cell=…` as well. Views refer to
these names as `param.cell`.

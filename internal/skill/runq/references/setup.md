# Setup: what runq declares for you, and code freshness

Read this when a project has a wrapper script, when you set up the environment,
or before submitting to a target other than the one holding the code.

## Let runq carry the setup

A wrapper script around the command is usually doing things runq can declare.
Moving them into YAML keeps the command a plain `python train.py`, makes each
setting visible in the draft's preview, and applies it the same way to every run:

| Typical wrapper line | Declare it in runq |
|---|---|
| `export HF_HOME=… OMP_NUM_THREADS=…` | project `environment:` (the flow's or a step's `env:` for less than the project) |
| `source .env`, tokens | `<working_dir>/.env` — sourced at every run's start, never stored |
| `cd $PROJECT` | already done — runs start in `working_dir` |
| `module load cuda/…`, cluster profile | the target's `env_setup` in `~/.runq/config.yaml` (runs before every run) |
| `source .venv/bin/activate` | `python_env: { type: uv, path: .venv }` (or `venv`; conda: `{ type: conda, name: … }`) |
| one-off install / model download | project `setup_command` (once per submit, on the login node) |
| `mkdir -p $OUT $CKPT` | already done — `ctx.output_dir` / `ctx.checkpoint_dir` exist at start |
| `test -f …`, `python -c 'import x'` | a short run of the same command on an interactive node; `preflight: { hf: [repo] }` for models that must be cached |
| building `--lr $LR --seed $SEED` | `params:` / `sweep:`, passed as `{{args}}` (or `ctx.params` for a one-off test) |
| choosing `--resume` | a step that reads the earlier run: `--resume_from {{@tk-…}}/checkpoints/<name>` |
| `qsub -hold_jid`, "wait for the job, then submit the next" | a ref: `{{@train}}` in the next step's command |
| train → eval → report in one script, skipping what is done | one step per stage; a draft reuses the stages that succeeded |
| splitting one job by index | `--shard step=N` on the draft; the script reads `RUNQ_SHARD`, `RUNQ_NUM_SHARDS` |
| rsync to another cluster | project `targets:` + `<working_dir>/.rsync` (mirrored on submit) |
| waiting on `qstat` | `runq ps fr-… --json` when there is a reason to look |

A few needs have no runq feature: a deadline derived from the walltime, starting a
step at a training step of a running one (use `runq wait`), GPU telemetry. Implement
those in the training code (Python) where possible, and
mention it in your report so the researcher knows where that logic lives.

Scoring is a step too: it reads the runs it scores (`ckpt: "@train[*]"`, or
`{{@eval[…]}}`) and writes `runq.result` rows into its own table; see
`references/views.md`.

## Code freshness

`submit` runs the project tree as it is on the target at that moment. With
`targets:` + `.rsync`, submitting to a non-source target mirrors the selected files
first; otherwise sync your edits to the target before submitting and say so. Editing
code does not make runq run a cell again: name the runs whose results it changes
(`references/flows.md`, "What is reused").
`.rsync` uses rsync include-file semantics: `/src/**` whole tree,
`/configs/**.yaml` files, `/data/` traversal only, `!pattern` always excludes.

# Configuration reference — project.yaml & flow.yaml

- **project.yaml** is a code base and how it runs: the code directory, the target, the
  environment, defaults. Registered with `runq project <file>`; runq reads it only then, so
  run the command again after an edit (`runq draft` warns when the file has changed).
- **A flow file** (`flows/<name>.yaml`) is one study: steps, what they sweep and read, and
  the tables they fill.
- `~/.runq/config.yaml` holds the targets ([hpc.md](./hpc.md)).

One directory may hold several projects (say, training and evaluation with different
environments): give each its own file (`train.project.yaml`, `eval.project.yaml`).

A flow runs on `-t` > the flow's `target:` > the project's `target:`.

## project.yaml

```yaml
project_name: resnet50
target: server-a                   # authoritative project filesystem
targets: [server-a, server-b]      # allowed submit/sync destinations
working_dir: /home/user/experiments/resnet50   # must exist at submit time
command: python train.py {{args}}   # optional: for steps without a command:
environment:                    # exported into every run; in HPC mode also
  WANDB_PROJECT: resnet-exp     # prefixed onto the submit command, so
                                # $VAR references in submit_template resolve

params:                         # optional: what each param is
  - {name: lr, type: float}
  - {name: optimizer, type: str, choices: [adam, sgd]}
  - {name: h_rt, type: str, scope: external}  # only the scheduler reads it
  - {name: server_dp, type: int, scope: infra}  # reaches the code; changes only how it runs
  - {name: debug_flag, type: bool, style: flag}

defaults:
  gpus_per_task: 1

setup_command: hf download {{base_model}}   # optional; runs ONCE per submit,
                                # before anything is persisted; may use the
                                # flow's shared params; failure aborts

job_name: "rq-{{run_id}}"       # the scheduler job name ({{name}} in submit_template):
                                # params, {{project}}, {{step}}, {{run_id}},
                                # {{flow_run_id}}; always sanitized. Shown: the default

# Secrets: <working_dir>/.env is sourced at each run's start and NEVER stored by
# runq (explicit environment: wins). There is no env_file key anymore.

# wandb:                        # optional; runq writes wandb_config.json per
#   project: my-experiment      # run; the SDK folds it into ctx.wandb_like_cfg
#   entity: my-team
#   tags: [vision, baseline]
#   mode: online
```

### Cross-target project sync

`target` is the project's single source of truth. `targets` declares every
machine on which the project may run and must include `target`. Before a submit
to another declared target, runq mirrors the project through the daemon using
`<working_dir>/.rsync`; the target machines do not need network access to
each other.

`.rsync` is a whitelist in the style of `rsync --include-from=.rsync
--exclude='*'`, with `!` rules for exclusions:

```gitignore
/src/**
/configs/**.yaml
/data/
/data/*.jsonl
/train.py
!/src/private/
!/configs/local.yaml
```

Blank lines and `#` comments are ignored. Patterns are relative to
`working_dir`; `*`, `?`, and `**` are supported. As in rsync, an included
directory pattern (`/data/`) only permits traversal — it does not select the
files inside; use `/src/**` for a whole tree. Exclusions always win (unlike
rsync's first-match order), and an excluded directory is never walked. Files
selected by the whitelist are overwritten and stale selected files are
deleted, while every other destination file is untouched. `.runq/` and `.git/`
are never traversed. Symbolic links selected for sync are rejected explicitly.

### Params: `scope`, `type`, `choices`

Any param of a flow may be used without being declared. Declaring one says more about it:

- `scope: experiment` (the default): it makes the cell.
- `scope: infra`: it reaches the command but only changes how a cell runs (parallelism,
  GPU memory fraction, workers). A cell stays the same cell when it changes.
- `scope: external`: only the scheduler reads it (walltime, reservation, node kind). It
  stays out of the command and of the cell. Params that the target's `submit_template`
  uses are external by themselves.
- `type` (`int`, `float`, `bool`) and a nonempty `choices` are checked at the draft.
- `style: flag` makes `{{args}}` write `--debug_flag` when it is true, and nothing otherwise.

Default values belong in code: argparse defaults, or `ctx.params.get("lr", 1e-3)`.

### Python environments

```yaml
python_env: { type: uv, path: .venv }      # or { type: venv, path: .venv } / { type: conda, name: myenv }
```

runq activates it around the run's command. Without `python_env` the command
runs with whatever `PATH` the run inherits (`environment:`, `setup_command`,
`.env`); nothing is auto-detected.

## flow.yaml

```yaml
project: resnet50               # required; runq draft -p overrides it
section: optimizer study        # an existing section; default: the project's rules, else unsorted
name: optimizer                 # default: the file's name without .yaml
description: Does SGD catch up with Adam once the batch size is right?
target: server-a                # default: the project's
params: {epochs: 5}             # shared by every step
env: {OMP_NUM_THREADS: "8"}     # over the project's environment:
gpus: 1                         # per run; default: the project's gpus_per_task
timeout: 6h                     # default: the project's

steps:
  prep:
    command: python prepare.py --out $RUNQ_OUTPUT_DIR
  train:
    into: training              # the table it fills; unique within the flow
    description: final training loss per recipe
    tags: [train]
    baseline: {optimizer: adam, lr: 0.001}   # params that name one cell; default: the first
    sweep: {optimizer: [adam, sgd], lr: [0.001, 0.01]}
    command: python train.py --data {{@prep}}/outputs {{args}}
    params: {epochs: 10}        # over the shared params
    gpus: 4                     # gpus, timeout and env over the flow's
  eval:
    into: evaluation
    sweep: {run: "@train[*]", split: [val, test]}
    command: python evaluate.py --ckpt {{run}}/checkpoints/last.json --split {{split}}
  ready: {wait: ["@train", "@eval"]}
  report:
    command: python report.py {{@eval[split=test]}}
    after: ["@ready"]
```

Unknown fields are errors. `runq draft <file>` shows the expansion; nothing is
submitted or synced by it. Annotated files to copy: [examples/](../examples/).

### Steps

A step has a `command:` (or uses the project's) and becomes one run per combination of its
sweep, or a single run without one. With `into:` its runs fill a table, otherwise they
are in none. `baseline:`, `tags:` and `description:` belong to the table.

A step with only `wait:` is a **join**: it runs nothing, and whoever waits for it waits for
everything it lists.

### Command placeholders

| Placeholder | Expands to |
|---|---|
| `{{lr}}` (any param) | its value, anywhere, even inside quoted strings; a param without a value is an error |
| `{{args}}` | `--key=value` for every param the command does not name, except external ones |
| `{{@step}}` | the directory of each run of that step, separated by spaces |
| `{{@step[lr=0.01]}}` | only the runs with these params: `[lr=0.01, split=[val, test]]`, or `[lr={{lr}}]` for this run's own value |
| `{{@tk-5e6f7a8b}}` | the directory of a run the project already has |

Every param is also in the run's `params.json` and `ctx.params`, named or not.
`{{param.x}}` belongs to the target's `submit_template`.

A step that names several runs gets several directories, so `{{@train}}/outputs` is right
for one run only; for more, pass `{{@train}}` and let the script add the subpath.

### Sweep

A mapping is a grid: the product of its axes. A list of mappings is several grids side by
side, for values that belong together or rows that do not form a grid:

```yaml
sweep:
  - {benchmark: [mmlu], h_rt: ["4:00:00"], model: [a, b]}
  - {benchmark: [gsm8k], h_rt: ["2:00:00"], model: [a, b]}
```

An axis may be a reference, `run: "@train[*]"`: one value per run of that step (a filter
works here too). The combination then has the experiment params of that run, as columns of
its own table; an axis of the same name is an error. Two combinations with the same
experiment params are an error.

### Dependencies

Every reference is also a dependency, see [concepts.md](./concepts.md#dependencies).
`after: ["@step"]` (or `"@tk-…"`) waits without reading anything; use it when the command
names no directory of the run it has to wait for.

### Grouping into scheduler jobs

Not in the file: `runq draft flow.yaml --shard prep=4 --pack eval=8`, or on the draft's
page. `--shard` splits each run of the step into N, which read `RUNQ_SHARD` (0-based) and
`RUNQ_NUM_SHARDS`. `--pack` runs N of them one after another in one scheduler job; see
[hpc.md](./hpc.md#packed-runs).

## Secrets

Never put tokens in `command` or `environment:`. Put them in
`working_dir/.env` — sourced at each run's start, never written to the
DB, logs, or UIs.

## Storage layout

A run lives in `<data>/<pj-…>/<fr-…>/<tk-…>/`. `<data>` is the target's `data_path` when set,
else `<working_dir>/.runq`:

```yaml
# ~/.runq/config.yaml
targets:
  - name: tsubame
    data_path: /gs/bs/tga-xxx/runq   # path on the target
```

A top-level `data_path` still applies to local targets, as a fallback.

| Path (per run) | What |
|---|---|
| `params.json` | its params |
| `metrics.jsonl` | curves (SDK `log`) |
| `results.jsonl` | result rows (SDK `result`) |
| `results.<producer>.jsonl` | rows another script wrote for it (SDK `read_run` / `experiment`) |
| `links.json` | external pages (SDK `link`, e.g. the W&B run) |
| `outputs/` | `RUNQ_OUTPUT_DIR` / `ctx.output_dir` — write outputs here |
| `checkpoints/` | `RUNQ_CHECKPOINT_DIR` / `ctx.checkpoint_dir` |
| (the directory itself) | `WANDB_DIR` / `ctx.wandb_dir` — W&B creates its own `wandb/` under it |
| `run.sh` / `status.json` | the generated wrapper and the status it reports |

`RUNQ_OUTPUT_DIR`, `RUNQ_CHECKPOINT_DIR` and `WANDB_DIR` always point into the run's
directory; setting them in `environment:` or `env:` is an error.
Pass runq's paths to scripts that take an output flag
(`--output_dir $RUNQ_OUTPUT_DIR`). runq creates the directories on the target
before submitting; preflight warns when it could not.

## Preflight

Every `runq draft` and every `runq submit dr-…` runs six checks against the
target. They only **warn** — nothing is ever blocked, and there is nothing to
switch off. They look for deterministic problems; whether the code actually runs
(imports, data, GPUs) shows in a short run on an interactive node.

| Check | Warns when |
|---|---|
| `entry` | the script the command runs (`*.py` / `*.sh`, relative to `working_dir`) does not exist |
| `interpreter` | the configured python (`python_env` venv's `bin/python`, an absolute path, or `python` on `PATH` inside the env) is missing or not executable |
| `env_activation` | `python_env` does not activate in a non-interactive shell — the shell class compute nodes give a run (a conda set up only in `~/.bashrc` fails here) |
| `data_dirs` | the data directory's nearest existing parent is not writable |
| `huggingface` | a repo listed under `preflight.hf` is not in the target's HF cache (files only; the warning carries the `huggingface-cli download` command) |
| `shell_syntax` | `bash -n` rejects the generated run.sh or the submit line |

The first five run as one shell on the target (login node for HPC); only the env
activation takes a second or two. A check that cannot run there (timeout, an
`hpc: preflight_local: false` target for the activation) reports `skipped`.
`runq draft` shows every result; `runq submit dr-…` prints the warnings (`--json`:
`preflight_warnings`).

```yaml
preflight:
  hf: [org/model, "{{param.model_name}}"]   # "{{param.X}}" checks every sweep value
```

`hf:` is the only key. `preflight.enabled`, `imports` and `extra_run` are retired:
`runq project <file>` warns and drops them.

## Views

Views are YAML files saved per project with `runq view <file.yaml>`: see
[views.md](views.md).

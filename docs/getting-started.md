# Getting started — your first study

This walkthrough uses an SGE/UGE cluster (TSUBAME); Slurm and PBS differ only
in the target preset. For a local GPU machine see the last section.

## 1. Install

```bash
curl -fsSL https://raw.githubusercontent.com/Gliese129/runq-lab/main/install.sh | sh
runq serve -d          # local runq service: CLI backend + dashboard (http://127.0.0.1:8077)
runq skill install     # if an agent (Codex / Claude Code) will drive runq
runq doctor
```

The installer replaces only the `runq` binary; configuration and the database
are untouched. Run `runq serve restart` and `runq skill install` after every
upgrade.

## 2. Add the cluster

```bash
runq target add tsubame --template=tsubame --host=login.t4.gsic.titech.ac.jp --user=alice
runq target check tsubame       # renders every template with sample values — free
runq target connect tsubame     # trusts the host key, installs the remote CLI
```

The preset is a starting point: adjust `submit_template` (group, resource
flags) in `~/.runq/config.yaml`, then `runq target check tsubame` again.
System OpenSSH reads your `~/.ssh/config`, including aliases, identity files,
IdentityAgent, and ProxyJump/ProxyCommand. See [hpc.md](./hpc.md).

## 3. Register the code base (once)

```yaml
# project.yaml
project_name: grpo
target: tsubame
working_dir: /gs/fs/me/grpo            # code on the cluster; runs start here
environment: { HF_HOME: /gs/bs/me/hf }
defaults: { gpus_per_task: 2, timeout: 12h }
```

```bash
runq project project.yaml
```

One project per code base. After editing the file, run the command again.

## 4. Write the script

```python
# train.py
import argparse, runq

p = argparse.ArgumentParser()
p.add_argument("--kl", type=float, default=0.0)
p.add_argument("--seed", type=int, default=0)
args = p.parse_args()

ctx = runq.context()
...
runq.log({"loss": loss}, step=step)               # dashboard curves
runq.result({"acc": acc}, section="val")          # the row the table shows
# outputs → ctx.output_dir, checkpoints → ctx.checkpoint_dir
```

It is an ordinary script: without runq it runs the same and writes its records
to the current directory. For a quick try-out, `ctx.params.get("kl", 0.0)` reads a
param without a flag.

## 5. Describe the study

```yaml
# flows/kl.yaml
project: grpo
params: { group: my-group, node_kind: node_f, h_rt: "12:00:00" }   # read by submit_template
steps:
  train:
    into: train                                    # the table its cells fill
    sweep: { kl: [0.0, 0.05, 0.1], seed: [1, 2] }  # 6 cells
    command: python train.py --kl {{kl}} --seed {{seed}}
  eval:
    into: eval
    params: { node_kind: node_q, h_rt: "1:00:00" }
    sweep: { run: "@train[*]", bench: [math, code] }
    command: python eval.py --ckpt {{run}}/checkpoints/last --bench {{bench}}
```

`"@train[*]"` gives one eval cell per train run. Each starts when its train run
has succeeded, with that run's directory in `{{run}}`, and has `kl` and `seed` as
columns of its own. [configuration.md](./configuration.md) has every field.

## 6. Draft, then submit

```bash
runq draft flows/kl.yaml
```

The draft is what submitting would do: the graph, `train ×6 → eval ×12`, each run
with the reason it runs, a sample command per step, the checks. It submits
nothing. `runq show dr-… --preview` adds the `run.sh` and the exact `qsub` line.
When it looks right:

```bash
runq submit dr-… --note "first pass"
```

The result is a flow run, `fr-…`. A draft lives for an hour without activity; after
that, draft the file again. At a terminal, `runq submit flows/kl.yaml` shows the
same plan and waits for a key.

## 7. Watch

```bash
runq ps fr-…                        # each run: status, what it waits on, its cell
runq wait fr-… --max 8h             # returns when something changes, fails or ends
runq logs tk-… --grep 'loss' -n 20  # last matching lines, grepped on the cluster
runq show ex-…                      # the table and its cells
runq view --experiment ex-…         # results written by runq.result
```

`ps` reads what runq knows; add `--fresh` to ask the cluster now. The dashboard
shows the same graph, logs, curves and results.

## 8. Change something

Edit the file and draft it again. Add `seed: [1, 2, 3]` and the draft reuses the runs
that succeeded and starts the new ones. After a failure:

```bash
runq draft --from fr-…              # the failed runs and what reads them
runq kill fr-…                      # stop a whole flow run
```

What counts as "the same run" is in [concepts.md](./concepts.md#reuse).
Every submit and kill, with the rendered command and the scheduler's raw reply,
is in `~/.runq/logs/runq.log`. Common errors and fixes:
`runq skill show references/troubleshooting.md`.

## Where things live

| Path | What |
|---|---|
| `~/.runq/config.yaml` | Global config and targets |
| `~/.local/share/runq/` | Service data: database, logs, socket (`runq serve status` prints them) |
| `<data>/<pj-…>/<fr-…>/<tk-…>/` | A run's directory: `params.json`, `metrics.jsonl`, `results.jsonl`, `outputs/`, `checkpoints/`, `run.sh`, `status.json` |

`<data>` is `<working_dir>/.runq` unless the target sets `data_path` (e.g. a
bulk-storage disk). In a flow file use `{{@step}}` and `{{@tk-…}}` instead of these
paths; from scripts, `--json`.

`runq clean --run tk-… --show` previews a deletion; `--yes` does it, for good.

## Local GPU machine

Install `runqd` (the GPU executor) from
[`runq-executor`](https://github.com/Gliese129/runq-executor) and start it
(normally via systemd), then `runq target add local` and use
`target: local` in the project. Everything else above is the same.

Next: [configuration.md](./configuration.md) · [hpc.md](./hpc.md) · [cli.md](./cli.md)

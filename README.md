# runq-lab

Run ablation studies on HPC clusters — built to be driven by AI agents.

![runq overview poster](assets/poster-en.png)

## What it is

You (or your coding agent) describe a study in one flow file: the steps
(prepare → train → eval → report), what each sweeps, and which table it fills.
runq expands it, hands the whole chain to the scheduler in order, and keeps
every run's log, params and outputs together. The researcher watches a
dashboard; the agent drives the CLI.

- **A table is the unit.** You say which table a step fills; runq keeps its
  cells, and for every number which run it came from and what that run read.
- **Edit the file, draft it again.** A new seed, a missing baseline or a
  failed cell is the same file: runq reuses what succeeded and runs the rest.
- **References are dependencies.** `{{@train}}` in a command is that run's
  directory, and makes the step wait for it. The cluster holds the chain, so it
  moves on while your computer is off.
- **No wrapper scripts.** Environment, setup commands, output and checkpoint
  directories, cross-machine code sync and scheduler resources are declared in
  YAML, so the command stays `python train.py --kl 0.1`.
- **Cheap for agents.** One way to do each thing, `--json` everywhere,
  `runq draft` previews for free, `runq logs --grep` returns only matching lines,
  and a built-in skill (`runq skill install`) teaches the rules.

runq works on top of SGE/UGE, Slurm and PBS (presets for TSUBAME and ABCI);
the cluster keeps scheduling. Local GPU machines are supported through the
separately installed executor `runqd`.

## Install

```bash
curl -fsSL https://raw.githubusercontent.com/Gliese129/runq-lab/main/install.sh | sh
runq serve -d          # start the local runq service (CLI backend + dashboard)
runq skill install     # teach Codex / Claude Code how to use runq (re-run after upgrades)
```

The installer detects Linux/macOS and amd64/arm64, asks whether to include the
web dashboard, verifies checksums, and replaces only the `runq` binary.

| Env var | Effect |
|---|---|
| `RUNQ_WITH_UI=0\|1` | Skip the dashboard prompt |
| `RUNQ_START_DAEMON=1` | Start (or restart) the runq service after install |
| `RUNQ_AUTOSTART=0\|1` | Start the runq service when you log in (asked at a terminal, default yes); `0` removes it |
| `RUNQ_INSTALL_DIR=…` | Custom install path |
| `RUNQ_VERSION=v…` | Pin a release, e.g. `v0.8.0` |

Starting at login uses a LaunchAgent on macOS
(`~/Library/LaunchAgents/io.github.gliese129.runq.plist`) and a systemd user
service on Linux (`runq.service`; add `loginctl enable-linger` to start it at
boot). On WSL it puts a shortcut in the Windows Startup folder that runs
`runq serve` in a hidden console: WSL stops a distro once nothing on Windows is
attached to it, so the service keeps running only while that console does. A
`runq serve restart` from a WSL terminal ties the service to that terminal until
the next Windows login.

Python SDK: `pip install runq-sdk`.

## Quickstart (HPC)

```bash
runq target add tsubame --template=tsubame --host=login.t4.gsic.titech.ac.jp --user=alice
runq target check tsubame      # validate templates (free, local)
runq target connect tsubame    # verify SSH, install the remote CLI
```

```yaml
# project.yaml — the code base (register once)
project_name: grpo
target: tsubame
working_dir: /gs/fs/me/grpo
command: python train.py
environment: { HF_HOME: /gs/bs/me/hf }
defaults: { gpus_per_task: 2, timeout: 12h }
```

```yaml
# flows/kl.yaml — one study
project: grpo
params: { group: my-group, node_kind: node_f, h_rt: "12:00:00" }   # read by qsub
steps:
  train:
    into: train                                    # the table its cells fill
    sweep: { kl: [0.0, 0.05, 0.1], seed: [1, 2] }  # 6 cells
    command: python train.py --kl {{kl}} --seed {{seed}}
  eval:
    into: eval
    params: { node_kind: node_q, h_rt: "1:00:00" }
    sweep: { run: "@train[*]", bench: [math, code] }   # 12 cells; each waits for its train run
    command: python eval.py --ckpt {{run}}/checkpoints/last --bench {{bench}}
```

```bash
runq project project.yaml
runq draft flows/kl.yaml               # the plan: graph, what runs and why → dr-… (nothing submitted)
runq submit dr-… --note "first pass"   # → fr-…, the flow run
runq ps fr-…                           # each run: status, what it waits on
runq logs tk-… --grep 'loss' -n 20
runq show ex-…                         # the table
runq draft --from fr-…                 # the failed part again
runq kill fr-…
```

```python
# train.py
import argparse, runq
p = argparse.ArgumentParser()
p.add_argument("--kl", type=float, default=0.0)
p.add_argument("--seed", type=int, default=0)
args = p.parse_args()
ctx = runq.context()
...
runq.log({"loss": loss}, step=step)            # dashboard curves
runq.result({"acc": acc}, section="val")       # the row the table shows
# write outputs to ctx.output_dir, checkpoints to ctx.checkpoint_dir
```

Walkthrough: [docs/getting-started.md](./docs/getting-started.md) ·
HPC details (templates, reservations, sync): [docs/hpc.md](./docs/hpc.md)

## Everyday commands

```bash
runq draft flow.yaml · runq submit dr-…    # plan / submit
runq ps [fr-…] [--json] [--fresh]         # flow runs, or the runs of one
runq show fr-… | ex-… | tk-…              # graph and failures | table | one run
runq wait fr-… --max 8h --json            # until something changes, fails or ends
runq logs tk-… --grep '<regex>' -n 20
runq view --experiment ex-…               # rows written by runq.result
runq draft --from fr-…                    # run the failed part again
runq kill fr-…                            # stop a flow run
runq clean --run tk-… --show              # preview; deletion is irreversible
```

Every id says what it is: `fr-…` flow run, `tk-…` run, `ex-…` table, `dr-…` draft,
`pj-…` project. Progress and paper tables: [docs/views.md](docs/views.md).
Full reference: [docs/cli.md](./docs/cli.md)

## For agents

Run `runq skill install` once per machine. The short version:

- Plan with `runq draft`, then `runq submit dr-…` when it runs what you meant.
- Grow a study by editing its flow file; a new question is a new flow file.
- Check state with one `runq ps fr-… --json` when there is a reason to look, and wait
  with `runq wait`.
- When runq and the scheduler disagree, report "unconfirmed" with both observations.
- Look at real outputs (generations, losses) before reporting a rate or widening a sweep.

## Documentation

| Doc | What |
|---|---|
| [docs/getting-started.md](./docs/getting-started.md) | First study end to end |
| [docs/concepts.md](./docs/concepts.md) | Projects, flows, tables, cells, runs, reuse, the service |
| [docs/configuration.md](./docs/configuration.md) | project.yaml / flow.yaml reference |
| [docs/hpc.md](./docs/hpc.md) | HPC targets, templates, reservations, sync |
| [docs/cli.md](./docs/cli.md) | Every command and flag |
| [docs/sdk_reference.md](./docs/sdk_reference.md) | Python SDK |
| [docs/views.md](./docs/views.md) | Progress and paper tables, charts |
| [examples/](./examples/) | Annotated configs |
| [CHANGELOG.md](./CHANGELOG.md) | What changed per release |

## License

[MIT](./LICENSE)

### SSH connections and recovery

runq uses system OpenSSH and your existing SSH configuration and agent. Use the
same host alias as in `ssh <host>`; jump hosts, custom known-hosts files and
identity selection stay in SSH config. Background connections require
noninteractive authentication (`BatchMode=yes`). No separate runq credential
store is needed. Configuration changes apply on the next connection; changing
`SSH_AUTH_SOCK` requires restarting the service from the new environment.

For connection problems, use **Targets → SSH diagnostics** or `runq doctor`.
They distinguish SSH contact from the remote CLI tunnel and show the failure
phase, original error, next retry and a command for reproducing authentication
with `ssh -vvv`. `runq serve status` locates the service log. runq uses its own
control sockets and does not close terminal SSH sessions.

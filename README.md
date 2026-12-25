# runq-lab

Run ablation studies on HPC clusters — built to be driven by AI agents.

![One study from flow file to results: draft and submit, the run graph, a seed added and its runs reused, a saved view](assets/demo.gif)

<sub>One minute, sped up, on a stand-in cluster with made-up data · [sharper as mp4](assets/demo.mp4)</sub>

You (or your coding agent) describe a study in one file: the steps
(prepare → train → eval → report), what each sweeps, and which table it fills.
runq hands the whole chain to the cluster's scheduler in order, and keeps every run's
log, params and outputs together. The agent drives the CLI; you watch the dashboard.

- **A table is the unit.** You say which table a step fills. runq keeps its cells,
  and for every number which run it came from and what that run read.
- **Edit the file, submit it again.** A new seed, a missing baseline or a failed cell
  is the same file: runq reuses what succeeded and runs the rest. In the clip a third
  seed is added: 19 runs are reused, 10 are new.
- **References are dependencies.** `{{@train}}` in a command is that run's directory, and
  makes the step wait for it. The cluster holds the chain, so it moves on while your
  computer is off.
- **No wrapper scripts.** Environment, setup, output directories, code sync and scheduler
  resources are declared in YAML; the command stays `python train.py --kl 0.1`.
- **Cheap for agents.** One way to do each thing, short `--json` everywhere, free previews,
  and a built-in skill that teaches the rules.

![By hand, a wrapper script per run and a number nobody can trace; with runq, one file per study, an agent at the CLI, and a table that knows its runs](assets/poster-ablation-en.png)

runq works on top of SGE/UGE, Slurm and PBS (presets for TSUBAME and ABCI); the cluster
keeps scheduling, and nothing needs root. Local GPU machines work through a separately
installed executor, [`runqd`](https://github.com/Gliese129/runq-executor).

**What runq leaves to other tools.** A step is one scheduler job. A pipeline of files inside
a job stays in your script, or in Snakemake run as one step. Curves are there to watch a run;
for deeper analysis, link a W&B run and `runq.log` writes to it too. Versions of the data are
DVC's or W&B Artifacts' to keep. A flow has no conditions and no loops, and a reference stays
within one project.

## Install

```bash
curl -fsSL https://raw.githubusercontent.com/Gliese129/runq-lab/main/install.sh | sh
runq serve -d          # the local service: CLI backend and dashboard
runq skill install     # teach Codex / Claude Code how to use runq
```

And in the environment your training code runs in: `pip install runq-sdk`.

The installer covers Linux and macOS on amd64 and arm64, asks about the dashboard and about
starting at login, and verifies checksums. After an upgrade, run `runq serve restart` and
`runq skill install` again.

<details>
<summary>Installer options, and starting at login</summary>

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

</details>

### Upgrading from 0.7

0.8 has a new model: flow files instead of `job.yaml`, and a new database, which it does not
convert by itself. While nothing is running, let `runq-migrate` (on the
[release page](https://github.com/Gliese129/runq-lab/releases)) write the new one:

```bash
runq serve stop
mkdir -p ~/runq-0.7 && mv ~/.local/share/runq/runq.db* ~/runq-0.7/
runq-migrate -from ~/runq-0.7/runq.db -to ~/.local/share/runq/runq.db
runq serve -d
```

The old file is not changed, and old runs keep their directories.
`runq skill show references/migration.md` shows how a `job.yaml` is written now.

## Quickstart (HPC)

**1. Connect the cluster** (once). The preset is a starting point; adjust it in
`~/.runq/config.yaml`.

```bash
runq target add tsubame --template=tsubame --host=login.t4.gsic.titech.ac.jp --user=alice
runq target check tsubame      # validate the templates (free, local)
runq target connect tsubame    # verify SSH, install the remote CLI
```

**2. Register the code base** (once): `runq project project.yaml`

```yaml
# project.yaml
project_name: grpo
target: tsubame
working_dir: /gs/fs/me/grpo                # the code on the cluster; runs start here
environment: { HF_HOME: /gs/bs/me/hf }
defaults: { gpus_per_task: 2, timeout: 12h }
```

**3. Describe the study**

```yaml
# flows/kl.yaml
project: grpo
params: { group: my-group, node_kind: node_f, h_rt: "12:00:00" }   # read by qsub
steps:
  cache:                                           # no into: → in no table
    command: python build_cache.py
  train:
    into: train                                    # the table its cells fill
    sweep: { kl: [0.0, 0.05, 0.1], seed: [1, 2] }  # 6 cells
    command: python train.py --data {{@cache}}/outputs --kl {{kl}} --seed {{seed}}
  eval:
    into: eval
    params: { node_kind: node_q, h_rt: "1:00:00" }
    sweep: { run: "@train[*]", bench: [math, code] }   # 12 cells; each waits for its train run
    command: python eval.py --ckpt {{run}}/checkpoints/last --bench {{bench}}
  report:
    command: python report.py {{@eval[bench=math]}}
```

**4. Write results from an ordinary script.** Without runq it runs the same.

```python
# train.py
import argparse, runq
p = argparse.ArgumentParser()
p.add_argument("--data")
p.add_argument("--kl", type=float, default=0.0)
p.add_argument("--seed", type=int, default=0)
args = p.parse_args()
ctx = runq.context()
...
runq.log({"loss": loss}, step=step)            # dashboard curves
runq.result({"acc": acc}, section="val")       # the row the table shows
# write outputs to ctx.output_dir, checkpoints to ctx.checkpoint_dir
```

**5. Look at the plan, then submit it**

```bash
runq submit flows/kl.yaml              # at a terminal: shows the plan, waits for a key
```

Agents and scripts do the same in two commands:

```bash
runq draft flows/kl.yaml               # the plan → dr-… (nothing submitted)
runq submit dr-… --note "first pass"   # → fr-…, the flow run
```

```
dr-128e0d0f rev 1  unsorted/kl · project grpo → tsubame · 20 to run, 0 reused

  cache ─▶ train ×6 ─▶ eval ×12 ─▶ report
```

**6. Change something.** Edit the file and submit it again; only what is new runs.

```bash
runq draft --from fr-…                         # the failed part of a flow run again
runq draft flows/kl.yaml --shard eval=4        # split each long run over 4 jobs; it stays one cell
runq draft flows/kl.yaml --pack eval=6         # many short runs: 6 in one job, one after another
```

A sharded script takes its part of the work from `RUNQ_SHARD` and `RUNQ_NUM_SHARDS`, and a next
step merges the parts. Packing has not yet been tried on a real cluster, so start small.

The full walkthrough: [docs/getting-started.md](./docs/getting-started.md) · templates,
reservations, sync, connection problems: [docs/hpc.md](./docs/hpc.md)

## Results

A table's page shows its results without any setup: drag what the rows are grouped by,
turn errors, best values or a heat colouring on and off. For a figure or a paper table, save a
[view](./docs/views.md) — here the mean over seeds, per KL weight and benchmark — and copy it as
LaTeX, or export the chart as SVG, PNG or PDF.

![A saved view: accuracy per KL weight on two benchmarks, with a bar chart](assets/dashboard-view.png)

`runq dashboard` opens it all; on the project page and with ⌘K you find a table by the params of
its cells (`kl=0.05`). (The picture shows made-up data.)

## Commands

Five for every day:

```bash
runq ps                          # what is running, what ended; runq ps fr-… for its runs
runq show fr-…                   # its graph and what failed; also tk-…, ex-…, or a name
runq logs fr-…                   # the output of its running or failed run
runq submit flow.yaml            # look at the plan, then submit it
runq kill fr-…                   # stop a flow run
```

And the ones agents use most:

```bash
runq draft flow.yaml                             # plan
runq wait fr-… --max 8h --json                   # return when something changes, fails or ends
runq logs tk-… --grep '<regex>' -n 20            # only matching lines, searched on the cluster
runq view --experiment ex-…                      # a table's results
runq clean --run tk-… --show                     # preview a deletion, which is final
```

Every id says what it is: `fr-…` flow run (one submit), `tk-…` run, `ex-…` table, `dr-…` draft,
`pj-…` project. Any unique prefix works. All commands and flags: [docs/cli.md](./docs/cli.md)

## For agents

Run `runq skill install` once per machine and after each upgrade. The short version:

- Plan with `runq draft`, and submit when "N to run" is what you meant to add.
- Grow a study by editing its flow file; a new question is a new flow file.
- Check state with one `runq ps fr-… --json` when there is a reason to look, and wait
  with `runq wait`. Add `--fresh` when the answer has to be from now.
- When runq and the scheduler disagree, report "unconfirmed" with both observations.
- Look at real outputs (generations, losses) before reporting a rate or widening a sweep.

## Documentation

| Doc | What |
|---|---|
| [docs/getting-started.md](./docs/getting-started.md) | First study end to end |
| [docs/concepts.md](./docs/concepts.md) | Projects, flows, tables, cells, runs, reuse, the service |
| [docs/configuration.md](./docs/configuration.md) | project.yaml / flow.yaml reference |
| [docs/hpc.md](./docs/hpc.md) | HPC targets, templates, reservations, sync, SSH |
| [docs/cli.md](./docs/cli.md) | Every command and flag |
| [docs/sdk_reference.md](./docs/sdk_reference.md) | Python SDK |
| [docs/views.md](./docs/views.md) | Progress and paper tables, charts |
| [examples/](./examples/) | Annotated configs |
| [CHANGELOG.md](./CHANGELOG.md) | What changed per release |

## License

[MIT](./LICENSE)

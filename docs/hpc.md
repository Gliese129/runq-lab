# HPC guide — running runq on SLURM / PBS / SGE clusters

On a cluster, runq does **not** replace the scheduler. It expands your
flow file, writes a directory per run, renders one submit command per run
from your template, and delegates scheduling to `sbatch`/`qsub`. No
resident daemon, no root, no admin cooperation — everything runs as your
user, and all scheduler dialect lives in *your* config.

## One-time target setup

```bash
runq target add tsubame --template=tsubame \
    --host=login.t4.gsic.titech.ac.jp --user=alice
runq target check tsubame
runq target connect tsubame
```

- `target add` writes a **preset** (slurm | pbs | sge | tsubame | abci)
  into `~/.runq/config.yaml`. Presets are starting points — edit the
  target's `submit_template`, `submit_id_regex`, and `kill_template` to
  match your site in config.yaml, then validate with `runq target check`.
- `target check` renders every template with sample values and validates
  placeholders and the id regex. It is free and local — run it after every
  template edit.
- `connect` verifies SSH, installs the matching remote CLI, and waits for a
  health round trip through the remote socket. Success verifies the controller,
  target, and version. A stopped daemon or failed install/forward returns nonzero.
  `runq target disconnect` stops that target's forward.

For TSUBAME, the preset uses `qsub -g {{param.group}}`. Set the charged
project group alongside the resource parameters in each flow file:

```yaml
params: { group: your-tsubame-group, node_kind: node_q, h_rt: "1:00:00" }
```

The dashboard's **Connect** button checks SSH for every SSH target. It also
restarts the remote CLI forward when `remote_cli: true` is configured.
Successful file browsing updates the same reachability status.

Start the local service with `runq serve -d` before connecting. Each controller
and target gets its own private socket and env file under
`~/.runq/f/<controller-id>/<target-hash>/`. Source the exact env path printed by
`connect` in the shell that will operate that target. The CLI executable in
`~/.runq/bin/runq` is shared; env files and sockets are isolated. Existing
`~/.runq/env` shell entries must be replaced with the target-specific path.

For a development version on a different platform, build and supply the
matching remote executable explicitly:

```bash
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build \
  -ldflags "-X github.com/gliese129/runq-lab/internal/version.Version=$VERSION" \
  -o /tmp/runq-linux-amd64 ./cmd/runq
runq target connect tsubame --remote-binary /tmp/runq-linux-amd64 --timeout 2m
```

`VERSION` must match the local `runq --version`. Published versions can download
an official platform asset with its SHA-256 checksum. Installs use a unique
remote temporary file, verify it runs and reports the correct version, then
atomically rename it; failed installs preserve the previous executable.

Connect, execution lanes, and forwards all use system OpenSSH and your
`~/.ssh/config`, including aliases, Include, Match, ProxyJump/ProxyCommand,
identity files, IdentityAgent, certificates, and HostKeyAlias.
The service retains its selected agent socket
path and reconnects to the agent for authentication. After changing that path,
restart the service; a successful SSH test in another shell does not update
its environment. If OpenSSH hides a stale socket's errno as `open failed`,
the ownership check uses a read-only `python3` Unix socket probe on the login
node; it only permits cleanup after `ECONNREFUSED`.

Background completion, metrics, heartbeat, and scheduler alignment continue
while the lane owns unfinished runs, independently of browser activity. After
the last one ends it reads results written back once more; an idle lane then
sends no request. Manual refreshes enter the
same sensor loop and respect its scheduler query floor.

Set project.target to the code source and default execution target.
A flow runs on `-t` > the flow's `target:` > the project's; `runq ps` covers every target
unless you pass `-t`.

### Alternate SSH addresses for the same target

If OpenSSH switches between a hostname and a fallback address for the same
scheduler and shared storage, declare the fallback in `~/.runq/config.yaml`:

```yaml
ssh_filesystem_aliases:
  login.example.org:
    - "64:ff9b::c000:207"
```

Use the effective `HostKeyAlias` as the key when OpenSSH sets it, or the
effective `HostName` otherwise. Set the same `HostKeyAlias` in SSH modes
whose `HostName` differs from the canonical hostname. Runq applies the
mapping within the target's SSH user and port. Restart the local Runq service
to apply a change to this mapping.

## Submitting

```bash
runq project project.yaml       # register or update the project
runq draft flows/kl.yaml        # the plan → dr-…
runq show dr-… --preview        # run.sh and the submit line of its first run
runq submit dr-…                # → fr-…
runq ps fr-… --fresh            # each run, after one scheduler probe
runq kill fr-…                  # cancels via your kill_template
```

## Dependencies between runs

A step that reads another (`{{@train}}`) must wait for it. With a `{{deps}}` segment in
`submit_template` the whole graph is submitted at once and the scheduler holds each run
until its upstreams are over; the cluster moves on while runq's computer is off. The
presets have it:

| Scheduler | Segment |
|---|---|
| SGE / UGE | `[[-hold_jid {{deps}}]]` |
| Slurm | `[[--dependency=afterok:{{deps}} --kill-on-invalid-dep=yes]]`, `deps_separator: ":"` |
| PBS | `[[-W depend=afterok:{{deps}}]]`, `deps_separator: ":"` |

`-hold_jid` waits for the end, not for success, so every `run.sh` first reads its
upstreams' `status.json` and stops with "上游失败：tk-…" unless they succeeded.

runq submits a run itself, after its upstreams succeeded, when the template has no such
segment, when an upstream is on another target, or when `max_inflight` keeps an
upstream from being queued. The run shows "等 runq：…" meanwhile, and this part pauses while
runq is off.

## Packed runs

`runq draft flows/kl.yaml --pack eval=8` puts eight runs of `eval` into one scheduler job,
one after another. They share one `max_inflight` slot; each keeps its own directory, log
and result, and one failing does not stop the next. They must ask the scheduler for the
same things, and the job's time limit (`h_rt`, walltime) has to cover all of them:
`{{timeout}}` is their sum, a `h_rt` param is yours to set. Runs the job did not get to
fail with "调度器作业在轮到它之前就结束了".

Packing has been tested with stand-in schedulers only, not yet on a real cluster.

## Advance reservations (SGE `qsub -ar`)

A reservation is an external param on the same target, so code, sync and
target stay as they are. Wrap the flag in an optional segment:

```yaml
# ~/.runq/config.yaml (the TSUBAME preset already has it)
submit_template: "qsub -g {{param.group}} [[-ar {{param.ar_id}}]] -l {{param.node_kind}}=1 ..."
```

```yaml
# flow.yaml — check the reservation's resource shape with `qrstat -ar <id>`
params: { group: your-group, ar_id: "9245", node_kind: node_f, h_rt: "4:00:00" }
```

Leave `ar_id` out (or set it to `""`) and `-ar` is not passed. Confirm `-ar '9245'`
appears in the submit line of `runq show dr-… --preview`.

To let reserved jobs through when this target's ordinary queue is full,
add this to the target entry in `~/.runq/config.yaml`:

```yaml
max_inflight_exempt_params: [ar_id]
```

A run is exempt when the template renders a nonempty value or enabled
switch for any listed parameter. Exempt runs can submit while the regular
`max_inflight` slots are full. They use the same submission cadence and the
cluster still enforces its own limits. runq saves the decision with each
run at submission and restores it on restart.

## Optional segments in `submit_template`

`[[...]]` is kept or dropped as a whole:

| Segment | Kept when | Renders |
|---|---|---|
| `[[-ar {{param.ar_id}}]]` | `ar_id` is set and not empty | `-ar '9245'` |
| `[[--no-requeue]]` | `no-requeue` is truthy (`true/1/yes/y/on`) | `--no-requeue` |
| `[[-hold_jid {{deps}}]]` | the run waits for unfinished runs | `-hold_jid 9816897,9816898` |

- One `{{param.*}}` per segment: write `[[-l h_rt={{param.h_rt}}]] [[-l gpu={{param.g}}]]`,
  not both in one.
- A switch segment's param is the flag name without its leading dashes, inner
  dashes kept (`[[--no-requeue]]` → `no-requeue`).
- Params in segments are external: they never reach `{{args}}`.
  A param also used outside a segment is still required.
- No nesting or escaping; `runq target check` previews every segment as kept.

Code is mirrored automatically when a flow runs on a target other than the
project's source target (`targets:` + `<working_dir>/.rsync`, see
[configuration.md](./configuration.md#cross-target-project-sync)).

## Scheduler knobs per run (walltime, queue)

Declare them with `scope: external`, and reference them in `submit_template` as
`{{param.*}}`:

```yaml
# project.yaml
params:
  - { name: h_rt, type: str, scope: external }
  - { name: node_kind, type: str, scope: external,
      choices: [node_q, node_h, node_f] }
```

```yaml
# flow.yaml — shared, per step, or per row: each benchmark with ITS walltime.
# Every param the template references outside [[...]] needs a value.
params: { group: your-group, node_kind: node_q, h_rt: "1:00:00" }
steps:
  eval:
    into: model × benchmark
    sweep:
      - { benchmark: [mmlu], h_rt: ["4:00:00"], model: [llama3-8b, qwen2-7b] }
      - { benchmark: [gsm8k], h_rt: ["2:00:00"], model: [llama3-8b, qwen2-7b] }
      - { benchmark: [humaneval], model: [llama3-8b, qwen2-7b] }
    command: python eval.py {{args}}
```

External params go to the submit command only, never to yours, and are not part of the
cell: a longer walltime runs nothing again. With nonempty `choices`, a typo'd queue
name fails at the draft — not after four hours in the queue.

`environment:` from project.yaml is exported into every run AND prefixed
onto the submit command, so `$TSUBAME_GROUP`-style references inside
submit_template resolve from project config.

## How runq behaves on the login node

runq is a polite login-node citizen. A run's state comes primarily from its
`status.json`, written by the generated run.sh at start, at exit,
and — via a signal trap — when the scheduler kills the run (walltime,
`qdel`): those are local file reads, not scheduler queries. The
`status_template` probe only covers runs that died without last words, is
rate-limited (20s floor for the dashboard's automatic polling;
`--fresh` forces one), and listing-style templates like
the presets' full `qstat` cost ONE scheduler call per pass however many runs
there are.

Each run starts **in the project's `working_dir`** (relative paths in
your command just work), with all output redirected to its own log —
`runq logs tk-…` and the dashboard read it; `-o`/`-e` in your
submit_template only catches scheduler-level noise. Run directories are
`<data>/<pj-…>/<fr-…>/<tk-…>/` (`<data>` = the target's `data_path`,
else `<working_dir>/.runq`).

## Preflight on strict login nodes

Preflight runs on the login node and only warns (passed / warning / skipped);
results that passed say "on <target> login node", since the compute node's
environment may still differ. For clusters that forbid activating environments
on the login node, set `hpc: preflight_local: false`: `env_activation` (and an
`interpreter` lookup that needs the env) then report skipped; the file checks
still run.

## Connection problems

runq uses the system OpenSSH with your own configuration and agent: use the same host alias as
in `ssh <host>`. Jump hosts, known-hosts files and the choice of key stay in SSH config, and runq
keeps no credentials of its own. Background connections cannot ask for a password
(`BatchMode=yes`). A configuration change applies on the next connection; a changed
`SSH_AUTH_SOCK` needs `runq serve restart` from the new environment.

**Targets → SSH diagnostics** in the dashboard and `runq doctor` tell the SSH connection and the
remote CLI tunnel apart. They show the phase that failed, the original error, the next retry, and
a command that reproduces the login with `ssh -vvv`. `runq serve status` prints where the service
log is. runq has its own control sockets and never closes the SSH sessions of your terminal.

## Debugging a failed submit

1. Read the error — runq errors state the fix.
2. `~/.runq/logs/runq.log` records every submit/kill with the fully
   rendered command and the scheduler's raw output.
3. `runq target check <name>` re-validates templates after any edit.
4. `runq doctor` checks the right paths per mode.

## CPU steps

A step that only scores or summarizes asks for a CPU node through its own external
params and `gpus: 0`, and waits for what it reads like any other step. For a quick look,
run the script yourself where the run directories are readable, with
`runq.experiment("ex-…")` or `runq.read_run(dir)`: see
[the SDK reference](./sdk_reference.md#read-other-runs).

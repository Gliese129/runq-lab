# runq on HPC clusters (SGE/UGE, Slurm, PBS)

runq does not replace the scheduler: it expands the flow, writes one
directory + `run.sh` per run, renders your `submit_template`, and runs it on
the login node over SSH. All scheduler dialect lives in `~/.runq/config.yaml`.

## Targets

```bash
runq target add tsubame --template=tsubame --host=<login host> --user=<user>   # writes a preset
runq target check tsubame        # render every template with sample values (free, local)
runq target connect tsubame      # verify host key, install remote CLI, start socket forward
runq target show [tsubame]       # current definition (alias: target ls)
```

- Presets: `slurm | pbs | sge | tsubame | abci`. They are starting points —
  edit `submit_template`, `submit_id_regex`, `status_template`,
  `kill_template` in `~/.runq/config.yaml` directly (not `target edit`, which
  opens `$EDITOR`), then `runq target check <name>`.
- `config.yaml` is hot-reloaded by the service. Only if `target connect`
  reports the lane missing, run `runq serve restart`.
- `max_inflight` (per target) caps how many scheduler jobs are in flight; further
  runs wait in runq's queue, not the cluster's.
- Submit target is `-t` > the flow's `target:` > the project's `target:`.

### SSH facts
- runq uses the system OpenSSH executable for connections, commands and SFTP.
  Keep hosts and identities in `~/.ssh/config`; aliases, Include/Match,
  ProxyJump/ProxyCommand, IdentityAgent, IdentitiesOnly, certificates and custom
  known-hosts files are handled by OpenSSH. Target fields are explicit overrides.
- Background connections use `BatchMode=yes`: unlock encrypted keys through
  your existing agent. Password/MFA prompts need an interactive terminal.
  `runq target connect <name>` delegates first-use prompts to system SSH when
  attached to a terminal, then verifies the service's noninteractive connection.
- runq owns private ControlMaster sockets, not your terminal's connections.
  It disables configured forwards/RemoteCommand/TTY for machine operations and
  applies bounded keepalives. SSH configuration is read again on reconnect.
- The service inherits `SSH_AUTH_SOCK` when started; `IdentityAgent` can override
  it. If you switch to a different agent socket, restart the service from that
  shell. A successful interactive login alone does not prove unattended auth.
- `runq doctor` and Dashboard → Targets show the SSH failure phase, raw error,
  retry time, service agent environment and a copyable `ssh -vvv` command.
  This command bypasses existing control masters and uses the target overrides.
- SSH reachability and the remote CLI tunnel are separate observations. A
  working login can coexist with a broken reverse forward. The tunnel probes
  the old endpoint's response before publishing a new socket generation;
  a responding or foreign-owned endpoint is not replaced.
- For a report, include the target, phase, raw error, attempt time, and relevant
  service log lines (`runq serve status` gives the log path). Redact sensitive
  host/user/path details before sharing OpenSSH debug output publicly.
- Cluster profile setup (`module load …`) belongs in the target's `env_setup`.

## Templates

Placeholders: `{{name}}`, `{{task_dir}}`, `{{run_sh}}`, `{{ext_id}}`,
`{{param.<x>}}` (external-scope params). `runq target check` lists issues.

Per-run scheduler knobs are params with `scope: external`, consumed only by
`submit_template` and never passed to your command. Params your command reads that only change how it runs (data
parallelism, GPU count) are `scope: infra`:

```yaml
# project.yaml
params:
  - { name: h_rt, type: str, scope: external }
  - { name: node_kind, type: str, scope: external, choices: [node_q, node_h, node_f] }
  - { name: server_dp, type: int, scope: infra }
```
```yaml
# flow.yaml — every param referenced outside [[...]] needs a value (defaults are not injected)
params: { group: tga-lab, node_kind: node_q, h_rt: "4:00:00" }
steps:
  eval:
    params: { h_rt: "1:00:00" }                    # this step asks for less
    sweep:
      - { benchmark: [mmlu] }
      - { benchmark: [gsm8k], h_rt: ["2:00:00"] }  # and this row for more
```

`environment:` in project.yaml is exported into every run **and** prefixed to
the submit command, so `$TSUBAME_GROUP`-style references in templates resolve.
Secrets belong in `<working_dir>/.env`, not `environment:`.

## Advance reservations (SGE `qsub -ar`) and optional flags

A reservation works best as a param on the same target — code, sync and target
stay unchanged. The TSUBAME preset carries `[[-ar {{param.ar_id}}]]`; for other
targets, add that segment to `submit_template`. Then set it in the flow:

```yaml
params: { ar_id: "9245", node_kind: node_f, h_rt: "4:00:00" }  # shape: qrstat -ar <id>
```

Leave `ar_id` out (or `""`) and `-ar` is not passed. Confirm `-ar '9245'` in the
submit line of `runq show dr-… --preview`, and placement with `qstat -j <ext_id>`.
A reservation is an external param, so moving a flow into one reuses what is done.

`[[...]]` segments are kept or dropped as a whole:
- `[[-ar {{param.ar_id}}]]` — kept when the param is set and not empty. One
  `{{param.*}}` per segment: `[[-l h_rt={{param.h_rt}}]] [[-l gpu={{param.g}}]]`.
- `[[--no-requeue]]` — a switch; its param is the flag name without leading
  dashes (`no-requeue`), kept when truthy (`true/1/yes/y/on`).
- Segment params are scheduler params (never in `{{args}}`); one also used
  outside a segment stays required.
- `[[-hold_jid {{deps}}]]` — the upstream job ids of a run that waits for
  other runs, joined with the target's `deps_separator` (`,` by default; `:`
  for Slurm `[[--dependency=afterok:{{deps}} --kill-on-invalid-dep=yes]]` and
  PBS `[[-W depend=afterok:{{deps}}]]`). The presets carry it. With it, a
  whole graph goes to the cluster at once and keeps moving while runq's
  machine is off; each downstream run.sh checks its upstreams' status.json
  and stops with "上游失败：tk-…" unless they succeeded. Without it (or for an
  upstream on another target) runq submits the downstream run after its
  upstreams succeed, and the run shows "等 runq：…" meanwhile.
- Packed runs (`--pack step=N`) share one scheduler job and one `max_inflight`
  slot. `{{timeout}}` is the sum of theirs; a `h_rt` param is yours to set for all N.
  Runs the job never got to fail with "调度器作业在轮到它之前就结束了". More in
  `references/flows.md`, "Shards and packs".

## Project home and cross-target sync

`project.yaml`:
```yaml
target: tsubame                 # source of truth for the project tree
targets: [tsubame, abci]        # where it may run
working_dir: /gs/fs/.../my-project
```
Submitting to a non-source member first mirrors files selected by
`<working_dir>/.rsync` from the source target. `.rsync` (rsync include-file
semantics): `/src/**` whole tree, `/configs/**.yaml` file pattern, `/data/`
traversal only, `!/results/**` exclusion (always wins). `.runq/` and `.git/`
are never synced. A project without `targets` is pinned to its `target`.

## How state is learned

- Each run's `run.sh` writes `status.json` at start, exit, and on scheduler
  kill (signal trap). Reading it is a file read, not a scheduler query.
- The service reads those files about every two minutes, and curves about every
  five. `runq ps fr-… --fresh` reads them now (at most every 10 s).
- `status_template` probes only cover runs that died silently. They cost the
  login node more, so they run every 15 minutes, and at most every 5 with `--fresh`.
- Every submit/kill is logged with the fully rendered command and raw
  scheduler output in `~/.runq/logs/runq.log`.
- Each run starts in `working_dir`; stdout/stderr go to the run's log
  (`runq logs`). `-o/-e` in `submit_template` only catch scheduler noise.

## CPU scoring

A scoring step asks for a CPU node through its own external params (`node_kind`,
`h_rt`) and waits for the runs it reads by itself. For a quick look, run the script
yourself on a node that can read the run directories (`runq show tk-… --detail` →
`task_dir`); light work fits the login node, heavy work an interactive CPU allocation.

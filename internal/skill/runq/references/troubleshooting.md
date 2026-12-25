# runq troubleshooting — first line of the error → what to do

Read the error first; runq errors usually name the fix. Do one diagnostic
step, then act or report; one retry is usually enough to tell a blip from a fault.

| Symptom (first line) | Meaning | Do |
|---|---|---|
| `dial unix …runq.sock: … no such file or directory` / `connection refused` | runq service not running | `runq serve status` → `runq serve -d` |
| `… (PID n) exists but is not responding` | service hung | `runq serve restart` |
| `context deadline exceeded` on submit / logs / show | the service is waiting on SSH to the target | `runq target show <name>`; one `ssh <host> true`; report "unconfirmed"; restart the service once if the target itself is reachable |
| `ssh: handshake failed: unable to authenticate` | no usable key | `ssh-add <key>` (agent is used first) or fix the key path in the target |
| `key … is passphrase-protected — add it to ssh-agent` | encrypted key, no agent | `ssh-add <key>` |
| `unknown host key for …` | first contact / rotated keys | `runq target connect <name>` |
| `Could not resolve hostname …` / `no such host` | DNS/VPN, or a typo in the target host / `~/.ssh/config` entry | `ssh -G <host>` to see what runq resolves; check the network once |
| `ProxyJump is not supported by runq's SSH transport` | an older runq service is running | upgrade and restart; current runq delegates ProxyJump to system OpenSSH |
| `handshake failed` although `ssh <host>` works in your shell | the service started without your ssh-agent | `runq serve restart` from a shell with `SSH_AUTH_SOCK` |
| `field fixed_params not found in type flow.File` (or `cells`, `name … sweep`) | the file is an old job.yaml | rewrite it: `references/migration.md` |
| `command names unknown param(s) x` | `{{x}}` in the command, no value in this step | add `x` to `params:` or `sweep:` |
| `param param.x not found` (`! preview: render submit_template` in a draft) | the target's `submit_template` uses `{{param.x}}` and the run has none | add `x` to the flow's `params:` |
| `@train[…]: no run of train has kl=0.2 (values: …)` | the filter names a value the step does not sweep | use one of the values it lists |
| `sweep kl is also a param of the runs sweep ckpt reads` | the ref already brings `kl` along | drop your `kl` axis, or rename it |
| `--until "train.step>=1": "train" matches 9 watched runs` | a step name stands for a run only when the step has one | name the run, `tk-….step>=1`, or drop the name: `step>=1` |
| `… are the same cell` | two sweep combinations have equal experiment params | drop one, or add the param that tells them apart |
| `{{@ready}}: a join step has no directory` | a join is only for waiting | `after: ["@ready"]`, and name the step you read |
| `no such run in project …` | `{{@tk-…}}` is in another project, or cleaned | pass a path as a param |
| `section "x" does not exist …` | sections are created, not implied | `runq section create <project> x`, or fix `section:` |
| `draft changed since you read it: …` on submit | the plan is not the one you read: more runs, other inputs or changed settings; nothing was submitted | `runq show dr-…`, then `runq submit dr-… --rev N` with the new rev if it is what you want |
| `kept tk-… (fr-…): still in use by …` on a clean | unfinished work reads or reuses that run | leave it; clean again when that work is over |
| `that draft is gone` | submitted, discarded, an hour idle, or the service restarted | `runq draft flow.yaml` again |
| `kill stops a whole flow run, not one run` | kill takes `fr-…` | see whether the rest of the flow run can go too |
| `N shared with fr-… keep going` after a kill | another flow run needs those runs, so they were left | usually right as it is; `--shared` stops them too, after asking the researcher |
| `上游失败：tk-…` on a run | an upstream failed or was killed; this one never started | fix the run it names, then `runq draft --from fr-…` |
| `上游 tk-… 未完成` / `还没交给调度器` (waiting on runq) | runq submits this run itself once the upstream has succeeded | nothing; runq has to be running for it |
| `step x cannot be packed this way` | packed runs ask for different resources | pack fewer, or give them the same values |
| `… was registered as pj… (renamed?)` on `runq project` | the project was renamed | set `project_name:` in the file to the new name |
| `project "x" is archived` | archived | `runq archive x --restore` |
| `target "x" is not declared in project … targets` / `is pinned to target` | project home rules | add `x` to the project's `targets:` (and `.rsync` for what to mirror) |
| `unknown command "…"` / `unknown flag: --into` | an earlier version's command | see `references/migration.md` |
| `unknown flag: --x` | wrong flag | `runq <cmd> --help` — one call, then use it |
| `runq logs` never returns | it follows when it thinks it is at a terminal | `--no-follow -n N` or `--grep '<re>' -n N` |
| `runq logs` times out on HPC | SSH slow | retry once; or `ssh <host> tail -n 200 '<log_path>'` (`log_path` from `runq show tk-… --detail`) |

## State looks wrong

- **`pending` although the log has output, or the run is over**: the service looks at a
  cluster about every two minutes; `runq ps fr-… --fresh` looks now.
- **Still `pending`**: `WAITS ON` in `runq ps fr-…` names an unfinished upstream;
  with nothing there the cluster is queueing it. `ssh <host> qstat -j <ext_id>`
  shows the reason/resources. Nothing to fix in runq.
- **runq says running, user says it finished (or vice versa)**:
  `runq ps fr-… --fresh --json` (forces a probe). If it still disagrees with
  `qstat` / `qacct -j <ext_id>`, report both values as "unconfirmed /
  conflicting" and let the researcher see both.
- **A dead run still "running" blocks new submits (max_inflight)**: after
  confirming with the scheduler that it is gone, `runq kill fr-…` when nothing else
  of that flow run still matters; otherwise ask the researcher.
- **The remote code is stale**: runq ran what was on the target at submit
  time. Sync (or use project `targets` + `.rsync`), then
  `runq draft --from fr-… --run tk-…`.
- **Need to change walltime/resources of a queued run**: edit the flow file,
  `runq kill fr-…`, then draft the file again: finished runs are reused, the rest
  starts with the new values (queue time is lost — tell the user first).
- **The draft wants to run everything again**: a shared param, the command text or an
  upstream changed; `references/flows.md`, "What is reused".

## Disk full

HPC filesystems fill up in bytes **or** in inodes (file count), and a target
often has several (home vs. bulk storage; `data_path` vs. `working_dir`).

- **Run failed with `disk full (inodes|space|quota): <mount> …`**: runq found
  `No space left on device` / `Disk quota exceeded` in the log and checked that
  filesystem. Inodes: too many small files (checkpoints every step, unpacked
  datasets). Quota: df can't see it; use the cluster's quota command.
- **Free space**: `runq clean --checkpoints --older-than 7d --show` lists each
  run's checkpoint bytes and the filesystems' free space; drop `--show` to
  delete only `checkpoints/*` (logs, results and outputs stay). Show the list
  to the researcher before deleting; a rerun may want to resume from them.
- **`warning: disk: <mount> is low on …` in a draft**: free space first or
  submit fewer runs; the estimate comes from this project's finished flow runs.

## Where to look

- Every submit/kill with the rendered command + raw scheduler output:
  `~/.runq/logs/runq.log`
- Service log, socket, data dir, API access log: `runq serve status`
- Run directory (log, params.json, run.sh, status.json, metrics, results):
  `runq show tk-… --detail` → `task_dir`
- Self-check of this machine's setup: `runq doctor`

### SSH recovery diagnostics

In Targets, inspect **SSH last observed** separately from **Remote CLI tunnel**.
`runq doctor` shows the same tunnel failure phase and original OpenSSH error.

- `ssh` / authentication: compare the displayed debug command in the service's
  environment; inspect `SSH_AUTH_SOCK` and `IdentityAgent`. Unlock the existing
  agent rather than copying keys into runq. Authentication failures retry at 30s.
- `socket_probe` / conflict: SSH succeeded, but the remote endpoint responds or
  belongs to another owner. Check for another controller before removing it.
- `forward_bind`: inspect remote forwarding permissions, SFTP support and socket
  directory permissions. Publication requires OpenSSH's SFTP posix-rename extension.
- DNS/network/timeout: check VPN and connectivity. Network retries back off from
  2s to 10s; OpenSSH and runq keepalives bound detection of dead connections.

After sleep, an owned socket that accepts but cannot return a response can be
replaced by a new generation. Submitted commands are never replayed on a lost
connection; OpenSSH exit 255 is conservatively treated as an unknown outcome.

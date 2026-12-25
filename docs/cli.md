# CLI reference

`runq <command> --help` is always the authoritative, current form.

**Ids** say what they name: `fr-…` a flow run, `tk-…` a run, `ex-…` a table, `dr-…` a draft,
`pj-…` a project. Any unique prefix is enough. A run can also be named by its place in a
table: `'ex-…/#3'` is the run the table shows for cell #3, `'ex-…/#3@v2'` an older one
(quote the `#`).

**Output.** Read commands take `--json`: a compact summary with ids, names, statuses,
counts, times, metrics and `url` (the dashboard page, when the service serves one).
`--detail` makes it the full payload: params, commands, directories, scheduler fields.
`--fresh` on `ps` and `show fr-…` asks the target before reading (rate-limited).
Errors say what is wrong and how to fix it, and exit non-zero.

## Run a study

| Command | What it does |
|---|---|
| `runq draft <flow.yaml \| -> [-p project] [-s section] [-t target] [--shard step=N] [--pack step=N]` | The plan: the graph, which runs start and which are reused and why, a sample command per step, the scheduler jobs, the checks. Submits nothing → `dr-…` |
| `runq draft --from fr-… [--run tk-… \| --all]` | A flow run's failed and killed runs again; of a run split into shards, only the shards that failed. What succeeded is reused, unless `--run` names it or `--all` forces everything. What reads a run that starts anew starts anew. Uses the file as it was submitted, and its grouping |
| `runq draft edit dr-… [-f flow.yaml] [--shard step=N] [--pack step=N] [--rev N]` | Replace a draft's file, or change its grouping (`N=1` undoes it) |
| `runq draft discard dr-…` | Throw a draft away now |
| `runq show dr-… [--yaml \| --preview]` | The draft again; its flow file; the submit line and run.sh of its first run |
| `runq submit dr-… [--note "why"] [--rev N] [--json]` | Submit it → `flow_run_id`, `new_runs`, `reused`, `tables`, `url`. The same draft again returns the same flow run. When the plan now starts more runs, reads other runs or uses changed settings, nothing is submitted: the draft gets a new rev to look at, and `--rev N` confirms it |
| `runq submit <flow.yaml>` (at a terminal) | Show the plan, then one key: `s` submit, `e` edit the file, `g` group, `p` project, `q` quit. Outside a terminal use `runq draft` |
| `runq kill fr-… [--shared]` | Stop a flow run: running runs are cancelled, pending ones never start. Runs another flow run needs go on, and the output names them; `--shared` stops those too |
| `runq export fr-… [-o file]` | The flow file it was submitted with, comments included |

A draft lives in the service's memory: an hour without activity or a service restart ends
it. `--shard` and `--pack` are described in
[configuration.md](configuration.md#grouping-into-scheduler-jobs).

## Watch it

| Command | What it does |
|---|---|
| `runq ps [name] [-p project] [-t target]` | Flow runs, newest first; a project's, section's or flow's name narrows the list. A terminal shows the ones still going and the latest 20, `--all` every one |
| `runq ps fr-… [--all]` | Its runs: step, id, status, time, what each waits on, the cell it fills. Pending runs that wait on the same thing share a line; `--all` unfolds them |
| `runq ps tk-…` | The flow run that run is in |
| `runq show fr-…` | Its graph with each step's state, its tables, what failed and why |
| `runq show tk-… [--inputs \| --detail]` | One run: status, times, params, what failed. `--inputs`: the runs and run directories it read; `--detail`: everything, as JSON |
| `runq show ex-…` | A table: its cells, and the flow runs that wrote it |
| `runq show <pj-… \| name>` | A project and its tables; a flow's name (or a part of it) shows its latest run |
| `runq wait <fr-… \| tk-…>… [--until '…'] [--max 30m]` | Block until something happens, below |
| `runq logs tk-… [-n 200]` | The tail; at a terminal it then follows (`--no-follow` stops that, `--timeout 2m` bounds it) |
| `runq logs <fr-… \| flow name>` | The log of its only running or failed run; with several, they are listed to pick from |
| `runq logs tk-… --grep '<regex>' -n 20` | The last 20 matching lines, grepped on the target |
| `runq view --experiment ex-…` | Rows written by `runq.result`, one view per section (`--spec`: as view YAML; `--format csv\|markdown\|latex`) |
| `runq dashboard` | Print the dashboard's URL and open it |

`runq wait` returns when an `--until` condition holds, a watched run fails or is killed, all
have finished, or `--max` passes; without `--until`, also at any status change. A condition is
`[run.]field op value`: `step>=119` (the last `runq.log` step, any watched run),
`tk-63b3.step>=119`, or `report.status==success` (a flow step with a single run). `--json` gives
`outcome` (by priority `failed`, `until`, `finished`, `changed`, `timeout`), the runs behind
it, `matched`, `counts`, `waited_seconds` and `last_refresh` (`null` = unknown). It reads the
local service, so more waiters add no load on the cluster. Connection errors are retried until
`--max`; it exits 1 if the service stays unreachable to the end. It goes on after an SSH
disconnect as long as its process lives: redirect the output to read the result later.

## Projects and sections

| Command | What it does |
|---|---|
| `runq project [project.yaml]` | Register or update the project the file names; prints what changed |
| `runq project ls` | List projects |
| `runq rename <pj-… \| name> <new-name>` | Rename a project; its id and directories stay |
| `runq archive <fr-… \| pj-… \| name> [--restore]` | Hide a flow run or a project from default lists |
| `runq section ls <project>` | Sections with flow counts and rules; always `unsorted` |
| `runq section create <project> <name>` / `runq section rm <project> <name>` | Add / remove one (its flows become unsorted) |
| `runq section move <section> <flow>…` | File flows, named by `fr-…`, `ex-…`, or by name with `--project`. Set `section:` in the file as well |
| `runq section move <section> --view <name>` | File a saved view |
| `runq section rule add <project> <section> --name GLOB \| --path GLOB` | File new flows by name or file path; the first match wins |
| `runq section rule rm <project> <rule-id>` / `runq section sort <project>` | Remove a rule / apply the rules to unsorted flows |
| `runq tag ex-… <tag…>` · `runq tag --view <name> <tag…>` · `--clear` | Replace a table's or a view's tags |
| `runq tag ls <project>` | The tags in use, with counts |

Flows and tables are named by the flow file (`name:`, `into:`); another name there is
another flow or table.

## Views

| Command | What it does |
|---|---|
| `runq view <file.yaml>` | Save and render a view |
| `runq view <name> [--experiment ex-…] [--json] [--format latex\|markdown\|csv]` | Render a saved view |
| `runq view <name> --refresh` / `--open` | Refresh script sources / open its page |
| `runq view ls [project]` / `runq view rm <name> --project <project>` | List / delete |

View YAML and the data behind it: [views.md](views.md).

## Targets

| Command | What it does |
|---|---|
| `runq target add <name> --template=<slurm\|pbs\|sge\|tsubame\|abci> --host=… --user=…` | Add an HPC target from a preset to `~/.runq/config.yaml` |
| `runq target add local` | Use the independently running local `runqd` (GPU executor) |
| `runq target check [<name>]` | Validate templates: placeholders, id regex, sample render — free, local |
| `runq target connect <name>` | Verify SSH + host key, install the remote CLI, start the socket forward |
| `runq target disconnect <name>` | Stop the forward |
| `runq target rm <name>` | Remove a target (refused while a project uses it) |
| `runq target show [<name>]` | Current definition |

To change a target, edit `~/.runq/config.yaml` and run `runq target check <name>`;
the service reloads the file by itself.

## Service and setup

| Command | What it does |
|---|---|
| `runq serve -d` | Start the runq service (CLI backend + dashboard) in the background |
| `runq serve status` | Running? plus data dir, socket, service log and access log |
| `runq serve restart` / `runq serve stop` | Restart (always in the background) / stop |
| `runq doctor` | Self-check of this machine's setup, with fixes |
| `runq skill install [--dir <root>]` | Install the agent skill for Codex and Claude Code (again after upgrading); `runq skill show [file]` prints it |
| `runq --version` | Build version |

`runq serve` is not `runqd`: runqd is the Linux GPU executor installed
separately on GPU machines. With no targets configured the service still
starts and serves history and the dashboard.

## Clean up

| Command | What it does |
|---|---|
| `runq clean --run tk-… --show` | Preview what would be deleted. Runs that unfinished work still reads or reuses are kept, checkpoints too, and the preview names what uses them |
| `runq clean --run tk-… --yes` | Delete the run's directory, log and records — **irreversible** |
| `runq clean --flow-run fr-… --show` | Every run a flow run started, not the ones it reused |
| `runq clean --checkpoints --older-than 7d --show` | Checkpoint bytes per run and the filesystems' free space; without `--show`, deletes `checkpoints/*` only |

Selectors: `--run`, `--flow-run`, `--older-than 7d` (units h/d/w/m/y), `--orphan`,
`--archived`, `-t <target>`; `--checkpoints` combines with any of them. Without
`--yes` on a terminal, an interactive picker asks first. Only runs that have ended
are deleted; a failure runq only guessed is kept until it is confirmed or 24 h old.

A flow run's succeeded runs may be reused or read by later ones: clean failed runs one by
one, or look at the preview first.

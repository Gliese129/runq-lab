# Working while the researcher is away

Read this before a long stretch without the researcher: an overnight run, a reservation, a
study that spans days. How to wait (`runq wait`) and how to report are in SKILL.md.

## Agree on these first

Agree on them once, before the stretch, and keep the answers with the live state (the
project's notes, or the flow file's `description:`):

- **Goal and stop**: what counts as done, the deadline, whether healthy runs go on after it.
- **Exploration**: whether you may go beyond the plan (extra cells, other hyperparameters,
  more resources). Without a yes, stay on the plan and keep the ideas for the report.
- **Failed artifacts**: keep everything, small files only, or one report. That answer is the
  confirmation `runq clean` needs for failed runs in this stretch.

## Work by priority

1. **Compute first.** Allocated GPUs and reservation hours are paid for whether they work or
   idle, so submit approved follow-ups ahead of time as steps, and plan saves and evaluation
   before the walltime ends.
2. **The researcher's attention next.** Notify on completion, a fault fixed, a deviation to
   decide, or compute you cannot keep busy.
3. **Tokens last.** A quiet check is one `runq wait` or `runq ps fr-… --json`.

## Fault or deviation

- **Fault** — the plan cannot run as written (crash, OOM, quota, wrong weights, corrupted
  outputs, a bug in the code or the evaluation). Fix it without asking: its own commit, a
  small run to check, then draft again, resuming from the last clean checkpoint where the
  code can. Stop a flow run that only burns hours. Record cause and evidence. If the same
  fix fails twice, notify with what you tried.
- **Deviation** — the run would answer a different question (recipe, data, model, metrics,
  stop rule, other resources). Report and wait; meanwhile keep compute on what is approved.
- A scientific stop rule that triggers is neither: stop as it says, and report.

## Habits for a long stretch

- **After a transition, read content.** After a checkpoint save, a resume, an eval switch or
  a new stage, decode 2–3 samples and check language, reward and loss; counts alone let a
  broken stage run on unnoticed.
- **Keep your own commands bounded.** Hand long work (verification, statistics, data prep) to
  a step, or to a detached command that writes a log. Where the site has free interactive
  nodes, use their detached form (on TSUBAME: `iqrsh` with a command).
- **Keep the service outside your shell.** On `connection refused`, run `runq serve -d` once; if
  it does not stay up (sandboxes may reap it), ask the researcher to start it from a terminal.

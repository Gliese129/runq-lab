"""runq — in-task SDK for runq-lab.

Public API::

    import runq
    from runq import stats                   # estimates with errors (needs numpy)

    # Write this run
    ctx = runq.context()
    lr = ctx.params.get("lr", 1e-3)          # ablation values from the sweep

    with runq.log_group("train"):
        runq.log({"loss": loss}, step=step)  # a training curve → train/loss
    runq.link("wandb", run)                  # show the W&B run; runq.log forwards to it

    runq.result({"acc": stats.est(per_problem)}, section="math")   # a result row
    runq.result({"pass": stats.pass_at_k(correct)}, section="math")  # one row per k

    # Read other runs and write results for them (a scoring script)
    for cell in runq.experiment("ex-9d2796ad").cells:      # a table, where `runq ps` works
        cell.selected.result({"acc": score(cell.selected.output_dir)}, section="math")
    v = runq.read_run(sys.argv[1])                         # a run directory ({{@step}}), anywhere

    # Checkpoints: write under ctx.checkpoint_dir; a run that continues
    # another one gets that run's directory ({{@tk-…}}) as a param.

``runq.report`` / ``runq.record`` are the older names of ``runq.log`` /
``runq.result`` (deprecated, removed in the next release).
"""

from ._context import context
from ._exceptions import RunqError
from ._experiment import experiment, job, read_run
from ._link import link
from ._log import log, report
from ._log_group import log_group
from ._result import record, result
from . import utils

__all__ = [  # noqa: RUF022
    # Write this run: training curves (mirrored to a linked W&B run)
    "context",
    "log_group",
    "log",
    # Result rows — what views show (see _result.py)
    "result",
    # External links shown on the run (e.g. the W&B run page)
    "link",
    # Read a table, or a run directory, and write results for its runs
    # (job: older name of experiment)
    "experiment",
    "read_run",
    "job",
    # Older names: report → log, record → result
    "report",
    "record",
    # Exceptions
    "RunqError",
]

__version__ = "0.7.3"

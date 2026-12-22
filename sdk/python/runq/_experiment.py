"""Read runs, and write results for them, from a script that is not the run.

Two ways in, depending on what the script has::

    import runq
    from runq import stats

    # A table, by id: needs the runq service (your machine, or a login node
    # runq is connected to).
    for cell in runq.experiment("ex-9d2796ad").cells:
        v = cell.selected                      # the run the table shows
        if v.status == "success" and v.local:
            correct = score(v.output_dir / "preds.jsonl")   # bool (problems, samples)
            v.result({"acc": stats.pass_at_k(correct)}, section="math")

    # Run directories, from a flow step ({{@train}} in its command): works
    # anywhere the directories are readable, no service needed.
    for d in sys.argv[1:]:
        v = runq.read_run(d)
        v.result({"acc": score(v.output_dir)}, section="math")

``v.result`` is ``runq.result`` for that run: same validation, same schema
freezing, written to ``<run dir>/results.<producer>.jsonl`` (producer: the
script's file name unless given). runq reads those files like the run's own
results.jsonl, so the rows show in the run's own table, with the producer
telling them apart.

A step with ``into:`` that writes plain ``runq.result`` rows is the other way
to score: the rows then fill a table of their own.

``runq.job()``, ``exp.tasks`` and ``.record()`` are older names of
``runq.experiment()``, the cells' selected versions and ``.result()``.
"""
from __future__ import annotations

import http.client
import json
import os
import re
import socket
import sys
import warnings
from dataclasses import dataclass, field
from pathlib import Path
from urllib.parse import quote

from ._result import _writer

_PRODUCER = re.compile(r"^[A-Za-z0-9_.-]+$")
_TABLE_ID = re.compile(r"^ex-[0-9a-f]+$")
_RUN_DIR = re.compile(r"^tk-?([0-9a-f]{4,})$")  # migrated runs keep tk… without the hyphen


@dataclass(frozen=True)
class Version:
    """One run (``tk-…``). In a table it is a version of a cell."""

    id: str
    status: str  # pending, running, success, failed, killed, …
    params: dict
    task_dir: Path
    output_dir: Path
    checkpoint_dir: Path
    producer: str = field(repr=False)
    started_at: int | None = None
    finished_at: int | None = None
    # Only when read through its table (runq.experiment):
    flow_run_id: str = ""
    step: str = ""
    cell: str = ""  # "#3"
    version: int = 0  # its number within its cell (1 = the cell's first)
    selected: bool = False  # the table shows it for its cell
    shard: int = 0
    num_shards: int = 1
    target: str = ""  # where it ran

    @property
    def local(self) -> bool:
        """Its directory is on this machine's filesystem."""
        return self.task_dir.is_dir()

    @property
    def results_file(self) -> Path:
        return self.task_dir / f"results.{self.producer}.jsonl"

    def result(self, values: dict | None = None, *, section: str | None = None, **axes) -> None:
        """``runq.result`` for this run, written as this script's results."""
        self._writer().write_values(values, section, axes, fn=".result", stacklevel=3)

    def record(self, metrics: dict | None = None, *, section: str | None = None, **axes) -> None:
        """Deprecated: renamed :meth:`result`."""
        warnings.warn(".record() is renamed .result()", DeprecationWarning, stacklevel=2)
        self._writer().write_values(metrics, section, axes, fn=".result", stacklevel=3)

    def _writer(self):
        if not self.local:
            where = f" on target {self.target}" if self.target else ""
            raise FileNotFoundError(
                f"run {self.id}: its directory {self.task_dir}{where} is not on this machine; "
                "run this script where it is (the cluster's login node, or a step of the flow)"
            )
        return _writer(self.results_file)


@dataclass(frozen=True)
class Cell:
    """One cell of a table: the run it shows, and every run it has had."""

    name: str  # "#3"
    runs: list[Version]  # the runs the table shows: one, or one per shard
    versions: list[Version]  # every run of the cell, oldest first

    @property
    def selected(self) -> Version:
        """The run the table shows. A cell split into shards has several:
        use ``cell.runs`` there."""
        if len(self.runs) != 1:
            raise ValueError(
                f"cell {self.name} shows {len(self.runs)} runs, one per shard; go through cell.runs"
            )
        return self.runs[0]

    @property
    def params(self) -> dict:
        """The params of the run the table shows."""
        return self.runs[0].params


@dataclass(frozen=True)
class Experiment:
    """A table (``runq.experiment("ex-…")``), as runq knew it when read."""

    id: str
    name: str
    project: str
    flow: str
    section: str
    cells: list[Cell]

    @property
    def versions(self) -> list[Version]:
        """Every run of every cell."""
        return [v for c in self.cells for v in c.versions]

    @property
    def tasks(self) -> list[Version]:
        """Deprecated: ``[c.selected for c in exp.cells]``."""
        warnings.warn("exp.tasks is deprecated; use [c.selected for c in exp.cells]",
                      DeprecationWarning, stacklevel=2)
        return [v for c in self.cells for v in c.runs]


def experiment(ref: str | None = None, *, producer: str | None = None) -> Experiment:
    """Read a table by its id (``ex-…``): its cells, their params, status and
    directories, as of now. Inside a run, no ``ref`` = the run's own table.

    It asks the runq service, so it works where ``runq ps`` works. On a
    compute node pass run directories (``{{@step}}``) and use
    :func:`read_run`.

    ``producer`` names this script's results (``results.<producer>.jsonl``);
    it defaults to the script's file name without ``.py`` and may use
    letters, digits, ``_``, ``.`` and ``-``.
    """
    producer = _producer(producer, "runq.experiment")
    if ref is None:
        ref = os.environ.get("RUNQ_EXPERIMENT_ID", "")
        if not ref:
            raise ValueError("runq.experiment: pass the table's id (ex-…, see runq show <project>); "
                             "this process is not a run of a table")
    ref = str(ref)
    if not _TABLE_ID.match(ref):
        raise ValueError(f"runq.experiment({ref!r}): pass the table's id, written ex-9d2796ad "
                         "(for a run directory: runq.read_run)")
    table = _get(ref, f"/api/v1/experiments/{quote(ref)}")
    by_cell: dict[int, list[Version]] = {}
    for r in _get(ref, f"/api/v1/experiments/{quote(ref)}/runs")["items"]:
        by_cell.setdefault(r["cell"], []).append(_table_run(r, producer))
    cells = []
    for number, versions in sorted(by_cell.items()):
        shown = [v for v in versions if v.selected] or versions[-1:]
        cells.append(Cell(name=f"#{number}", runs=shown, versions=versions))
    return Experiment(id=table["id"], name=table.get("name", ""), project=table.get("project", ""),
                      flow=table.get("flow", ""), section=table.get("section", ""), cells=cells)


def read_run(directory: str | os.PathLike, *, producer: str | None = None) -> Version:
    """Read a run from its directory — what ``{{@step}}`` puts in a command:
    its params, status and paths, and ``.result()`` to write results for it.
    Needs no runq service. ``producer`` as in :func:`experiment`."""
    producer = _producer(producer, "runq.read_run")
    path = Path(directory)
    params_file = path / "params.json"
    try:
        params = json.loads(params_file.read_text(encoding="utf-8"))
    except FileNotFoundError:
        raise FileNotFoundError(
            f"runq.read_run: {path} is not a run directory (no params.json); "
            "pass {{@step}} as it is, without a subpath"
        ) from None
    if not isinstance(params, dict):
        raise ValueError(f"runq.read_run: {params_file} is not a JSON object")
    try:
        status = json.loads((path / "status.json").read_text(encoding="utf-8"))
    except FileNotFoundError:
        status = {}  # not started yet
    name = path.resolve().name
    run_id = _RUN_DIR.match(name)
    return Version(
        id=f"tk-{run_id.group(1)}" if run_id else name,
        status=status.get("status") or "pending",
        params=params,
        task_dir=path,
        output_dir=path / "outputs",
        checkpoint_dir=path / "checkpoints",
        producer=producer,
        started_at=status.get("started_at") or None,
        finished_at=status.get("finished_at") or None,
    )


def job(ref: str | None = None, *, producer: str | None = None) -> Experiment:
    """The older name of :func:`experiment`."""
    warnings.warn("runq.job() is renamed runq.experiment()", DeprecationWarning, stacklevel=2)
    return experiment(ref, producer=producer)


def _table_run(r: dict, producer: str) -> Version:
    return Version(
        id=r["id"], status=r["status"], params=dict(r.get("params") or {}),
        task_dir=Path(r["task_dir"]), output_dir=Path(r["output_dir"]),
        checkpoint_dir=Path(r["checkpoint_dir"]), producer=producer,
        started_at=r.get("started_at"), finished_at=r.get("finished_at"),
        flow_run_id=r["flow_run_id"], step=r["step"], cell=f"#{r['cell']}", version=r["version"],
        selected=r["shown"], shard=r["shard_index"], num_shards=r["shard_count"],
        target=r.get("target", ""),
    )


def _producer(name: str | None, fn: str) -> str:
    if name is None:
        script = sys.argv[0] if sys.argv else ""
        name = Path(script).stem if script not in ("", "-c", "-") else ""
        if not name:
            raise ValueError(f'{fn}: no script name to use as producer; pass producer="..."')
    if not isinstance(name, str) or not _PRODUCER.match(name):
        raise ValueError(
            f"{fn}: producer {name!r} must be letters, digits, '_', '.' or '-' "
            "(it names results.<producer>.jsonl)"
        )
    return name


# ── the runq service, over its Unix socket ──


def _socket_path() -> str:
    if os.environ.get("RUNQ_SOCKET"):
        return os.environ["RUNQ_SOCKET"]
    data = os.environ.get("RUNQ_DATA_DIR")
    if not data:
        root = getattr(os, "geteuid", lambda: 1)() == 0
        data = "/var/lib/runq" if root else str(Path.home() / ".local/share/runq")
    return str(Path(data) / "runq.sock")


class _UnixHTTP(http.client.HTTPConnection):
    def __init__(self, path: str):
        super().__init__("localhost", timeout=30)
        self._path = path

    def connect(self):
        self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.sock.settimeout(self.timeout)
        self.sock.connect(self._path)


def _get(ref: str, path: str) -> dict:
    sock = _socket_path()
    try:
        conn = _UnixHTTP(sock)
        conn.request("GET", path)
        resp = conn.getresponse()
        body = resp.read()
    except OSError as e:
        raise ConnectionError(
            f"runq.experiment({ref!r}): no runq service at {sock} ({e}). It works where `runq ps` "
            "does; elsewhere (a compute node) pass run directories ({{@step}}) and use runq.read_run"
        ) from None
    if resp.status != 200:
        raise LookupError(f"runq.experiment({ref!r}): {body.decode(errors='replace').strip()}")
    return json.loads(body)

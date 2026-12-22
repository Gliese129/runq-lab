"""runq.experiment() and runq.read_run(): reading runs and writing results
for them from a script that is not the run."""
import http.server
import json
import os
import socketserver
import sys
import tempfile
import threading

import pytest

import runq


def _lines(path):
    return [json.loads(line) for line in path.read_text().splitlines()]


def _run_dir(root, name="tk-5e6f7a8b", params=None, status="success"):
    d = root / name
    d.mkdir(parents=True)
    (d / "params.json").write_text(json.dumps(params or {"kl": 0.1}))
    if status:
        (d / "status.json").write_text(json.dumps({"status": status, "started_at": 10, "finished_at": 20}))
    return d


# ---- read_run: from a directory, no service ------------------------


def test_read_run(clean_env, tmp_path):
    d = _run_dir(tmp_path)
    v = runq.read_run(str(d), producer="score")
    assert (v.id, v.status, v.params, v.started_at, v.finished_at) == ("tk-5e6f7a8b", "success", {"kl": 0.1}, 10, 20)
    assert (v.output_dir, v.checkpoint_dir) == (d / "outputs", d / "checkpoints")
    assert v.local


def test_read_run_of_a_migrated_or_unstarted_run(clean_env, tmp_path):
    v = runq.read_run(_run_dir(tmp_path, "tk5e6f7a8b", status=None), producer="score")
    assert (v.id, v.status, v.started_at) == ("tk-5e6f7a8b", "pending", None)


def test_read_run_says_what_to_pass(clean_env, tmp_path):
    (tmp_path / "tk-1" / "outputs").mkdir(parents=True)
    with pytest.raises(FileNotFoundError, match="without a subpath"):
        runq.read_run(tmp_path / "tk-1" / "outputs", producer="score")


def test_result_matches_the_runs_own(clean_env, tmp_path, monkeypatch):
    """Same writer: identical lines (but ts) as runq.result inside a run."""
    own = tmp_path / "self"
    own.mkdir()
    monkeypatch.setenv("RUNQ_TASK_ID", "self")
    monkeypatch.setenv("RUNQ_TASK_DIR", str(own))
    monkeypatch.setenv("RUNQ_METRICS_FILE", str(own / "metrics.jsonl"))
    runq.context()
    values = {"acc": 0.5, "bad": float("nan")}
    with pytest.warns(UserWarning, match="dropped"):
        runq.result(values, section="math", split="test", step=100)
    d = _run_dir(tmp_path)
    with pytest.warns(UserWarning, match="dropped"):
        runq.read_run(d, producer="score").result(values, section="math", split="test", step=100)
    mine, scored = _lines(own / "results.jsonl"), _lines(d / "results.score.jsonl")
    for rec in mine + scored:
        rec.pop("ts")
    assert mine == scored
    assert scored[0]["metrics"] == {"acc": 0.5}


def test_result_freezes_keys_across_handles_and_restarts(clean_env, tmp_path):
    d = _run_dir(tmp_path)
    runq.read_run(d, producer="score").result({"acc": 0.5}, section="math", split="test")
    # A second handle in the same process shares the frozen keys.
    with pytest.warns(UserWarning, match="keys changed"):
        runq.read_run(d, producer="score").result({"acc": 0.6, "f1": 0.1}, section="math", split="test")
    # A restarted script recovers them from the file.
    from runq import _result
    _result._reset_for_tests()
    with pytest.warns(UserWarning, match="keys changed"):
        runq.read_run(d, producer="score").result({"f1": 0.2}, section="math", split="test")
    assert [r["metrics"] for r in _lines(d / "results.score.jsonl")] == [{"acc": 0.5}, {"acc": 0.6}, {"acc": None}]
    # Producers are separate sources: another one starts fresh.
    runq.read_run(d, producer="judge").result({"f1": 0.3}, section="math", split="test")
    assert _lines(d / "results.judge.jsonl")[0]["metrics"] == {"f1": 0.3}


def test_producer_defaults_to_the_script_name(clean_env, tmp_path, monkeypatch):
    d = _run_dir(tmp_path)
    monkeypatch.setattr(sys, "argv", ["/home/me/eval/score_math.py", str(d)])
    runq.read_run(d).result({"acc": 0.5})
    assert (d / "results.score_math.jsonl").exists()
    monkeypatch.setattr(sys, "argv", ["-c"])
    with pytest.raises(ValueError, match="producer="):
        runq.read_run(d)


@pytest.mark.parametrize("bad", ["bad name", "a/b", "", "über"])
def test_producer_is_validated(clean_env, tmp_path, bad):
    with pytest.raises(ValueError, match="producer"):
        runq.read_run(_run_dir(tmp_path), producer=bad)


# ---- experiment: a table, through the service ----------------------


def _table_run(root, n, version, shown=True, **over):
    run_id = over.pop("id", f"tk-{n}{version}")
    d = root / run_id
    return {"id": run_id, "flow_run_id": f"fr-{version}", "step": "train", "cell": n, "version": version,
            "shard_index": 0, "shard_count": 1, "shown": shown, "status": "success", "params": {"kl": n / 10},
            "target": "tsubame", "task_dir": str(d), "output_dir": str(d / "outputs"),
            "checkpoint_dir": str(d / "checkpoints"), "started_at": 1, "finished_at": 2, **over}


@pytest.fixture
def service(clean_env, monkeypatch):
    """A runq service with one table, ex-9d27: serve(runs) sets its runs."""
    runs: list = []

    class Handler(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            code, body = 404, {"error": "table not found"}
            if self.path == "/api/v1/experiments/ex-9d27":
                code, body = 200, {"id": "ex-9d2796ad", "name": "训练", "project": "p", "flow": "kl", "section": "main"}
            elif self.path == "/api/v1/experiments/ex-9d27/runs":
                code, body = 200, {"items": runs}
            self.send_response(code)
            self.end_headers()
            self.wfile.write(json.dumps(body).encode())

        def address_string(self):
            return "unix"

        def log_message(self, *args):
            pass

    with tempfile.TemporaryDirectory(dir="/tmp") as d:
        sock = os.path.join(d, "s")
        server = socketserver.UnixStreamServer(sock, Handler)
        threading.Thread(target=server.serve_forever, daemon=True).start()
        monkeypatch.setenv("RUNQ_SOCKET", sock)
        yield runs.extend
        server.shutdown()
        server.server_close()


def test_experiment_reads_cells(service, tmp_path):
    service([_table_run(tmp_path, 1, 1, shown=False, status="failed"), _table_run(tmp_path, 1, 2), _table_run(tmp_path, 2, 1)])
    exp = runq.experiment("ex-9d27", producer="score")
    assert (exp.id, exp.name, exp.project, exp.flow, exp.section) == ("ex-9d2796ad", "训练", "p", "kl", "main")
    one, two = exp.cells
    assert (one.name, one.selected.id, one.selected.version, one.params) == ("#1", "tk-12", 2, {"kl": 0.1})
    assert [(v.id, v.status, v.selected) for v in one.versions] == [("tk-11", "failed", False), ("tk-12", "success", True)]
    assert two.selected.output_dir == tmp_path / "tk-21" / "outputs"
    assert len(exp.versions) == 3


def test_experiment_writes_results_where_the_run_is(service, tmp_path):
    _run_dir(tmp_path, "tk-11")
    service([_table_run(tmp_path, 1, 1), _table_run(tmp_path, 2, 1)])  # tk-21 ran on another machine
    here, elsewhere = [c.selected for c in runq.experiment("ex-9d27", producer="score").cells]
    here.result({"acc": 0.5}, section="math")
    assert _lines(tmp_path / "tk-11" / "results.score.jsonl")[0]["metrics"] == {"acc": 0.5}
    assert here.local and not elsewhere.local
    with pytest.raises(FileNotFoundError, match="target tsubame"):
        elsewhere.result({"acc": 0.5})


def test_a_sharded_cell_shows_several_runs(service, tmp_path):
    service([_table_run(tmp_path, 1, 1, id=f"tk-a{i}", shard_index=i, shard_count=2) for i in range(2)])
    (cell,) = runq.experiment("ex-9d27", producer="score").cells
    assert [(v.shard, v.num_shards) for v in cell.runs] == [(0, 2), (1, 2)]
    with pytest.raises(ValueError, match="cell.runs"):
        cell.selected


def test_experiment_of_the_run_itself(service, tmp_path, monkeypatch):
    service([_table_run(tmp_path, 1, 1)])
    monkeypatch.setenv("RUNQ_EXPERIMENT_ID", "ex-9d27")
    assert runq.experiment(producer="score").name == "训练"
    monkeypatch.delenv("RUNQ_EXPERIMENT_ID")
    with pytest.raises(ValueError, match="not a run of a table"):
        runq.experiment(producer="score")


def test_experiment_errors_say_what_to_do(service, monkeypatch, tmp_path):
    with pytest.raises(LookupError, match="table not found"):
        runq.experiment("ex-0000", producer="score")
    for ref in ("ex57139a4d", str(tmp_path)):
        with pytest.raises(ValueError, match="runq.read_run"):
            runq.experiment(ref, producer="score")
    monkeypatch.setenv("RUNQ_SOCKET", str(tmp_path / "none.sock"))
    with pytest.raises(ConnectionError, match="runq.read_run"):
        runq.experiment("ex-9d27", producer="score")


def test_older_names_still_work(service, tmp_path):
    _run_dir(tmp_path, "tk-11")
    service([_table_run(tmp_path, 1, 1)])
    with pytest.warns(DeprecationWarning, match="runq.experiment"):
        exp = runq.job("ex-9d27", producer="score")
    with pytest.warns(DeprecationWarning, match="exp.cells"):
        (task,) = exp.tasks
    with pytest.warns(DeprecationWarning, match="result"):
        task.record({"acc": 0.5})
    assert (tmp_path / "tk-11" / "results.score.jsonl").exists()

# examples/

Starting points to copy. The files are annotated; the full reference is
[docs/configuration.md](../docs/configuration.md).

| You want to… | Copy |
|---|---|
| Submit a first sweep | [`flow_simple.yaml`](./flow_simple.yaml) |
| See a whole study: prepare → train → eval → report, with every field | [`flow.yaml`](./flow.yaml) |
| See every project.yaml field | [`project.yaml`](./project.yaml) |
| Evaluate models × benchmarks on a cluster, each benchmark with its own walltime | [`hpc/`](./hpc/) |
| Read params, log curves, record results in a script | [`test_train.py`](./test_train.py), [`evaluate.py`](./evaluate.py) |
| Read the runs of an earlier step | [`report.py`](./report.py) |

```bash
cp *.yaml *.py ~/my-code/ && cd ~/my-code     # then edit project.yaml
runq project project.yaml
runq draft flow.yaml                # the plan, free → dr-…
runq submit dr-… --note "first pass"
```

- **project.yaml is the code base**: where it lives, how it runs, its environment.
  **A flow file is one study.** A new study is a new flow file; a new cell, another seed
  or one more evaluation is the same file edited and drafted again.
- **A mapping under `sweep:` is a grid, a list of mappings is several grids side by
  side.** Values that belong together (a benchmark and its walltime) share a mapping.
- **`{{@step}}` is that step's run directory**, and the dependency on it.

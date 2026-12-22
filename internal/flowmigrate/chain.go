package flowmigrate

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/gliese129/runq-lab/internal/flow"
	"github.com/gliese129/runq-lab/internal/store"
)

// holdEnv is how a submission waited for another before flows: the template
// passed this scheduler job id to -hold_jid. It is a dependency the
// researcher declared, so a chain keeps it as an edge.
const holdEnv = "RUNQ_HOLD_JID"

// Chain joins experiments that were the steps of one pipeline, each waiting
// for the one before, into one flow: a flow run per attempt, its steps in
// order, the last one filling the table. An attempt may name runs of an
// earlier one; it reused them.
type Chain struct {
	Table    string              `yaml:"table"`
	Name     string              `yaml:"name"` // of the flow; "" keeps the table's flow's
	Steps    []string            `yaml:"steps"`
	FlowRuns []map[string]string `yaml:"flow_runs"` // step → run
	// QueueOnly are runs whose hold only ordered the queue (the job they
	// waited for is not what they read): no edge comes from it.
	QueueOnly []string `yaml:"queue_only"`
}

func (g Chain) check() error {
	if g.Table == "" || len(g.Steps) < 2 || len(g.FlowRuns) == 0 {
		return fmt.Errorf("chain into %q: table, steps (two or more) and flow_runs are required", g.Table)
	}
	for i, s := range g.Steps {
		if slices.Contains(g.Steps[:i], s) {
			return fmt.Errorf("chain into %s: step %q twice", g.Table, s)
		}
	}
	for i, fr := range g.FlowRuns {
		if len(fr) != len(g.Steps) {
			return fmt.Errorf("chain into %s: flow run %d names %d runs for %d steps", g.Table, i+1, len(fr), len(g.Steps))
		}
		for _, s := range g.Steps {
			if fr[s] == "" {
				return fmt.Errorf("chain into %s: flow run %d has no run for step %s", g.Table, i+1, s)
			}
		}
	}
	return nil
}

type chainMember struct {
	step, run, fr string // fr: the flow run it was in
	reused        bool
}

// joinedFlowRun keeps the snapshot of a flow run that became a step of
// another.
type joinedFlowRun struct {
	FlowRun  string       `json:"flow_run"`
	Step     string       `json:"step"`
	Migrated migratedFrom `json:"migrated"`
	Was      tidiedFrom   `json:"was"`
}

type chainRun struct {
	id, fr, table, external, hold string
}

func (t *tidier) chainRun(id string) (*chainRun, error) {
	r := &chainRun{id: id}
	var env string
	err := t.tx.QueryRowContext(t.ctx, `SELECT flow_run_id, experiment_id, COALESCE(external_id, ''), COALESCE(env_json, '') FROM runs WHERE id = ?`, id).Scan(&r.fr, &r.table, &r.external, &env)
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("run %s is not in this database", id)
	}
	if err != nil {
		return nil, err
	}
	vars := map[string]string{}
	if env != "" {
		if err := json.Unmarshal([]byte(env), &vars); err != nil {
			return nil, fmt.Errorf("run %s environment: %w", id, err)
		}
	}
	r.hold = vars[holdEnv]
	return r, nil
}

func (t *tidier) chain(g Chain) error {
	tb, err := t.table(g.Table)
	if err != nil {
		return err
	}
	last := g.Steps[len(g.Steps)-1]
	queueOnly := map[string]bool{}
	for _, id := range g.QueueOnly {
		queueOnly[id] = true
	}

	// Who is in which attempt, and what each run waited for.
	runs := map[string]*chainRun{}
	stepOf := map[string]string{}
	attempts := make([][]chainMember, len(g.FlowRuns))
	tables := []*tidyTable{tb}
	for i, fr := range g.FlowRuns {
		var prev *chainRun
		for _, step := range g.Steps {
			id := fr[step]
			u := runs[id]
			reused := u != nil
			if !reused {
				if u, err = t.chainRun(id); err != nil {
					return err
				}
				runs[id], stepOf[id] = u, step
				if (u.table == tb.id) != (step == last) {
					return fmt.Errorf("run %s of step %s is in table %s; only the last step fills %s", id, step, orNone(u.table), tb.id)
				}
				if !slices.ContainsFunc(tables, func(x *tidyTable) bool { return x.id == u.table }) {
					x, err := t.table(u.table)
					if err != nil {
						return err
					}
					if x.project != tb.project || x.section != tb.section {
						return fmt.Errorf("table %s is in another section", x.id)
					}
					tables = append(tables, x)
				}
				if err := t.chainEdge(u, prev, prev != nil && slices.ContainsFunc(attempts[i], func(m chainMember) bool { return m.run == prev.id && m.reused }), queueOnly); err != nil {
					return err
				}
			} else if stepOf[id] != step {
				return fmt.Errorf("run %s is step %s in one flow run and %s in another", id, stepOf[id], step)
			} else if step == last {
				return fmt.Errorf("flow run %d starts nothing: run %s of its last step is an earlier one's", i+1, id)
			}
			attempts[i] = append(attempts[i], chainMember{step: step, run: id, fr: u.fr, reused: reused})
			prev = u
		}
	}

	// Nothing may be left over: a table that goes, or a flow run that is
	// joined, has all its runs in this chain.
	into := map[string]string{} // flow run → the one its runs go to
	for _, members := range attempts {
		to := members[len(members)-1].fr
		for _, m := range members {
			if m.reused {
				continue
			}
			if was, ok := into[m.fr]; ok && was != to {
				return fmt.Errorf("flow run %s started runs of two attempts", m.fr)
			}
			into[m.fr] = to
		}
	}
	for _, x := range tables {
		for _, c := range x.cells {
			for _, u := range c.runs {
				if runs[u.id] == nil && (x != tb || into[u.fr] != "") {
					return fmt.Errorf("run %s of table %s is in no flow run of the chain", u.id, x.id)
				}
			}
		}
	}

	for _, x := range tables[1:] {
		if err := t.dropTable(x); err != nil {
			return err
		}
	}
	// The table's other flow runs call the step the same.
	for id, fr := range t.frs {
		if fr.from.Table != tb.id && t.gone[fr.from.Table] != tb.id || into[id] != "" {
			continue
		}
		fr.step = last
		for _, table := range []string{"runs", "flow_run_members", "steps"} {
			col := "step"
			if table == "steps" {
				col = "name"
			}
			if err := t.exec(`UPDATE `+table+` SET `+col+` = ? WHERE flow_run_id = ? AND `+col+` = ?`, last, id, StepName); err != nil {
				return err
			}
		}
		for run := range fr.from.Cells {
			t.changed[run] = true
		}
	}
	for _, members := range attempts {
		if err := t.joinAttempt(tb, members); err != nil {
			return err
		}
	}
	for _, x := range tables[1:] {
		var left int
		if err := t.tx.QueryRowContext(t.ctx, `SELECT COUNT(*) FROM flow_runs WHERE flow_id = ?`, x.flowID).Scan(&left); err != nil {
			return err
		}
		if left > 0 {
			return fmt.Errorf("flow %s keeps %d flow runs without a table", x.flowID, left)
		}
		if err := t.exec(`DELETE FROM flows WHERE id = ?`, x.flowID); err != nil {
			return err
		}
	}
	name := g.Name
	if name == "" {
		if err := t.tx.QueryRowContext(t.ctx, `SELECT name FROM flows WHERE id = ?`, tb.flowID).Scan(&name); err != nil {
			return err
		}
	}
	return t.joinFlows([]*tidyTable{tb}, name)
}

// chainEdge records that a run waits for the step before it. The run must
// have said so itself (its hold names that job), except behind a reused
// run: that one had finished, so there was nothing to hold on.
func (t *tidier) chainEdge(u, prev *chainRun, prevReused bool, queueOnly map[string]bool) error {
	declared := prev != nil && u.hold != "" && u.hold == prev.external
	switch {
	case u.hold != "" && !declared && !queueOnly[u.id]:
		return fmt.Errorf("run %s waited for job %s, which is not the step before it; list it under queue_only if that only ordered the queue", u.id, u.hold)
	case declared && queueOnly[u.id]:
		return fmt.Errorf("run %s is listed under queue_only but waited for the step before it", u.id)
	case prev == nil:
		return nil
	case !declared && !prevReused:
		return fmt.Errorf("run %s never said it waits for run %s", u.id, prev.id)
	}
	t.edges = append(t.edges, [2]string{u.id, prev.id})
	return t.exec(`INSERT INTO run_inputs (run_id, kind, upstream_run_id, source) VALUES (?, ?, ?, ?)`, u.id, store.InputWait, prev.id, store.SourceRef)
}

// joinAttempt makes one flow run of an attempt: the one that started its
// last step, with the runs of the others.
func (t *tidier) joinAttempt(tb *tidyTable, members []chainMember) error {
	id := members[len(members)-1].fr
	var from []string
	for _, m := range members {
		if !m.reused && !slices.Contains(from, m.fr) {
			from = append(from, m.fr)
		}
	}
	// Its own facts, from the flow runs it is made of.
	marks, args := strings.TrimSuffix(strings.Repeat("?, ", len(from)), ", "), make([]any, len(from))
	for i, fr := range from {
		args[i], t.chained[fr] = fr, true
	}
	var created int64
	var cancelled int
	var finished, refreshed sql.NullInt64
	if err := t.tx.QueryRowContext(t.ctx, `SELECT MIN(created_at), MAX(finished_at), MAX(refreshed_at), COUNT(cancelled_at) FROM flow_runs WHERE id IN (`+marks+`)`, args...).Scan(&created, &finished, &refreshed, &cancelled); err != nil {
		return err
	}
	if cancelled > 0 {
		// The mark stops everything a flow run started: joined, it would say
		// so of steps nobody stopped.
		return fmt.Errorf("one of the flow runs %s was cancelled as a whole; it cannot become part of another", strings.Join(from, ", "))
	}
	if err := t.exec(`CREATE TEMP TABLE chain_usage AS SELECT SUM(bytes) AS bytes, SUM(files) AS files, SUM(run_count) AS runs, MAX(measured_at) AS at FROM flow_run_usage WHERE flow_run_id IN (`+marks+`) HAVING COUNT(*) > 0`, args...); err != nil {
		return err
	}
	for _, q := range []string{`DELETE FROM steps WHERE flow_run_id IN (` + marks + `)`, `DELETE FROM flow_run_members WHERE flow_run_id IN (` + marks + `)`, `DELETE FROM flow_run_usage WHERE flow_run_id IN (` + marks + `)`} {
		if err := t.exec(q, args...); err != nil {
			return err
		}
	}
	if err := t.exec(`INSERT INTO flow_run_usage (flow_run_id, bytes, files, run_count, measured_at) SELECT ?, bytes, files, runs, at FROM chain_usage`, id); err != nil {
		return err
	}
	if err := t.exec(`DROP TABLE chain_usage`); err != nil {
		return err
	}
	statuses := make([]store.Run, len(members))
	for i, m := range members {
		role := "new"
		var table any
		if i == len(members)-1 {
			table = tb.id
		}
		if m.reused {
			role = "reused"
		} else {
			t.changed[m.run] = true
			if err := t.exec(`UPDATE runs SET flow_run_id = ?, step = ? WHERE id = ?`, id, m.step, m.run); err != nil {
				return err
			}
		}
		if err := t.exec(`INSERT INTO steps (flow_run_id, name, kind, experiment_id, position) VALUES (?, ?, ?, ?, ?)`, id, m.step, flow.KindRun, table, i); err != nil {
			return err
		}
		if err := t.exec(`INSERT INTO flow_run_members (flow_run_id, run_id, step, role) VALUES (?, ?, ?, ?)`, id, m.run, m.step, role); err != nil {
			return err
		}
		statuses[i].ID = m.run
		if err := t.tx.QueryRowContext(t.ctx, `SELECT status FROM runs WHERE id = ?`, m.run).Scan(&statuses[i].Status); err != nil {
			return err
		}
	}
	status, err := store.ProjectFlowRunStatus(statuses, false)
	if err != nil {
		return err
	}
	if !store.IsTerminalFlowRunStatus(status) {
		finished = sql.NullInt64{}
	}
	if err := t.exec(`UPDATE flow_runs SET total_runs = ?, status = ?, created_at = ?, finished_at = ?, refreshed_at = ? WHERE id = ?`, len(members), status, created, finished, refreshed, id); err != nil {
		return err
	}
	t.frs[id].chain = members
	for _, fr := range from {
		if fr != id {
			t.frs[fr].gone = true
			if err := t.exec(`DELETE FROM flow_runs WHERE id = ?`, fr); err != nil {
				return err
			}
		}
	}
	line := FlowRunChain{FlowRun: id, Status: status}
	for _, m := range members {
		mark := ""
		if m.reused {
			mark = " (reused)"
		}
		line.Runs = append(line.Runs, m.step+" "+m.run+mark)
	}
	t.rep.Chains = append(t.rep.Chains, line)
	return nil
}

// chainSnapshot writes the plan of a joined flow run: each step as its own
// submission had it, waiting for the one before by after: and no longer by
// a job id in the environment.
func (t *tidier) chainSnapshot(id string, fr *tidyFR, flowName, into string) error {
	s := &flowRunSpec{Source: "rebuild", SourcePath: fr.spec.SourcePath, Runs: map[string][]string{}, Migrated: fr.spec.Migrated, Tidied: &fr.from}
	old := fr.spec.Plan
	s.Plan = &flow.Plan{Project: old.Project, Section: old.Section, Flow: flowName, Description: old.Description, Target: old.Target}
	for i, m := range fr.chain {
		was := t.frs[m.fr]
		var planned *flow.PlannedRun
		for _, r := range was.spec.Plan.Runs {
			if slices.Equal(was.spec.Runs[r.Key], []string{m.run}) {
				planned = r
			}
		}
		if planned == nil {
			return fmt.Errorf("flow run %s has no plan for run %s", m.fr, m.run)
		}
		if was.spec.Source == "" {
			s.Source = ""
		}
		if was.spec.Plan.Target != s.Plan.Target {
			return fmt.Errorf("run %s went to target %s, the last step to %s", m.run, was.spec.Plan.Target, s.Plan.Target)
		}
		step, r := *was.spec.Plan.Steps[0], *planned
		key := m.step + "#1"
		step.Name, step.Into, step.Baseline, step.Runs, step.Upstream = m.step, "", "", []string{key}, nil
		if i == len(fr.chain)-1 {
			step.Into, step.Baseline = into, key
		}
		step.Env = map[string]string{}
		for k, v := range was.spec.Plan.Steps[0].Env {
			if k != holdEnv {
				step.Env[k] = v
			}
		}
		r.Key, r.Step, r.Into, r.Upstreams = key, m.step, step.Into, nil
		if i > 0 {
			step.Upstream = []string{fr.chain[i-1].step}
			r.Upstreams = []flow.Edge{{Key: fr.chain[i-1].step + "#1"}}
		}
		if m.reused {
			r.Decision, r.Reused = flow.DecisionReuse, []string{m.run}
		}
		if err := t.renamePlanned(m.run, &r); err != nil {
			return err
		}
		s.Plan.Steps = append(s.Plan.Steps, &step)
		s.Plan.Runs = append(s.Plan.Runs, &r)
		s.Runs[key] = []string{m.run}
		if m.fr != id && !m.reused {
			fr.from.Joined = append(fr.from.Joined, joinedFlowRun{FlowRun: m.fr, Step: m.step, Migrated: was.spec.Migrated, Was: was.from})
		}
	}
	return t.writeSpec(id, s)
}

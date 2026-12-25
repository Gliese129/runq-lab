package flow

import (
	"fmt"
	"regexp"
	"strings"
)

// Env is what expansion needs from outside the file.
type Env struct {
	Rules Rules
	// DefaultCommand is the project's command: a step with neither
	// command: nor wait: runs it.
	DefaultCommand string
	// Run looks up a run the project already has, for {{@tk-…}}; nil =
	// such refs are refused.
	Run func(id string) (*PriorRun, error)
}

// PriorRun is a run the project already has, as a ref sees it.
type PriorRun struct {
	ID      string
	Step    string
	TaskDir string
	Status  string
	Params  Params
}

// Plan is one expansion of a flow file: the steps and every run they make,
// in dependency order. A draft shows it; submitting it makes a flow run.
type Plan struct {
	Project     string        `json:"project"`
	Section     string        `json:"section,omitempty"`
	Flow        string        `json:"flow"`
	Description string        `json:"description,omitempty"`
	Target      string        `json:"target,omitempty"`
	Steps       []*PlanStep   `json:"steps"`
	Runs        []*PlannedRun `json:"runs"`
}

// PlanStep is one step of the plan. A join step has no runs of its own:
// Members are the runs it stands for.
type PlanStep struct {
	Name        string            `json:"name"`
	Kind        string            `json:"kind"` // run | join
	Into        string            `json:"into,omitempty"`
	Description string            `json:"description,omitempty"`
	Tags        []string          `json:"tags,omitempty"`
	Baseline    string            `json:"baseline,omitempty"` // key of the baseline run
	Command     string            `json:"command,omitempty"`  // template
	Upstream    []string          `json:"upstream,omitempty"` // step names (joins as written)
	Runs        []string          `json:"runs,omitempty"`     // keys
	Members     []Edge            `json:"members,omitempty"`  // join only
	Target      string            `json:"target,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
	GPUs        *int              `json:"gpus,omitempty"`
	Timeout     string            `json:"timeout,omitempty"`
}

// Kinds of plan step.
const (
	KindRun  = "run"
	KindJoin = "join"
)

// PlannedRun is one run of the plan: one cell of a step (one execution;
// with shards it becomes several runs at submit).
type PlannedRun struct {
	Key  string `json:"key"` // step#n, stable within the plan
	Step string `json:"step"`
	Into string `json:"into,omitempty"`
	// Params holds every scope; a param whose value is a ref holds the
	// ref's token ({{@train#1}}) until Finalize.
	Params Params `json:"params"`
	// CellParams are the experiment-scope params (inherited from upstream
	// runs included, ref-valued params left out): what the cell is.
	CellParams Params `json:"cell_params"`
	CellKey    string `json:"cell_key"`
	// Inherited names the params taken from an upstream run.
	Inherited []string `json:"inherited,omitempty"`
	Template  string   `json:"template"`
	Command   string   `json:"command"` // rendered, refs still tokens
	Upstreams []Edge   `json:"upstreams,omitempty"`
	Shards    int      `json:"shards"`
	// Decision: new | reuse (Decide fills these).
	Decision string   `json:"decision,omitempty"`
	Reused   []string `json:"reused,omitempty"` // run ids reused (one per shard)
	// Kept, on a new run whose earlier execution lost only some shards:
	// per shard index the run that stands, "" for the ones that run again.
	Kept []string `json:"kept,omitempty"`
	// ReusedStatus is the reused execution's status when the plan was made.
	ReusedStatus string `json:"reused_status,omitempty"`
	Note         string `json:"note,omitempty"`
}

// Edge is a run → upstream edge: to a run of this plan (Key) or to a run
// the project already has (RunID). Read: the run reads it (a ref);
// otherwise it only waits (after:, a join).
type Edge struct {
	Key   string `json:"key,omitempty"`
	RunID string `json:"run_id,omitempty"`
	Read  bool   `json:"read"`
}

func (e Edge) target() string {
	if e.RunID != "" {
		return e.RunID
	}
	return e.Key
}

// token is how a ref sits in a command until Finalize.
func (e Edge) token() string { return "{{@" + e.target() + "}}" }

// Decisions.
const (
	DecisionNew   = "new"
	DecisionReuse = "reuse"
)

// Run returns the planned run with this key, nil if none.
func (p *Plan) Run(key string) *PlannedRun {
	for _, r := range p.Runs {
		if r.Key == key {
			return r
		}
	}
	return nil
}

// Step returns the plan step with this name, nil if none.
func (p *Plan) Step(name string) *PlanStep {
	for _, s := range p.Steps {
		if s.Name == name {
			return s
		}
	}
	return nil
}

type expander struct {
	f     *File
	env   Env
	plan  *Plan
	steps map[string]*Step
	byKey map[string]*PlannedRun
}

// Expand turns a flow file into its plan: steps in dependency order, one
// run per cell, refs resolved into edges. Any ref that selects nothing, a
// filter value no run has, or a step that expands to no run is a plan
// error.
func Expand(f *File, env Env) (*Plan, error) {
	if err := f.Validate(); err != nil {
		return nil, err
	}
	x := &expander{f: f, env: env, steps: map[string]*Step{}, byKey: map[string]*PlannedRun{},
		plan: &Plan{Project: f.Project, Section: f.Section, Flow: f.Name, Description: f.Description, Target: f.Target}}
	for i := range f.Steps {
		st := &f.Steps[i]
		if IsRunID(st.Name) {
			return nil, fmt.Errorf("step %s: a step name cannot look like a run id", st.Name)
		}
		x.steps[st.Name] = st
	}
	order, deps, err := x.order()
	if err != nil {
		return nil, err
	}
	for _, name := range order {
		st := x.steps[name]
		ps := &PlanStep{Name: name, Into: st.Into, Description: st.Description, Tags: st.Tags,
			Upstream: deps[name], Target: f.Target, Env: mergeEnv(f.Env, st.Env),
			GPUs: st.GPUs, Timeout: firstNonEmpty(st.Timeout, f.Timeout)}
		if ps.GPUs == nil {
			ps.GPUs = f.GPUs
		}
		x.plan.Steps = append(x.plan.Steps, ps)
		if st.IsJoin() {
			ps.Kind = KindJoin
			for _, raw := range st.Wait {
				ref, err := parseListRef(raw)
				if err != nil {
					return nil, fmt.Errorf("step %s: wait: %w", name, err)
				}
				edges, err := x.resolve(ref, name, nil)
				if err != nil {
					return nil, fmt.Errorf("step %s: wait: %w", name, err)
				}
				ps.Members = appendEdges(ps.Members, edges, false)
			}
			continue
		}
		ps.Kind = KindRun
		if err := x.expandStep(st, ps); err != nil {
			return nil, fmt.Errorf("step %s: %w", name, err)
		}
	}
	return x.plan, nil
}

// order sorts steps so every step comes after what it refers to (file
// order among independent steps), refusing unknown steps and cycles.
func (x *expander) order() ([]string, map[string][]string, error) {
	deps := map[string][]string{}
	for _, st := range x.f.Steps {
		names, err := stepRefs(st)
		if err != nil {
			return nil, nil, fmt.Errorf("step %s: %w", st.Name, err)
		}
		for _, n := range names {
			if n == st.Name {
				return nil, nil, fmt.Errorf("step %s refers to itself", st.Name)
			}
			if x.steps[n] == nil {
				return nil, nil, fmt.Errorf("step %s refers to @%s, which is not a step of this flow (steps: %s)", st.Name, n, strings.Join(sortedKeys(x.steps), ", "))
			}
		}
		deps[st.Name] = names
	}
	var order []string
	done := map[string]bool{}
	for len(order) < len(x.f.Steps) {
		progressed := false
		for _, st := range x.f.Steps {
			if done[st.Name] {
				continue
			}
			ready := true
			for _, d := range deps[st.Name] {
				if !done[d] {
					ready = false
					break
				}
			}
			if ready {
				done[st.Name] = true
				order = append(order, st.Name)
				progressed = true
			}
		}
		if !progressed {
			var stuck []string
			for _, st := range x.f.Steps {
				if !done[st.Name] {
					stuck = append(stuck, st.Name)
				}
			}
			return nil, nil, fmt.Errorf("steps %s refer to each other in a cycle", strings.Join(stuck, ", "))
		}
	}
	return order, deps, nil
}

// stepRefs lists the steps a step refers to, in first-use order.
func stepRefs(st Step) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	add := func(r Ref) {
		if r.Step != "" && !seen[r.Step] {
			seen[r.Step] = true
			out = append(out, r.Step)
		}
	}
	spans, err := scanRefs(st.Command)
	if err != nil {
		return nil, err
	}
	for _, sp := range spans {
		add(sp.Ref)
	}
	for _, g := range st.Sweep.Grids {
		for _, ax := range g {
			if ax.Ref != nil {
				add(*ax.Ref)
			}
		}
	}
	for _, list := range [][]string{st.Wait, st.After} {
		for _, raw := range list {
			r, err := parseListRef(raw)
			if err != nil {
				return nil, err
			}
			add(r)
		}
	}
	return out, nil
}

// assignment is one axis value of one combination.
type assignment struct {
	name      string
	value     any
	edge      *Edge  // ref axis: the upstream run
	inherited Params // ref axis: the upstream run's cell params
}

func (x *expander) expandStep(st *Step, ps *PlanStep) error {
	template := st.Command
	if template == "" {
		template = x.env.DefaultCommand
	}
	if strings.TrimSpace(template) == "" {
		return fmt.Errorf("no command (write command:, or set the project's command)")
	}
	ps.Command = template
	base := Params{}
	for k, v := range x.f.Params {
		base[k] = v
	}
	for k, v := range st.Params {
		base[k] = v
	}
	combos := [][]assignment{nil}
	if len(st.Sweep.Grids) > 0 {
		combos = nil
		for _, g := range st.Sweep.Grids {
			gc, err := x.gridCombos(st.Name, g)
			if err != nil {
				return err
			}
			combos = append(combos, gc...)
		}
	}
	spans, err := scanRefs(template)
	if err != nil {
		return err
	}
	seenCell := map[string]string{}
	for _, combo := range combos {
		run, err := x.buildRun(st, base, combo, template, spans)
		if err != nil {
			return err
		}
		run.Key = fmt.Sprintf("%s#%d", st.Name, len(ps.Runs)+1)
		if prev, ok := seenCell[run.CellKey]; ok {
			return fmt.Errorf("%s and %s are the same cell (same experiment params %s); drop one", prev, run.Key, formatParams(run.CellParams))
		}
		seenCell[run.CellKey] = run.Key
		ps.Runs = append(ps.Runs, run.Key)
		x.byKey[run.Key] = run
		x.plan.Runs = append(x.plan.Runs, run)
	}
	if len(ps.Runs) == 0 {
		return fmt.Errorf("expands to 0 runs; check its sweep")
	}
	if len(st.Baseline) > 0 {
		key, err := x.baseline(st, ps)
		if err != nil {
			return err
		}
		ps.Baseline = key
	} else if st.Into != "" {
		ps.Baseline = ps.Runs[0]
	}
	return nil
}

// gridCombos is the cross product of one grid's axes.
func (x *expander) gridCombos(step string, g Grid) ([][]assignment, error) {
	combos := [][]assignment{nil}
	for _, ax := range g {
		var vals []assignment
		if ax.Ref != nil {
			if ax.Ref.RunID != "" {
				return nil, fmt.Errorf("sweep %s: sweep over a step's runs (\"@step[*]\"); use {{@%s}} in the command for one existing run", ax.Name, ax.Ref.RunID)
			}
			for _, m := range ax.Ref.Filter {
				if m.Self != "" {
					return nil, fmt.Errorf("sweep %s: {{%s}} has no value while the sweep is expanding; filter with literal values", ax.Name, m.Self)
				}
			}
			if x.steps[ax.Ref.Step].IsJoin() {
				return nil, fmt.Errorf("sweep %s: @%s is a join step; sweep over the step whose runs you read", ax.Name, ax.Ref.Step)
			}
			edges, err := x.resolve(*ax.Ref, step, nil)
			if err != nil {
				return nil, fmt.Errorf("sweep %s: %w", ax.Name, err)
			}
			for _, e := range edges {
				e := e
				e.Read = true
				up := x.byKey[e.Key]
				vals = append(vals, assignment{name: ax.Name, value: e.token(), edge: &e, inherited: up.CellParams})
			}
		} else {
			for _, v := range ax.Values {
				vals = append(vals, assignment{name: ax.Name, value: v})
			}
		}
		var next [][]assignment
		for _, c := range combos {
			for _, v := range vals {
				nc := append(append([]assignment(nil), c...), v)
				next = append(next, nc)
			}
		}
		combos = next
	}
	return combos, nil
}

func (x *expander) buildRun(st *Step, base Params, combo []assignment, template string, spans []refSpan) (*PlannedRun, error) {
	rules := x.env.Rules
	params := cloneParams(base)
	refParam := map[string]bool{}
	inheritedFrom := map[string]string{} // param → axis it came from
	var edges []Edge
	// Inherited params override the shared params …
	for _, a := range combo {
		if a.edge == nil {
			continue
		}
		edges = appendEdges(edges, []Edge{*a.edge}, true)
		for _, k := range sortedKeys(a.inherited) {
			v := a.inherited[k]
			if from, ok := inheritedFrom[k]; ok && !SameValue(params[k], v) {
				return nil, fmt.Errorf("sweep %s and %s both bring param %s with different values (%s vs %s)", from, a.name, k, FormatValue(params[k]), FormatValue(v))
			}
			params[k] = v
			inheritedFrom[k] = a.name
		}
	}
	// … and this step's own axes override both.
	for _, a := range combo {
		if from, ok := inheritedFrom[a.name]; ok {
			return nil, fmt.Errorf("sweep %s is also a param of the runs sweep %s reads; rename one", a.name, from)
		}
		params[a.name] = a.value
		if a.edge != nil {
			refParam[a.name] = true
		}
	}
	run := &PlannedRun{Step: st.Name, Into: st.Into, Params: params, Template: template, Shards: 1}
	run.Inherited = sortedKeys(inheritedFrom)
	run.CellParams = Params{}
	for k, v := range params {
		if rules.CellParam(k) && !refParam[k] {
			run.CellParams[k] = v
		}
	}
	run.CellKey = CellKey(run.CellParams)

	// Command refs: each becomes the tokens of the runs it selects.
	var b strings.Builder
	last := 0
	for _, sp := range spans {
		if sp.Ref.Step != "" && x.steps[sp.Ref.Step].IsJoin() {
			return nil, fmt.Errorf("{{@%s}}: a join step has no directory; wait on it with after: [\"@%s\"]", sp.Ref.Step, sp.Ref.Step)
		}
		sel, err := x.resolve(sp.Ref, st.Name, params)
		if err != nil {
			return nil, err
		}
		toks := make([]string, len(sel))
		for i := range sel {
			sel[i].Read = true
			toks[i] = sel[i].token()
		}
		edges = appendEdges(edges, sel, true)
		b.WriteString(template[last:sp.Start])
		b.WriteString(strings.Join(toks, " "))
		last = sp.End
	}
	b.WriteString(template[last:])
	cmd, err := rules.Render(b.String(), params)
	if err != nil {
		return nil, err
	}
	run.Command = cmd
	for _, raw := range st.After {
		ref, err := parseListRef(raw)
		if err != nil {
			return nil, fmt.Errorf("after: %w", err)
		}
		sel, err := x.resolve(ref, st.Name, params)
		if err != nil {
			return nil, fmt.Errorf("after: %w", err)
		}
		edges = appendEdges(edges, sel, false)
	}
	run.Upstreams = edges
	return run, nil
}

// resolve is the runs a ref selects. self gives {{param}} in filters their
// value (nil while a sweep expands).
func (x *expander) resolve(ref Ref, from string, self Params) ([]Edge, error) {
	if ref.RunID != "" {
		if x.env.Run == nil {
			return nil, fmt.Errorf("@%s: refs to existing runs need the project's runs", ref.RunID)
		}
		pr, err := x.env.Run(ref.RunID)
		if err != nil {
			return nil, fmt.Errorf("@%s: %w", ref.RunID, err)
		}
		if pr == nil {
			return nil, fmt.Errorf("@%s: no such run in project %s", ref.RunID, x.f.Project)
		}
		return []Edge{{RunID: ref.RunID}}, nil
	}
	ps := x.plan.Step(ref.Step)
	if ps == nil {
		return nil, fmt.Errorf("@%s is not expanded before %s (internal order error)", ref.Step, from)
	}
	if ps.Kind == KindJoin {
		if len(ref.Filter) > 0 {
			return nil, fmt.Errorf("@%s is a join step; filter the steps it waits on instead", ref.Step)
		}
		return append([]Edge(nil), ps.Members...), nil
	}
	cands := make([]*PlannedRun, 0, len(ps.Runs))
	for _, k := range ps.Runs {
		cands = append(cands, x.byKey[k])
	}
	for _, m := range ref.Filter {
		values := m.Values
		if m.Self != "" {
			v, ok := self[m.Self]
			if !ok {
				return nil, fmt.Errorf("@%s: filter %s={{%s}}: %s has no param %s", ref.String(), m.Param, m.Self, from, m.Self)
			}
			values = []any{v}
		}
		var have []any
		for _, c := range cands {
			if v, ok := c.Params[m.Param]; ok {
				have = appendUnique(have, v)
			}
		}
		if len(have) == 0 {
			return nil, fmt.Errorf("@%s: step %s has no param %s (params: %s)", ref.String(), ref.Step, m.Param, strings.Join(paramNames(cands), ", "))
		}
		for _, v := range values {
			if !containsValue(have, v) {
				return nil, fmt.Errorf("@%s: no run of %s has %s=%s (values: %s)", ref.String(), ref.Step, m.Param, FormatValue(v), formatValues(have))
			}
		}
		var kept []*PlannedRun
		for _, c := range cands {
			if v, ok := c.Params[m.Param]; ok && containsValue(values, v) {
				kept = append(kept, c)
			}
		}
		cands = kept
	}
	if len(cands) == 0 {
		return nil, fmt.Errorf("@%s selects 0 runs", ref.String())
	}
	out := make([]Edge, len(cands))
	for i, c := range cands {
		out[i] = Edge{Key: c.Key}
	}
	return out, nil
}

// baseline finds the one run whose params include every baseline: value.
func (x *expander) baseline(st *Step, ps *PlanStep) (string, error) {
	var hits []string
	for _, k := range ps.Runs {
		r := x.byKey[k]
		ok := true
		for name, v := range st.Baseline {
			if got, has := r.Params[name]; !has || !SameValue(got, v) {
				ok = false
				break
			}
		}
		if ok {
			hits = append(hits, k)
		}
	}
	switch len(hits) {
	case 1:
		return hits[0], nil
	case 0:
		return "", fmt.Errorf("baseline %s matches no cell", formatParams(st.Baseline))
	default:
		return "", fmt.Errorf("baseline %s matches %d cells (%s); add params until it names one", formatParams(st.Baseline), len(hits), strings.Join(hits, ", "))
	}
}

// appendEdges adds edges not yet present; a read edge upgrades a wait.
func appendEdges(dst, add []Edge, read bool) []Edge {
	for _, e := range add {
		e.Read = e.Read || read
		found := false
		for i := range dst {
			if dst[i].target() == e.target() {
				dst[i].Read = dst[i].Read || e.Read
				found = true
				break
			}
		}
		if !found {
			dst = append(dst, e)
		}
	}
	return dst
}

func appendUnique(list []any, v any) []any {
	if containsValue(list, v) {
		return list
	}
	return append(list, v)
}

func containsValue(list []any, v any) bool {
	for _, x := range list {
		if SameValue(x, v) {
			return true
		}
	}
	return false
}

func formatValues(vals []any) string {
	out := make([]string, len(vals))
	for i, v := range vals {
		out[i] = FormatValue(v)
	}
	return strings.Join(out, ", ")
}

func formatParams(p map[string]any) string {
	keys := sortedKeys(p)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = k + "=" + FormatValue(p[k])
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

func paramNames(runs []*PlannedRun) []string {
	set := map[string]bool{}
	for _, r := range runs {
		for k := range r.Params {
			set[k] = true
		}
	}
	return sortedKeys(set)
}

func mergeEnv(a, b map[string]string) map[string]string {
	if len(a) == 0 && len(b) == 0 {
		return nil
	}
	out := make(map[string]string, len(a)+len(b))
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

var tokenRe = regexp.MustCompile(`\{\{@([A-Za-z0-9_-]+#[0-9]+|tk-[0-9a-f]+)}}`)

// Finalize swaps every ref token in s for what dirOf gives the run it
// names (a plan key or an existing run id): its directory, or the
// directories of all its shards joined by spaces.
func Finalize(s string, dirOf func(target string) (string, error)) (string, error) {
	var firstErr error
	out := tokenRe.ReplaceAllStringFunc(s, func(tok string) string {
		target := tokenRe.FindStringSubmatch(tok)[1]
		dir, err := dirOf(target)
		if err != nil && firstErr == nil {
			firstErr = err
		}
		return dir
	})
	return out, firstErr
}

// FinalizeParams is Finalize over every string param value.
func FinalizeParams(p Params, dirOf func(target string) (string, error)) (Params, error) {
	out := make(Params, len(p))
	for k, v := range p {
		if s, ok := v.(string); ok && strings.Contains(s, "{{@") {
			fs, err := Finalize(s, dirOf)
			if err != nil {
				return nil, err
			}
			out[k] = fs
			continue
		}
		out[k] = v
	}
	return out, nil
}

// Starts is how many runs a planned run starts when split into shards.
func (r *PlannedRun) Starts(shards int) int {
	if r.Decision == DecisionReuse {
		return 0
	}
	n := max(shards, 1)
	for _, id := range r.Kept {
		if id != "" {
			n--
		}
	}
	return n
}

// Counts sums a decided plan: runs to start and runs reused.
func (p *Plan) Counts() (fresh, reused int) {
	for _, r := range p.Runs {
		if r.Decision == DecisionReuse {
			reused += len(r.Reused)
		} else {
			n := r.Starts(r.Shards)
			fresh += n
			reused += max(r.Shards, 1) - n // individual shards that stand
		}
	}
	return fresh, reused
}

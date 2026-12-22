package flow

import (
	"fmt"
	"regexp"
	"slices"
)

var shardParam = regexp.MustCompile(`(?i)(^|[_-])shard([_-]?(id|idx|index|i|no|rank))?$`)

// HandShards warns about table steps that sweep a shard number: every shard
// becomes a row the researcher reads, where the row should be the whole
// cell. Splitting is the draft's business (--shard).
func (p *Plan) HandShards() []string {
	var out []string
	for _, st := range p.Steps {
		if st.Into == "" {
			continue
		}
		fresh := false
		values := map[string][]string{}
		for _, key := range st.Runs {
			r := p.Run(key)
			fresh = fresh || r.Decision != DecisionReuse
			for name, v := range r.CellParams {
				if !shardParam.MatchString(name) || p.inherits(r, name) {
					continue // said once, at the step that sweeps it
				}
				if s := fmt.Sprint(v); !slices.Contains(values[name], s) {
					values[name] = append(values[name], s)
				}
			}
		}
		if !fresh {
			continue
		}
		for _, name := range sortedKeys(values) {
			if n := len(values[name]); n > 1 {
				out = append(out, fmt.Sprintf("step %s sweeps %s, so each shard becomes its own row of the table. For one cell in %d shards: take %s out of sweep:, let the script read RUNQ_SHARD and RUNQ_NUM_SHARDS, and draft with --shard %s=%d",
					st.Name, name, n, name, st.Name, n))
			}
		}
	}
	return out
}

func (p *Plan) inherits(r *PlannedRun, name string) bool {
	return slices.ContainsFunc(r.Upstreams, func(e Edge) bool {
		if e.Key == "" {
			return false
		}
		_, ok := p.Run(e.Key).CellParams[name]
		return ok
	})
}

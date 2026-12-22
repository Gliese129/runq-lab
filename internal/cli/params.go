package cli

import (
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/gliese129/runq-lab/internal/flow"
)

// Cells have no names (approach/experiment-id-autocreate): what tells one
// from its neighbours is the params that differ. These helpers pick those
// out, so a line says "model=paired" instead of every param.

// varying lists the params whose value is not the same in every set
// (sorted); a param some sets lack varies too. One set varies in nothing.
func varying(sets []map[string]any) []string {
	first := map[string]any{}
	seen := map[string]int{}
	differs := map[string]bool{}
	for _, s := range sets {
		for k, v := range s {
			seen[k]++
			if f, ok := first[k]; !ok {
				first[k] = v
			} else if !flow.SameValue(f, v) {
				differs[k] = true
			}
		}
	}
	var out []string
	for k, n := range seen {
		if differs[k] || n != len(sets) {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// withoutRunDirs drops the names whose values are run directories (a sweep
// over "@step[*]"), unless nothing else is left: the upstream run and the
// params inherited from it say the same.
func withoutRunDirs(names []string, sets []map[string]any) []string {
	var out []string
	for _, n := range names {
		for _, s := range sets {
			if v, ok := s[n].(string); !ok || !runDirRe.MatchString(v) {
				out = append(out, n)
				break
			}
		}
	}
	if len(out) == 0 {
		return names
	}
	return out
}

// pickParams writes the named params of one set: "model=paired window=w1".
func pickParams(params map[string]any, names []string) string {
	var parts []string
	for _, k := range names {
		if v, ok := params[k]; ok {
			parts = append(parts, k+"="+shortValue(v))
		}
	}
	return strings.Join(parts, " ")
}

// shape names a set of cells by what varies: "model × window" when they are
// the full cross product, "model, window" when only some combinations are
// there.
func shape(sets []map[string]any) string {
	names := varying(sets)
	product := 1
	for _, k := range names {
		var vals []any
		for _, s := range sets {
			v := s[k]
			known := false
			for _, x := range vals {
				known = known || flow.SameValue(x, v)
			}
			if !known {
				vals = append(vals, v)
			}
		}
		product *= len(vals)
	}
	if product == len(sets) {
		return strings.Join(names, " × ")
	}
	return strings.Join(names, ", ")
}

var runDirRe = regexp.MustCompile(`^\S*/(tk-[0-9a-f]+)(/\S*)?$`)

// shortValue keeps a param readable on a line: a run directory is the run's
// id, a long path its last part.
func shortValue(v any) string {
	s := strings.Join(strings.Fields(flow.FormatValue(v)), " ") // one line
	if m := runDirRe.FindStringSubmatch(s); m != nil {
		return m[1] + m[2]
	}
	const limit = 36
	if displayWidth(s) <= limit {
		return s
	}
	if strings.Contains(s, "/") && !strings.Contains(s, " ") {
		if base := "…/" + path.Base(s); displayWidth(base) <= limit {
			return base
		}
	}
	return width.Truncate(s, limit, "…")
}

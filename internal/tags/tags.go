// Package tags normalizes the tags an experiment or a view carries.
//
// A name says what one thing is; a section says which part of the report it
// belongs to (one each); tags are the dimensions that cut across sections —
// the kind of run (train, eval, probe, baseline, smoke) and the benchmark —
// so a list can be filtered by them. Several per thing.
package tags

import (
	"fmt"
	"regexp"
	"strings"
)

// Max is how many tags one experiment or view may carry.
const Max = 16

var valid = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,39}$`)

// Normalize trims and lower-cases each tag and drops repeats, keeping the
// first-given order. A tag is a word: a lower-case letter or digit first,
// then letters, digits, '.', '_' or '-', at most 40 characters ("eval",
// "math-dev40", "aime2024"). Empty input gives nil.
func Normalize(in []string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, raw := range in {
		t := strings.ToLower(strings.TrimSpace(raw))
		if t == "" || seen[t] {
			continue
		}
		if !valid.MatchString(t) {
			return nil, fmt.Errorf("tag %q: use one word of letters, digits, '.', '_' or '-' (e.g. eval, math-dev40)", raw)
		}
		seen[t] = true
		out = append(out, t)
	}
	if len(out) > Max {
		return nil, fmt.Errorf("%d tags: at most %d", len(out), Max)
	}
	return out, nil
}

// Count is how often a tag is used in a project.
type Count struct {
	Tag         string `json:"tag"`
	Experiments int    `json:"experiments"`
	Views       int    `json:"views"`
}

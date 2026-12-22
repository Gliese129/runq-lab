// Package flow reads flow files (flow.yaml) and expands them into the runs
// one submission would make: every step becomes one run per cell, refs
// ({{@step}}, {{@step[filter]}}, {{@tk-…}}, "@step[*]" as a sweep value)
// become run → run edges, and join steps (wait: only) dissolve into the
// edges of the steps that wait on them. The expansion is the draft preview
// and the submission at once: the same Plan.
package flow

import (
	"bytes"
	"fmt"
	"path"
	"strings"

	"gopkg.in/yaml.v3"
)

// File is one flow.yaml.
type File struct {
	Project string `yaml:"project"`
	Section string `yaml:"section,omitempty"`
	// Name names the flow inside its section; empty = the file's name
	// without .yaml.
	Name        string            `yaml:"name,omitempty"`
	Description string            `yaml:"description,omitempty"`
	Target      string            `yaml:"target,omitempty"`
	Params      map[string]any    `yaml:"params,omitempty"`
	Env         map[string]string `yaml:"env,omitempty"`
	// GPUs (per run) and Timeout (human duration, "3h") default the
	// project's defaults; a step may set its own.
	GPUs    *int   `yaml:"gpus,omitempty"`
	Timeout string `yaml:"timeout,omitempty"`
	Steps   Steps  `yaml:"steps"`

	sourcePath string
}

// Steps keep the order the file writes them in (a YAML mapping).
type Steps []Step

// Step is one entry of steps:. A step with only wait: is a join: it makes
// no run, and whoever waits on it waits on everything it lists.
type Step struct {
	Name    string `yaml:"-"`
	Command string `yaml:"command,omitempty"`
	// Into names the table (experiment) this step's runs fill; empty =
	// the runs stay out of every table.
	Into        string         `yaml:"into,omitempty"`
	Description string         `yaml:"description,omitempty"`
	Tags        []string       `yaml:"tags,omitempty"`
	Baseline    map[string]any `yaml:"baseline,omitempty"`
	Sweep       Sweep          `yaml:"sweep,omitempty"`
	Params      map[string]any `yaml:"params,omitempty"`
	// Wait makes a join step (no command); After waits without reading.
	Wait    []string          `yaml:"wait,omitempty"`
	After   []string          `yaml:"after,omitempty"`
	Env     map[string]string `yaml:"env,omitempty"`
	GPUs    *int              `yaml:"gpus,omitempty"`
	Timeout string            `yaml:"timeout,omitempty"`
}

// IsJoin reports whether the step only joins others (wait: and nothing to run).
func (s Step) IsJoin() bool { return len(s.Wait) > 0 }

// Sweep is one grid (a mapping: the cross product of its axes) or the union
// of several (a list of mappings).
type Sweep struct{ Grids []Grid }

// Grid keeps its axes in the order written.
type Grid []Axis

// Axis is one swept param: literal values, or a ref ("@train[*]") whose
// selected runs are the values.
type Axis struct {
	Name   string
	Values []any
	Ref    *Ref
}

// UnmarshalYAML reads steps: as an ordered mapping.
func (s *Steps) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: steps: is a mapping of step name → step", n.Line)
	}
	seen := map[string]bool{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		name := n.Content[i].Value
		if !validName(name) {
			return fmt.Errorf("line %d: step name %q: use letters, digits, - and _", n.Content[i].Line, name)
		}
		if seen[name] {
			return fmt.Errorf("line %d: step %q appears twice", n.Content[i].Line, name)
		}
		seen[name] = true
		var st Step
		if err := n.Content[i+1].Decode(&st); err != nil {
			return fmt.Errorf("step %s: %w", name, err)
		}
		st.Name = name
		*s = append(*s, st)
	}
	return nil
}

// UnmarshalYAML reads a sweep: a mapping, or a list of mappings.
func (s *Sweep) UnmarshalYAML(n *yaml.Node) error {
	switch n.Kind {
	case yaml.MappingNode:
		g, err := decodeGrid(n)
		if err != nil {
			return err
		}
		s.Grids = []Grid{g}
	case yaml.SequenceNode:
		for _, item := range n.Content {
			if item.Kind != yaml.MappingNode {
				return fmt.Errorf("line %d: each sweep entry is a mapping of param → values", item.Line)
			}
			g, err := decodeGrid(item)
			if err != nil {
				return err
			}
			s.Grids = append(s.Grids, g)
		}
	default:
		return fmt.Errorf("line %d: sweep: is a mapping of param → values, or a list of them", n.Line)
	}
	return nil
}

func decodeGrid(n *yaml.Node) (Grid, error) {
	var g Grid
	for i := 0; i+1 < len(n.Content); i += 2 {
		name, val := n.Content[i].Value, n.Content[i+1]
		ax := Axis{Name: name}
		switch val.Kind {
		case yaml.SequenceNode:
			if err := val.Decode(&ax.Values); err != nil {
				return nil, fmt.Errorf("sweep %s: %w", name, err)
			}
			if len(ax.Values) == 0 {
				return nil, fmt.Errorf("line %d: sweep %s has no values", val.Line, name)
			}
		case yaml.ScalarNode:
			var v any
			if err := val.Decode(&v); err != nil {
				return nil, fmt.Errorf("sweep %s: %w", name, err)
			}
			if str, ok := v.(string); ok && strings.HasPrefix(str, "@") {
				ref, err := ParseRef(str[1:])
				if err != nil {
					return nil, fmt.Errorf("sweep %s: %w", name, err)
				}
				ax.Ref = &ref
			} else {
				ax.Values = []any{v}
			}
		default:
			return nil, fmt.Errorf("line %d: sweep %s: give a list of values or a ref like \"@train[*]\"", val.Line, name)
		}
		g = append(g, ax)
	}
	return g, nil
}

// Parse reads a flow file. sourcePath (may be empty) names the flow when
// the file sets no name:.
func Parse(src []byte, sourcePath string) (*File, error) {
	var f File
	dec := yaml.NewDecoder(bytes.NewReader(src))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("read flow file: %w", err)
	}
	f.sourcePath = sourcePath
	if f.Name == "" && sourcePath != "" {
		base := path.Base(strings.ReplaceAll(sourcePath, "\\", "/"))
		f.Name = strings.TrimSuffix(strings.TrimSuffix(base, ".yaml"), ".yml")
	}
	if err := f.Validate(); err != nil {
		return nil, err
	}
	return &f, nil
}

// Validate checks what can be checked without the project: names, the
// shape of each step, table names unique within the flow.
func (f *File) Validate() error {
	if strings.TrimSpace(f.Project) == "" {
		return fmt.Errorf("project: is required")
	}
	if strings.TrimSpace(f.Name) == "" {
		return fmt.Errorf("name: is required (or pass the file's path)")
	}
	if len(f.Steps) == 0 {
		return fmt.Errorf("steps: is empty")
	}
	tables := map[string]string{}
	for _, st := range f.Steps {
		if st.IsJoin() {
			if st.Command != "" || st.Into != "" || len(st.Sweep.Grids) > 0 || len(st.Params) > 0 {
				return fmt.Errorf("step %s: a join step has only wait: (no command, into, sweep or params)", st.Name)
			}
			continue
		}
		if st.Into != "" {
			if prev, ok := tables[st.Into]; ok {
				return fmt.Errorf("steps %s and %s both write table %q: a table belongs to one step", prev, st.Name, st.Into)
			}
			tables[st.Into] = st.Name
		} else if len(st.Baseline) > 0 || len(st.Tags) > 0 {
			return fmt.Errorf("step %s: baseline and tags belong to a table, and it has no into: key", st.Name)
		}
		for _, g := range st.Sweep.Grids {
			seen := map[string]bool{}
			for _, ax := range g {
				if seen[ax.Name] {
					return fmt.Errorf("step %s: sweep names %s twice", st.Name, ax.Name)
				}
				seen[ax.Name] = true
			}
		}
	}
	return nil
}

func validName(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

// SourcePathOrEmpty is the path Parse was given ("" = none), for section
// rules that match a file path.
func (f *File) SourcePathOrEmpty() string { return f.sourcePath }

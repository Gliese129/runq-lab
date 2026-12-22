package cli

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/gliese129/runq-lab/internal/backend"
)

// ── ids (approach/id-prefix-hyphen) ──
//
// Every id a person or an agent types carries its kind: pj- project,
// ex- table, fr- flow run, tk- run, dr- draft. Any unique prefix of an id is
// enough (the service resolves it); a run may also be named by its place in
// a table: ex-…/#3 (the version the table shows) or ex-…/#3@v2.

type refKind int

const (
	refName refKind = iota // anything else: a project's name
	refProject
	refTable
	refFlowRun
	refRun
	refDraft
)

var idRe = regexp.MustCompile(`^(pj|ex|fr|tk|dr)-[0-9a-f]*$`)

var kindOfPrefix = map[string]refKind{"pj": refProject, "ex": refTable, "fr": refFlowRun, "tk": refRun, "dr": refDraft}

func kindOf(ref string) refKind {
	if exp, cell, ok := strings.Cut(ref, "/"); ok && kindOf(exp) == refTable && cell != "" {
		return refRun
	}
	if !idRe.MatchString(ref) {
		return refName
	}
	return kindOfPrefix[ref[:2]]
}

func (k refKind) String() string {
	switch k {
	case refProject:
		return "a project"
	case refTable:
		return "a table"
	case refFlowRun:
		return "a flow run"
	case refRun:
		return "a run"
	case refDraft:
		return "a draft"
	}
	return "not an id"
}

// wrongRef says what a command takes instead of the ref it got.
func wrongRef(command, takes, ref string) error {
	return fmt.Errorf("%s takes %s; %s is %s", command, takes, ref, kindOf(ref))
}

// resolveFlowRun, resolveRun and resolveTable turn a typed id or prefix into
// the full id.
func resolveFlowRun(ctx context.Context, be backend.Backend, ref string) (string, error) {
	d, err := be.GetFlowRun(ctx, ref)
	if err != nil {
		return "", err
	}
	return d.FlowRun.ID, nil
}

func resolveRun(ctx context.Context, be backend.Backend, ref string) (string, error) {
	v, err := be.GetTask(ctx, ref)
	if err != nil {
		return "", err
	}
	return v.ID, nil
}

func resolveTable(ctx context.Context, be backend.Backend, ref string) (*backend.ExperimentView, error) {
	if kindOf(ref) != refTable {
		return nil, wrongRef("this", "a table (ex-…)", ref)
	}
	x, ok := be.(backend.Experimenter)
	if !ok {
		return nil, fmt.Errorf("this backend does not read tables")
	}
	return x.GetExperiment(ctx, ref)
}

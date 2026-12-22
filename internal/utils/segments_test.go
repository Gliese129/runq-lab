package utils

import (
	"reflect"
	"strings"
	"testing"
)

func TestRenderSubmitSegments(t *testing.T) {
	const tmpl = "qsub -g {{param.group}} [[-ar {{param.ar_id}}]] [[--no-requeue]] -N {{name}} {{run_sh}}"
	base := map[string]string{"param.group": "tga-x", "name": "rq-1", "run_sh": "/r.sh"}
	with := func(kv ...string) map[string]string {
		vars := map[string]string{}
		for k, v := range base {
			vars[k] = v
		}
		for i := 0; i < len(kv); i += 2 {
			vars[kv[i]] = kv[i+1]
		}
		return vars
	}

	cases := []struct {
		name string
		vars map[string]string
		want string
	}{
		{"both on", with("param.ar_id", "9245", "param.no-requeue", "true"),
			"qsub -g 'tga-x' -ar '9245' --no-requeue -N 'rq-1' '/r.sh'"},
		{"both missing", base,
			"qsub -g 'tga-x' -N 'rq-1' '/r.sh'"},
		{"empty value and falsy switch drop", with("param.ar_id", "", "param.no-requeue", "false"),
			"qsub -g 'tga-x' -N 'rq-1' '/r.sh'"},
		{"switch truthiness is case-insensitive", with("param.no-requeue", "Yes"),
			"qsub -g 'tga-x' --no-requeue -N 'rq-1' '/r.sh'"},
		{"value is shell-quoted", with("param.ar_id", "1; rm -rf ~"),
			"qsub -g 'tga-x' -ar '1; rm -rf ~' -N 'rq-1' '/r.sh'"},
	}
	for _, c := range cases {
		got, err := RenderSubmit(tmpl, c.vars)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

func TestRenderSubmitDroppedSegmentSpacing(t *testing.T) {
	for tmpl, want := range map[string]string{
		"[[-ar {{param.x}}]] qsub a":                   "qsub a",
		"qsub a [[-ar {{param.x}}]]":                   "qsub a",
		"qsub [[-a {{param.x}}]] [[-b {{param.y}}]] a": "qsub a",
		"qsub -l h=1[[,g={{param.x}}]] a":              "qsub -l h=1 a",
	} {
		got, err := RenderSubmit(tmpl, map[string]string{})
		if err != nil {
			t.Fatalf("%q: %v", tmpl, err)
		}
		if got != want {
			t.Errorf("%q: got %q want %q", tmpl, got, want)
		}
	}
}

func TestRenderSubmitSegmentErrors(t *testing.T) {
	for tmpl, wantSub := range map[string]string{
		"qsub [[-l h_rt={{param.h_rt}},gpu={{param.g}}]] x": "use one {{param.*}} or {{deps}} per segment: [[... {{param.h_rt}}]] [[... {{param.g}}]]",
		"qsub [[-ar {{param.x}} x":                          "without a closing",
		"qsub -ar x]] y":                                    "without a matching",
		"qsub [[a [[-ar {{param.x}}]] b]]":                  "cannot be nested",
		"qsub [[-N {{name}}]] x":                            "needs one {{param.NAME}}",
		"qsub [[-l exclusive]] x":                           "needs one {{param.NAME}}",
	} {
		_, err := RenderSubmit(tmpl, map[string]string{"name": "n", "param.x": "1"})
		if err == nil || !strings.Contains(err.Error(), wantSub) {
			t.Errorf("%q: got err %v, want it to contain %q", tmpl, err, wantSub)
		}
	}
}

func TestRenderSubmitDepsSegment(t *testing.T) {
	for _, tc := range []struct{ tmpl, deps, want string }{
		{"qsub [[-hold_jid {{deps}}]] -N n run.sh", "101,102", "qsub -hold_jid '101,102' -N n run.sh"},
		{"qsub [[-hold_jid {{deps}}]] -N n run.sh", "", "qsub -N n run.sh"},
		{"sbatch [[--dependency=afterok:{{deps}} --kill-on-invalid-dep=yes]] run.sh", "7:8", "sbatch --dependency=afterok:'7:8' --kill-on-invalid-dep=yes run.sh"},
		{"qsub [[-W depend=afterok:{{deps}}]] run.sh", "", "qsub run.sh"},
	} {
		got, params, err := RenderSubmitWithParams(tc.tmpl, map[string]string{"deps": tc.deps})
		if err != nil || got != tc.want {
			t.Errorf("%q deps=%q: got %q (%v), want %q", tc.tmpl, tc.deps, got, err, tc.want)
		}
		if len(params) != 0 {
			t.Errorf("deps must not count as a scheduler param, got %v", params)
		}
	}
	if _, err := RenderSubmit("qsub [[-hold_jid {{deps}} -ar {{param.ar}}]] x", map[string]string{"deps": "1"}); err == nil {
		t.Fatal("a segment holding deps and a param must be rejected")
	}
}

func TestDepsOutsideSegment(t *testing.T) {
	if !DepsOutsideSegment("qsub -hold_jid {{deps}} x") {
		t.Error("bare {{deps}} not reported")
	}
	if DepsOutsideSegment("qsub [[-hold_jid {{deps}}]] x") || DepsOutsideSegment("qsub x") {
		t.Error("segment-only or absent {{deps}} reported")
	}
}

func TestRenderSubmitParamOutsideSegmentStillRequired(t *testing.T) {
	_, err := RenderSubmit("qsub [[-ar {{param.ar_id}}]] -l h_rt={{param.ar_id}} x", map[string]string{})
	if err == nil || !strings.Contains(err.Error(), "param.ar_id not found") {
		t.Fatalf("param referenced outside a segment must stay required, got %v", err)
	}
}

func TestSegmentSwitchParams(t *testing.T) {
	got := SegmentSwitchParams("qsub [[--no-requeue]] [[-notify]] [[-ar {{param.ar}}]] x")
	if want := []string{"no-requeue", "notify"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

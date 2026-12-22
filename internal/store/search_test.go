package store

import (
	"context"
	"testing"
)

// What a person remembers of an experiment is often a value: the tables
// whose cells have it are found, live ones first, and say why.
func TestSearchFindsTablesByTheirCellsParams(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := st.DB().ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO projects (name, id, config_json) VALUES ('p', 'pj-p', '{}'), ('q', 'pj-q', '{}')`)
	exec(`INSERT INTO flows (id, project_id, name, created_at) VALUES ('fl-1', 'pj-p', 'sweep', 1), ('fl-2', 'pj-q', 'other', 1)`)
	exec(`INSERT INTO experiments (id, project_name, flow_id, name, tags, created_at, archived_at) VALUES
		('ex-old', 'p', 'fl-1', 'old', '[]', 9, 10), ('ex-1', 'p', 'fl-1', 'kl', '["polymath"]', 1, NULL), ('ex-2', 'q', 'fl-2', 'elsewhere', '[]', 2, NULL)`)
	for i, c := range []struct{ table, params string }{
		{"ex-1", `{"kl":0.05,"model":"Qwen3-8B","warm":true}`}, {"ex-1", `{"kl":0.055,"model":"Qwen3-8B"}`}, {"ex-1", `{"lr":0.0001,"model":"R5 Dr.GRPO"}`},
		{"ex-1", `{"model":"/gs/bs/team/cache/hub/models--Gemma-3/snapshots/0123456789"}`},
		{"ex-old", `{"kl":0.05}`}, {"ex-2", `{"kl":0.05}`},
	} {
		exec(`INSERT INTO cells (id, experiment_id, ordinal, params_json, params_key) VALUES (?, ?, ?, ?, ?)`, string(rune('a'+i)), c.table, i+1, c.params, i)
	}
	type hit struct {
		id    string
		cells int
		match string
	}
	for _, c := range []struct {
		project, q string
		want       []hit
	}{
		{"p", "kl=0.05", []hit{{"ex-1", 1, "kl=0.05"}, {"ex-old", 1, "kl=0.05"}}},
		{"", "kl=0.05", []hit{{"ex-2", 1, "kl=0.05"}, {"ex-1", 1, "kl=0.05"}, {"ex-old", 1, "kl=0.05"}}},
		{"p", "QWEN3-8b", []hit{{"ex-1", 2, "model=Qwen3-8B"}}},
		{"p", "polymath kl=0.05", []hit{{"ex-1", 1, "kl=0.05"}}},
		{"p", "lr=1e-4", []hit{{"ex-1", 1, "lr=0.0001"}}},
		{"p", "dr.grpo", []hit{{"ex-1", 1, "model=R5 Dr.GRPO"}}},
		{"p", "warm=true", []hit{{"ex-1", 1, "warm=true"}}},
		{"p", "gemma", []hit{{"ex-1", 1, "model=…hub/models--Gemma-3/snapshots…"}}},
		{"p", "polymath", []hit{{"ex-1", 0, ""}}}, // by its tag: the table itself
		{"p", "kl=0.05 nowhere", nil},
		{"p", "kl=", nil},
	} {
		got, err := st.Search(ctx, c.project, c.q, 10)
		if err != nil {
			t.Fatal(err)
		}
		var have []hit
		for _, h := range got.Tables {
			have = append(have, hit{h.ID, len(h.Cells), h.Match})
		}
		if len(have) != len(c.want) {
			t.Fatalf("%q in %q = %+v, want %+v", c.q, c.project, have, c.want)
		}
		for i := range have {
			if have[i] != c.want[i] {
				t.Errorf("%q in %q = %+v, want %+v", c.q, c.project, have, c.want)
				break
			}
		}
	}
	if got, _ := st.Search(ctx, "p", "old", 10); len(got.Tables) != 1 || !got.Tables[0].Archived {
		t.Fatalf("an archived table says so: %+v", got.Tables)
	}
}

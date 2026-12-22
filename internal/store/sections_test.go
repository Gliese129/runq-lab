package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newSectionStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if _, err := s.DB().Exec(`INSERT INTO projects (name, id, config_json) VALUES ('kl', 'pj-00000001', '{}')`); err != nil {
		t.Fatal(err)
	}
	return s
}

func addFlow(t *testing.T, s *Store, id, name, section string, archived bool) {
	t.Helper()
	var at any
	if archived {
		at = 1
	}
	if _, err := s.DB().Exec(`INSERT INTO flows (id, project_id, section_id, name, created_at, archived_at) VALUES (?, 'pj-00000001', ?, ?, ?, ?)`,
		id, section, name, time.Now().Unix(), at); err != nil {
		t.Fatal(err)
	}
}

func flowSection(t *testing.T, s *Store, id string) string {
	t.Helper()
	var sid string
	if err := s.DB().QueryRow(`SELECT section_id FROM flows WHERE id = ?`, id).Scan(&sid); err != nil {
		t.Fatal(err)
	}
	return sid
}

func TestSectionsAndRules(t *testing.T) {
	s := newSectionStore(t)
	ctx := context.Background()

	secs, err := s.ListSections(ctx, "kl")
	if err != nil {
		t.Fatal(err)
	}
	if len(secs) != 1 || secs[0].Name != SectionUnsorted {
		t.Fatalf("a new project has unsorted only, got %+v", secs)
	}
	if _, err := s.CreateSection(ctx, "kl", "unsorted"); err == nil {
		t.Fatal("unsorted is reserved")
	}
	if _, err := s.CreateSection(ctx, "kl", "KL 消融"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateSection(ctx, "kl", "KL 消融"); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("duplicate section must fail, got %v", err)
	}
	if _, err := s.ResolveSection(ctx, "kl", "nope"); err == nil || !strings.Contains(err.Error(), "runq section create") {
		t.Fatalf("miss must say how to create it, got %v", err)
	}

	// Rules apply in order; first match wins.
	if _, err := s.CreateSection(ctx, "kl", "probe"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddRule(ctx, "kl", "probe", RuleName, "*probe*"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddRule(ctx, "kl", "KL 消融", RuleName, "kl*"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddRule(ctx, "kl", "KL 消融", RulePath, "exp/kl/**"); err != nil {
		t.Fatal(err)
	}
	klID, _ := s.ResolveSection(ctx, "kl", "KL 消融")
	probeID, _ := s.ResolveSection(ctx, "kl", "probe")
	for _, c := range []struct{ name, path, want string }{
		{"kl probe", "", probeID},
		{"KL=0.1", "", klID},
		{"baseline", "exp/kl/deep/a.yaml", klID},
		{"baseline", "exp/other.yaml", ""},
	} {
		got, _, err := s.MatchSection(ctx, "kl", c.name, c.path)
		if err != nil || got != c.want {
			t.Errorf("MatchSection(%q, %q) = %q, %v; want %q", c.name, c.path, got, err, c.want)
		}
	}
}

func TestSectionMoveSortAndRemove(t *testing.T) {
	s := newSectionStore(t)
	ctx := context.Background()
	if _, err := s.CreateSection(ctx, "kl", "main"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateSection(ctx, "kl", "probe"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddRule(ctx, "kl", "probe", RuleName, "*probe*"); err != nil {
		t.Fatal(err)
	}
	addFlow(t, s, "fl-1", "a1 probe", "", false)
	addFlow(t, s, "fl-2", "A1 原始基线", "", false)
	if err := s.MoveFlow(ctx, "kl", "unsorted", "A1 原始基线", "main"); err != nil {
		t.Fatalf("move: %v", err)
	}
	if moved, err := s.SortUnsorted(ctx, "kl"); err != nil || moved != 1 {
		t.Fatalf("sort should move the probe flow only: %d %v", moved, err)
	}
	probeID, _ := s.ResolveSection(ctx, "kl", "probe")
	if got := flowSection(t, s, "fl-1"); got != probeID {
		t.Fatalf("probe flow landed in %q", got)
	}
	if _, err := s.RemoveSection(ctx, "kl", SectionUnsorted); err == nil {
		t.Fatal("unsorted cannot be removed")
	}
	if moved, err := s.RemoveSection(ctx, "kl", "main"); err != nil || moved != 1 {
		t.Fatalf("removing main should unsort its flow: %d %v", moved, err)
	}
	if got := flowSection(t, s, "fl-2"); got != "" {
		t.Fatalf("flow should be unsorted, got %q", got)
	}
}

// Section counts are of live flows.
func TestSectionCountsLeaveArchivedOut(t *testing.T) {
	s := newSectionStore(t)
	ctx := context.Background()
	sec, err := s.CreateSection(ctx, "kl", "main")
	if err != nil {
		t.Fatal(err)
	}
	addFlow(t, s, "fl-1", "a", sec.ID, false)
	addFlow(t, s, "fl-2", "b", sec.ID, true)
	addFlow(t, s, "fl-3", "c", "", false)
	addFlow(t, s, "fl-4", "d", "", true)
	secs, err := s.ListSections(ctx, "kl")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	for _, x := range secs {
		got[x.Name] = x.Flows
	}
	if got["main"] != 1 || got[SectionUnsorted] != 1 {
		t.Fatalf("counts = %v", got)
	}
}

// Sections take the order they are given (unsorted stays first); a list
// that misses or repeats a section is refused.
func TestOrderSections(t *testing.T) {
	s := newSectionStore(t)
	ctx := context.Background()
	for _, n := range []string{"a", "b", "c"} {
		if _, err := s.CreateSection(ctx, "kl", n); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.OrderSections(ctx, "kl", []string{"b", "c", "a"}); err != nil {
		t.Fatal(err)
	}
	secs, err := s.ListSections(ctx, "kl")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, x := range secs {
		got = append(got, x.Name)
	}
	if strings.Join(got, ",") != "unsorted,b,c,a" {
		t.Fatalf("order = %v", got)
	}
	for _, bad := range [][]string{{"a", "b"}, {"a", "a", "b", "c"}, {"a", "b", "c", "nope"}} {
		if err := s.OrderSections(ctx, "kl", bad); err == nil {
			t.Errorf("order %v: want an error", bad)
		}
	}
}

// Databases made while every project had a built-in smoke section: the empty
// ones go on open, one with flows stays and can be removed like any other.
func TestOpenDropsBuiltinSections(t *testing.T) {
	file := filepath.Join(t.TempDir(), "runq.db")
	s, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`ALTER TABLE sections ADD COLUMN builtin TEXT NOT NULL DEFAULT ''`,
		`INSERT INTO projects (id, name, config_json, created_at, updated_at) VALUES ('pj-1', 'empty', '{}', 1, 1), ('pj-2', 'used', '{}', 1, 1)`,
		`INSERT INTO sections (id, project_id, name, builtin, created_at) VALUES ('sc1', 'pj-1', 'smoke', 'smoke', 1), ('sc2', 'pj-2', 'smoke', 'smoke', 1), ('sc3', 'pj-1', 'main', '', 1)`,
		`INSERT INTO section_rules (project_id, section_id, kind, pattern) VALUES ('pj-1', 'sc1', 'name', '*smoke*'), ('pj-2', 'sc2', 'name', '*smoke*')`,
		`INSERT INTO flows (id, project_id, section_id, name, created_at) VALUES ('fl-1', 'pj-2', 'sc2', 'old', 1)`,
	} {
		if _, err := s.DB().Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	s.Close()
	for range 2 { // and opening again is harmless
		if s, err = Open(file); err != nil {
			t.Fatal(err)
		}
		for project, want := range map[string]string{"empty": "unsorted,main", "used": "unsorted,smoke"} {
			secs, err := s.ListSections(context.Background(), project)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, x := range secs {
				got = append(got, x.Name)
			}
			if strings.Join(got, ",") != want {
				t.Errorf("%s: sections = %v, want %s", project, got, want)
			}
		}
		s.Close()
	}
}

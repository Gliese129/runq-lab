package backend

import (
	"context"
	"strings"
	"testing"
)

// A job file's tags are normalized when the draft is read, a bad one is an
// error there (before anything runs), and an --into draft says it leaves
// the experiment's tags alone.
func TestDraftTags(t *testing.T) {
	cfg, warns, err := parseDraftYAML("project: p\ntags: [Eval, polymath, eval]\ncells:\n  - {cell: a}\n")
	if err != nil || strings.Join(cfg.Tags, ",") != "eval,polymath" || len(warns) != 0 {
		t.Fatalf("tags %v, warns %v, err %v", cfg.Tags, warns, err)
	}
	if _, _, err := parseDraftYAML("project: p\ntags: [two words]\n"); err == nil {
		t.Fatal("a tag with a space was accepted")
	}
	_, warns, err = parseDraftYAML("project: p\ninto: ex1\ntags: [eval]\n")
	if err != nil || len(warns) != 1 || !strings.Contains(warns[0], "runq tag") {
		t.Fatalf("--into with tags: warns %v, err %v", warns, err)
	}
}

// `runq export` writes the experiment's current tags (set with runq tag).
func TestExportWritesTags(t *testing.T) {
	m, _, st := newDraftBackend(t)
	seedJob(t, st, "ex11112222", "success", "success")
	if _, _, err := m.SetJobTags(context.Background(), "ex1111", []string{"eval", "polymath"}); err != nil {
		t.Fatal(err)
	}
	raw, doc := exportDoc(t, m, "ex11112222")
	tags, _ := doc["tags"].([]any)
	if len(tags) != 2 || tags[0] != "eval" {
		t.Fatalf("export tags = %v:\n%s", doc["tags"], raw)
	}
	list, err := m.ListJobs(context.Background(), "")
	if err != nil || len(list) != 1 || strings.Join(list[0].Tags, ",") != "eval,polymath" {
		t.Fatalf("job summary tags: %+v %v", list, err)
	}
}

package store

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/gliese129/runq-lab/internal/views"
)

// Tags are labels: a new experiment's come with it, `runq tag` replaces
// them, and a project lists what it uses so a new tag can reuse a word.
func TestJobAndViewTags(t *testing.T) {
	s := batchTestStore(t)
	ctx := context.Background()
	if err := s.InsertJob(ctx, &JobRow{ID: "exaa000001", ProjectName: "p", Name: "a", ConfigJSON: "{}", Status: "done", Tags: []string{"eval", "polymath"}, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := s.InsertJob(ctx, &JobRow{ID: "exbb000001", ProjectName: "p", Name: "b", ConfigJSON: "{}", Status: "done", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if j, _ := s.GetJob(ctx, "exaa000001"); !reflect.DeepEqual(j.Tags, []string{"eval", "polymath"}) {
		t.Fatalf("stored tags = %v", j.Tags)
	}
	id, stored, err := s.SetJobTags(ctx, "exbb", []string{" Train ", "train", "math-dev40"})
	if err != nil || id != "exbb000001" || !reflect.DeepEqual(stored, []string{"train", "math-dev40"}) {
		t.Fatalf("set: %s %v %v", id, stored, err)
	}
	if _, _, err := s.SetJobTags(ctx, "exbb", []string{"two words"}); err == nil {
		t.Fatal("a tag with a space was accepted")
	}

	// A view's tags come from its file; a file without tags: keeps them.
	if err := s.SaveView(ctx, SavedView{Spec: views.Spec{Name: "suite", Project: "p", Tags: []string{"Eval"}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveView(ctx, SavedView{Spec: views.Spec{Name: "suite", Project: "p", Title: "edited"}}); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.GetView(ctx, "p", "suite"); !reflect.DeepEqual(v.Spec.Tags, []string{"eval"}) || v.Spec.Title != "edited" {
		t.Fatalf("view after a save without tags: %+v", v.Spec)
	}
	if got, err := s.SetViewTags(ctx, "p", "suite", []string{"eval", "polymath"}); err != nil || len(got) != 2 {
		t.Fatalf("set view tags: %v %v", got, err)
	}
	list, _ := s.ListViews(ctx, "p")
	if len(list) != 1 || !reflect.DeepEqual(list[0].Tags, []string{"eval", "polymath"}) {
		t.Fatalf("view list tags = %+v", list)
	}

	counts, err := s.ProjectTags(ctx, "p")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][2]int{}
	for _, c := range counts {
		got[c.Tag] = [2]int{c.Experiments, c.Views}
	}
	want := map[string][2]int{"eval": {1, 1}, "polymath": {1, 1}, "train": {1, 0}, "math-dev40": {1, 0}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("project tags = %v, want %v", got, want)
	}

	// tags: [] in a file clears them.
	if err := s.SaveView(ctx, SavedView{Spec: views.Spec{Name: "suite", Project: "p", Tags: []string{}}}); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.GetView(ctx, "p", "suite"); len(v.Spec.Tags) != 0 {
		t.Fatalf("tags: [] should clear, got %v", v.Spec.Tags)
	}
}

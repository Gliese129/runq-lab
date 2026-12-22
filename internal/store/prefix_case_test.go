package store

import (
	"context"
	"errors"
	"testing"
)

// An id prefix matches with its case, as the dashboard matches it.
func TestIDPrefixKeepsCase(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	seedRun(t, st, Run{ID: "tk-65aa", Status: "success"})
	if fr, err := st.ResolveFlowRunRef(ctx, "fr-tk-65"); err != nil || fr.ID != "fr-tk-65aa" {
		t.Fatalf("fr-tk-65: %v %v", fr, err)
	}
	if _, err := st.ResolveFlowRunRef(ctx, "FR-TK-65"); !errors.Is(err, ErrRefNotFound) {
		t.Fatalf("FR-TK-65 must not match: %v", err)
	}
	if id, err := st.ResolveRunRef(ctx, "tk-6"); err != nil || id != "tk-65aa" {
		t.Fatalf("tk-6: %v %v", id, err)
	}
}

package utils

import (
	"slices"
	"testing"
)

func TestClosest(t *testing.T) {
	names := []string{"think-lang", "think-in-jp-eval", "tij-slime", "tij-bline", "COT-score", "tij-slime"}
	for want, first := range map[string]string{"think-lnag": "think-lang", "TIJ-SLIM": "tij-slime", "cot": "COT-score"} {
		if got := Closest(want, names, 3); len(got) == 0 || got[0] != first {
			t.Errorf("Closest(%q) = %v, want %s first", want, got, first)
		}
	}
	if got := Closest("zzzz", names, 3); len(got) != 0 {
		t.Errorf("nothing is like zzzz: %v", got)
	}
	if got := Closest("tij-slime", names, 5); slices.Index(got, "tij-slime") != 0 || slices.Contains(got[1:], "tij-slime") {
		t.Errorf("each name once: %v", got)
	}
}

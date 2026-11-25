package tags

import (
	"reflect"
	"testing"
)

func TestNormalize(t *testing.T) {
	got, err := Normalize([]string{" Eval ", "polymath", "eval", "", "Math-Dev40", "aime2024", "a.b_c"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"eval", "polymath", "math-dev40", "aime2024", "a.b_c"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got, err := Normalize(nil); err != nil || got != nil {
		t.Fatalf("empty: %v, %v", got, err)
	}
	for _, bad := range []string{"two words", "-lead", "slash/y", "日本語", "x2345678901234567890123456789012345678901"} {
		if _, err := Normalize([]string{bad}); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	many := make([]string, Max+1)
	for i := range many {
		many[i] = string(rune('a'+i%26)) + string(rune('a'+i/26))
	}
	if _, err := Normalize(many); err == nil {
		t.Error("more than Max tags accepted")
	}
}

package views

import "testing"

func TestCellsSortByNumber(t *testing.T) {
	for _, c := range []struct {
		a, b any
		want int
	}{{"#2", "#10", -1}, {"#10", "#2", 1}, {"#3", "#3", 0}, {"#a", "#b", -1}, {2.0, "#1", -1}} {
		got := compareValues(c.a, c.b)
		if got < 0 && c.want >= 0 || got > 0 && c.want <= 0 || got == 0 && c.want != 0 {
			t.Errorf("compare %v %v = %d", c.a, c.b, got)
		}
	}
}

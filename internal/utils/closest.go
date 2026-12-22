package utils

import (
	"slices"
	"sort"
	"strings"
)

// Closest picks the names most like want (at most n, best first), for a "did
// you mean" after a name that matched nothing. Names that share neither a
// word nor most of their letters with it are left out.
func Closest(want string, names []string, n int) []string {
	w := strings.ToLower(want)
	words := nameWords(w)
	type scored struct {
		name  string
		score float64 // 0 = the same
	}
	var out []scored
	for _, name := range names {
		l := strings.ToLower(name)
		s := float64(editDistance([]rune(w), []rune(l))) / float64(max(len([]rune(w)), len([]rune(l)), 1))
		if slices.ContainsFunc(nameWords(l), func(x string) bool { return slices.Contains(words, x) }) {
			s /= 2
		}
		if s <= 0.5 && !slices.ContainsFunc(out, func(x scored) bool { return x.name == name }) {
			out = append(out, scored{name, s})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].score < out[j].score })
	var names2 []string
	for _, s := range out[:min(n, len(out))] {
		names2 = append(names2, s.name)
	}
	return names2
}

// nameWords splits a name into the words that mean something in it.
func nameWords(s string) []string {
	return slices.DeleteFunc(strings.FieldsFunc(s, func(r rune) bool { return strings.ContainsRune(" -_./:—", r) }),
		func(w string) bool { return len([]rune(w)) < 3 })
}

func editDistance(a, b []rune) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := range a {
		cur := make([]int, len(b)+1)
		cur[0] = i + 1
		for j := range b {
			cost := 1
			if a[i] == b[j] {
				cost = 0
			}
			cur[j+1] = min(prev[j+1]+1, cur[j]+1, prev[j]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}

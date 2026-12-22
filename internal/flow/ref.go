package flow

import (
	"fmt"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// Ref points at runs: every run of a step (@train), the runs of a step a
// filter selects (@train[model=original, window=[w1,w2]]), all of them
// spelled out (@train[*]), or one run the project already has (@tk-3c0e91).
type Ref struct {
	Step   string
	RunID  string
	All    bool
	Filter []Match
}

// Match is one filter term: Param equals one of Values, or (Self) equals
// this run's own value of the param named Self ({{model}} inside a filter).
type Match struct {
	Param  string
	Values []any
	Self   string
}

var runIDRe = regexp.MustCompile(`^tk-[0-9a-f]{4,}$`)

// IsRunID reports whether s is a run id (tk-…).
func IsRunID(s string) bool { return runIDRe.MatchString(s) }

// String writes the ref back as it is spelled (without the leading @).
func (r Ref) String() string {
	if r.RunID != "" {
		return r.RunID
	}
	if r.All {
		return r.Step + "[*]"
	}
	if len(r.Filter) == 0 {
		return r.Step
	}
	parts := make([]string, len(r.Filter))
	for i, m := range r.Filter {
		switch {
		case m.Self != "":
			parts[i] = m.Param + "={{" + m.Self + "}}"
		case len(m.Values) == 1:
			parts[i] = m.Param + "=" + FormatValue(m.Values[0])
		default:
			vals := make([]string, len(m.Values))
			for j, v := range m.Values {
				vals[j] = FormatValue(v)
			}
			parts[i] = m.Param + "=[" + strings.Join(vals, ",") + "]"
		}
	}
	return r.Step + "[" + strings.Join(parts, ", ") + "]"
}

// ParseRef reads a ref's body (what follows @): name, then an optional
// [filter] or [*].
func ParseRef(body string) (Ref, error) {
	body = strings.TrimSpace(body)
	name, rest := body, ""
	if i := strings.IndexByte(body, '['); i >= 0 {
		name, rest = body[:i], body[i:]
	}
	name = strings.TrimSpace(name)
	if !validName(name) {
		return Ref{}, fmt.Errorf("ref @%s: %q is not a step name or run id", body, name)
	}
	if IsRunID(name) {
		if rest != "" {
			return Ref{}, fmt.Errorf("ref @%s: a run id takes no filter", body)
		}
		return Ref{RunID: name}, nil
	}
	ref := Ref{Step: name}
	if rest == "" {
		return ref, nil
	}
	if !strings.HasSuffix(rest, "]") {
		return Ref{}, fmt.Errorf("ref @%s: filter must end with ]", body)
	}
	inner := strings.TrimSpace(rest[1 : len(rest)-1])
	if inner == "*" {
		ref.All = true
		return ref, nil
	}
	if inner == "" {
		return Ref{}, fmt.Errorf("ref @%s: empty filter (write @%s or @%s[*])", body, name, name)
	}
	for _, term := range splitTop(inner) {
		eq := strings.IndexByte(term, '=')
		if eq <= 0 {
			return Ref{}, fmt.Errorf("ref @%s: filter term %q is not param=value", body, term)
		}
		m := Match{Param: strings.TrimSpace(term[:eq])}
		val := strings.TrimSpace(term[eq+1:])
		switch {
		case strings.HasPrefix(val, "{{") && strings.HasSuffix(val, "}}"):
			m.Self = strings.TrimSpace(val[2 : len(val)-2])
			if !validName(m.Self) {
				return Ref{}, fmt.Errorf("ref @%s: %q is not a param", body, val)
			}
		case strings.HasPrefix(val, "["):
			if err := yaml.Unmarshal([]byte(val), &m.Values); err != nil || len(m.Values) == 0 {
				return Ref{}, fmt.Errorf("ref @%s: cannot read values %s", body, val)
			}
		default:
			var v any
			if err := yaml.Unmarshal([]byte(val), &v); err != nil || v == nil {
				return Ref{}, fmt.Errorf("ref @%s: cannot read value %q", body, val)
			}
			m.Values = []any{v}
		}
		ref.Filter = append(ref.Filter, m)
	}
	return ref, nil
}

// splitTop splits on commas outside [...] and {{...}}.
func splitTop(s string) []string {
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '[', '{':
			depth++
		case ']', '}':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, strings.TrimSpace(s[start:i]))
				start = i + 1
			}
		}
	}
	return append(out, strings.TrimSpace(s[start:]))
}

// refSpan is one {{@…}} in a command: s[Start:End] is the whole token.
type refSpan struct {
	Start, End int
	Ref        Ref
}

// scanRefs finds every {{@…}} in a command, filters with nested {{param}}
// included.
func scanRefs(cmd string) ([]refSpan, error) {
	var out []refSpan
	for i := 0; i < len(cmd); {
		j := strings.Index(cmd[i:], "{{@")
		if j < 0 {
			break
		}
		start := i + j
		k := start + 3
		depth := 0
		end := -1
		for ; k < len(cmd); k++ {
			c := cmd[k]
			if c == '[' {
				depth++
			} else if c == ']' {
				depth--
			} else if depth == 0 && strings.HasPrefix(cmd[k:], "}}") {
				end = k + 2
				break
			} else if depth > 0 && strings.HasPrefix(cmd[k:], "{{") {
				close := strings.Index(cmd[k:], "}}")
				if close < 0 {
					break
				}
				k += close + 1
			}
		}
		if end < 0 {
			return nil, fmt.Errorf("unclosed ref at %q", truncate(cmd[start:], 40))
		}
		ref, err := ParseRef(cmd[start+3 : end-2])
		if err != nil {
			return nil, err
		}
		out = append(out, refSpan{Start: start, End: end, Ref: ref})
		i = end
	}
	return out, nil
}

// parseListRef reads a ref written in wait: or after: ("@aux-cache").
func parseListRef(s string) (Ref, error) {
	s = strings.TrimSpace(s)
	s = strings.TrimSuffix(strings.TrimPrefix(s, "{{"), "}}")
	if !strings.HasPrefix(s, "@") {
		return Ref{}, fmt.Errorf("%q is not a ref (write \"@step\" or \"@tk-…\")", s)
	}
	return ParseRef(s[1:])
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

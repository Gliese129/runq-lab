package utils

import (
	"fmt"
	"regexp"
	"strings"
)

// Optional segments in submit_template: [[...]] is kept or dropped as a
// whole, so a scheduler flag can depend on a param without every job
// having to set it (e.g. an advance reservation).
//
//   - [[-ar {{param.ar_id}}]] — value segment: exactly one {{param.*}};
//     dropped when that param is missing or empty.
//   - [[-hold_jid {{deps}}]] — the built-in {{deps}} (upstream scheduler
//     job ids) works the same way: dropped when the run has nothing to wait
//     for natively. It is a scheduler fact, never a task param.
//   - [[--no-requeue]] — switch segment: a bare flag bound to the param of
//     the same name (leading dashes stripped, inner dashes kept); emitted
//     only when the param is truthy (see Truthy).
//
// No nesting, no escaping. A dropped segment also takes one adjacent space
// with it so the rendered command has no double spaces.

var (
	segmentParamRe = regexp.MustCompile(`\{\{\s*param\.([\w\-]+)\s*}}`)
	segmentVarRe   = regexp.MustCompile(`\{\{\s*(param\.[\w\-]+|deps)\s*}}`)
	segmentFlagRe  = regexp.MustCompile(`^\s*(-{1,2}([A-Za-z0-9_][\w\-]*))\s*$`)
)

type templateSegment struct {
	start, end int    // byte span of "[[...]]" in the template
	inner      string // text between the brackets
	key        string // value segment: its one var, "param.NAME" or "deps"
	param      string // value segment on a param: NAME
	flag       string // switch segment: the literal flag, e.g. "--no-requeue"
	flagParam  string // switch segment: its param name, e.g. "no-requeue"
}

func parseSegments(tmpl string) ([]templateSegment, error) {
	var segs []templateSegment
	for i := 0; i < len(tmpl); {
		open := strings.Index(tmpl[i:], "[[")
		closing := strings.Index(tmpl[i:], "]]")
		if closing >= 0 && (open < 0 || closing < open) {
			return nil, fmt.Errorf("optional segment: \"]]\" without a matching \"[[\"")
		}
		if open < 0 {
			break
		}
		start := i + open
		rest := tmpl[start+2:]
		c := strings.Index(rest, "]]")
		if c < 0 {
			return nil, fmt.Errorf("optional segment: \"[[\" without a closing \"]]\"")
		}
		inner := rest[:c]
		if strings.Contains(inner, "[[") {
			return nil, fmt.Errorf("optional segment [[%s]]: segments cannot be nested", inner)
		}
		seg := templateSegment{start: start, end: start + 2 + c + 2, inner: inner}
		refs := segmentVarRe.FindAllStringSubmatch(inner, -1)
		switch {
		case len(refs) == 1:
			seg.key = refs[0][1]
			seg.param = strings.TrimPrefix(seg.key, "param.")
			if seg.key == DepsVar {
				seg.param = ""
			}
		case len(refs) > 1:
			var split []string
			for _, r := range refs {
				split = append(split, "[[... {{"+r[1]+"}}]]")
			}
			return nil, fmt.Errorf("optional segment [[%s]] references %d values; use one {{param.*}} or {{deps}} per segment: %s",
				inner, len(refs), strings.Join(split, " "))
		default:
			m := segmentFlagRe.FindStringSubmatch(inner)
			if m == nil {
				return nil, fmt.Errorf("optional segment [[%s]] needs one {{param.NAME}} (e.g. [[-ar {{param.ar_id}}]]) or a bare switch (e.g. [[--no-requeue]])", inner)
			}
			seg.flag, seg.flagParam = m[1], m[2]
		}
		segs = append(segs, seg)
		i = seg.end
	}
	return segs, nil
}

// DepsVar is the built-in submit_template var holding the upstream scheduler
// job ids a run waits for, joined in the target's dialect.
const DepsVar = "deps"

// DepsOutsideSegment reports whether tmpl uses {{deps}} outside an optional
// segment. A bare {{deps}} would render an empty dependency flag for every
// run without upstreams, so it is only meaningful inside [[...]].
func DepsOutsideSegment(tmpl string) bool {
	segs, err := parseSegments(tmpl)
	if err != nil {
		return false // rendering reports the parse error
	}
	var rest strings.Builder
	last := 0
	for _, s := range segs {
		rest.WriteString(tmpl[last:s.start])
		last = s.end
	}
	rest.WriteString(tmpl[last:])
	for _, m := range segmentVarRe.FindAllStringSubmatch(rest.String(), -1) {
		if m[1] == DepsVar {
			return true
		}
	}
	return false
}

// SegmentSwitchParams returns the param names bound by switch segments
// ([[--flag]]) in tmpl. Malformed templates yield nil; rendering reports
// the error.
func SegmentSwitchParams(tmpl string) []string {
	segs, err := parseSegments(tmpl)
	if err != nil {
		return nil
	}
	var names []string
	for _, s := range segs {
		if s.flagParam != "" {
			names = append(names, s.flagParam)
		}
	}
	return names
}

// RenderSubmit is Render with optional [[...]] segments resolved first.
// Params are looked up as vars["param.NAME"].
func RenderSubmit(tmpl string, vars map[string]string) (string, error) {
	cmd, _, err := renderSubmit(tmpl, vars, false)
	return cmd, err
}

// RenderSubmitWithParams also reports which nonempty parameters and enabled
// switches made it into the command after optional segments were resolved.
func RenderSubmitWithParams(tmpl string, vars map[string]string) (string, []string, error) {
	return renderSubmit(tmpl, vars, true)
}

func renderSubmit(tmpl string, vars map[string]string, collectParams bool) (string, []string, error) {
	segs, err := parseSegments(tmpl)
	if err != nil {
		return "", nil, err
	}
	isSpace := func(c byte) bool { return c == ' ' || c == '\t' }
	var out []byte
	var params []string
	last := 0
	for _, s := range segs {
		out = append(out, tmpl[last:s.start]...)
		last = s.end
		switch {
		case s.flag != "" && Truthy(vars["param."+s.flagParam]):
			out = append(out, s.flag...)
			if collectParams {
				params = append(params, s.flagParam)
			}
			continue
		case s.key != "" && vars[s.key] != "":
			out = append(out, s.inner...)
			continue
		}
		// Dropped: swallow one adjacent space.
		prevSpace := len(out) > 0 && isSpace(out[len(out)-1])
		nextSpace := last < len(tmpl) && isSpace(tmpl[last])
		switch {
		case prevSpace && (nextSpace || last == len(tmpl)):
			out = out[:len(out)-1]
		case len(out) == 0 && nextSpace:
			last++
		}
	}
	out = append(out, tmpl[last:]...)
	resolved := string(out)
	cmd, err := Render(resolved, vars)
	if err != nil {
		return "", nil, err
	}
	if collectParams {
		for _, match := range segmentParamRe.FindAllStringSubmatch(resolved, -1) {
			if strings.TrimSpace(vars["param."+match[1]]) != "" {
				params = append(params, match[1])
			}
		}
	}
	return cmd, params, nil
}

// Truthy reports whether a switch-style value means "on". Anything else —
// false/0/no/None/empty — means off.
func Truthy(s string) bool {
	switch strings.ToLower(s) {
	case "true", "1", "yes", "y", "on":
		return true
	}
	return false
}

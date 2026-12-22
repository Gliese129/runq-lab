package flow

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/gliese129/runq-lab/internal/utils"
)

// Params are one run's parameter values, every scope.
type Params map[string]any

// FormatValue is how a parameter value is written into commands, names and
// checks. Params cross JSON on the way from the CLI to the service, so an
// int arrives as float64 — and %v prints float64(20261009) as
// "2.0261009e+07", which argparse rejects. Integral floats print as
// integers and other floats in full decimal.
func FormatValue(v any) string {
	switch n := v.(type) {
	case float64:
		if n == math.Trunc(n) && math.Abs(n) < 1e15 {
			return strconv.FormatInt(int64(n), 10)
		}
		return strconv.FormatFloat(n, 'f', -1, 64)
	case float32:
		return FormatValue(float64(n))
	}
	return fmt.Sprintf("%v", v)
}

// SameValue is the one semantic comparison of parameter values (cell
// identity, filters): scalar types stay apart (true and "true" differ),
// numbers compare by value (1 and 1.0 are the same).
func SameValue(a, b any) bool { return valueKey(a) == valueKey(b) }

// valueKey is SameValue's canonical form.
func valueKey(v any) string {
	switch x := v.(type) {
	case nil:
		return "z:"
	case bool:
		return "b:" + strconv.FormatBool(x)
	case string:
		return "s:" + x
	case float64, float32, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return "n:" + FormatValue(toFloat(x))
	}
	raw, err := json.Marshal(v) // lists and maps: JSON keeps scalar types apart
	if err != nil {
		return "v:" + fmt.Sprintf("%#v", v)
	}
	return "j:" + string(raw)
}

func toFloat(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case float32:
		return float64(n)
	case int:
		return float64(n)
	case int8:
		return float64(n)
	case int16:
		return float64(n)
	case int32:
		return float64(n)
	case int64:
		return float64(n)
	case uint:
		return float64(n)
	case uint8:
		return float64(n)
	case uint16:
		return float64(n)
	case uint32:
		return float64(n)
	case uint64:
		return float64(n)
	}
	return 0
}

// CellKey is the canonical hash of a cell's experiment-scope params: two
// runs with the same CellKey in one table are the same cell.
func CellKey(p Params) string {
	keys := sortedKeys(p)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(valueKey(p[k]))
		b.WriteByte('\n')
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:8])
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func cloneParams(p Params) Params {
	out := make(Params, len(p))
	for k, v := range p {
		out[k] = v
	}
	return out
}

// placeholderRe matches {{name}} params (a ref token {{@…}} never matches).
var placeholderRe = regexp.MustCompile(`\{\{(\w+)}}`)

var emptyArgsRe = regexp.MustCompile(`[ \t]*\{\{args}}`)

// Rules say how params reach a command: External params are read only by
// the scheduler (they stay out of the command and of {{args}}), Infra
// params reach the code but do not make the cell, Flags render as bare
// switches in {{args}}.
type Rules struct {
	External map[string]bool
	Infra    map[string]bool
	Flags    map[string]bool
}

// CellParam reports whether a param makes the cell (experiment scope).
func (r Rules) CellParam(name string) bool { return !r.External[name] && !r.Infra[name] }

// TruthyFlag reports whether a flag-style param value means "on".
func TruthyFlag(v any) bool { return utils.Truthy(FormatValue(v)) }

// Render fills {{name}} placeholders with param values and {{args}} with
// the params the template does not name (as --key=value, flags as bare
// --key when truthy). External params never reach the command. A ref
// token {{@…}} is left as it is (Finalize swaps it for directories).
func (r Rules) Render(template string, params Params) (string, error) {
	consumed := make(map[string]bool, len(r.External))
	for name := range r.External {
		consumed[name] = true
	}
	var missing []string
	result := placeholderRe.ReplaceAllStringFunc(template, func(match string) string {
		key := match[2 : len(match)-2]
		if key == "args" {
			return match
		}
		val, ok := params[key]
		if !ok {
			missing = append(missing, key)
			return ""
		}
		consumed[key] = true
		return FormatValue(val)
	})
	if len(missing) > 0 {
		return "", fmt.Errorf("command names unknown param(s) %s; params here: %s",
			strings.Join(missing, ", "), strings.Join(sortedKeys(params), ", "))
	}
	var parts []string
	for _, key := range sortedKeys(params) {
		if consumed[key] {
			continue
		}
		if r.Flags[key] {
			if TruthyFlag(params[key]) {
				parts = append(parts, "--"+key)
			}
			continue
		}
		parts = append(parts, fmt.Sprintf("--%s=%s", key, FormatValue(params[key])))
	}
	if len(parts) == 0 {
		result = emptyArgsRe.ReplaceAllString(result, "")
	} else {
		result = strings.ReplaceAll(result, "{{args}}", strings.Join(parts, " "))
	}
	return strings.TrimSpace(result), nil
}

// DefaultJobNameTemplate names a run's scheduler job when project.yaml
// sets no job_name. Run ids are hex and may start with a digit after the
// prefix is dropped, so the default keeps a letter prefix.
const DefaultJobNameTemplate = "rq-{{run_id}}"

// RenderJobName resolves {{placeholder}}s in a run's scheduler job name
// (params plus the builtins the caller gives), then sanitizes it. Unknown
// placeholders render empty: the name is cosmetic.
func RenderJobName(tmpl string, params Params, builtins map[string]string) string {
	if strings.TrimSpace(tmpl) == "" {
		tmpl = DefaultJobNameTemplate
	}
	out := placeholderRe.ReplaceAllStringFunc(tmpl, func(match string) string {
		key := match[2 : len(match)-2]
		if v, ok := builtins[key]; ok {
			return v
		}
		if v, ok := params[key]; ok {
			return FormatValue(v)
		}
		return ""
	})
	return SanitizeJobName(out)
}

// SanitizeJobName makes a string safe as a scheduler job name across
// SLURM/PBS/SGE dialects: only [A-Za-z0-9_.-], letter first, ≤ 64 chars.
func SanitizeJobName(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			r == '_', r == '-', r == '.':
			b.WriteRune(r)
		default:
			b.WriteRune('-')
		}
	}
	out := b.String()
	for strings.Contains(out, "--") {
		out = strings.ReplaceAll(out, "--", "-")
	}
	out = strings.Trim(out, "-.")
	if out == "" {
		return "rq"
	}
	if c := out[0]; !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
		out = "rq-" + out
	}
	if len(out) > 64 {
		out = strings.Trim(out[:64], "-.")
	}
	return out
}

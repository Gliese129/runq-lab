package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/gliese129/runq-lab/internal/preflight"
)

func TestPrintPreflightWarnings(t *testing.T) {
	var b bytes.Buffer
	printPreflightWarnings(&b, nil)
	if b.Len() != 0 {
		t.Fatalf("no warnings, no output: %q", b.String())
	}
	printPreflightWarnings(&b, []preflight.CheckResult{{Name: "huggingface", Status: "warning", Detail: "org/m is not in the HF cache", Commands: []string{"huggingface-cli download org/m"}}})
	for _, s := range []string{"submitted with 1 warning(s)", "! huggingface", "$ huggingface-cli download org/m"} {
		if !strings.Contains(b.String(), s) {
			t.Errorf("missing %q:\n%s", s, b.String())
		}
	}
}

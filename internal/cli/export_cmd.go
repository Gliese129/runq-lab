package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/gliese129/runq-lab/internal/backend"
	"github.com/gliese129/runq-lab/internal/store"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

var exportCmd = &cobra.Command{
	Use:   "export <fr-…>",
	Short: "Write back the flow file a flow run was submitted with",
	Long: `Write the flow file a flow run was submitted with: the text as it was, comments
included, whether it came from a file, from a draft edited on the way, or from
a rerun. project:, section:, name: and target: are set to what the flow run
used where -p, -s, -t, a rule or the file's path decided them, so drafting the
exported file gives the same flow. Splitting into shards and jobs is not part of a flow file; it is printed
as the flags to pass.`,
	Example: `  runq export fr-1a2b -o flows/lang-reward.yaml
  runq export fr-1a2b | less`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if kindOf(args[0]) != refFlowRun {
			return wrongRef("export", "a flow run (fr-…)", args[0])
		}
		out, _ := cmd.Flags().GetString("output")
		return withBackend(cmd, func(be backend.Backend) error {
			d, err := be.GetFlowRun(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			projectTarget := ""
			if cfg, err := be.GetProject(cmd.Context(), d.FlowRun.Project); err == nil {
				projectTarget = cfg.Target
			}
			text, flags, err := exportFlow(d, projectTarget, out)
			if err != nil {
				return err
			}
			if out == "" || out == "-" {
				fmt.Print(text)
			} else {
				if err := os.WriteFile(out, []byte(text), 0o644); err != nil {
					return err
				}
				fmt.Fprintf(os.Stderr, "wrote %s\n", out)
			}
			if flags != "" {
				fmt.Fprintf(os.Stderr, "submitted with %s\n", flags)
			}
			return nil
		})
	},
}

// exportFlow returns a flow run's flow file and its grouping as draft flags.
// out is where it goes: a file whose name is the flow's needs no name:.
func exportFlow(d *backend.FlowRunDetail, projectTarget, out string) (text, flags string, err error) {
	var spec struct {
		Source     string         `json:"source"`
		SourcePath string         `json:"source_path"`
		Shards     map[string]int `json:"shards"`
		Pack       map[string]int `json:"pack"`
	}
	if err := json.Unmarshal(d.Spec, &spec); err != nil {
		return "", "", fmt.Errorf("read what %s was submitted with: %w", d.FlowRun.ID, err)
	}
	if spec.Source == "" {
		return "", "", fmt.Errorf("%s keeps no flow file", d.FlowRun.ID)
	}
	f := d.FlowRun
	if base := path.Base(filepath.ToSlash(out)); strings.TrimSuffix(strings.TrimSuffix(base, ".yaml"), ".yml") == f.Flow {
		f.Flow = "" // nothing to pin
	}
	text, err = pinHeader(spec.Source, f, projectTarget)
	if err != nil {
		return "", "", err
	}
	var parts []string
	for _, g := range []struct {
		flag  string
		steps map[string]int
	}{{"--shard", spec.Shards}, {"--pack", spec.Pack}} {
		var steps []string
		for s := range g.steps {
			steps = append(steps, s)
		}
		sort.Strings(steps)
		for _, s := range steps {
			parts = append(parts, fmt.Sprintf("%s %s=%d", g.flag, s, g.steps[s]))
		}
	}
	return text, strings.Join(parts, " "), nil
}

// pinHeader makes the file say the project, section, name and target the
// flow run used, where the file says something else or leaves to others
// what -p, -s, -t, its path or a rule decided. Every other line stays byte
// for byte. projectTarget is the project's own target: a file that leaves
// the target to it goes on doing so.
func pinHeader(src string, f backend.FlowRunSummary, projectTarget string) (string, error) {
	pins := [][2]string{{"project", f.Project}, {"section", f.Section}, {"name", f.Flow}, {"target", f.Target}}
	top, root, err := flowMapping(src)
	if err != nil {
		return "", fmt.Errorf("the flow file of %s does not parse: %w", f.ID, err)
	}
	lines := strings.SplitAfter(src, "\n")
	var add []string
	for _, pin := range pins {
		key, want := pin[0], pin[1]
		val := valueOf(top, key)
		switch {
		case want == "" || (val != nil && strings.TrimSpace(val.Value) == want):
		case val == nil && (key == "section" && want == store.SectionUnsorted || key == "target" && want == projectTarget):
		case val == nil:
			add = append(add, yamlLine(key, want)+"\n")
		default:
			ln := &lines[val.Line-1]
			end := (*ln)[len(strings.TrimRight(*ln, "\r\n")):]
			*ln = yamlLine(key, want)
			if val.LineComment != "" {
				*ln += "  " + val.LineComment
			}
			*ln += end
		}
	}
	at := top.Content[0].Line - 1
	out := strings.Join(lines[:at], "") + strings.Join(add, "") + strings.Join(lines[at:], "")
	if saysPins(out, pins, projectTarget) {
		return out, nil
	}
	// A header written in an unusual way ({project: …} on one line, a block
	// scalar): write the whole file anew.
	for _, pin := range pins {
		if val := valueOf(top, pin[0]); val != nil {
			val.SetString(pin[1])
		} else if pin[1] != "" {
			top.Content = append([]*yaml.Node{{Kind: yaml.ScalarNode, Value: pin[0]}, {Kind: yaml.ScalarNode, Tag: "!!str", Value: pin[1]}}, top.Content...)
		}
	}
	raw, err := yaml.Marshal(root)
	return string(raw), err
}

func flowMapping(src string) (top, root *yaml.Node, err error) {
	root = &yaml.Node{}
	if err := yaml.Unmarshal([]byte(src), root); err != nil {
		return nil, nil, err
	}
	if len(root.Content) == 0 || root.Content[0].Kind != yaml.MappingNode || len(root.Content[0].Content) == 0 {
		return nil, nil, fmt.Errorf("it is not a mapping")
	}
	return root.Content[0], root, nil
}

func valueOf(top *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(top.Content); i += 2 {
		if top.Content[i].Value == key {
			return top.Content[i+1]
		}
	}
	return nil
}

func yamlLine(key, value string) string {
	raw, _ := yaml.Marshal(map[string]string{key: value})
	return strings.TrimRight(string(raw), "\n")
}

func saysPins(src string, pins [][2]string, projectTarget string) bool {
	top, _, err := flowMapping(src)
	if err != nil {
		return false
	}
	for _, pin := range pins {
		val := valueOf(top, pin[0])
		if val == nil {
			if pin[1] == "" || pin[0] == "section" && pin[1] == store.SectionUnsorted || pin[0] == "target" && pin[1] == projectTarget {
				continue
			}
			return false
		}
		if pin[1] != "" && strings.TrimSpace(val.Value) != pin[1] {
			return false
		}
	}
	return true
}

func init() {
	exportCmd.Flags().StringP("output", "o", "", "write to this file instead of stdout")
	exportCmd.GroupID = groupAdvanced
	rootCmd.AddCommand(exportCmd)
}

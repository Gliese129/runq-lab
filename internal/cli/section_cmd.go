package cli

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/gliese129/runq-lab/internal/backend"
	"github.com/spf13/cobra"
)

var sectionCmd = &cobra.Command{
	Use:   "section",
	Short: "Organize a project's flows and views into sections (studies)",
	Long: `Sections organize a project's flows, with their tables; they carry no
execution config.

A new flow lands in the section named by 'runq draft -s' or the flow file's
section: (it must exist), else in the first section whose rule matches, else
in "unsorted", which every project has. Moving a flow changes nothing on disk.`,
}

func withSectioner(cmd *cobra.Command, fn func(backend.Sectioner) error) error {
	return withBackend(cmd, func(be backend.Backend) error {
		sec, ok := be.(backend.Sectioner)
		if !ok {
			return fmt.Errorf("this backend does not support sections")
		}
		return fn(sec)
	})
}

var sectionLsCmd = &cobra.Command{
	Use:     "ls <project>",
	Aliases: []string{"list"},
	Short:   "List a project's sections with flow counts and rules",
	Args:    cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		jsonOut, _ := cmd.Flags().GetBool("json")
		return withSectioner(cmd, func(sec backend.Sectioner) error {
			secs, err := sec.ListSections(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if jsonOut {
				printJSON(secs)
				return nil
			}
			w := newTable()
			fmt.Fprintf(w, "SECTION\tFLOWS\tRULES\n")
			for _, s := range secs {
				var rules []string
				for _, r := range s.Rules {
					rules = append(rules, fmt.Sprintf("#%d %s %s", r.ID, r.Kind, r.Pattern))
				}
				if len(rules) == 0 {
					rules = []string{"-"}
				}
				fmt.Fprintf(w, "%s\t%d\t%s\n", s.Name, s.Flows, strings.Join(rules, ", "))
			}
			return w.Flush()
		})
	},
}

var sectionCreateCmd = &cobra.Command{
	Use:     "create <project> <name>",
	Short:   "Create a section",
	Example: `  runq section create think-lang "KL 消融"`,
	Args:    cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		return withSectioner(cmd, func(sec backend.Sectioner) error {
			s, err := sec.CreateSection(cmd.Context(), args[0], args[1])
			if err != nil {
				return err
			}
			fmt.Printf("section %q created\n", s.Name)
			return nil
		})
	},
}

var sectionRmCmd = &cobra.Command{
	Use:   "rm <project> <name>",
	Short: "Remove a section; its flows become unsorted",
	Args:  cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		return withSectioner(cmd, func(sec backend.Sectioner) error {
			n, err := sec.RemoveSection(cmd.Context(), args[0], args[1])
			if err != nil {
				return err
			}
			fmt.Printf("section %q removed; %d flow(s) now unsorted\n", args[1], n)
			return nil
		})
	},
}

var sectionMoveCmd = &cobra.Command{
	Use:   "move <section> <flow>... | move <section> --view <name>",
	Short: "File flows or a saved view under a section of their project (\"unsorted\" clears it)",
	Long: `File flows, with their tables, under a section. Name a flow by one of its flow
runs (fr-…) or tables (ex-…), or by name with --project; when two sections have
a flow by that name, write section/name.

A flow is its section plus its name, so set section: in the flow file too: a
draft of a file that still says otherwise is another flow, with no earlier
runs to reuse.`,
	Example: `  runq section move main fr-7817
  runq section move main lang-reward --project think-lang
  runq section move ablation --view a1-suite`,
	Args: cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		view, _ := cmd.Flags().GetString("view")
		project, _ := cmd.Flags().GetString("project")
		if view != "" {
			if len(args) != 1 {
				return fmt.Errorf("with --view, give only the section: runq section move <section> --view <name>")
			}
			return withSectioner(cmd, func(sec backend.Sectioner) error {
				p, err := sec.MoveView(cmd.Context(), project, view, args[0])
				if err != nil {
					return err
				}
				fmt.Printf("view %s/%s → %s\n", p, view, args[0])
				return nil
			})
		}
		if len(args) < 2 {
			return fmt.Errorf("name the flows to move: runq section move <section> <fr-… | ex-… | name> [more]")
		}
		return withBackend(cmd, func(be backend.Backend) error {
			sec, ok := be.(backend.Sectioner)
			if !ok {
				return fmt.Errorf("this backend does not support sections")
			}
			var flows []flowRef
			for _, ref := range args[1:] { // resolve all before moving any
				f, err := resolveFlow(cmd, be, ref, project)
				if err != nil {
					return err
				}
				flows = append(flows, f)
			}
			for _, f := range flows {
				if err := sec.MoveFlow(cmd.Context(), f.project, f.section, f.name, args[0]); err != nil {
					return err
				}
				fmt.Printf("flow %s/%s → %s\n", f.section, f.name, args[0])
			}
			return nil
		})
	},
}

// flowRef names a flow: it has no id of its own in the CLI, it is a
// section + name of a project.
type flowRef struct{ project, section, name string }

func resolveFlow(cmd *cobra.Command, be backend.Backend, ref, project string) (flowRef, error) {
	ctx := cmd.Context()
	switch kindOf(ref) {
	case refFlowRun:
		d, err := be.GetFlowRun(ctx, ref)
		if err != nil {
			return flowRef{}, err
		}
		return flowRef{d.FlowRun.Project, d.FlowRun.Section, d.FlowRun.Flow}, nil
	case refTable:
		t, err := resolveTable(ctx, be, ref)
		if err != nil {
			return flowRef{}, err
		}
		return flowRef{t.Project, t.Section, t.Flow}, nil
	case refName:
	default:
		return flowRef{}, wrongRef("section move", "flows (one of their fr-… or ex-…, or a name with --project)", ref)
	}
	if project == "" {
		return flowRef{}, fmt.Errorf("%s: a flow given by name needs --project", ref)
	}
	cfg, err := be.GetProject(ctx, project)
	if err != nil {
		return flowRef{}, err
	}
	frs, err := be.ListFlowRuns(ctx, cfg.ProjectName)
	if err != nil {
		return flowRef{}, err
	}
	var hits, all []flowRef
	seen := map[flowRef]bool{}
	for _, f := range frs {
		r := flowRef{f.Project, f.Section, f.Flow}
		if seen[r] {
			continue
		}
		seen[r] = true
		all = append(all, r)
		if ref == r.name || ref == r.section+"/"+r.name {
			hits = append(hits, r)
		}
	}
	names := func(list []flowRef) string {
		out := make([]string, len(list))
		for i, r := range list {
			out[i] = r.section + "/" + r.name
		}
		return strings.Join(out, ", ")
	}
	switch len(hits) {
	case 1:
		return hits[0], nil
	case 0:
		return flowRef{}, fmt.Errorf("project %s has no flow %q (flows: %s)", cfg.ProjectName, ref, names(all))
	}
	return flowRef{}, fmt.Errorf("%q names several flows (%s); write section/name", ref, names(hits))
}

var sectionSortCmd = &cobra.Command{
	Use:   "sort <project>",
	Short: "Apply the project's rules to its unsorted flows",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return withSectioner(cmd, func(sec backend.Sectioner) error {
			n, err := sec.SortSections(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			fmt.Printf("%d unsorted flow(s) filed\n", n)
			return nil
		})
	},
}

var sectionRuleCmd = &cobra.Command{
	Use:   "rule",
	Short: "Rules that file new flows into sections (first match wins)",
}

var sectionRuleAddCmd = &cobra.Command{
	Use:   "add <project> <section> (--name GLOB | --path GLOB)",
	Short: "File new flows whose name or file path matches into a section",
	Long: `Add a rule. Rules apply in order to new flows without an explicit
section; the first match wins. Globs: * and ? stay within one path segment,
** crosses '/'; matching ignores case. A --path pattern without '/' matches
the flow file's base name; with '/', the path as passed to 'runq draft'.`,
	Example: `  runq section rule add think-lang "KL 消融" --name 'kl*'
  runq section rule add think-lang main --path 'flows/main/**'`,
	Args: cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		name, _ := cmd.Flags().GetString("name")
		pth, _ := cmd.Flags().GetString("path")
		if (name == "") == (pth == "") {
			return fmt.Errorf("give exactly one of --name or --path")
		}
		kind, pattern := "name", name
		if pth != "" {
			kind, pattern = "path", pth
		}
		return withSectioner(cmd, func(sec backend.Sectioner) error {
			r, err := sec.AddSectionRule(cmd.Context(), args[0], args[1], kind, pattern)
			if err != nil {
				return err
			}
			fmt.Printf("rule #%d: %s %s → %s\n", r.ID, r.Kind, r.Pattern, args[1])
			return nil
		})
	},
}

var sectionRuleRmCmd = &cobra.Command{
	Use:   "rm <project> <rule-id>",
	Short: "Remove a rule (ids are shown by 'runq section ls')",
	Args:  cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		id, err := strconv.ParseInt(strings.TrimPrefix(args[1], "#"), 10, 64)
		if err != nil {
			return fmt.Errorf("rule id must be a number (see runq section ls %s)", args[0])
		}
		return withSectioner(cmd, func(sec backend.Sectioner) error {
			if err := sec.RemoveSectionRule(cmd.Context(), args[0], id); err != nil {
				return err
			}
			fmt.Printf("rule #%d removed\n", id)
			return nil
		})
	},
}

func init() {
	addJSONFlags(sectionLsCmd, "output JSON (already compact; --detail adds nothing)")
	sectionRuleAddCmd.Flags().String("name", "", "glob on the flow name")
	sectionRuleAddCmd.Flags().String("path", "", "glob on the flow file path")
	sectionMoveCmd.Flags().String("view", "", "file this saved view instead of flows")
	sectionMoveCmd.Flags().String("project", "", "the flow's project, when it is given by name; the view's, when several projects have one by that name")
	sectionRuleCmd.AddCommand(sectionRuleAddCmd, sectionRuleRmCmd)
	sectionCmd.AddCommand(sectionLsCmd, sectionCreateCmd, sectionRmCmd, sectionMoveCmd, sectionSortCmd, sectionRuleCmd)
	sectionCmd.GroupID = groupAdvanced
	rootCmd.AddCommand(sectionCmd)
}

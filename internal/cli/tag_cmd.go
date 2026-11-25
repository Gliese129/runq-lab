package cli

import (
	"fmt"
	"strings"

	"github.com/gliese129/runq-lab/internal/backend"
	"github.com/spf13/cobra"
)

func withTagger(cmd *cobra.Command, fn func(backend.Tagger) error) error {
	return withBackend(cmd, func(be backend.Backend) error {
		t, ok := be.(backend.Tagger)
		if !ok {
			return fmt.Errorf("this backend does not support tags")
		}
		return fn(t)
	})
}

func tagList(list []string) string {
	if len(list) == 0 {
		return "(none)"
	}
	return strings.Join(list, " ")
}

var tagCmd = &cobra.Command{
	Use:   "tag <ex…> <tag…> | tag --view <name> <tag…>",
	Short: "Set the tags of an experiment or a saved view (replaces them; --clear removes them)",
	Long: `Tags are labels that cut across sections: the kind of run (train, eval,
probe, baseline, smoke) and the benchmark. A new experiment or view takes
them from its file (tags: [eval, polymath]); this command changes them on
one that exists. The list given replaces the old one. Tags are lower-cased
words of letters, digits, '.', '_' and '-'.

See which tags a project already uses with: runq tag ls <project>`,
	Example: `  runq tag ex7817 eval polymath
  runq tag ex7817 --clear
  runq tag --view math-dev40 eval math-dev40
  runq tag ls tij-slime`,
	Args: cobra.ArbitraryArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		view, _ := cmd.Flags().GetString("view")
		project, _ := cmd.Flags().GetString("project")
		clearAll, _ := cmd.Flags().GetBool("clear")
		if view == "" {
			if len(args) == 0 || !isExperimentRef(args[0]) {
				return fmt.Errorf("name the experiment first (runq tag <ex…> <tag…>), or a view with --view <name>")
			}
		}
		list := args
		if view == "" {
			list = args[1:]
		}
		if len(list) == 0 && !clearAll {
			return fmt.Errorf("give the tags (they replace the old ones), or --clear to remove them")
		}
		if len(list) > 0 && clearAll {
			return fmt.Errorf("give tags or --clear, not both")
		}
		return withTagger(cmd, func(t backend.Tagger) error {
			if view != "" {
				p, stored, err := t.SetViewTags(cmd.Context(), project, view, list)
				if err != nil {
					return err
				}
				fmt.Printf("view %s/%s tags: %s\n", p, view, tagList(stored))
				return nil
			}
			id, stored, err := t.SetJobTags(cmd.Context(), args[0], list)
			if err != nil {
				return err
			}
			fmt.Printf("experiment %s tags: %s\n", id, tagList(stored))
			return nil
		})
	},
}

var tagLsCmd = &cobra.Command{
	Use:     "ls <project>",
	Aliases: []string{"list"},
	Short:   "List the tags a project's experiments and views use, most used first",
	Args:    cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		jsonOut, _ := cmd.Flags().GetBool("json")
		return withTagger(cmd, func(t backend.Tagger) error {
			project, counts, err := t.ProjectTags(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if jsonOut {
				printJSON(map[string]any{"project": project, "tags": counts})
				return nil
			}
			if len(counts) == 0 {
				fmt.Printf("%s: no tags yet\n", project)
				return nil
			}
			w := newTable()
			fmt.Fprintf(w, "TAG\tEXPERIMENTS\tVIEWS\n")
			for _, c := range counts {
				fmt.Fprintf(w, "%s\t%d\t%d\n", c.Tag, c.Experiments, c.Views)
			}
			return w.Flush()
		})
	},
}

func init() {
	tagCmd.Flags().String("view", "", "tag this saved view instead of an experiment")
	tagCmd.Flags().String("project", "", "the view's project, when several projects have a view by that name")
	tagCmd.Flags().Bool("clear", false, "remove all tags")
	addJSONFlags(tagLsCmd, "output JSON (already compact; --detail adds nothing)")
	tagCmd.AddCommand(tagLsCmd)
	tagCmd.GroupID = groupManagement
	rootCmd.AddCommand(tagCmd)
}

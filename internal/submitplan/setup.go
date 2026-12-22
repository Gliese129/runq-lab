package submitplan

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"

	"github.com/gliese129/runq-lab/internal/flow"

	"github.com/gliese129/runq-lab/internal/project"
	"github.com/gliese129/runq-lab/internal/rfs"
	"github.com/gliese129/runq-lab/internal/utils"
)

// RunSetup executes the project's setup_command, if any. Backends call this
// AFTER Build (which stays side-effect-free) and BEFORE persisting or
// submitting anything, so a setup failure aborts with zero residue.
//
// Execution context is WHERE THE TASK'S FILES LIVE (Codex r1 #4): for a
// remote target, fsys is the target's rfs.FS and the command runs on the
// login node — after the target's env_setup, cwd = working_dir, project
// environment exported. Running it on the daemon machine would download
// a model into the wrong filesystem and leave the target's cache empty.
// fsys == nil = local execution (local targets, tests). The prelude is
// THE environment (Codex r2 #3): callers pass the plan's merged env +
// target env_setup + resolved HOME through utils.EnvPrelude, so setup
// sees exactly what preflight probed and run.sh will export — .env,
// submit overrides and HOME included. Output streams to the caller's
// stdout/stderr — a model pre-download should be watchable.
func RunSetup(ctx context.Context, proj *project.Config, shared map[string]any, fsys rfs.FS, prelude utils.EnvPrelude) error {
	if proj == nil || proj.SetupCommand == "" {
		return nil
	}
	rendered, err := renderSetup(proj.SetupCommand, shared)
	if err != nil {
		return fmt.Errorf("setup_command: %w", err)
	}

	if fsys == nil {
		cmd := exec.CommandContext(ctx, "sh", "-c", prelude.Render()+rendered)
		cmd.Dir = proj.WorkingDir
		cmd.Env = os.Environ()
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr

		fmt.Printf("setup: %s\n", rendered)
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("setup_command failed (nothing submitted): %w", err)
		}
		return nil
	}

	// Remote: same prelude as every other execution surface, then cd +
	// command on the target's login node.
	script := prelude.Render() +
		"cd " + utils.ShellQuote(proj.WorkingDir) + " || exit 1\n" +
		rendered + "\n"

	fmt.Printf("setup (on target): %s\n", rendered)
	stream, err := fsys.ExecStream(ctx, "sh", "-c", script)
	if err != nil {
		return fmt.Errorf("setup_command failed to start on target: %w", err)
	}
	defer stream.Close()
	if _, err := io.Copy(os.Stdout, stream); err != nil {
		return fmt.Errorf("setup_command failed on target (nothing submitted): %w", err)
	}
	return nil
}

var setupPlaceholderRe = regexp.MustCompile(`\{\{(\w+)}}`)

// renderSetup fills a setup_command from the flow's shared params (it runs
// once per flow run, so a step's or a sweep's params are not available).
func renderSetup(template string, shared map[string]any) (string, error) {
	var bad []string
	out := setupPlaceholderRe.ReplaceAllStringFunc(template, func(match string) string {
		key := match[2 : len(match)-2]
		if v, ok := shared[key]; ok {
			return flow.FormatValue(v)
		}
		bad = append(bad, key)
		return ""
	})
	if len(bad) > 0 {
		return "", fmt.Errorf("setup_command names %s, which the flow's top-level params: do not set (it runs once per flow run)", strings.Join(bad, ", "))
	}
	return out, nil
}

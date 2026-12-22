// Command runq-migrate moves a runq database of the job/task model into a
// new database of the flow model (internal/flowmigrate). It reads the old
// database and writes a new file; it never changes the old one.
//
// With -tidy it instead reads a migrated database and applies the
// researcher's list to a copy of it: tables that are one table, tables and
// smoke cells that belong in none, steps of one pipeline that are one flow.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"gopkg.in/yaml.v3"

	"github.com/gliese129/runq-lab/internal/config"
	"github.com/gliese129/runq-lab/internal/flowmigrate"
)

func main() {
	from := flag.String("from", "", "old database (read only; a backup, not the one a running service writes)")
	to := flag.String("to", "", "new database to create")
	cfgPath := flag.String("config", config.ConfigPath(), "config.yaml, for the params the submit templates read")
	report := flag.String("report", "", "write the full report here as JSON")
	tidy := flag.String("tidy", "", "apply this tidy plan (YAML) to a migrated database instead of migrating one")
	flag.Parse()
	if *from == "" || *to == "" || flag.NArg() > 0 {
		flag.Usage()
		os.Exit(2)
	}
	var err error
	if *tidy != "" {
		err = runTidy(*from, *to, *tidy, *report)
	} else {
		err = run(*from, *to, *cfgPath, *report)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "runq-migrate:", err)
		os.Exit(1)
	}
}

func run(from, to, cfgPath, report string) error {
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return err
	}
	var cfg config.GlobalConfig
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		return fmt.Errorf("read %s: %w", cfgPath, err)
	}
	params := map[string][]string{}
	for _, t := range cfg.Targets {
		params[t.Name] = config.HPCTemplateParamRefs(t.SubmitTemplate)
	}
	rep, merr := flowmigrate.Run(context.Background(), flowmigrate.Options{From: from, To: to, SubmitParams: params})
	if rep != nil {
		if err := show(rep, report); err != nil {
			return err
		}
	}
	return merr
}

func runTidy(from, to, planPath, report string) error {
	raw, err := os.ReadFile(planPath)
	if err != nil {
		return err
	}
	plan, err := flowmigrate.ReadTidyPlan(raw)
	if err != nil {
		return err
	}
	rep, terr := flowmigrate.Tidy(context.Background(), from, to, plan)
	if rep != nil {
		if err := show(rep, report); err != nil {
			return err
		}
	}
	return terr
}

// show prints a report's summary and writes all of it as JSON.
func show(rep interface{ Summary() string }, path string) error {
	if path != "" {
		out, err := json.MarshalIndent(rep, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(path, out, 0o600); err != nil {
			return err
		}
	}
	fmt.Print(rep.Summary())
	return nil
}

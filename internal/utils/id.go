package utils

import (
	"crypto/rand"
	"fmt"
)

// Typed ids are "two-letter prefix + hyphen + 8 hex": the prefix tells a
// flow run, a run, a table, a draft and a project apart at a glance — in
// paths, qstat output and CLI arguments.

// GenerateFlowRunID returns a flow run's id ("fr-…").
func GenerateFlowRunID() string { return "fr-" + GenerateID() }

// GenerateRunID returns a run's id ("tk-…").
func GenerateRunID() string { return "tk-" + GenerateID() }

// GenerateExperimentID returns a table's id ("ex-…").
func GenerateExperimentID() string { return "ex-" + GenerateID() }

// GenerateDraftID returns a draft's id ("dr-…").
func GenerateDraftID() string { return "dr-" + GenerateID() }

// GenerateProjectID returns a project's immutable id ("pj-…"). The name is
// a renamable label; the id names the project's storage directory.
func GenerateProjectID() string { return "pj-" + GenerateID() }

// GenerateID returns a short, human-friendly 8-hex-char ID.
// Format: 4 bytes random -> "a3f1b20e". Collision probability is negligible
// at lab scale (< 10k tasks): ~1 in 4 billion per pair.
func GenerateID() string {
	rd := make([]byte, 4)
	if _, err := rand.Read(rd); err != nil {
		panic("entropy source unavailable")
	}
	return fmt.Sprintf("%x", rd)
}

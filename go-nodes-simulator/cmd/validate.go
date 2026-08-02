package cmd

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/tijnverbeek2004/nodetester/internal/engine"
	"github.com/tijnverbeek2004/nodetester/internal/scenario"
)

func init() {
	rootCmd.AddCommand(validateCmd)
}

// validateCmd exists so a scenario can be checked without Docker running. The
// parser already does thorough validation; there was just no way to reach it
// except by starting a real run, which made a typo in a 90-second scenario cost
// 90 seconds to find.
var validateCmd = &cobra.Command{
	Use:   "validate [scenario.yaml...]",
	Short: "Check scenario files for errors without running them",
	Long: `Parse and validate one or more scenario files.

Requires no Docker daemon, so it is safe to run in a pre-commit hook or a lint job.
Also prints a summary of what each scenario would do.`,
	Args:         cobra.MinimumNArgs(1),
	RunE:         runValidate,
	SilenceUsage: true,
}

func runValidate(cmd *cobra.Command, args []string) error {
	failed := 0

	for _, path := range args {
		sc, err := scenario.Load(path)
		if err != nil {
			fmt.Printf("FAIL  %s\n      %v\n", path, err)
			failed++
			continue
		}

		target := sc.Nodes.Image
		if sc.Nodes.Preset != "" {
			target = fmt.Sprintf("preset %s", sc.Nodes.Preset)
		}

		var last time.Duration
		for _, e := range sc.Events {
			if end := eventEnd(e.At.Duration, e.Every.Duration, e.Count, e.Until.Duration); end > last {
				last = end
			}
		}
		for _, a := range sc.Assertions {
			if a.At.Duration > last {
				last = a.At.Duration
			}
		}

		fmt.Printf("OK    %s\n", path)
		fmt.Printf("      %d nodes (%s), %d events, %d assertions, ~%s runtime\n",
			sc.Nodes.Count, target, len(sc.Events), len(sc.Assertions), engine.FormatDuration(last))
	}

	if failed > 0 {
		return fmt.Errorf("%d of %d scenario(s) failed validation", failed, len(args))
	}
	return nil
}

// eventEnd is when the last instance of a (possibly repeating) event fires.
func eventEnd(at, every time.Duration, count int, until time.Duration) time.Duration {
	if every <= 0 {
		return at
	}
	if until > 0 {
		return until
	}
	if count > 0 {
		return at + every*time.Duration(count-1)
	}
	return at
}

package cmd

import (
	"errors"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/tijnverbeek2004/nodetester/internal/ci"
	"github.com/tijnverbeek2004/nodetester/internal/engine"
	"github.com/tijnverbeek2004/nodetester/internal/scenario"
	"github.com/tijnverbeek2004/nodetester/internal/ui"
)

var (
	reportPath string
	ciMode     bool
	keepNodes  bool
	runTimeout time.Duration
	htmlPath   string
)

func init() {
	runCmd.Flags().StringVarP(&reportPath, "report", "r", "report.json", "path for the JSON report output")
	runCmd.Flags().BoolVar(&ciMode, "ci", false, "CI mode: no TUI, structured stdout, exit code based on assertions")
	runCmd.Flags().BoolVar(&keepNodes, "keep", false, "leave containers and the network up after the run, for debugging")
	runCmd.Flags().DurationVar(&runTimeout, "timeout", 0, "abort the run after this long (e.g. 5m); 0 means no limit")
	runCmd.Flags().StringVar(&htmlPath, "html", "", "also write a self-contained HTML report to this path")
	rootCmd.AddCommand(runCmd)
}

var runCmd = &cobra.Command{
	Use:   "run [scenario.yaml]",
	Short: "Run a chaos test scenario",
	Long: `Run a chaos test scenario.

Exits non-zero if any assertion fails, in both TUI and CI mode.`,
	Args: cobra.ExactArgs(1),
	RunE: runScenario,
	// A failing assertion is a legitimate result, not a usage mistake — printing
	// cobra's usage block after it would bury the actual report.
	SilenceUsage: true,
}

func runScenario(cmd *cobra.Command, args []string) error {
	scenarioPath := args[0]
	sc, err := scenario.Load(scenarioPath)
	if err != nil {
		return err
	}

	opts := engine.Options{
		ReportPath:     reportPath,
		HTMLPath:       htmlPath,
		ScenarioName:   filepath.Base(scenarioPath),
		KeepContainers: keepNodes,
		Timeout:        runTimeout,
	}
	if ciMode {
		err = ci.Run(scenarioPath, sc, opts)
	} else {
		err = ui.Run(scenarioPath, sc, opts)
	}

	// Results have already been displayed; re-printing "assertions failed" on
	// top of the summary is noise. The non-zero exit code carries the signal.
	if errors.Is(err, engine.ErrAssertionsFailed) {
		cmd.SilenceErrors = true
	}
	return err
}

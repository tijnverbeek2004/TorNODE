package cmd

import (
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/tijnverbeek2004/nodetester/internal/engine"
)

var rootCmd = &cobra.Command{
	Use:   "nodetester",
	Short: "Spin up, manage, and chaos-test distributed node systems",
	Long: `nodetester is a CLI tool for chaos-testing distributed systems.
It creates real Docker containers, runs failure scenarios, and reports results.`,
}

// Execute is called from main.go — the single entrypoint.
func Execute() {
	err := rootCmd.Execute()
	if err == nil {
		return
	}
	// A failing assertion is a reported result, not an error to announce again:
	// the run already printed the full assertions table. Exit non-zero and stay
	// quiet, so CI logs end on the summary rather than a bare "assertions failed".
	if !errors.Is(err, engine.ErrAssertionsFailed) {
		fmt.Fprintln(os.Stderr, err)
	}
	os.Exit(1)
}

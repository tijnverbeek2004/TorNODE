package cmd

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/tijnverbeek2004/nodetester/internal/docker"
)

var logsLines int

func init() {
	logsCmd.Flags().IntVarP(&logsLines, "tail", "n", 50, "number of lines to show per node")
	rootCmd.AddCommand(logsCmd)
}

// logsCmd surfaces node logs from inside containers.
//
// Presets write their node's output to a file inside the container (geth.log,
// tornode.log, simd.log…) rather than to stdout, because the process is started
// in the background via exec. That made those logs unreachable without knowing
// each preset's path by heart — and they vanish with the container at the end of
// a run. Pair this with `run --keep` to debug a failed scenario.
var logsCmd = &cobra.Command{
	Use:   "logs [node...]",
	Short: "Show logs from nodetester nodes",
	Long: `Show logs from running nodetester containers.

With no arguments, shows logs for every node. Reads the log files the devnet
presets write inside each container, falling back to the container's own stdout.

Use with 'run --keep' to inspect a scenario after it finishes.`,
	RunE:         runLogs,
	SilenceUsage: true,
}

// Where each preset parks its node output.
var presetLogPaths = []string{
	"/tmp/tornode.log",
	"/data/geth.log",
	"/data/simd.log",
	"/data/validator.log",
	"/tmp/miner.log",
	"/tmp/nodetester-binary.log",
	"/var/log/p2p-node.log",
}

func runLogs(cmd *cobra.Command, args []string) error {
	ctx := context.Background()

	dc, err := docker.New()
	if err != nil {
		return err
	}
	defer dc.Close()

	nodes, err := dc.ListNodes(ctx)
	if err != nil {
		return err
	}
	if len(nodes) == 0 {
		fmt.Println("No nodetester containers found. Run a scenario with --keep to inspect one.")
		return nil
	}

	wanted := map[string]bool{}
	for _, name := range args {
		wanted[name] = true
	}

	shown := 0
	for _, n := range nodes {
		if len(wanted) > 0 && !wanted[n.Name] {
			continue
		}
		shown++
		fmt.Printf("\n=== %s (%s) ===\n", n.Name, n.State)

		if n.State != "running" {
			fmt.Println("  (container is not running; cannot exec into it)")
			continue
		}

		// Concatenate whichever preset log files exist.
		script := fmt.Sprintf(
			"found=0; for f in %s; do "+
				"if [ -f \"$f\" ]; then echo \"--- $f ---\"; tail -n %d \"$f\"; found=1; fi; "+
				"done; [ \"$found\" = 1 ] || echo '(no preset log files found)'",
			strings.Join(presetLogPaths, " "), logsLines,
		)
		out, err := dc.Exec(ctx, n.Name, []string{"sh", "-c", script})
		if err != nil && strings.TrimSpace(out) == "" {
			fmt.Printf("  (could not read logs: %v)\n", err)
			continue
		}
		fmt.Println(strings.TrimSpace(out))
	}

	if shown == 0 {
		return fmt.Errorf("no containers matched %v", args)
	}
	return nil
}

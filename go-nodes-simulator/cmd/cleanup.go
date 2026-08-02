package cmd

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/tijnverbeek2004/nodetester/internal/docker"
	"github.com/tijnverbeek2004/nodetester/internal/engine"
)

var cleanupNetwork string

func init() {
	cleanupCmd.Flags().StringVar(&cleanupNetwork, "network", engine.DefaultNetworkName,
		"network to remove (match your scenario's nodes.network if it sets one)")
	rootCmd.AddCommand(cleanupCmd)
}

var cleanupCmd = &cobra.Command{
	Use:   "cleanup",
	Short: "Remove all nodetester containers and networks",
	RunE:  runCleanup,
}

func runCleanup(cmd *cobra.Command, args []string) error {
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
		fmt.Println("No nodetester containers to clean up.")
	}
	for _, n := range nodes {
		fmt.Printf("[cleanup] removing container %s\n", n.Name)
	}

	fmt.Printf("[cleanup] removing network %s\n", cleanupNetwork)
	if err := engine.Cleanup(ctx, dc, cleanupNetwork); err != nil {
		fmt.Printf("[cleanup] WARNING: %v\n", err)
	}

	fmt.Println("[cleanup] done")
	return nil
}

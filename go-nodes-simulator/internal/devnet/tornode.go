package devnet

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/tijnverbeek2004/nodetester/internal/docker"
	"github.com/tijnverbeek2004/nodetester/pkg/types"
)

// DefaultTorNodeImage is published to GHCR by .github/workflows/publish-tornode-image.yml,
// so `preset: tornode` needs no setup. GHCR is free and unlimited for public
// repositories, which keeps this inside the project's zero-cost rule.
//
// To run a locally modified node instead, build with this exact tag — the engine
// skips the pull whenever the image is already present locally:
//
//	docker build -f docker/Dockerfile -t ghcr.io/tijnverbeek2004/tornode:latest blockchain/
//
// Or point a single scenario elsewhere with `nodes.image`.
const DefaultTorNodeImage = "ghcr.io/tijnverbeek2004/tornode:latest"

const (
	tornodeRPCPort = 8545
	tornodeP2PPort = 26656
)

// TorNodeDevnet orchestrates a TorNODE proof-of-authority devnet.
//
// Setup is far shorter than the other presets because tornode was built for
// this: `--dev-validators N --node-index I` derives the entire validator set
// from a fixed seed, so each container computes the same genesis independently.
// There is no genesis file to distribute, no keys to generate and copy, and no
// ordering constraint between nodes — which is exactly what makes the containers
// safe to stop and restart in any order mid-scenario.
type TorNodeDevnet struct {
	docker      docker.API
	networkName string
	config      types.TorNodeConfig
	nodes       []string
	status      func(string)
}

func NewTorNodeDevnet(dc docker.API, networkName string, cfg types.TorNodeConfig) *TorNodeDevnet {
	if cfg.ChainID == 0 {
		cfg.ChainID = 7777
	}
	if cfg.BlockTime == 0 {
		cfg.BlockTime = 2.0
	}
	return &TorNodeDevnet{docker: dc, networkName: networkName, config: cfg}
}

func (d *TorNodeDevnet) emit(msg string) {
	if d.status != nil {
		d.status(msg)
	}
}

// Setup starts a tornode process in every container and wires them together.
func (d *TorNodeDevnet) Setup(ctx context.Context, nodeNames []string, statusFn func(string)) error {
	d.status = statusFn
	d.nodes = nodeNames

	validators := d.config.Validators
	if validators <= 0 {
		validators = len(nodeNames)
	}

	d.emit(fmt.Sprintf("starting %d nodes (%d validators)...", len(nodeNames), validators))
	if err := d.startNodes(ctx, validators); err != nil {
		return err
	}

	d.emit("waiting for RPC...")
	return d.waitForRPC(ctx)
}

func (d *TorNodeDevnet) startNodes(ctx context.Context, validators int) error {
	for i, name := range d.nodes {
		// Peers are addressed by container name; Docker's embedded DNS resolves
		// them on a user-defined bridge network, and unlike an IP it survives the
		// container being restarted mid-scenario.
		var boots []string
		for j, peer := range d.nodes {
			if i != j {
				boots = append(boots, fmt.Sprintf("--bootnode %s:%d", peer, tornodeP2PPort))
			}
		}

		args := []string{
			fmt.Sprintf("--node-id %s", name),
			fmt.Sprintf("--listen 0.0.0.0:%d", tornodeP2PPort),
			fmt.Sprintf("--rpc 0.0.0.0:%d", tornodeRPCPort),
			fmt.Sprintf("--dev-validators %d", validators),
			fmt.Sprintf("--chain-id %d", d.config.ChainID),
			fmt.Sprintf("--block-time %g", d.config.BlockTime),
		}
		// Nodes beyond the validator count run as non-validating peers: they
		// gossip and serve RPC but never seal. --node-index is 0-based.
		if i < validators {
			args = append(args, fmt.Sprintf("--node-index %d", i))
		}
		args = append(args, boots...)

		// Write the launch command rather than running it. The container's own
		// command watches for this file and execs it, so the node is restarted
		// with the container — exec'ing it directly meant `docker restart`
		// brought back an idle container with no chain process in it.
		script := fmt.Sprintf(
			"#!/bin/sh\nexec tornode-node %s > /tmp/tornode.log 2>&1\n",
			strings.Join(args, " "),
		)
		if err := d.docker.CopyToContainer(
			ctx, name, "/tmp", filepath.Base(docker.StartScriptPath), []byte(script), 0o755,
		); err != nil {
			return fmt.Errorf("installing start script on %s: %w", name, err)
		}
	}
	return nil
}

func (d *TorNodeDevnet) waitForRPC(ctx context.Context) error {
	for _, name := range d.nodes {
		if err := d.waitForNodeRPC(ctx, name); err != nil {
			return err
		}
	}
	return nil
}

func (d *TorNodeDevnet) waitForNodeRPC(ctx context.Context, name string) error {
	deadline := time.After(45 * time.Second)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline:
			// Include the node's own log: a startup failure (bad flag, port
			// clash) is otherwise invisible behind a bare timeout.
			log, _ := d.docker.Exec(ctx, name, []string{"sh", "-c", "tail -20 /tmp/tornode.log"})
			return fmt.Errorf("timeout waiting for tornode RPC on %s. Last log lines:\n%s",
				name, strings.TrimSpace(log))
		case <-ticker.C:
			if _, err := d.nodeStatus(ctx, name); err == nil {
				return nil
			}
		}
	}
}

// tornodeStatus mirrors the JSON served by tornode's GET /status.
type tornodeStatus struct {
	NodeID      string `json:"node_id"`
	ChainID     int    `json:"chain_id"`
	Height      int    `json:"height"`
	Head        string `json:"head"`
	Peers       int    `json:"peers"`
	Pending     int    `json:"pending"`
	IsValidator bool   `json:"is_validator"`
}

func (d *TorNodeDevnet) nodeStatus(ctx context.Context, name string) (*tornodeStatus, error) {
	out, err := d.docker.Exec(ctx, name, []string{
		"curl", "-fsS", "--max-time", "3",
		fmt.Sprintf("http://127.0.0.1:%d/status", tornodeRPCPort),
	})
	if err != nil {
		return nil, err
	}
	var status tornodeStatus
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &status); err != nil {
		return nil, fmt.Errorf("parsing status from %s (%q): %w", name, out, err)
	}
	return &status, nil
}

// WaitForBlocks waits until the chain has produced at least one block.
func (d *TorNodeDevnet) WaitForBlocks(ctx context.Context) error {
	deadline := time.After(60 * time.Second)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline:
			log, _ := d.docker.Exec(ctx, d.nodes[0], []string{"sh", "-c", "tail -20 /tmp/tornode.log"})
			return fmt.Errorf("timeout waiting for tornode block production. Last log lines:\n%s",
				strings.TrimSpace(log))
		case <-ticker.C:
			status, err := d.nodeStatus(ctx, d.nodes[0])
			if err == nil && status.Height > 0 {
				d.emit(fmt.Sprintf("height %d, %d peers", status.Height, status.Peers))
				return nil
			}
		}
	}
}

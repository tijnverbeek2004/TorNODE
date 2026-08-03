package docker

import (
	"context"
	"io"

	ntypes "github.com/tijnverbeek2004/nodetester/pkg/types"
)

// StartScriptPath is where a preset writes the command that launches its node.
//
// The container's own command waits for this file and execs it, so the node
// comes back after `docker restart` instead of the container returning to an
// idle sleep with a dead chain process inside it. Written in /tmp because that
// is the one directory an unprivileged container user can always write to.
const StartScriptPath = "/tmp/nodetester-start.sh"

// API is the set of Docker operations the rest of nodetester depends on.
//
// This exists so chaos, assert, devnet, metrics, and the run engine can be
// tested without a Docker daemon. Every one of those packages previously took
// the concrete *Client, which meant none of them had a single unit test — the
// only way to exercise target resolution, assertion evaluation, or report
// building was to spin up real containers.
//
// *Client implements this. Tests use a fake.
type API interface {
	ImageExists(ctx context.Context, imageName string) bool
	PullImage(ctx context.Context, imageName string, out io.Writer) error

	CreateNetwork(ctx context.Context, name string) (string, error)
	RemoveNetwork(ctx context.Context, name string) error

	CreateNode(ctx context.Context, name, networkName string, spec ntypes.NodeSpec) (string, error)
	StopNode(ctx context.Context, name string) error
	RestartNode(ctx context.Context, name string) error
	RemoveNode(ctx context.Context, name string) error

	InspectNode(ctx context.Context, name string) (*ntypes.NodeStatus, error)
	ListNodes(ctx context.Context) ([]ntypes.NodeStatus, error)
	GetContainerIP(ctx context.Context, containerName, networkName string) (string, error)
	ContainerStats(ctx context.Context, containerName string) (*ntypes.ContainerStats, error)

	CopyToContainer(ctx context.Context, containerName, destDir, fileName string, content []byte, mode int64) error
	CopyFileToContainer(ctx context.Context, containerName, destDir, destName, hostPath string) error

	Exec(ctx context.Context, containerName string, cmd []string) (string, error)
	ExecAsUser(ctx context.Context, containerName, user string, cmd []string) (string, error)

	Close() error
}

// Compile-time assertion that the real client satisfies the interface.
var _ API = (*Client)(nil)

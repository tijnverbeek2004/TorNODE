package docker

import (
	"context"
	"fmt"
	"io"
	"sync"

	ntypes "github.com/tijnverbeek2004/nodetester/pkg/types"
)

// Fake is an in-memory API implementation for tests.
//
// It lives in the non-test build so every package can use it without an import
// cycle or a duplicated copy. It is small enough that the alternative — a
// generated mock — would be more machinery than the thing it replaces.
type Fake struct {
	mu sync.Mutex

	// Nodes keyed by container name.
	Nodes map[string]*ntypes.NodeStatus
	IPs   map[string]string
	Stats map[string]ntypes.ContainerStats

	// ExecResults maps a command string to what Exec should return. Commands
	// with no entry succeed with empty output.
	ExecResults map[string]FakeExecResult
	// ExecLog records every command run, in order.
	ExecLog []FakeExec

	// Networks that have been created and not removed.
	Networks map[string]bool

	// Failures let a test force a specific call to error.
	FailList    error
	FailInspect error
	FailPull    error

	// LocalImages marks images as already present, so no pull is attempted.
	LocalImages map[string]bool
	Pulled      []string

	RemovedNodes []string
	// ExecUsers records the user each ExecAsUser call requested.
	ExecUsers []string
}

// FakeExecResult is a canned response for a single command.
type FakeExecResult struct {
	Output string
	Err    error
}

// FakeExec is one recorded invocation.
type FakeExec struct {
	Container string
	Cmd       []string
}

// NewFake returns an empty fake with the given container names running.
func NewFake(names ...string) *Fake {
	f := &Fake{
		Nodes:       map[string]*ntypes.NodeStatus{},
		IPs:         map[string]string{},
		Stats:       map[string]ntypes.ContainerStats{},
		ExecResults: map[string]FakeExecResult{},
		Networks:    map[string]bool{},
		LocalImages: map[string]bool{},
	}
	for i, name := range names {
		f.Nodes[name] = &ntypes.NodeStatus{
			Name:        name,
			ContainerID: fmt.Sprintf("ctr%09d", i),
			State:       "running",
		}
		f.IPs[name] = fmt.Sprintf("172.20.0.%d", i+2)
	}
	return f
}

// SetState forces a container into a given state.
func (f *Fake) SetState(name, state string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if n, ok := f.Nodes[name]; ok {
		n.State = state
	}
}

// SetRestarts forces a container's restart count.
func (f *Fake) SetRestarts(name string, count int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if n, ok := f.Nodes[name]; ok {
		n.RestartCount = count
	}
}

// LocalImages are treated as already present, so PullImage is never needed.
func (f *Fake) ImageExists(_ context.Context, name string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.LocalImages[name]
}

func (f *Fake) PullImage(context.Context, string, io.Writer) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Pulled = append(f.Pulled, "pulled")
	return f.FailPull
}

func (f *Fake) CreateNetwork(_ context.Context, name string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Networks[name] = true
	return "net-" + name, nil
}

func (f *Fake) RemoveNetwork(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.Networks, name)
	return nil
}

func (f *Fake) CreateNode(_ context.Context, name, _ string, _ ntypes.NodeSpec) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := fmt.Sprintf("ctr%09d", len(f.Nodes))
	f.Nodes[name] = &ntypes.NodeStatus{Name: name, ContainerID: id, State: "running"}
	if _, ok := f.IPs[name]; !ok {
		f.IPs[name] = fmt.Sprintf("172.20.0.%d", len(f.Nodes)+1)
	}
	return id, nil
}

func (f *Fake) StopNode(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	n, ok := f.Nodes[name]
	if !ok {
		return fmt.Errorf("no such container: %s", name)
	}
	n.State = "exited"
	return nil
}

func (f *Fake) RestartNode(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	n, ok := f.Nodes[name]
	if !ok {
		return fmt.Errorf("no such container: %s", name)
	}
	n.State = "running"
	// Deliberately does NOT touch RestartCount. Docker's RestartCount counts
	// restart-*policy* restarts only; an explicit `docker restart` never
	// increments it. A fake that bumped it here would make tests pass while the
	// real thing reported zero — which is exactly what happened once already.
	return nil
}

func (f *Fake) RemoveNode(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.Nodes, name)
	f.RemovedNodes = append(f.RemovedNodes, name)
	return nil
}

func (f *Fake) InspectNode(_ context.Context, name string) (*ntypes.NodeStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.FailInspect != nil {
		return nil, f.FailInspect
	}
	n, ok := f.Nodes[name]
	if !ok {
		return nil, fmt.Errorf("no such container: %s", name)
	}
	copied := *n
	return &copied, nil
}

func (f *Fake) ListNodes(context.Context) ([]ntypes.NodeStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.FailList != nil {
		return nil, f.FailList
	}
	// Sorted so tests are deterministic.
	names := make([]string, 0, len(f.Nodes))
	for name := range f.Nodes {
		names = append(names, name)
	}
	sortStrings(names)

	out := make([]ntypes.NodeStatus, 0, len(names))
	for _, name := range names {
		n := f.Nodes[name]
		// Mirrors the real ListNodes, which cannot populate RestartCount.
		out = append(out, ntypes.NodeStatus{
			Name:        n.Name,
			ContainerID: n.ContainerID,
			State:       n.State,
		})
	}
	return out, nil
}

func (f *Fake) GetContainerIP(_ context.Context, name, _ string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ip, ok := f.IPs[name]
	if !ok {
		return "", fmt.Errorf("no IP for %s", name)
	}
	return ip, nil
}

func (f *Fake) ContainerStats(_ context.Context, name string) (*ntypes.ContainerStats, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.Stats[name]
	if !ok {
		return nil, fmt.Errorf("no stats for %s", name)
	}
	return &s, nil
}

func (f *Fake) CopyToContainer(context.Context, string, string, string, []byte, int64) error {
	return nil
}

func (f *Fake) CopyFileToContainer(context.Context, string, string, string, string) error {
	return nil
}

func (f *Fake) ExecAsUser(ctx context.Context, container, user string, cmd []string) (string, error) {
	f.mu.Lock()
	f.ExecUsers = append(f.ExecUsers, user)
	f.mu.Unlock()
	return f.Exec(ctx, container, cmd)
}

func (f *Fake) Exec(_ context.Context, container string, cmd []string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ExecLog = append(f.ExecLog, FakeExec{Container: container, Cmd: cmd})
	key := joinCmd(cmd)
	if res, ok := f.ExecResults[key]; ok {
		return res.Output, res.Err
	}
	return "", nil
}

func (f *Fake) Close() error { return nil }

// ExecCommands returns every command run, joined, for assertions.
func (f *Fake) ExecCommands() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.ExecLog))
	for i, e := range f.ExecLog {
		out[i] = joinCmd(e.Cmd)
	}
	return out
}

func joinCmd(cmd []string) string {
	s := ""
	for i, part := range cmd {
		if i > 0 {
			s += " "
		}
		s += part
	}
	return s
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

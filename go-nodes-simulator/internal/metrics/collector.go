package metrics

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/tijnverbeek2004/nodetester/internal/docker"
	"github.com/tijnverbeek2004/nodetester/pkg/types"
)

// Collector gathers container status and records chaos events and assertion results.
type Collector struct {
	docker     docker.API
	mu         sync.Mutex
	events     []types.EventRecord
	assertions []types.AssertionResult
	restarts   map[string]int
}

// NewCollector creates a metrics collector.
func NewCollector(d docker.API) *Collector {
	return &Collector{docker: d, restarts: make(map[string]int)}
}

// AddRestarts records restarts performed by the chaos executor, to be added to
// whatever Docker's own restart-policy counter reports.
func (c *Collector) AddRestarts(counts map[string]int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for name, count := range counts {
		c.restarts[name] += count
	}
}

// RecordEvent logs a chaos event that was executed.
func (c *Collector) RecordEvent(action, target string, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	record := types.EventRecord{
		Timestamp: time.Now(),
		Action:    action,
		Target:    target,
		Success:   err == nil,
	}
	if err != nil {
		record.Error = err.Error()
	}
	c.events = append(c.events, record)
}

// RecordAssertion logs an assertion result.
func (c *Collector) RecordAssertion(result types.AssertionResult) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.assertions = append(c.assertions, result)
}

// Assertions returns a copy of all recorded assertion results.
func (c *Collector) Assertions() []types.AssertionResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	results := make([]types.AssertionResult, len(c.assertions))
	copy(results, c.assertions)
	return results
}

// Snapshot polls Docker and returns current status of all nodetester nodes.
//
// Restart counts come from an inspect call per node rather than from the list:
// Docker's container-list API simply does not carry RestartCount, so the old
// list-only implementation reported 0 restarts for every node in every report,
// in `nodetester status`, and in the TUI — for a chaos tool whose whole job
// includes restarting things. Inspect is a handful of extra calls on a set
// capped at 50 nodes, and Snapshot runs at end-of-run and on demand, not in the
// event hot path.
func (c *Collector) Snapshot(ctx context.Context) ([]types.NodeStatus, error) {
	nodes, err := c.docker.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	chaosRestarts := make(map[string]int, len(c.restarts))
	for name, count := range c.restarts {
		chaosRestarts[name] = count
	}
	c.mu.Unlock()

	now := time.Now()
	for i := range nodes {
		nodes[i].LastChecked = now
		// Restarts we performed ourselves. Docker's counter misses these
		// entirely, so this is the number that actually reflects the scenario.
		nodes[i].RestartCount = chaosRestarts[nodes[i].Name]

		detail, err := c.docker.InspectNode(ctx, nodes[i].Name)
		if err != nil {
			// The container can disappear between list and inspect; keep the
			// row we already have rather than failing the whole snapshot.
			continue
		}
		// Plus any the restart policy triggered (a crash-looping node).
		nodes[i].RestartCount += detail.RestartCount
		nodes[i].State = detail.State
	}
	return nodes, nil
}

// Report holds the final output of a scenario run.
type Report struct {
	Nodes      []types.NodeStatus      `json:"nodes"`
	Events     []types.EventRecord     `json:"events"`
	Assertions []types.AssertionResult `json:"assertions,omitempty"`
	Stats      []types.StatsSnapshot   `json:"stats,omitempty"`
}

// WriteReport writes a JSON report to the given file path (without stats).
func (c *Collector) WriteReport(ctx context.Context, path string) error {
	return c.WriteReportWithStats(ctx, path, nil)
}

// WriteReportWithStats writes a JSON report including resource usage history.
func (c *Collector) WriteReportWithStats(ctx context.Context, path string, stats []types.StatsSnapshot) error {
	nodes, err := c.Snapshot(ctx)
	if err != nil {
		return fmt.Errorf("collecting final snapshot: %w", err)
	}

	// Both slices are written by assertion/event handlers running concurrently
	// in the timeline, so both reads must hold the lock. Reading c.assertions
	// unguarded here was a real data race, caught by `go test -race`.
	events := c.Events()
	assertions := c.Assertions()

	report := Report{
		Nodes:      nodes,
		Events:     events,
		Assertions: assertions,
		Stats:      stats,
	}

	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling report: %w", err)
	}

	if err := os.WriteFile(path, data, 0644); err != nil {
		return fmt.Errorf("writing report file: %w", err)
	}

	return nil
}

// Events returns a copy of all recorded event records.
func (c *Collector) Events() []types.EventRecord {
	c.mu.Lock()
	defer c.mu.Unlock()
	events := make([]types.EventRecord, len(c.events))
	copy(events, c.events)
	return events
}

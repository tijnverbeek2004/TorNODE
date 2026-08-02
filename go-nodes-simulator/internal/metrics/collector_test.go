package metrics

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/tijnverbeek2004/nodetester/internal/docker"
	"github.com/tijnverbeek2004/nodetester/pkg/types"
)

func TestSnapshotReportsPolicyRestarts(t *testing.T) {
	// Restarts triggered by a container's restart policy come from inspect.
	fake := docker.NewFake("node-1", "node-2")
	fake.SetRestarts("node-2", 3)

	nodes, err := NewCollector(fake).Snapshot(context.Background())
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	got := map[string]int{}
	for _, n := range nodes {
		got[n.Name] = n.RestartCount
	}
	if got["node-2"] != 3 {
		t.Errorf("node-2 restart count = %d, want 3", got["node-2"])
	}
	if got["node-1"] != 0 {
		t.Errorf("node-1 restart count = %d, want 0", got["node-1"])
	}
}

func TestSnapshotSurvivesAContainerVanishing(t *testing.T) {
	// A container can be removed between the list and the inspect; that must
	// degrade one row, not fail the whole snapshot.
	fake := docker.NewFake("node-1")
	fake.FailInspect = os.ErrNotExist

	nodes, err := NewCollector(fake).Snapshot(context.Background())
	if err != nil {
		t.Fatalf("Snapshot should not fail when inspect does: %v", err)
	}
	if len(nodes) != 1 {
		t.Fatalf("got %d nodes, want 1", len(nodes))
	}
}

func TestConcurrentRecordingIsRaceFree(t *testing.T) {
	// Run with -race. Assertions and events are written from parallel timeline
	// goroutines while the report is being built; an unguarded read here was a
	// real data race.
	c := NewCollector(docker.NewFake("node-1"))

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				c.RecordAssertion(types.AssertionResult{Type: "state", Success: true})
				c.RecordEvent("stop", "node-1", nil)
			}
		}()
	}
	for i := 0; i < 100; i++ {
		_ = c.Assertions()
		_ = c.Events()
	}
	wg.Wait()

	if len(c.Assertions()) != 800 {
		t.Errorf("got %d assertions, want 800", len(c.Assertions()))
	}
}

func TestWriteReportIsRaceFreeWhileRecording(t *testing.T) {
	c := NewCollector(docker.NewFake("node-1"))
	path := filepath.Join(t.TempDir(), "report.json")

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			c.RecordAssertion(types.AssertionResult{Type: "state", Success: true})
		}
	}()
	for i := 0; i < 20; i++ {
		if err := c.WriteReportWithStats(context.Background(), path, nil); err != nil {
			t.Errorf("WriteReportWithStats: %v", err)
		}
	}
	wg.Wait()
}

func TestReportRoundTrips(t *testing.T) {
	fake := docker.NewFake("node-1")
	fake.SetRestarts("node-1", 2)
	c := NewCollector(fake)
	c.RecordEvent("stop", "node-1", nil)
	c.RecordAssertion(types.AssertionResult{Type: "state", Target: "node-1", Success: true})

	path := filepath.Join(t.TempDir(), "report.json")
	if err := c.WriteReportWithStats(context.Background(), path, nil); err != nil {
		t.Fatalf("WriteReportWithStats: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading report: %v", err)
	}
	var report Report
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatalf("report is not valid JSON: %v", err)
	}

	if len(report.Events) != 1 || len(report.Assertions) != 1 {
		t.Fatalf("got %d events / %d assertions, want 1 / 1",
			len(report.Events), len(report.Assertions))
	}
	if report.Nodes[0].RestartCount != 2 {
		t.Errorf("report restart count = %d, want 2", report.Nodes[0].RestartCount)
	}
}

func TestRecordEventCapturesFailure(t *testing.T) {
	c := NewCollector(docker.NewFake())
	c.RecordEvent("stop", "node-9", os.ErrNotExist)

	events := c.Events()
	if len(events) != 1 || events[0].Success {
		t.Fatalf("expected one failed event, got %+v", events)
	}
	if events[0].Error == "" {
		t.Error("failed event should carry an error message")
	}
}

func TestSnapshotCountsChaosInitiatedRestarts(t *testing.T) {
	// Regression, and the subtle half of it: Docker's RestartCount only counts
	// restart-*policy* restarts. An explicit `docker restart` — which is what
	// every chaos scenario does — never increments it, so reading Docker alone
	// reported 0 restarts for a node the scenario had just restarted twice.
	fake := docker.NewFake("node-1", "node-2")
	c := NewCollector(fake)
	c.AddRestarts(map[string]int{"node-1": 2})

	nodes, err := c.Snapshot(context.Background())
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	got := map[string]int{}
	for _, n := range nodes {
		got[n.Name] = n.RestartCount
	}
	if got["node-1"] != 2 {
		t.Errorf("node-1 restart count = %d, want 2", got["node-1"])
	}
	if got["node-2"] != 0 {
		t.Errorf("node-2 restart count = %d, want 0", got["node-2"])
	}
}

func TestChaosAndPolicyRestartsAreSummed(t *testing.T) {
	fake := docker.NewFake("node-1")
	fake.SetRestarts("node-1", 1) // crash-looped once under its restart policy
	c := NewCollector(fake)
	c.AddRestarts(map[string]int{"node-1": 3}) // and chaos restarted it three times

	nodes, _ := c.Snapshot(context.Background())
	if nodes[0].RestartCount != 4 {
		t.Errorf("restart count = %d, want 4 (1 policy + 3 chaos)", nodes[0].RestartCount)
	}
}

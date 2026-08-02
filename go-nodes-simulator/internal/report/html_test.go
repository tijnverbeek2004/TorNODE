package report

import (
	"strings"
	"testing"
	"time"

	"github.com/tijnverbeek2004/nodetester/pkg/types"
)

func sampleData() Data {
	base := time.Date(2026, 8, 2, 12, 0, 0, 0, time.UTC)
	return Data{
		ScenarioName: "demo.yaml",
		GeneratedAt:  base.Add(time.Minute),
		Duration:     90 * time.Second,
		Nodes: []types.NodeStatus{
			{Name: "node-1", ContainerID: "abc123", State: "running", RestartCount: 2},
		},
		Events: []types.EventRecord{
			{Timestamp: base.Add(10 * time.Second), Action: "stop", Target: "node-2", Success: true},
			{Timestamp: base.Add(20 * time.Second), Action: "latency", Target: "node-1",
				Success: false, Error: "tc not available"},
		},
		Assertions: []types.AssertionResult{
			{Timestamp: base.Add(15 * time.Second), Type: "state", Target: "node-2",
				Success: true, Message: "node-2 is exited"},
			{Timestamp: base.Add(25 * time.Second), Type: "exec", Target: "node-1",
				Success: false, Message: "output missing \"ok\""},
		},
		Stats: []types.StatsSnapshot{
			{Timestamp: base, Nodes: map[string]types.ContainerStats{
				"node-1": {CPUPercent: 1.5, MemUsage: 20 << 20},
			}},
			{Timestamp: base.Add(10 * time.Second), Nodes: map[string]types.ContainerStats{
				"node-1": {CPUPercent: 3.0, MemUsage: 30 << 20},
			}},
		},
	}
}

func TestRenderProducesSelfContainedHTML(t *testing.T) {
	page, err := render(sampleData())
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	html := string(page)

	if !strings.HasPrefix(html, "<!doctype html>") {
		t.Error("output should be a complete HTML document")
	}
	// The report has to open from file:// on a machine with no network.
	for _, forbidden := range []string{"src=\"http", "href=\"http", "cdn.", "fonts.googleapis"} {
		if strings.Contains(html, forbidden) {
			t.Errorf("report must not reference external resources, found %q", forbidden)
		}
	}
}

func TestRenderShowsSummaryCounts(t *testing.T) {
	page, _ := render(sampleData())
	html := string(page)

	if !strings.Contains(html, "1/2") {
		t.Error("summary should show 1 of 2 assertions passing")
	}
	if !strings.Contains(html, "demo.yaml") {
		t.Error("scenario name should appear")
	}
	if !strings.Contains(html, "abc123") {
		t.Error("node table should list the container id")
	}
}

func TestTimelineIsChronologicalAndMerged(t *testing.T) {
	// Events and assertions interleave: reading them in one ordered list is how
	// you reconstruct "we stopped node-2 and *then* that assertion failed".
	rows := buildTimeline(sampleData(), time.Date(2026, 8, 2, 12, 0, 0, 0, time.UTC))

	if len(rows) != 4 {
		t.Fatalf("got %d rows, want 4", len(rows))
	}
	want := []string{"0:10", "0:15", "0:20", "0:25"}
	for i, w := range want {
		if rows[i].At != w {
			t.Errorf("row %d at %s, want %s", i, rows[i].At, w)
		}
	}
	if rows[0].Kind != "event" || rows[1].Kind != "assertion" {
		t.Error("events and assertions should be interleaved by time, not grouped")
	}
	if rows[2].Status != "fail" || rows[2].Detail == "" {
		t.Errorf("failed event should carry its error: %+v", rows[2])
	}
}

func TestChartSeriesAreCappedAndSorted(t *testing.T) {
	// A ninth series would need a colour the validated palette does not have.
	d := sampleData()
	snap := types.StatsSnapshot{Timestamp: d.GeneratedAt, Nodes: map[string]types.ContainerStats{}}
	for _, n := range []string{"n01", "n02", "n03", "n04", "n05", "n06", "n07", "n08", "n09", "n10"} {
		snap.Nodes[n] = types.ContainerStats{CPUPercent: 1}
	}
	d.Stats = []types.StatsSnapshot{snap}

	page, err := render(d)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if strings.Contains(string(page), `"node":"n09"`) {
		t.Errorf("series should be capped at %d", maxChartSeries)
	}
	if !strings.Contains(string(page), `"node":"n01"`) {
		t.Error("the first series should be plotted")
	}
}

func TestRenderHandlesAnEmptyRun(t *testing.T) {
	page, err := render(Data{ScenarioName: "empty.yaml", GeneratedAt: time.Now()})
	if err != nil {
		t.Fatalf("render should tolerate a run with no data: %v", err)
	}
	if !strings.Contains(string(page), "No events or assertions") {
		t.Error("an empty run should say so rather than render a blank table")
	}
}

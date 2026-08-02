package engine

import (
	"time"

	"github.com/tijnverbeek2004/nodetester/pkg/types"
)

// Reporter receives everything a scenario run produces. The TUI and the CI
// runner are two implementations; nothing else about running a scenario differs
// between them.
//
// Implementations must tolerate being called from multiple goroutines: items
// scheduled at the same timestamp execute in parallel.
type Reporter interface {
	PhaseStart(name, info string)
	PhaseUpdate(name, info string)
	PhaseDone(name, info string)
	PhaseError(name string, err error)

	// TimelinePlanned is called once, before execution, with every item in
	// scheduled order. Indices in ItemStarted/ItemFinished refer to this slice.
	TimelinePlanned(items []PlannedItem)
	ItemStarted(index int)
	ItemFinished(index int, outcome Outcome)

	StatsUpdated(stats map[string]types.ContainerStats)
	Finished(result Result)
}

// PlannedItem describes one scheduled event or assertion.
type PlannedItem struct {
	At          time.Duration
	Action      string // chaos action name, or "assert:<type>"
	Target      string
	IsAssertion bool
	Conditional bool
}

// Status is how a timeline item ended.
type Status int

const (
	StatusOK Status = iota
	StatusFailed
	StatusSkipped
)

// Outcome is the result of executing one timeline item.
type Outcome struct {
	Status  Status
	Message string
}

// Result is the final state of a run.
type Result struct {
	Nodes      []types.NodeStatus
	Events     []types.EventRecord
	Assertions []types.AssertionResult
	Stats      []types.StatsSnapshot
	ReportPath string
	HTMLPath   string
	Err        error
}

// AssertionsPassed reports whether every assertion in the result succeeded.
func (r Result) AssertionsPassed() bool {
	for _, a := range r.Assertions {
		if !a.Success {
			return false
		}
	}
	return true
}

// PassedCount returns how many assertions succeeded, and how many there were.
func (r Result) PassedCount() (passed, total int) {
	for _, a := range r.Assertions {
		if a.Success {
			passed++
		}
	}
	return passed, len(r.Assertions)
}

// NopReporter ignores everything. Useful in tests.
type NopReporter struct{}

func (NopReporter) PhaseStart(string, string)                    {}
func (NopReporter) PhaseUpdate(string, string)                   {}
func (NopReporter) PhaseDone(string, string)                     {}
func (NopReporter) PhaseError(string, error)                     {}
func (NopReporter) TimelinePlanned([]PlannedItem)                {}
func (NopReporter) ItemStarted(int)                              {}
func (NopReporter) ItemFinished(int, Outcome)                    {}
func (NopReporter) StatsUpdated(map[string]types.ContainerStats) {}
func (NopReporter) Finished(Result)                              {}

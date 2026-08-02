// Package ci runs a scenario without a TUI: structured stdout, exit code driven
// by assertions. It is a Reporter over internal/engine — all the actual work of
// running a scenario lives there.
package ci

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"

	"github.com/tijnverbeek2004/nodetester/internal/docker"
	"github.com/tijnverbeek2004/nodetester/internal/engine"
	"github.com/tijnverbeek2004/nodetester/pkg/types"
)

// ErrAssertionsFailed is re-exported so existing callers keep working.
var ErrAssertionsFailed = engine.ErrAssertionsFailed

// Run executes the scenario in CI mode.
func Run(scenarioPath string, sc *types.Scenario, reportPath string, keep bool) error {
	// SIGTERM as well as SIGINT: CI runners terminate jobs with SIGTERM, and a
	// run that only handled Ctrl-C would leave containers behind on every
	// cancelled build.
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	dc, err := docker.New()
	if err != nil {
		return err
	}
	defer dc.Close()

	rep := &reporter{}
	err = engine.New(dc, rep, engine.Options{
		ReportPath:     reportPath,
		KeepContainers: keep,
	}).Run(ctx, sc)

	rep.printResults()
	return err
}

// reporter prints run progress as plain lines.
type reporter struct {
	mu      sync.Mutex
	planned []engine.PlannedItem
	result  engine.Result
	done    bool
}

func (r *reporter) PhaseStart(name, info string) {
	fmt.Printf("[%s] %s\n", tag(name), info)
}

func (r *reporter) PhaseUpdate(name, info string) {
	if info != "" {
		fmt.Printf("[%s]   %s\n", tag(name), info)
	}
}

func (r *reporter) PhaseDone(name, info string) {
	fmt.Printf("[%s] OK: %s\n", tag(name), info)
}

func (r *reporter) PhaseError(name string, err error) {
	fmt.Printf("[%s] FAILED: %s\n", tag(name), err)
}

func (r *reporter) TimelinePlanned(items []engine.PlannedItem) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.planned = items
}

func (r *reporter) ItemStarted(int) {}

func (r *reporter) ItemFinished(index int, outcome engine.Outcome) {
	r.mu.Lock()
	var item engine.PlannedItem
	if index < len(r.planned) {
		item = r.planned[index]
	}
	r.mu.Unlock()

	status := "OK"
	switch outcome.Status {
	case engine.StatusFailed:
		status = "FAIL"
	case engine.StatusSkipped:
		status = "SKIP"
	}
	fmt.Printf("  %s  %-14s %-20s %-5s %s\n",
		engine.FormatDuration(item.At), item.Action, item.Target, status, outcome.Message)
}

func (r *reporter) StatsUpdated(map[string]types.ContainerStats) {}

func (r *reporter) Finished(result engine.Result) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.result = result
	r.done = true
}

func (r *reporter) printResults() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.done {
		return
	}
	res := r.result

	fmt.Println()
	fmt.Println("=== RESULTS ===")
	fmt.Println()

	fmt.Printf("%-14s %-14s %-12s %s\n", "NODE", "CONTAINER", "STATE", "RESTARTS")
	fmt.Println(strings.Repeat("-", 50))
	for _, n := range res.Nodes {
		fmt.Printf("%-14s %-14s %-12s %d\n", n.Name, n.ContainerID, n.State, n.RestartCount)
	}

	if len(res.Events) > 0 {
		fmt.Println()
		fmt.Printf("%-14s %-20s %-8s %s\n", "ACTION", "TARGET", "RESULT", "ERROR")
		fmt.Println(strings.Repeat("-", 55))
		for _, e := range res.Events {
			outcome := "PASS"
			if !e.Success {
				outcome = "FAIL"
			}
			fmt.Printf("%-14s %-20s %-8s %s\n", e.Action, e.Target, outcome, e.Error)
		}
	}

	if len(res.Assertions) > 0 {
		fmt.Println()
		fmt.Printf("%-14s %-20s %-8s %s\n", "TYPE", "TARGET", "RESULT", "MESSAGE")
		fmt.Println(strings.Repeat("-", 55))
		for _, a := range res.Assertions {
			outcome := "FAIL"
			if a.Success {
				outcome = "PASS"
			}
			fmt.Printf("%-14s %-20s %-8s %s\n", a.Type, a.Target, outcome, a.Message)
		}
		passed, total := res.PassedCount()
		fmt.Printf("\nAssertions: %d/%d passed\n", passed, total)
	}

	if res.ReportPath != "" {
		fmt.Printf("\nReport: %s\n", res.ReportPath)
	}
}

// tag shortens a phase name into a stable lowercase log tag.
func tag(name string) string {
	return strings.ReplaceAll(strings.ToLower(name), " ", "-")
}

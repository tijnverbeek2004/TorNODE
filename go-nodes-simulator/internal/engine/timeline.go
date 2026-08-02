package engine

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tijnverbeek2004/nodetester/internal/assert"
	"github.com/tijnverbeek2004/nodetester/internal/chaos"
	"github.com/tijnverbeek2004/nodetester/internal/docker"
	"github.com/tijnverbeek2004/nodetester/internal/metrics"
	"github.com/tijnverbeek2004/nodetester/pkg/types"
)

var conditionPattern = regexp.MustCompile(`^(\S+)\.state\s*==\s*(\S+)$`)

// timelineItem is one scheduled unit of work: a chaos event or an assertion.
type timelineItem struct {
	at        time.Duration
	isAssert  bool
	eventIdx  int
	assertIdx int
	condition string
}

// expandEvents turns repeat/loop events into individual scheduled items.
func expandEvents(events []types.Event) []timelineItem {
	var items []timelineItem
	for i, e := range events {
		if e.Every.Duration <= 0 {
			items = append(items, timelineItem{at: e.At.Duration, eventIdx: i, condition: e.If})
			continue
		}
		at := e.At.Duration
		for count := 0; ; count++ {
			if e.Count > 0 && count >= e.Count {
				break
			}
			if e.Until.Duration > 0 && at > e.Until.Duration {
				break
			}
			items = append(items, timelineItem{at: at, eventIdx: i, condition: e.If})
			at += e.Every.Duration
		}
	}
	return items
}

// buildTimeline expands events, merges in assertions, and sorts by time.
func buildTimeline(sc *types.Scenario) []timelineItem {
	items := expandEvents(sc.Events)
	for i, a := range sc.Assertions {
		items = append(items, timelineItem{at: a.At.Duration, isAssert: true, assertIdx: i})
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].at < items[j].at })
	return items
}

func plannedItems(sc *types.Scenario, items []timelineItem) []PlannedItem {
	planned := make([]PlannedItem, len(items))
	for i, item := range items {
		if item.isAssert {
			a := sc.Assertions[item.assertIdx]
			planned[i] = PlannedItem{
				At:          item.at,
				Action:      "assert:" + a.Type,
				Target:      a.Target,
				IsAssertion: true,
			}
			continue
		}
		e := sc.Events[item.eventIdx]
		planned[i] = PlannedItem{
			At:          item.at,
			Action:      e.Action,
			Target:      e.Target,
			Conditional: item.condition != "",
		}
	}
	return planned
}

type timelineDeps struct {
	exec      *chaos.Executor
	checker   *assert.Checker
	collector *metrics.Collector
	dc        docker.API
	reporter  Reporter
}

// executeTimeline runs every scheduled item at its appointed time. Items sharing
// a timestamp run concurrently.
func executeTimeline(ctx context.Context, sc *types.Scenario, items []timelineItem, deps timelineDeps) error {
	start := time.Now()

	for i := 0; i < len(items); {
		groupStart := i
		groupAt := items[i].at
		for i < len(items) && items[i].at == groupAt {
			i++
		}
		group := items[groupStart:i]

		if wait := groupAt - time.Since(start); wait > 0 {
			select {
			case <-time.After(wait):
			case <-ctx.Done():
				return ctx.Err()
			}
		}

		if len(group) == 1 {
			runItem(ctx, sc, group[0], groupStart, deps)
			continue
		}

		var wg sync.WaitGroup
		for offset, item := range group {
			wg.Add(1)
			go func(item timelineItem, index int) {
				defer wg.Done()
				runItem(ctx, sc, item, index, deps)
			}(item, groupStart+offset)
		}
		wg.Wait()
	}

	return nil
}

func runItem(ctx context.Context, sc *types.Scenario, item timelineItem, index int, deps timelineDeps) {
	deps.reporter.ItemStarted(index)

	if item.isAssert {
		a := sc.Assertions[item.assertIdx]
		result := deps.checker.Check(ctx, a)
		deps.collector.RecordAssertion(result)
		status := StatusFailed
		if result.Success {
			status = StatusOK
		}
		deps.reporter.ItemFinished(index, Outcome{Status: status, Message: result.Message})
		return
	}

	event := sc.Events[item.eventIdx]

	if item.condition != "" {
		met, err := evaluateCondition(ctx, item.condition, deps.dc)
		if err != nil {
			deps.reporter.ItemFinished(index, Outcome{
				Status:  StatusFailed,
				Message: fmt.Sprintf("condition error: %s", err),
			})
			return
		}
		if !met {
			deps.collector.RecordEvent(event.Action, event.Target, nil)
			deps.reporter.ItemFinished(index, Outcome{
				Status:  StatusSkipped,
				Message: "condition not met",
			})
			return
		}
	}

	err := deps.exec.Run(ctx, event.Action, event.Target, event.Params)
	deps.collector.RecordEvent(event.Action, event.Target, err)
	if err != nil {
		deps.reporter.ItemFinished(index, Outcome{Status: StatusFailed, Message: err.Error()})
		return
	}
	deps.reporter.ItemFinished(index, Outcome{Status: StatusOK})
}

// evaluateCondition checks a simple condition like "node-1.state == exited".
func evaluateCondition(ctx context.Context, condition string, dc docker.API) (bool, error) {
	match := conditionPattern.FindStringSubmatch(strings.TrimSpace(condition))
	if match == nil {
		return false, fmt.Errorf(
			"unsupported condition syntax: %q (use: node-X.state == running|exited)", condition)
	}
	nodeName, expectedState := match[1], match[2]

	nodes, err := dc.ListNodes(ctx)
	if err != nil {
		return false, fmt.Errorf("listing nodes: %w", err)
	}
	for _, n := range nodes {
		if n.Name == nodeName {
			return n.State == expectedState, nil
		}
	}
	return false, fmt.Errorf("node %q not found", nodeName)
}

// FormatDuration renders an elapsed offset as m:ss for display.
func FormatDuration(d time.Duration) string {
	return fmt.Sprintf("%d:%02d", int(d.Minutes()), int(d.Seconds())%60)
}

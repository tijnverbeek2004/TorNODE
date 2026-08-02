package engine

import (
	"context"
	"testing"
	"time"

	"github.com/tijnverbeek2004/nodetester/internal/docker"
	"github.com/tijnverbeek2004/nodetester/pkg/types"
)

func dur(s string) types.Duration {
	d, err := time.ParseDuration(s)
	if err != nil {
		panic(err)
	}
	return types.Duration{Duration: d}
}

func offsets(items []timelineItem) []time.Duration {
	out := make([]time.Duration, len(items))
	for i, item := range items {
		out[i] = item.at
	}
	return out
}

func TestExpandEventsWithoutRepeat(t *testing.T) {
	items := expandEvents([]types.Event{
		{At: dur("5s"), Action: "stop", Target: "node-1"},
		{At: dur("10s"), Action: "restart", Target: "node-1"},
	})
	want := []time.Duration{5 * time.Second, 10 * time.Second}
	if got := offsets(items); !equalDurations(got, want) {
		t.Errorf("offsets = %v, want %v", got, want)
	}
}

func TestExpandEventsWithCount(t *testing.T) {
	items := expandEvents([]types.Event{
		{At: dur("5s"), Every: dur("5s"), Count: 3, Action: "latency", Target: "node-1"},
	})
	want := []time.Duration{5 * time.Second, 10 * time.Second, 15 * time.Second}
	if got := offsets(items); !equalDurations(got, want) {
		t.Errorf("offsets = %v, want %v", got, want)
	}
}

func TestExpandEventsWithUntil(t *testing.T) {
	items := expandEvents([]types.Event{
		{At: dur("30s"), Every: dur("10s"), Until: dur("50s"), Action: "stress", Target: "node-1"},
	})
	want := []time.Duration{30 * time.Second, 40 * time.Second, 50 * time.Second}
	if got := offsets(items); !equalDurations(got, want) {
		t.Errorf("offsets = %v, want %v", got, want)
	}
}

func TestExpandEventsCountWinsOverUntil(t *testing.T) {
	// Both set: whichever limit is hit first should stop expansion.
	items := expandEvents([]types.Event{
		{At: dur("1s"), Every: dur("1s"), Count: 2, Until: dur("10s"), Action: "stop", Target: "n"},
	})
	if len(items) != 2 {
		t.Errorf("got %d items, want 2", len(items))
	}
}

func TestBuildTimelineInterleavesAssertionsInTimeOrder(t *testing.T) {
	sc := &types.Scenario{
		Events: []types.Event{
			{At: dur("10s"), Action: "stop", Target: "node-2"},
			{At: dur("5s"), Action: "latency", Target: "node-1"},
		},
		Assertions: []types.Assertion{
			{At: dur("7s"), Type: "state", Target: "node-1", Expect: "running"},
		},
	}

	items := buildTimeline(sc)
	want := []time.Duration{5 * time.Second, 7 * time.Second, 10 * time.Second}
	if got := offsets(items); !equalDurations(got, want) {
		t.Fatalf("offsets = %v, want %v", got, want)
	}
	if !items[1].isAssert {
		t.Error("the 7s item should be the assertion")
	}
}

func TestBuildTimelineIsStableForSameTimestamp(t *testing.T) {
	sc := &types.Scenario{Events: []types.Event{
		{At: dur("10s"), Action: "stop", Target: "a"},
		{At: dur("10s"), Action: "loss", Target: "b"},
	}}
	items := buildTimeline(sc)
	if items[0].eventIdx != 0 || items[1].eventIdx != 1 {
		t.Error("equal timestamps must preserve declaration order")
	}
}

func TestPlannedItemsDescribeEventsAndAssertions(t *testing.T) {
	sc := &types.Scenario{
		Events: []types.Event{
			{At: dur("5s"), Action: "stop", Target: "node-1", If: "node-1.state == running"},
		},
		Assertions: []types.Assertion{
			{At: dur("8s"), Type: "state", Target: "node-*", Expect: "running"},
		},
	}
	planned := plannedItems(sc, buildTimeline(sc))

	if planned[0].Action != "stop" || !planned[0].Conditional {
		t.Errorf("event planned incorrectly: %+v", planned[0])
	}
	if planned[1].Action != "assert:state" || !planned[1].IsAssertion {
		t.Errorf("assertion planned incorrectly: %+v", planned[1])
	}
}

// --- conditions --------------------------------------------------------------

func TestEvaluateCondition(t *testing.T) {
	fake := docker.NewFake("node-1", "node-2")
	fake.SetState("node-2", "exited")
	ctx := context.Background()

	tests := []struct {
		condition string
		want      bool
	}{
		{"node-1.state == running", true},
		{"node-1.state == exited", false},
		{"node-2.state == exited", true},
		{"  node-2.state==exited  ", true}, // whitespace tolerance
	}
	for _, tc := range tests {
		got, err := evaluateCondition(ctx, tc.condition, fake)
		if err != nil {
			t.Errorf("%q: unexpected error %v", tc.condition, err)
			continue
		}
		if got != tc.want {
			t.Errorf("%q = %v, want %v", tc.condition, got, tc.want)
		}
	}
}

func TestEvaluateConditionErrors(t *testing.T) {
	fake := docker.NewFake("node-1")
	ctx := context.Background()

	if _, err := evaluateCondition(ctx, "node-1.health == green", fake); err == nil {
		t.Error("unsupported condition syntax should error")
	}
	if _, err := evaluateCondition(ctx, "node-9.state == running", fake); err == nil {
		t.Error("unknown node should error")
	}
}

// --- formatting ----------------------------------------------------------------

func TestFormatDuration(t *testing.T) {
	tests := map[time.Duration]string{
		0:                                     "0:00",
		5 * time.Second:                       "0:05",
		65 * time.Second:                      "1:05",
		10 * time.Minute:                      "10:00",
		90*time.Second + 500*time.Millisecond: "1:30",
	}
	for d, want := range tests {
		if got := FormatDuration(d); got != want {
			t.Errorf("FormatDuration(%v) = %q, want %q", d, got, want)
		}
	}
}

// --- results -------------------------------------------------------------------

func TestResultAssertionAccounting(t *testing.T) {
	res := Result{Assertions: []types.AssertionResult{
		{Success: true}, {Success: false}, {Success: true},
	}}
	passed, total := res.PassedCount()
	if passed != 2 || total != 3 {
		t.Errorf("PassedCount = %d/%d, want 2/3", passed, total)
	}
	if res.AssertionsPassed() {
		t.Error("AssertionsPassed should be false when one failed")
	}

	allGood := Result{Assertions: []types.AssertionResult{{Success: true}}}
	if !allGood.AssertionsPassed() {
		t.Error("AssertionsPassed should be true when all succeeded")
	}

	// No assertions at all is a pass, not a failure.
	if !(Result{}).AssertionsPassed() {
		t.Error("a run with no assertions should not be treated as failed")
	}
}

func equalDurations(a, b []time.Duration) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

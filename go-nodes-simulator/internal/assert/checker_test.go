package assert

import (
	"errors"
	"strings"
	"testing"

	"context"

	"github.com/tijnverbeek2004/nodetester/internal/docker"
	"github.com/tijnverbeek2004/nodetester/pkg/types"
)

func check(t *testing.T, fake *docker.Fake, a types.Assertion) types.AssertionResult {
	t.Helper()
	return NewChecker(fake, "nodetester-net").Check(context.Background(), a)
}

// --- state assertions ------------------------------------------------------------

func TestStateAssertionPasses(t *testing.T) {
	fake := docker.NewFake("node-1")
	res := check(t, fake, types.Assertion{Type: "state", Target: "node-1", Expect: "running"})
	if !res.Success {
		t.Errorf("expected pass, got %q", res.Message)
	}
}

func TestStateAssertionFailsWithAUsefulMessage(t *testing.T) {
	fake := docker.NewFake("node-1")
	fake.SetState("node-1", "exited")

	res := check(t, fake, types.Assertion{Type: "state", Target: "node-1", Expect: "running"})
	if res.Success {
		t.Fatal("expected failure")
	}
	for _, want := range []string{"node-1", "exited", "running"} {
		if !strings.Contains(res.Message, want) {
			t.Errorf("message %q should mention %q", res.Message, want)
		}
	}
}

func TestStateAssertionAcrossAGlob(t *testing.T) {
	fake := docker.NewFake("node-1", "node-2", "node-3")
	res := check(t, fake, types.Assertion{Type: "state", Target: "node-*", Expect: "running"})
	if !res.Success {
		t.Fatalf("expected pass, got %q", res.Message)
	}

	fake.SetState("node-2", "exited")
	res = check(t, fake, types.Assertion{Type: "state", Target: "node-*", Expect: "running"})
	if res.Success {
		t.Error("one exited node should fail the glob assertion")
	}
	if !strings.Contains(res.Message, "node-2") {
		t.Errorf("message should name the offending node, got %q", res.Message)
	}
}

func TestStateAssertionOnMissingContainer(t *testing.T) {
	fake := docker.NewFake("node-1")
	res := check(t, fake, types.Assertion{Type: "state", Target: "node-9", Expect: "running"})
	if res.Success {
		t.Error("an assertion on a nonexistent container must fail")
	}
}

func TestGlobMatchingNothingFails(t *testing.T) {
	fake := docker.NewFake("node-1")
	res := check(t, fake, types.Assertion{Type: "state", Target: "worker-*", Expect: "running"})
	if res.Success {
		t.Error("a glob matching no containers should fail, not vacuously pass")
	}
}

// --- exec assertions -------------------------------------------------------------

func TestExecAssertionSuccess(t *testing.T) {
	fake := docker.NewFake("node-1")
	fake.ExecResults["sh -c echo hello"] = docker.FakeExecResult{Output: "hello\n"}

	res := check(t, fake, types.Assertion{Type: "exec", Target: "node-1", Command: "echo hello"})
	if !res.Success {
		t.Errorf("expected pass, got %q", res.Message)
	}
}

func TestExecAssertionContains(t *testing.T) {
	fake := docker.NewFake("node-1")
	fake.ExecResults["sh -c cat /status"] = docker.FakeExecResult{Output: "height=42 healthy\n"}

	res := check(t, fake, types.Assertion{
		Type: "exec", Target: "node-1", Command: "cat /status", Contains: "healthy",
	})
	if !res.Success {
		t.Errorf("expected pass, got %q", res.Message)
	}

	res = check(t, fake, types.Assertion{
		Type: "exec", Target: "node-1", Command: "cat /status", Contains: "syncing",
	})
	if res.Success {
		t.Error("expected failure when the output lacks the string")
	}
}

func TestExecAssertionExpectingFailure(t *testing.T) {
	fake := docker.NewFake("node-1")
	fake.ExecResults["sh -c nslookup example.com"] = docker.FakeExecResult{
		Err: errors.New("exit code 1"),
	}

	res := check(t, fake, types.Assertion{
		Type: "exec", Target: "node-1", Command: "nslookup example.com", Expect: "failure",
	})
	if !res.Success {
		t.Errorf("expected pass when the command failed as predicted, got %q", res.Message)
	}
}

func TestExecAssertionExpectingFailureButSucceeding(t *testing.T) {
	fake := docker.NewFake("node-1")
	res := check(t, fake, types.Assertion{
		Type: "exec", Target: "node-1", Command: "true", Expect: "failure",
	})
	if res.Success {
		t.Error("a command that succeeded should fail an expect:failure assertion")
	}
}

func TestExpectFailureCombinedWithContains(t *testing.T) {
	// Regression: docker.Exec discarded stdout whenever the exit code was
	// non-zero, so the Contains check always ran against an empty string and
	// this combination could never pass — despite "what did the failing command
	// print?" being the most interesting question during a chaos run.
	fake := docker.NewFake("node-1")
	fake.ExecResults["sh -c my-node status"] = docker.FakeExecResult{
		Output: "error: consensus stalled at height 42",
		Err:    errors.New("exit code 1"),
	}

	res := check(t, fake, types.Assertion{
		Type:     "exec",
		Target:   "node-1",
		Command:  "my-node status",
		Expect:   "failure",
		Contains: "consensus stalled",
	})
	if !res.Success {
		t.Errorf("expect:failure + contains should be satisfiable, got %q", res.Message)
	}
}

func TestUnknownAssertionType(t *testing.T) {
	fake := docker.NewFake("node-1")
	res := check(t, fake, types.Assertion{Type: "telepathy", Target: "node-1"})
	if res.Success || !strings.Contains(res.Message, "unknown assertion type") {
		t.Errorf("got %+v, want an unknown-type failure", res)
	}
}

func TestResultCarriesTypeAndTarget(t *testing.T) {
	fake := docker.NewFake("node-1")
	res := check(t, fake, types.Assertion{Type: "state", Target: "node-1", Expect: "running"})
	if res.Type != "state" || res.Target != "node-1" {
		t.Errorf("result should echo type/target, got %+v", res)
	}
	if res.Timestamp.IsZero() {
		t.Error("result should be timestamped")
	}
}

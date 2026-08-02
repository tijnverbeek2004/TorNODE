package chaos

import (
	"context"
	"strings"
	"testing"

	"github.com/tijnverbeek2004/nodetester/internal/docker"
)

func newExec(names ...string) (*Executor, *docker.Fake) {
	fake := docker.NewFake(names...)
	return NewExecutor(fake, "nodetester-net"), fake
}

// --- target resolution --------------------------------------------------------

func TestResolveExactTarget(t *testing.T) {
	e, _ := newExec("node-1", "node-2")
	got, err := e.resolveTargets(context.Background(), "node-2")
	if err != nil {
		t.Fatalf("resolveTargets: %v", err)
	}
	if len(got) != 1 || got[0] != "node-2" {
		t.Errorf("got %v, want [node-2]", got)
	}
}

func TestResolveCommaList(t *testing.T) {
	e, _ := newExec("node-1", "node-2", "node-3")
	got, _ := e.resolveTargets(context.Background(), "node-1, node-3")
	if len(got) != 2 || got[0] != "node-1" || got[1] != "node-3" {
		t.Errorf("got %v, want [node-1 node-3]", got)
	}
}

func TestResolveGlob(t *testing.T) {
	e, _ := newExec("node-1", "node-2", "other")
	got, _ := e.resolveTargets(context.Background(), "node-*")
	if len(got) != 2 {
		t.Fatalf("got %v, want 2 matches", got)
	}
	for _, name := range got {
		if !strings.HasPrefix(name, "node-") {
			t.Errorf("glob matched %q, which is not node-*", name)
		}
	}
}

func TestResolveRandomPicksOnlyRunningNodes(t *testing.T) {
	e, fake := newExec("node-1", "node-2", "node-3")
	fake.SetState("node-2", "exited")
	fake.SetState("node-3", "exited")

	for i := 0; i < 20; i++ {
		got, err := e.resolveTargets(context.Background(), "random(2)")
		if err != nil {
			t.Fatalf("resolveTargets: %v", err)
		}
		// Only one node is running, so random(2) must clamp to it.
		if len(got) != 1 || got[0] != "node-1" {
			t.Fatalf("got %v, want [node-1]", got)
		}
	}
}

func TestResolveRandomFailsWhenNothingIsRunning(t *testing.T) {
	e, fake := newExec("node-1")
	fake.SetState("node-1", "exited")
	if _, err := e.resolveTargets(context.Background(), "random(1)"); err == nil {
		t.Error("random() with no running nodes should error")
	}
}

// --- actions --------------------------------------------------------------------

func TestStopAndRestartChangeState(t *testing.T) {
	e, fake := newExec("node-1")
	ctx := context.Background()

	if err := e.Run(ctx, "stop", "node-1", nil); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if fake.Nodes["node-1"].State != "exited" {
		t.Errorf("state = %q, want exited", fake.Nodes["node-1"].State)
	}

	if err := e.Run(ctx, "restart", "node-1", nil); err != nil {
		t.Fatalf("restart: %v", err)
	}
	if fake.Nodes["node-1"].State != "running" {
		t.Errorf("state = %q, want running", fake.Nodes["node-1"].State)
	}
}

func TestRestartsAreCounted(t *testing.T) {
	e, _ := newExec("node-1", "node-2")
	ctx := context.Background()

	_ = e.Run(ctx, "restart", "node-1", nil)
	_ = e.Run(ctx, "restart", "node-1", nil)
	_ = e.Run(ctx, "restart", "node-2", nil)

	counts := e.RestartCounts()
	if counts["node-1"] != 2 {
		t.Errorf("node-1 = %d, want 2", counts["node-1"])
	}
	if counts["node-2"] != 1 {
		t.Errorf("node-2 = %d, want 1", counts["node-2"])
	}
}

func TestRestartCountsCoverGlobTargets(t *testing.T) {
	e, _ := newExec("node-1", "node-2")
	_ = e.Run(context.Background(), "restart", "node-*", nil)

	counts := e.RestartCounts()
	if counts["node-1"] != 1 || counts["node-2"] != 1 {
		t.Errorf("counts = %v, want each node at 1", counts)
	}
}

func TestUnknownTargetErrors(t *testing.T) {
	e, _ := newExec("node-1")
	if err := e.Run(context.Background(), "stop", "node-*x*", nil); err == nil {
		t.Error("a target matching nothing should error")
	}
}

func TestUnknownActionErrors(t *testing.T) {
	e, _ := newExec("node-1")
	err := e.Run(context.Background(), "teleport", "node-1", nil)
	if err == nil || !strings.Contains(err.Error(), "not yet implemented") {
		t.Errorf("got %v, want a not-implemented error", err)
	}
}

// --- parameter validation --------------------------------------------------------

func TestLatencyRequiresValidMs(t *testing.T) {
	e, _ := newExec("node-1")
	ctx := context.Background()

	for _, params := range []map[string]string{
		nil,
		{"ms": "not-a-number"},
		{"ms": "0"},
		{"ms": "-5"},
	} {
		if err := e.Run(ctx, "latency", "node-1", params); err == nil {
			t.Errorf("latency with params %v should error", params)
		}
	}
}

func TestPercentActionsRejectOutOfRange(t *testing.T) {
	e, _ := newExec("node-1")
	ctx := context.Background()

	for _, action := range []string{"loss", "corrupt", "reorder", "duplicate"} {
		for _, pct := range []string{"0", "-1", "101", "abc"} {
			if err := e.Run(ctx, action, "node-1", map[string]string{"percent": pct}); err == nil {
				t.Errorf("%s with percent=%q should error", action, pct)
			}
		}
	}
}

func TestLatencyBuildsTheExpectedTcCommand(t *testing.T) {
	e, fake := newExec("node-1")
	if err := e.Run(context.Background(), "latency", "node-1",
		map[string]string{"ms": "200", "jitter": "50"}); err != nil {
		t.Fatalf("latency: %v", err)
	}

	var found bool
	for _, cmd := range fake.ExecCommands() {
		if strings.Contains(cmd, "netem delay 200ms 50ms") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected a netem delay command with jitter, got:\n%s",
			strings.Join(fake.ExecCommands(), "\n"))
	}
}

func TestBandwidthRequiresRate(t *testing.T) {
	e, _ := newExec("node-1")
	if err := e.Run(context.Background(), "bandwidth", "node-1", nil); err == nil {
		t.Error("bandwidth without a rate should error")
	}
}

func TestPartitionRequiresFrom(t *testing.T) {
	e, _ := newExec("node-1", "node-2")
	if err := e.Run(context.Background(), "partition", "node-1", nil); err == nil {
		t.Error("partition without 'from' should error")
	}
}

func TestPartitionBlocksBothDirections(t *testing.T) {
	e, fake := newExec("node-1", "node-2")
	err := e.Run(context.Background(), "partition", "node-1", map[string]string{"from": "node-2"})
	if err != nil {
		t.Fatalf("partition: %v", err)
	}

	cmds := strings.Join(fake.ExecCommands(), "\n")
	ip1, ip2 := fake.IPs["node-1"], fake.IPs["node-2"]
	if !strings.Contains(cmds, ip2) {
		t.Errorf("node-1 should have a rule blocking %s", ip2)
	}
	if !strings.Contains(cmds, ip1) {
		t.Errorf("node-2 should have a rule blocking %s", ip1)
	}
}

func TestStressRequiresAStressor(t *testing.T) {
	e, _ := newExec("node-1")
	if err := e.Run(context.Background(), "stress", "node-1",
		map[string]string{"duration": "5s"}); err == nil {
		t.Error("stress with no cpu/vm/io/hdd should error")
	}
}

// --- netem composition -----------------------------------------------------------

func lastNetemCommand(fake *docker.Fake) string {
	cmds := fake.ExecCommands()
	for i := len(cmds) - 1; i >= 0; i-- {
		if strings.Contains(cmds[i], "netem") {
			return cmds[i]
		}
	}
	return ""
}

func TestImpairmentsCompose(t *testing.T) {
	// Regression: `tc qdisc change ... netem <args>` replaces the whole netem
	// config, so latency-then-loss used to silently drop the latency.
	e, fake := newExec("node-1")
	ctx := context.Background()

	if err := e.Run(ctx, "latency", "node-1", map[string]string{"ms": "200"}); err != nil {
		t.Fatalf("latency: %v", err)
	}
	if err := e.Run(ctx, "loss", "node-1", map[string]string{"percent": "10"}); err != nil {
		t.Fatalf("loss: %v", err)
	}

	final := lastNetemCommand(fake)
	if !strings.Contains(final, "delay 200ms") {
		t.Errorf("latency was lost when loss was applied; final netem: %q", final)
	}
	if !strings.Contains(final, "loss 10.0%") {
		t.Errorf("loss missing from final netem: %q", final)
	}
}

func TestThreeImpairmentsAllSurvive(t *testing.T) {
	e, fake := newExec("node-1")
	ctx := context.Background()

	_ = e.Run(ctx, "latency", "node-1", map[string]string{"ms": "50"})
	_ = e.Run(ctx, "loss", "node-1", map[string]string{"percent": "5"})
	_ = e.Run(ctx, "duplicate", "node-1", map[string]string{"percent": "2"})

	final := lastNetemCommand(fake)
	for _, want := range []string{"delay 50ms", "loss 5.0%", "duplicate 2.0%"} {
		if !strings.Contains(final, want) {
			t.Errorf("final netem %q is missing %q", final, want)
		}
	}
}

func TestImpairmentsAreTrackedPerNode(t *testing.T) {
	e, fake := newExec("node-1", "node-2")
	ctx := context.Background()

	_ = e.Run(ctx, "latency", "node-1", map[string]string{"ms": "100"})
	_ = e.Run(ctx, "loss", "node-2", map[string]string{"percent": "20"})

	// node-2's command must not inherit node-1's delay.
	var node2Cmd string
	for _, entry := range fake.ExecLog {
		if entry.Container == "node-2" && strings.Contains(strings.Join(entry.Cmd, " "), "netem") {
			node2Cmd = strings.Join(entry.Cmd, " ")
		}
	}
	if strings.Contains(node2Cmd, "delay") {
		t.Errorf("node-2 picked up node-1's delay: %q", node2Cmd)
	}
	if !strings.Contains(node2Cmd, "loss 20.0%") {
		t.Errorf("node-2 netem = %q, want loss 20.0%%", node2Cmd)
	}
}

func TestReorderAddsAnImplicitDelay(t *testing.T) {
	e, fake := newExec("node-1")
	_ = e.Run(context.Background(), "reorder", "node-1", map[string]string{"percent": "25"})

	final := lastNetemCommand(fake)
	if !strings.Contains(final, "delay") || !strings.Contains(final, "reorder 25.0%") {
		t.Errorf("reorder needs a base delay to be observable; got %q", final)
	}
}

// --- heal ------------------------------------------------------------------------

func TestHealRemovesTcAndIptables(t *testing.T) {
	// Regression: heal only flushed iptables, so injected latency/loss could
	// never be undone — recovery scenarios were impossible to express.
	e, fake := newExec("node-1")
	ctx := context.Background()

	_ = e.Run(ctx, "latency", "node-1", map[string]string{"ms": "300"})
	if err := e.Run(ctx, "heal", "node-1", nil); err != nil {
		t.Fatalf("heal: %v", err)
	}

	cmds := strings.Join(fake.ExecCommands(), "\n")
	if !strings.Contains(cmds, "tc qdisc del dev eth0 root") {
		t.Error("heal should delete the tc qdisc")
	}
	if !strings.Contains(cmds, "iptables -F NODETESTER") {
		t.Error("heal should flush the iptables chain")
	}
}

func TestHealClearsRememberedStateSoLaterImpairmentsStartFresh(t *testing.T) {
	e, fake := newExec("node-1")
	ctx := context.Background()

	_ = e.Run(ctx, "latency", "node-1", map[string]string{"ms": "300"})
	_ = e.Run(ctx, "heal", "node-1", nil)
	_ = e.Run(ctx, "loss", "node-1", map[string]string{"percent": "5"})

	final := lastNetemCommand(fake)
	if strings.Contains(final, "delay") {
		t.Errorf("healed latency came back on the next impairment: %q", final)
	}
}

func TestBandwidthDiscardsNetemState(t *testing.T) {
	// tbf and netem cannot share a root qdisc, so a bandwidth cap necessarily
	// replaces the impairments. The remembered state must reflect that.
	e, fake := newExec("node-1")
	ctx := context.Background()

	_ = e.Run(ctx, "latency", "node-1", map[string]string{"ms": "100"})
	_ = e.Run(ctx, "bandwidth", "node-1", map[string]string{"rate": "1mbit"})
	_ = e.Run(ctx, "loss", "node-1", map[string]string{"percent": "5"})

	final := lastNetemCommand(fake)
	if strings.Contains(final, "delay") {
		t.Errorf("latency should not survive a bandwidth cap: %q", final)
	}
}

// --- package installation ----------------------------------------------------------

func TestInstallIsSkippedWhenToolIsPresent(t *testing.T) {
	// The old one-liner's operator precedence meant the install ran even when
	// `which` succeeded. The script must now short-circuit on the first check.
	e, fake := newExec("node-1")
	_ = e.Run(context.Background(), "latency", "node-1", map[string]string{"ms": "10"})

	var install string
	for _, cmd := range fake.ExecCommands() {
		if strings.Contains(cmd, "iproute2") {
			install = cmd
		}
	}
	if install == "" {
		t.Fatal("expected an iproute2 install guard command")
	}
	if !strings.HasPrefix(install, "sh -c if command -v tc") {
		t.Errorf("install should check for tc before doing anything: %q", install)
	}
	if !strings.Contains(install, "then exit 0; fi") {
		t.Errorf("install should exit early when tc exists: %q", install)
	}
}

// --- shell quoting -------------------------------------------------------------------

func TestShellQuoteEscapesSingleQuotes(t *testing.T) {
	tests := map[string]string{
		"plain":       `'plain'`,
		"it's":        `'it'\''s'`,
		"a b":         `'a b'`,
		"$(rm -rf /)": `'$(rm -rf /)'`,
	}
	for in, want := range tests {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %q, want %q", in, got, want)
		}
	}
}

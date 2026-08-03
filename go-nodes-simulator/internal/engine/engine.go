// Package engine runs a scenario. It is the single implementation of the run
// loop; the TUI and the CI runner differ only in how they report what it does.
//
// Previously ui/run.go and ci/runner.go each carried their own copy of the
// timeline expansion, condition evaluation, binary injection, and cleanup —
// about 200 near-identical lines. They had already drifted apart: CI mode was
// missing a binary-exists check the TUI had, and the TUI exited 0 on a failing
// assertion while CI exited 1. Both classes of bug disappear when there is one
// copy.
package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tijnverbeek2004/nodetester/internal/assert"
	"github.com/tijnverbeek2004/nodetester/internal/chaos"
	"github.com/tijnverbeek2004/nodetester/internal/devnet"
	"github.com/tijnverbeek2004/nodetester/internal/docker"
	"github.com/tijnverbeek2004/nodetester/internal/metrics"
	"github.com/tijnverbeek2004/nodetester/internal/report"
	"github.com/tijnverbeek2004/nodetester/pkg/types"
)

// ErrAssertionsFailed is returned when the scenario ran but one or more
// assertions did not hold. Both run modes return it, so `nodetester run` and
// `nodetester run --ci` agree on the exit code.
var ErrAssertionsFailed = errors.New("assertions failed")

// DefaultNetworkName is used when the scenario does not name one.
const DefaultNetworkName = "nodetester-net"

// Options configures a run.
type Options struct {
	ReportPath string
	// KeepContainers leaves containers and the network in place after the run
	// so a failure can be inspected.
	KeepContainers bool
	// HTMLPath, when set, also writes a self-contained HTML report.
	HTMLPath string
	// ScenarioName labels the report. Usually the scenario file's name.
	ScenarioName string
	// Timeout aborts the run if it exceeds this duration. Zero means no limit.
	// Without it, a devnet that never reaches a healthy state — or a chaos action
	// wedged on an unresponsive container — hangs a CI job indefinitely.
	Timeout time.Duration
}

// Engine runs one scenario.
type Engine struct {
	docker   docker.API
	reporter Reporter
	opts     Options
}

// New creates an engine. The caller owns closing the Docker client.
func New(dc docker.API, reporter Reporter, opts Options) *Engine {
	if reporter == nil {
		reporter = NopReporter{}
	}
	return &Engine{docker: dc, reporter: reporter, opts: opts}
}

// Run executes the scenario end to end and reports through the Reporter.
//
// It always calls Finished exactly once. The returned error mirrors
// Result.Err, so callers can either watch the reporter or the return value.
func (e *Engine) Run(ctx context.Context, sc *types.Scenario) error {
	if e.opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, e.opts.Timeout)
		defer cancel()
	}

	networkName := DefaultNetworkName
	if sc.Nodes.Network != "" {
		networkName = sc.Nodes.Network
	}

	// Teardown must survive interruption. `ctx` is cancelled the moment the user
	// hits Ctrl-C, which is exactly when cleanup matters most — running it on
	// the cancelled context left every container and the network behind, and the
	// old code did not even reach the cleanup call because it returned early.
	defer func() {
		if e.opts.KeepContainers {
			return
		}
		teardown, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		e.cleanup(teardown, networkName)
	}()

	result, err := e.run(ctx, sc, networkName)
	result.Err = err
	e.reporter.Finished(result)
	return err
}

func (e *Engine) run(ctx context.Context, sc *types.Scenario, networkName string) (Result, error) {
	var result Result
	started := time.Now()

	// Clear leftovers from a previous run before starting.
	e.cleanup(ctx, networkName)

	imageName := sc.Nodes.Image
	if imageName == "" {
		imageName = devnet.DefaultImageForPreset(sc.Nodes.Preset)
		sc.Nodes.Image = imageName
	}

	e.reporter.PhaseStart("Pull image", imageName)
	if e.docker.ImageExists(ctx, imageName) {
		// Already local. Skipping matters for images that are built rather than
		// pulled — the tornode preset uses one — and lets cached runs work offline.
		e.reporter.PhaseDone("Pull image", imageName+" (local)")
	} else {
		if err := e.docker.PullImage(ctx, imageName, io.Discard); err != nil {
			e.reporter.PhaseError("Pull image", err)
			return result, err
		}
		e.reporter.PhaseDone("Pull image", imageName)
	}

	e.reporter.PhaseStart("Create network", networkName)
	if _, err := e.docker.CreateNetwork(ctx, networkName); err != nil {
		err = fmt.Errorf("creating network: %w", err)
		e.reporter.PhaseError("Create network", err)
		return result, err
	}
	e.reporter.PhaseDone("Create network", networkName)

	// Decide NET_ADMIN once, from what the scenario actually does. An explicit
	// nodes.net_admin still wins; NeedsNetAdmin honours it.
	netAdmin := sc.NeedsNetAdmin()
	sc.Nodes.NetAdmin = &netAdmin

	e.reporter.PhaseStart("Spin up nodes", fmt.Sprintf("0/%d", sc.Nodes.Count))
	nodeNames := make([]string, sc.Nodes.Count)
	for i := 1; i <= sc.Nodes.Count; i++ {
		name := fmt.Sprintf("node-%d", i)
		nodeNames[i-1] = name
		e.reporter.PhaseUpdate("Spin up nodes", fmt.Sprintf("%d/%d  %s", i, sc.Nodes.Count, name))
		if _, err := e.docker.CreateNode(ctx, name, networkName, sc.Nodes); err != nil {
			err = fmt.Errorf("creating %s: %w", name, err)
			e.reporter.PhaseError("Spin up nodes", err)
			return result, err
		}
	}
	e.reporter.PhaseDone("Spin up nodes", fmt.Sprintf("%d containers", sc.Nodes.Count))

	if sc.Nodes.Preset != "" {
		phase := sc.Nodes.Preset + " devnet"
		e.reporter.PhaseStart(phase, "initializing...")
		statusFn := func(msg string) { e.reporter.PhaseUpdate(phase, msg) }

		if err := devnet.SetupPreset(ctx, sc, e.docker, networkName, nodeNames, statusFn); err != nil {
			err = fmt.Errorf("%s devnet setup: %w", sc.Nodes.Preset, err)
			e.reporter.PhaseError(phase, err)
			return result, err
		}
		e.reporter.PhaseUpdate(phase, "waiting for blocks...")
		if err := devnet.WaitForBlocks(ctx, sc.Nodes.Preset, e.docker, networkName, nodeNames, sc); err != nil {
			err = fmt.Errorf("%s devnet: %w", sc.Nodes.Preset, err)
			e.reporter.PhaseError(phase, err)
			return result, err
		}
		e.reporter.PhaseDone(phase, fmt.Sprintf("%d nodes ready", sc.Nodes.Count))
	}

	if sc.Nodes.Binary != nil {
		e.reporter.PhaseStart("Inject binary", sc.Nodes.Binary.Path)
		if err := injectBinary(ctx, e.docker, nodeNames, sc.Nodes.Binary); err != nil {
			err = fmt.Errorf("injecting binary: %w", err)
			e.reporter.PhaseError("Inject binary", err)
			return result, err
		}
		e.reporter.PhaseDone("Inject binary", "")
	}

	statsCtx, statsCancel := context.WithCancel(ctx)
	stats := metrics.NewStatsCollector(e.docker, nodeNames, 2*time.Second, e.reporter.StatsUpdated)
	stats.Start(statsCtx)
	// Cancel signals; Stop waits for the goroutine to actually be gone. Without
	// the wait, a poll still inside the callback can outlive the caller's
	// teardown — in the TUI that meant writing to a closed channel.
	stopStats := func() {
		statsCancel()
		stats.Stop()
	}
	defer stopStats()

	collector := metrics.NewCollector(e.docker)
	executor := chaos.NewExecutor(e.docker, networkName)
	deps := timelineDeps{
		exec:      executor,
		checker:   assert.NewChecker(e.docker, networkName),
		collector: collector,
		dc:        e.docker,
		reporter:  e.reporter,
	}

	if len(sc.Events) > 0 || len(sc.Assertions) > 0 {
		items := buildTimeline(sc)
		e.reporter.TimelinePlanned(plannedItems(sc, items))
		e.reporter.PhaseStart("Execute timeline", fmt.Sprintf("0/%d", len(items)))

		if err := executeTimeline(ctx, sc, items, deps); err != nil {
			e.reporter.PhaseError("Execute timeline", err)
			return result, err
		}
		e.reporter.PhaseDone("Execute timeline", fmt.Sprintf("%d/%d complete", len(items), len(items)))
	}

	stopStats()

	// Fold in the restarts we performed. Docker's own counter only tracks
	// restart-policy restarts, so on its own it reports 0 for every explicitly
	// restarted node — see chaos.Executor.RestartCounts.
	collector.AddRestarts(executor.RestartCounts())

	absReport, _ := filepath.Abs(e.opts.ReportPath)
	if err := collector.WriteReportWithStats(ctx, absReport, stats.History()); err != nil {
		return result, err
	}

	nodes, _ := collector.Snapshot(ctx)
	result = Result{
		Nodes:      nodes,
		Events:     collector.Events(),
		Assertions: collector.Assertions(),
		Stats:      stats.History(),
		ReportPath: absReport,
	}

	if e.opts.HTMLPath != "" {
		absHTML, _ := filepath.Abs(e.opts.HTMLPath)
		name := e.opts.ScenarioName
		if name == "" {
			name = "scenario"
		}
		htmlErr := report.Write(absHTML, report.Data{
			ScenarioName: name,
			GeneratedAt:  time.Now(),
			Duration:     time.Since(started),
			Nodes:        result.Nodes,
			Events:       result.Events,
			Assertions:   result.Assertions,
			Stats:        result.Stats,
		})
		if htmlErr != nil {
			// A report-rendering problem must not mask the scenario's own result.
			return result, htmlErr
		}
		result.HTMLPath = absHTML
	}

	if !result.AssertionsPassed() {
		return result, ErrAssertionsFailed
	}
	return result, nil
}

func (e *Engine) cleanup(ctx context.Context, networkName string) {
	nodes, err := e.docker.ListNodes(ctx)
	if err != nil {
		return
	}
	for _, n := range nodes {
		_ = e.docker.RemoveNode(ctx, n.Name)
	}
	// Remove the scenario's own network, not just the default one. A scenario
	// setting nodes.network leaked its network on every single run.
	_ = e.docker.RemoveNetwork(ctx, networkName)
	if networkName != DefaultNetworkName {
		_ = e.docker.RemoveNetwork(ctx, DefaultNetworkName)
	}
}

// Cleanup removes every nodetester container and the given network. Exposed for
// the `nodetester cleanup` command.
func Cleanup(ctx context.Context, dc docker.API, networkName string) error {
	nodes, err := dc.ListNodes(ctx)
	if err != nil {
		return err
	}
	var firstErr error
	for _, n := range nodes {
		if err := dc.RemoveNode(ctx, n.Name); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	_ = dc.RemoveNetwork(ctx, networkName)
	return firstErr
}

func injectBinary(ctx context.Context, dc docker.API, nodeNames []string, bin *types.CustomBinary) error {
	absPath, err := filepath.Abs(bin.Path)
	if err != nil {
		return fmt.Errorf("resolving binary path: %w", err)
	}
	// CI mode used to skip this check and surface a confusing Docker error
	// instead of "the file you named does not exist".
	if _, err := os.Stat(absPath); err != nil {
		return fmt.Errorf("binary not found at %s: %w", absPath, err)
	}

	binaryName := filepath.Base(absPath)
	for _, name := range nodeNames {
		if err := dc.CopyFileToContainer(ctx, name, "/usr/local/bin/", binaryName, absPath); err != nil {
			return fmt.Errorf("copying binary to %s: %w", name, err)
		}

		launch := "/usr/local/bin/" + binaryName
		for _, arg := range bin.Args {
			launch += " " + shellQuote(arg)
		}

		// Two things this has to get right, both learned the hard way:
		//
		// The log goes to /tmp, not /var/log. A well-built node image runs its
		// process unprivileged, and /var/log is root-owned — the redirect failed,
		// which killed the whole command before the binary ever ran.
		//
		// And the failure has to be *detected*. Backgrounding with `&` makes sh
		// exit 0 whatever happens to the child, so injection reported success
		// while starting nothing at all. Capture the pid, give it a moment, and
		// check it is still alive — surfacing the log when it is not, since a
		// binary built for the wrong platform is the likeliest cause.
		script := fmt.Sprintf(
			"nohup %s > %s 2>&1 & echo $! > %s; sleep 0.5; "+
				"if ! kill -0 $(cat %s) 2>/dev/null; then "+
				"echo '--- process exited immediately; its output follows ---'; "+
				"cat %s 2>/dev/null; exit 1; fi",
			launch, InjectedBinaryLog, injectedPidFile, injectedPidFile, InjectedBinaryLog,
		)

		out, err := dc.Exec(ctx, name, []string{"sh", "-c", script})
		if err != nil {
			return fmt.Errorf("starting %s on %s: %w\n%s", binaryName, name, err, strings.TrimSpace(out))
		}
	}
	return nil
}

// InjectedBinaryLog is where an injected binary's output goes. /tmp because it
// is the one directory an unprivileged container user can always write to;
// `nodetester logs` reads it from here.
const InjectedBinaryLog = "/tmp/nodetester-binary.log"

const injectedPidFile = "/tmp/nodetester-binary.pid"

// shellQuote wraps an argument for `sh -c`, escaping embedded single quotes.
func shellQuote(v string) string {
	return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'"
}

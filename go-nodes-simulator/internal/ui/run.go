// Package ui is the Bubble Tea front end. It is a Reporter over
// internal/engine: it turns run events into tea.Msg values and renders them.
// Nothing about *running* a scenario lives here any more.
package ui

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"sync"
	"syscall"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/tijnverbeek2004/nodetester/internal/docker"
	"github.com/tijnverbeek2004/nodetester/internal/engine"
	"github.com/tijnverbeek2004/nodetester/pkg/types"
)

// Run starts the TUI and executes the scenario with live visual feedback.
func Run(scenarioPath string, scenario *types.Scenario, reportPath string, keep bool) error {
	ch := make(chan tea.Msg, 100)
	rep := &reporter{ch: ch}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	dc, err := docker.New()
	if err != nil {
		return err
	}
	defer dc.Close()

	var runErr error
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		// Closing the channel is what tells the model the run is over. The
		// engine guarantees the stats collector has stopped before Run returns,
		// so nothing can still be writing to ch at this point — that ordering
		// was previously unguarded and could panic on a closed channel.
		defer rep.close()
		runErr = engine.New(dc, rep, engine.Options{
			ReportPath:     reportPath,
			KeepContainers: keep,
		}).Run(ctx, scenario)
	}()

	program := tea.NewProgram(newModel(scenarioPath, scenario, ch))
	if _, err := program.Run(); err != nil {
		cancel()
		wg.Wait()
		return fmt.Errorf("TUI error: %w", err)
	}

	// If the user quit the TUI early, stop the run rather than leaving it
	// working against Docker with nobody watching.
	cancel()
	wg.Wait()

	return runErr
}

// reporter converts engine callbacks into Bubble Tea messages.
type reporter struct {
	ch chan tea.Msg

	mu     sync.Mutex
	closed bool
}

// send drops messages once the channel is closed. Reporter callbacks can arrive
// from parallel timeline goroutines, so this needs the guard.
func (r *reporter) send(msg tea.Msg) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	select {
	case r.ch <- msg:
	default:
		// The model is not draining (usually because the user quit). Dropping a
		// progress message is strictly better than blocking the run forever.
	}
}

func (r *reporter) close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	r.closed = true
	close(r.ch)
}

func (r *reporter) PhaseStart(name, info string)  { r.send(phaseStartMsg{name: name, info: info}) }
func (r *reporter) PhaseUpdate(name, info string) { r.send(phaseUpdateMsg{name: name, info: info}) }
func (r *reporter) PhaseDone(name, info string)   { r.send(phaseDoneMsg{name: name, info: info}) }
func (r *reporter) PhaseError(name string, err error) {
	r.send(phaseErrorMsg{name: name, err: err})
}

func (r *reporter) TimelinePlanned(items []engine.PlannedItem) {
	entries := make([]eventEntry, len(items))
	for i, item := range items {
		action := item.Action
		if item.Conditional {
			action += " [if]"
		}
		entries[i] = eventEntry{
			at:     engine.FormatDuration(item.At),
			action: action,
			target: item.Target,
		}
	}
	r.send(eventScheduledMsg{events: entries})
}

func (r *reporter) ItemStarted(index int) { r.send(eventRunningMsg{index: index}) }

func (r *reporter) ItemFinished(index int, outcome engine.Outcome) {
	msg := eventDoneMsg{index: index}
	switch outcome.Status {
	case engine.StatusOK:
		msg.success = true
	case engine.StatusSkipped:
		msg.skipped = true
	default:
		msg.errMsg = outcome.Message
	}
	r.send(msg)
}

func (r *reporter) StatsUpdated(stats map[string]types.ContainerStats) {
	r.send(statsUpdateMsg{stats: stats})
}

func (r *reporter) Finished(result engine.Result) {
	r.send(scenarioDoneMsg{
		nodes:      result.Nodes,
		events:     result.Events,
		assertions: result.Assertions,
		stats:      result.Stats,
		reportPath: result.ReportPath,
		err:        result.Err,
	})
}

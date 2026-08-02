// Package report renders a run as a self-contained HTML page.
//
// The JSON report already carries everything needed — per-node resource samples,
// timestamped chaos events, assertion results — but nobody reads a JSON blob to
// understand what happened. This turns the same data into the artifact you
// actually paste into a pull request: a pass/fail summary, a timeline of what was
// done to which node, and CPU/memory charts with the chaos events marked on them,
// so "the latency injection is when memory spiked" is visible rather than
// inferred.
//
// Output is a single file with no external requests: no CDN, no fonts, no
// JavaScript libraries. It has to open from a file:// URL on a laptop with no
// network, and a report that phones out to a CDN is neither private nor free.
package report

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html/template"
	"os"
	"sort"
	"time"

	"github.com/tijnverbeek2004/nodetester/pkg/types"
)

// Data is everything the page renders.
type Data struct {
	ScenarioName string
	GeneratedAt  time.Time
	Duration     time.Duration
	Nodes        []types.NodeStatus
	Events       []types.EventRecord
	Assertions   []types.AssertionResult
	Stats        []types.StatsSnapshot
}

// Write renders the report to path.
func Write(path string, d Data) error {
	page, err := render(d)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, page, 0o644); err != nil {
		return fmt.Errorf("writing HTML report: %w", err)
	}
	return nil
}

type series struct {
	Node   string    `json:"node"`
	Times  []float64 `json:"times"`
	CPU    []float64 `json:"cpu"`
	Memory []float64 `json:"memory"`
}

type marker struct {
	At     float64 `json:"at"`
	Label  string  `json:"label"`
	Failed bool    `json:"failed"`
}

// TimelineRow is one event or assertion, rendered chronologically.
type TimelineRow struct {
	At     string
	Kind   string
	Action string
	Target string
	Status string // "pass" | "fail" | "skip"
	Detail string

	// stamp is what the rows are ordered by. It lives on the row rather than in
	// a parallel slice so sorting cannot desynchronise the two.
	stamp time.Time
}

type view struct {
	Data
	PassedAssertions int
	TotalAssertions  int
	FailedEvents     int
	AllPassed        bool
	DurationText     string
	Timeline         []TimelineRow
	Series           template.JS
	Markers          template.JS
	HasStats         bool
}

// maxChartSeries caps how many nodes are plotted.
//
// The categorical palette validates for colour-vision separation up to eight
// hues; past that, a ninth colour would be invented and two series would become
// indistinguishable. Scenarios can run 50 nodes, so the honest handling is to
// plot the first eight and say so, rather than draw a chart nobody can read.
const maxChartSeries = 8

func render(d Data) ([]byte, error) {
	v := view{Data: d, TotalAssertions: len(d.Assertions)}
	for _, a := range d.Assertions {
		if a.Success {
			v.PassedAssertions++
		}
	}
	for _, e := range d.Events {
		if !e.Success {
			v.FailedEvents++
		}
	}

	origin := runStart(d)
	v.AllPassed = v.PassedAssertions == v.TotalAssertions
	if d.Duration > 0 {
		v.DurationText = fmt.Sprintf("%dm %02ds",
			int(d.Duration.Minutes()), int(d.Duration.Seconds())%60)
	}
	v.Timeline = buildTimeline(d, origin)

	byNode := map[string]*series{}
	for _, snap := range d.Stats {
		offset := snap.Timestamp.Sub(origin).Seconds()
		for name, s := range snap.Nodes {
			cur, ok := byNode[name]
			if !ok {
				cur = &series{Node: name}
				byNode[name] = cur
			}
			cur.Times = append(cur.Times, offset)
			cur.CPU = append(cur.CPU, s.CPUPercent)
			cur.Memory = append(cur.Memory, float64(s.MemUsage)/(1024*1024))
		}
	}
	names := make([]string, 0, len(byNode))
	for name := range byNode {
		names = append(names, name)
	}
	sort.Strings(names)
	if len(names) > maxChartSeries {
		names = names[:maxChartSeries]
	}
	all := make([]*series, 0, len(names))
	for _, name := range names {
		all = append(all, byNode[name])
	}

	markers := make([]marker, 0, len(d.Events))
	for _, e := range d.Events {
		markers = append(markers, marker{
			At:     e.Timestamp.Sub(origin).Seconds(),
			Label:  e.Action + " " + e.Target,
			Failed: !e.Success,
		})
	}

	seriesJSON, err := json.Marshal(all)
	if err != nil {
		return nil, fmt.Errorf("encoding stats series: %w", err)
	}
	markersJSON, err := json.Marshal(markers)
	if err != nil {
		return nil, fmt.Errorf("encoding event markers: %w", err)
	}
	v.Series = template.JS(seriesJSON)
	v.Markers = template.JS(markersJSON)
	v.HasStats = len(all) > 0

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, v); err != nil {
		return nil, fmt.Errorf("rendering HTML report: %w", err)
	}
	return buf.Bytes(), nil
}

// runStart picks the earliest timestamp in the data as t=0, so the chart and the
// event markers share an origin.
func runStart(d Data) time.Time {
	origin := time.Time{}
	consider := func(t time.Time) {
		if t.IsZero() {
			return
		}
		if origin.IsZero() || t.Before(origin) {
			origin = t
		}
	}
	for _, s := range d.Stats {
		consider(s.Timestamp)
	}
	for _, e := range d.Events {
		consider(e.Timestamp)
	}
	for _, a := range d.Assertions {
		consider(a.Timestamp)
	}
	if origin.IsZero() {
		origin = d.GeneratedAt
	}
	return origin
}

func offsetSeconds(origin time.Time) func(time.Time) string {
	return func(t time.Time) string {
		d := t.Sub(origin)
		return fmt.Sprintf("%d:%02d", int(d.Minutes()), int(d.Seconds())%60)
	}
}

// buildTimeline merges events and assertions into one chronological list, which
// is how a reader actually reconstructs a run: "we stopped node-2, and *then*
// that assertion failed" is invisible when the two live in separate tables.
func buildTimeline(d Data, origin time.Time) []TimelineRow {
	at := offsetSeconds(origin)
	rows := make([]TimelineRow, 0, len(d.Events)+len(d.Assertions))

	for _, e := range d.Events {
		status, detail := "pass", ""
		if !e.Success {
			status, detail = "fail", e.Error
		}
		rows = append(rows, TimelineRow{
			At: at(e.Timestamp), Kind: "event", Action: e.Action,
			Target: e.Target, Status: status, Detail: detail, stamp: e.Timestamp,
		})
	}
	for _, a := range d.Assertions {
		status := "fail"
		if a.Success {
			status = "pass"
		}
		rows = append(rows, TimelineRow{
			At: at(a.Timestamp), Kind: "assertion", Action: a.Type,
			Target: a.Target, Status: status, Detail: a.Message, stamp: a.Timestamp,
		})
	}

	sort.SliceStable(rows, func(i, j int) bool { return rows[i].stamp.Before(rows[j].stamp) })
	return rows
}

var tmpl = template.Must(template.New("report").Parse(pageHTML))

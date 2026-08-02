package types

import (
	"fmt"
	"strconv"
	"strings"
)

// NetworkChaosActions are the actions that need NET_ADMIN inside the container.
//
// Granting the capability only when one of these appears means an ordinary
// stop/restart scenario runs its containers without the ability to reconfigure
// networking — which is what NET_ADMIN actually confers, and is not something a
// chaos harness should hand out by default just because it sometimes needs it.
var NetworkChaosActions = map[string]bool{
	"latency":   true,
	"loss":      true,
	"corrupt":   true,
	"reorder":   true,
	"duplicate": true,
	"bandwidth": true,
	"partition": true,
	"heal":      true,
	"dns-fail":  true,
}

// NeedsNetAdmin reports whether a scenario uses any action requiring NET_ADMIN.
// An explicit nodes.net_admin always wins.
func (s *Scenario) NeedsNetAdmin() bool {
	if s.Nodes.NetAdmin != nil {
		return *s.Nodes.NetAdmin
	}
	for _, e := range s.Events {
		if NetworkChaosActions[e.Action] {
			return true
		}
	}
	return false
}

// PidsLimit returns the effective process cap: the configured value, the
// default, or 0 for "unlimited" when explicitly disabled with -1.
func (r *ResourceLimits) PidsLimit() int64 {
	if r == nil || r.Pids == 0 {
		return DefaultPidsLimit
	}
	if r.Pids < 0 {
		return 0
	}
	return r.Pids
}

// MemoryBytes parses the memory cap. Zero means unlimited.
func (r *ResourceLimits) MemoryBytes() (int64, error) {
	if r == nil || r.Memory == "" {
		return 0, nil
	}
	return ParseMemory(r.Memory)
}

// NanoCPUs parses the CPU cap into Docker's nano-CPU units. Zero means unlimited.
func (r *ResourceLimits) NanoCPUs() (int64, error) {
	if r == nil || r.CPUs == "" {
		return 0, nil
	}
	cpus, err := strconv.ParseFloat(strings.TrimSpace(r.CPUs), 64)
	if err != nil {
		return 0, fmt.Errorf("invalid cpus %q: want a number like \"0.5\" or \"2\"", r.CPUs)
	}
	if cpus <= 0 {
		return 0, fmt.Errorf("cpus must be positive, got %q", r.CPUs)
	}
	return int64(cpus * 1e9), nil
}

// ParseMemory converts a Docker-style size ("512m", "1g", "1.5g") to bytes.
func ParseMemory(s string) (int64, error) {
	raw := strings.TrimSpace(strings.ToLower(s))
	if raw == "" {
		return 0, nil
	}

	// Accept the "b"/"kb"/"mb"/"gb" spellings as well as bare unit letters,
	// because both are in common use and rejecting one is just a papercut.
	multiplier := int64(1)
	switch {
	case strings.HasSuffix(raw, "gb"):
		multiplier, raw = 1<<30, strings.TrimSuffix(raw, "gb")
	case strings.HasSuffix(raw, "mb"):
		multiplier, raw = 1<<20, strings.TrimSuffix(raw, "mb")
	case strings.HasSuffix(raw, "kb"):
		multiplier, raw = 1<<10, strings.TrimSuffix(raw, "kb")
	case strings.HasSuffix(raw, "g"):
		multiplier, raw = 1<<30, strings.TrimSuffix(raw, "g")
	case strings.HasSuffix(raw, "m"):
		multiplier, raw = 1<<20, strings.TrimSuffix(raw, "m")
	case strings.HasSuffix(raw, "k"):
		multiplier, raw = 1<<10, strings.TrimSuffix(raw, "k")
	case strings.HasSuffix(raw, "b"):
		raw = strings.TrimSuffix(raw, "b")
	}

	value, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil {
		return 0, fmt.Errorf("invalid memory %q: want a size like \"512m\" or \"1g\"", s)
	}
	if value <= 0 {
		return 0, fmt.Errorf("memory must be positive, got %q", s)
	}

	bytes := int64(value * float64(multiplier))
	// Docker rejects anything under 6MB outright; catching it here gives a
	// reason instead of a daemon error halfway through container creation.
	const dockerMinimum = 6 << 20
	if bytes < dockerMinimum {
		return 0, fmt.Errorf("memory %q is below Docker's 6m minimum", s)
	}
	return bytes, nil
}

// Validate checks the limits parse, so a typo fails at scenario-load time
// rather than after the image has been pulled.
func (r *ResourceLimits) Validate() error {
	if r == nil {
		return nil
	}
	if _, err := r.MemoryBytes(); err != nil {
		return err
	}
	if _, err := r.NanoCPUs(); err != nil {
		return err
	}
	return nil
}

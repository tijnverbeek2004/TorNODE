package types

import "testing"

func TestParseMemory(t *testing.T) {
	tests := map[string]int64{
		"512m":  512 << 20,
		"512mb": 512 << 20,
		"1g":    1 << 30,
		"1gb":   1 << 30,
		"1.5g":  1536 << 20,
		"2G":    2 << 30,
		" 256m": 256 << 20,
	}
	for in, want := range tests {
		got, err := ParseMemory(in)
		if err != nil {
			t.Errorf("ParseMemory(%q): %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("ParseMemory(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestParseMemoryRejectsGarbage(t *testing.T) {
	for _, in := range []string{"lots", "-1g", "0", "512x", "m"} {
		if _, err := ParseMemory(in); err == nil {
			t.Errorf("ParseMemory(%q) should have failed", in)
		}
	}
}

func TestParseMemoryRejectsBelowDockerMinimum(t *testing.T) {
	// Docker refuses under 6m; catching it here gives a reason rather than a
	// daemon error partway through container creation.
	if _, err := ParseMemory("1m"); err == nil {
		t.Error("1m is below Docker's minimum and should be rejected")
	}
	if _, err := ParseMemory("6m"); err != nil {
		t.Errorf("6m is exactly the minimum and should be accepted: %v", err)
	}
}

func TestEmptyLimitsMeanUnlimited(t *testing.T) {
	var r *ResourceLimits
	if b, err := r.MemoryBytes(); err != nil || b != 0 {
		t.Errorf("nil limits memory = %d, %v; want 0, nil", b, err)
	}
	if c, err := r.NanoCPUs(); err != nil || c != 0 {
		t.Errorf("nil limits cpus = %d, %v; want 0, nil", c, err)
	}
}

func TestNanoCPUs(t *testing.T) {
	tests := map[string]int64{"0.5": 5e8, "1": 1e9, "2.5": 25e8}
	for in, want := range tests {
		got, err := (&ResourceLimits{CPUs: in}).NanoCPUs()
		if err != nil {
			t.Errorf("NanoCPUs(%q): %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("NanoCPUs(%q) = %d, want %d", in, got, want)
		}
	}
	for _, bad := range []string{"none", "-1", "0"} {
		if _, err := (&ResourceLimits{CPUs: bad}).NanoCPUs(); err == nil {
			t.Errorf("NanoCPUs(%q) should have failed", bad)
		}
	}
}

func TestPidsLimitDefaultsOn(t *testing.T) {
	// The one limit that defaults to enabled: an unbounded process count is what
	// turns a misconfigured stress action into a fork bomb.
	var nilLimits *ResourceLimits
	if got := nilLimits.PidsLimit(); got != DefaultPidsLimit {
		t.Errorf("nil limits pids = %d, want the default %d", got, DefaultPidsLimit)
	}
	if got := (&ResourceLimits{Pids: 64}).PidsLimit(); got != 64 {
		t.Errorf("explicit pids = %d, want 64", got)
	}
	if got := (&ResourceLimits{Pids: -1}).PidsLimit(); got != 0 {
		t.Errorf("pids -1 should disable the cap, got %d", got)
	}
}

func TestValidateSurfacesBadValues(t *testing.T) {
	if err := (&ResourceLimits{Memory: "banana"}).Validate(); err == nil {
		t.Error("bad memory should fail validation")
	}
	if err := (&ResourceLimits{CPUs: "banana"}).Validate(); err == nil {
		t.Error("bad cpus should fail validation")
	}
	if err := (&ResourceLimits{Memory: "1g", CPUs: "2"}).Validate(); err != nil {
		t.Errorf("valid limits should pass: %v", err)
	}
}

// --- NET_ADMIN -----------------------------------------------------------------

func TestNetAdminGrantedOnlyForNetworkChaos(t *testing.T) {
	plain := &Scenario{Events: []Event{{Action: "stop"}, {Action: "restart"}}}
	if plain.NeedsNetAdmin() {
		t.Error("a stop/restart scenario does not need NET_ADMIN")
	}

	for _, action := range []string{"latency", "loss", "partition", "heal", "bandwidth", "dns-fail"} {
		sc := &Scenario{Events: []Event{{Action: "stop"}, {Action: action}}}
		if !sc.NeedsNetAdmin() {
			t.Errorf("%s needs NET_ADMIN", action)
		}
	}
}

func TestExplicitNetAdminOverridesDetection(t *testing.T) {
	on, off := true, false

	forced := &Scenario{Events: []Event{{Action: "stop"}}}
	forced.Nodes.NetAdmin = &on
	if !forced.NeedsNetAdmin() {
		t.Error("an explicit net_admin: true must win over detection")
	}

	denied := &Scenario{Events: []Event{{Action: "latency"}}}
	denied.Nodes.NetAdmin = &off
	if denied.NeedsNetAdmin() {
		t.Error("an explicit net_admin: false must win over detection")
	}
}

func TestScenarioWithNoEventsNeedsNoNetAdmin(t *testing.T) {
	if (&Scenario{}).NeedsNetAdmin() {
		t.Error("a scenario with no events should not be granted NET_ADMIN")
	}
}

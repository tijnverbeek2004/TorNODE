package chaos

import (
	"context"
	"fmt"
	"math/rand"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/tijnverbeek2004/nodetester/internal/docker"
)

var randomPattern = regexp.MustCompile(`^random\((\d+)\)$`)

// Executor runs chaos actions against real containers.
type Executor struct {
	docker      docker.API
	networkName string

	mu       sync.Mutex
	restarts map[string]int
	netem    map[string]netemState
}

// NewExecutor creates a chaos executor backed by a Docker client.
func NewExecutor(d docker.API, networkName string) *Executor {
	return &Executor{
		docker:      d,
		networkName: networkName,
		restarts:    make(map[string]int),
		netem:       make(map[string]netemState),
	}
}

// RestartCounts returns how many times this executor restarted each node.
//
// Docker's own RestartCount only counts restarts triggered by a container's
// restart *policy* — an explicit restart, which is what every chaos scenario
// does, never increments it. Reading Docker's counter therefore reported zero
// restarts in every report a chaos tool ever produced. Counting our own actions
// is the only way to answer "how many times was this node restarted".
func (e *Executor) RestartCounts() map[string]int {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make(map[string]int, len(e.restarts))
	for name, count := range e.restarts {
		out[name] = count
	}
	return out
}

func (e *Executor) recordRestart(target string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.restarts[target]++
}

// Run dispatches a chaos action to the appropriate handler.
func (e *Executor) Run(ctx context.Context, action, target string, params map[string]string) error {
	if action == "partition" {
		return e.partition(ctx, target, params)
	}
	if action == "heal" {
		return e.heal(ctx, target)
	}
	if action == "http" {
		return e.httpRequest(ctx, target, params)
	}

	targets, err := e.resolveTargets(ctx, target)
	if err != nil {
		return err
	}
	if len(targets) == 0 {
		return fmt.Errorf("no containers matched target %q", target)
	}

	for _, t := range targets {
		var actionErr error
		switch action {
		case "stop":
			actionErr = e.docker.StopNode(ctx, t)
		case "restart":
			actionErr = e.docker.RestartNode(ctx, t)
			if actionErr == nil {
				e.recordRestart(t)
			}
		case "latency":
			actionErr = e.latency(ctx, t, params)
		case "loss":
			actionErr = e.loss(ctx, t, params)
		case "corrupt":
			actionErr = e.corrupt(ctx, t, params)
		case "reorder":
			actionErr = e.reorder(ctx, t, params)
		case "duplicate":
			actionErr = e.duplicate(ctx, t, params)
		case "stress":
			actionErr = e.stress(ctx, t, params)
		case "dns-fail":
			actionErr = e.dnsFail(ctx, t)
		case "dns-restore":
			actionErr = e.dnsRestore(ctx, t)
		case "bandwidth":
			actionErr = e.bandwidth(ctx, t, params)
		default:
			actionErr = fmt.Errorf("action %q not yet implemented", action)
		}
		if actionErr != nil {
			return fmt.Errorf("%s on %s: %w", action, t, actionErr)
		}
	}
	return nil
}

func (e *Executor) resolveTargets(ctx context.Context, pattern string) ([]string, error) {
	// Handle random(N) targeting — pick N random running nodes
	if match := randomPattern.FindStringSubmatch(strings.TrimSpace(pattern)); match != nil {
		n, _ := strconv.Atoi(match[1])
		nodes, err := e.docker.ListNodes(ctx)
		if err != nil {
			return nil, fmt.Errorf("listing nodes for random selection: %w", err)
		}
		var running []string
		for _, node := range nodes {
			if node.State == "running" {
				running = append(running, node.Name)
			}
		}
		if n > len(running) {
			n = len(running)
		}
		if n == 0 {
			return nil, fmt.Errorf("no running nodes available for random(%d)", n)
		}
		rand.Shuffle(len(running), func(i, j int) { running[i], running[j] = running[j], running[i] })
		return running[:n], nil
	}

	parts := strings.Split(pattern, ",")
	var allMatched []string

	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}

		if !hasGlobChar(p) {
			allMatched = append(allMatched, p)
			continue
		}

		nodes, err := e.docker.ListNodes(ctx)
		if err != nil {
			return nil, fmt.Errorf("listing nodes for target resolution: %w", err)
		}
		for _, n := range nodes {
			ok, err := filepath.Match(p, n.Name)
			if err != nil {
				return nil, fmt.Errorf("invalid target pattern %q: %w", p, err)
			}
			if ok {
				allMatched = append(allMatched, n.Name)
			}
		}
	}

	return allMatched, nil
}

// execRoot runs a command as root inside a container.
//
// Every privileged chaos operation goes through this. Node images that follow
// good practice run their process as an unprivileged user, and tc / iptables /
// package installs all need root — so using the image's default user made
// network chaos fail on exactly the images most worth testing.
func (e *Executor) execRoot(ctx context.Context, target string, cmd []string) (string, error) {
	return e.docker.ExecAsUser(ctx, target, "root", cmd)
}

// shellQuote wraps a value in single quotes, escaping any it contains.
//
// Header values and URLs are interpolated into an `sh -c` string. Only the body
// was escaped before, so a single quote in a header value (or a crafted target)
// broke out of the quoting into the shell. The YAML is author-written, so this
// is not a privilege boundary — but nodetester runs in CI pipelines against
// scenario files people copy around, and silently mangling a header containing
// an apostrophe is a bug regardless.
func shellQuote(v string) string {
	return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'"
}

func hasGlobChar(s string) bool {
	for _, c := range s {
		if c == '*' || c == '?' || c == '[' {
			return true
		}
	}
	return false
}

// ensurePackage installs a tool inside the container if it is not already there.
//
// The command is written as an explicit if/then rather than a chain of || and &&.
// The previous one-liner —
//
//	which tc || apk add iproute2 || apt-get update && apt-get install -y iproute2 || true
//
// parses left-to-right at equal precedence, so it reads as
// ((((which || apk) || apt-get update) && apt-get install) || true): when `which`
// *succeeded*, the install still ran. Every chaos action paid for a redundant
// package install on every invocation.
func (e *Executor) ensurePackage(ctx context.Context, target, binary, pkg string) error {
	script := fmt.Sprintf(
		"if command -v %s >/dev/null 2>&1; then exit 0; fi; "+
			"if command -v apk >/dev/null 2>&1; then apk add --no-cache %s >/dev/null 2>&1 && exit 0; fi; "+
			"if command -v apt-get >/dev/null 2>&1; then "+
			"apt-get update >/dev/null 2>&1 && apt-get install -y %s >/dev/null 2>&1 && exit 0; fi; "+
			"command -v %s >/dev/null 2>&1",
		binary, pkg, pkg, binary,
	)
	if _, err := e.execRoot(ctx, target, []string{"sh", "-c", script}); err != nil {
		return fmt.Errorf(
			"%s is not available on %s and could not be installed (is the image minimal?): %w",
			binary, target, err)
	}
	return nil
}

func (e *Executor) ensureIproute2(ctx context.Context, target string) error {
	return e.ensurePackage(ctx, target, "tc", "iproute2")
}

// netemState tracks the netem options currently applied to a container, so that
// applying a second impairment composes with the first instead of erasing it.
//
// `tc qdisc change ... netem <args>` replaces the *entire* netem configuration.
// So a scenario that added 200ms latency and then 10% loss ended up with loss and
// no latency — silently, with both actions reported as successful. Remembering
// the options and re-issuing the union is what makes chaos additive, which is
// what anyone writing "degrade this link" expects.
type netemState struct {
	delay     string
	jitter    string
	loss      string
	corrupt   string
	reorder   string
	duplicate string
}

func (n netemState) args() []string {
	var args []string
	if n.delay != "" {
		args = append(args, "delay", n.delay)
		if n.jitter != "" {
			args = append(args, n.jitter)
		}
	}
	if n.reorder != "" {
		// reorder is meaningless without a delay to reorder against.
		if n.delay == "" {
			args = append(args, "delay", "10ms")
		}
		args = append(args, "reorder", n.reorder)
	}
	if n.loss != "" {
		args = append(args, "loss", n.loss)
	}
	if n.corrupt != "" {
		args = append(args, "corrupt", n.corrupt)
	}
	if n.duplicate != "" {
		args = append(args, "duplicate", n.duplicate)
	}
	return args
}

// mutateNetem updates a container's impairment set and re-applies the union.
func (e *Executor) mutateNetem(ctx context.Context, target string, mutate func(*netemState)) error {
	if err := e.ensureIproute2(ctx, target); err != nil {
		return err
	}

	e.mu.Lock()
	state := e.netem[target]
	mutate(&state)
	e.netem[target] = state
	e.mu.Unlock()

	return e.applyNetem(ctx, target, state.args()...)
}

// applyNetem installs a netem qdisc with exactly the given options, replacing
// whatever is on the interface now.
func (e *Executor) applyNetem(ctx context.Context, target string, netemArgs ...string) error {
	if len(netemArgs) == 0 {
		_, _ = e.execRoot(ctx, target, []string{"tc", "qdisc", "del", "dev", "eth0", "root"})
		return nil
	}

	addCmd := append([]string{"tc", "qdisc", "add", "dev", "eth0", "root", "netem"}, netemArgs...)
	if _, err := e.execRoot(ctx, target, addCmd); err == nil {
		return nil
	}

	changeCmd := append([]string{"tc", "qdisc", "change", "dev", "eth0", "root", "netem"}, netemArgs...)
	if _, err := e.execRoot(ctx, target, changeCmd); err == nil {
		return nil
	}

	// A non-netem qdisc (tbf, from a bandwidth action) is on the root and cannot
	// be `change`d into netem. Replace it outright rather than failing.
	_, _ = e.execRoot(ctx, target, []string{"tc", "qdisc", "del", "dev", "eth0", "root"})
	if _, err := e.execRoot(ctx, target, addCmd); err != nil {
		return fmt.Errorf("applying tc netem: %w", err)
	}
	return nil
}

func (e *Executor) latency(ctx context.Context, target string, params map[string]string) error {
	msStr, ok := params["ms"]
	if !ok {
		return fmt.Errorf("latency action requires 'ms' parameter")
	}
	ms, err := strconv.Atoi(msStr)
	if err != nil || ms <= 0 {
		return fmt.Errorf("invalid latency ms value: %q", msStr)
	}
	// Support optional jitter: delay Xms Yms (uniform distribution ±Y around X)
	jitterArg := ""
	if jitter, ok := params["jitter"]; ok {
		j, err := strconv.Atoi(jitter)
		if err != nil || j < 0 {
			return fmt.Errorf("invalid jitter value: %q", jitter)
		}
		jitterArg = fmt.Sprintf("%dms", j)
	}
	return e.mutateNetem(ctx, target, func(n *netemState) {
		n.delay = fmt.Sprintf("%dms", ms)
		n.jitter = jitterArg
	})
}

func (e *Executor) loss(ctx context.Context, target string, params map[string]string) error {
	pctStr, ok := params["percent"]
	if !ok {
		return fmt.Errorf("loss action requires 'percent' parameter")
	}
	pct, err := strconv.ParseFloat(pctStr, 64)
	if err != nil || pct <= 0 || pct > 100 {
		return fmt.Errorf("invalid loss percent: %q (must be 0-100)", pctStr)
	}
	return e.mutateNetem(ctx, target, func(n *netemState) {
		n.loss = fmt.Sprintf("%.1f%%", pct)
	})
}

func (e *Executor) corrupt(ctx context.Context, target string, params map[string]string) error {
	pctStr, ok := params["percent"]
	if !ok {
		return fmt.Errorf("corrupt action requires 'percent' parameter")
	}
	pct, err := strconv.ParseFloat(pctStr, 64)
	if err != nil || pct <= 0 || pct > 100 {
		return fmt.Errorf("invalid corrupt percent: %q (must be 0-100)", pctStr)
	}
	return e.mutateNetem(ctx, target, func(n *netemState) {
		n.corrupt = fmt.Sprintf("%.1f%%", pct)
	})
}

func (e *Executor) reorder(ctx context.Context, target string, params map[string]string) error {
	pctStr, ok := params["percent"]
	if !ok {
		return fmt.Errorf("reorder action requires 'percent' parameter")
	}
	pct, err := strconv.ParseFloat(pctStr, 64)
	if err != nil || pct <= 0 || pct > 100 {
		return fmt.Errorf("invalid reorder percent: %q (must be 0-100)", pctStr)
	}
	// reorder requires a base delay to have any observable effect. Only set one
	// if the caller asked for it or nothing else already established a delay.
	delay := params["delay"]
	return e.mutateNetem(ctx, target, func(n *netemState) {
		n.reorder = fmt.Sprintf("%.1f%%", pct)
		if delay != "" {
			n.delay = delay
		}
	})
}

func (e *Executor) duplicate(ctx context.Context, target string, params map[string]string) error {
	pctStr, ok := params["percent"]
	if !ok {
		return fmt.Errorf("duplicate action requires 'percent' parameter")
	}
	pct, err := strconv.ParseFloat(pctStr, 64)
	if err != nil || pct <= 0 || pct > 100 {
		return fmt.Errorf("invalid duplicate percent: %q (must be 0-100)", pctStr)
	}
	return e.mutateNetem(ctx, target, func(n *netemState) {
		n.duplicate = fmt.Sprintf("%.1f%%", pct)
	})
}

func (e *Executor) stress(ctx context.Context, target string, params map[string]string) error {
	if err := e.ensurePackage(ctx, target, "stress-ng", "stress-ng"); err != nil {
		return err
	}

	// Build stress-ng command from params
	args := []string{"stress-ng"}
	if cpu, ok := params["cpu"]; ok {
		args = append(args, "--cpu", cpu)
	}
	if vm, ok := params["vm"]; ok {
		args = append(args, "--vm", vm)
	}
	if vmBytes, ok := params["vm-bytes"]; ok {
		args = append(args, "--vm-bytes", vmBytes)
	}
	if io, ok := params["io"]; ok {
		args = append(args, "--io", io)
	}
	if hdd, ok := params["hdd"]; ok {
		args = append(args, "--hdd", hdd)
	}
	// Check for a stressor *before* appending --timeout. Appending first made
	// len(args) always >= 3, so this guard could never fire and a stressor-less
	// stress action silently ran `stress-ng --timeout 30s`, which does nothing.
	if len(args) == 1 {
		return fmt.Errorf("stress action requires at least one stressor (cpu, vm, io, hdd)")
	}

	duration := params["duration"]
	if duration == "" {
		duration = "30s"
	}
	args = append(args, "--timeout", duration)

	// Run in background so it doesn't block the event pipeline
	cmd := strings.Join(args, " ") + " &"
	if _, err := e.execRoot(ctx, target, []string{"sh", "-c", cmd}); err != nil {
		return fmt.Errorf("running stress-ng: %w", err)
	}
	return nil
}

func (e *Executor) dnsFail(ctx context.Context, target string) error {
	// Save resolv.conf contents to /tmp (can't cp Docker bind-mounts), then break DNS
	if _, err := e.execRoot(ctx, target, []string{"sh", "-c",
		"cat /etc/resolv.conf > /tmp/resolv.conf.nodetester.bak 2>/dev/null; echo 'nameserver 127.0.0.1' > /etc/resolv.conf"}); err != nil {
		return fmt.Errorf("breaking DNS: %w", err)
	}
	return nil
}

func (e *Executor) dnsRestore(ctx context.Context, target string) error {
	// Restore original resolv.conf contents from backup
	if _, err := e.execRoot(ctx, target, []string{"sh", "-c",
		"if [ -f /tmp/resolv.conf.nodetester.bak ]; then cat /tmp/resolv.conf.nodetester.bak > /etc/resolv.conf; fi"}); err != nil {
		return fmt.Errorf("restoring DNS: %w", err)
	}
	return nil
}

func (e *Executor) bandwidth(ctx context.Context, target string, params map[string]string) error {
	rate, ok := params["rate"]
	if !ok {
		return fmt.Errorf("bandwidth action requires 'rate' parameter (e.g. '1mbit', '500kbit')")
	}
	burst := params["burst"]
	if burst == "" {
		burst = "32kbit"
	}
	lat := params["latency"]
	if lat == "" {
		lat = "400ms"
	}

	if err := e.ensureIproute2(ctx, target); err != nil {
		return err
	}

	// tbf and netem are different qdiscs and cannot share a root, so applying a
	// bandwidth cap necessarily discards any netem impairment. Forget the netem
	// state too, otherwise a later latency/loss action would silently "restore"
	// impairments the user thinks they replaced.
	_, _ = e.execRoot(ctx, target, []string{"tc", "qdisc", "del", "dev", "eth0", "root"})
	e.mu.Lock()
	delete(e.netem, target)
	e.mu.Unlock()

	_, err := e.execRoot(ctx, target, []string{
		"tc", "qdisc", "add", "dev", "eth0", "root", "tbf",
		"rate", rate, "burst", burst, "latency", lat,
	})
	if err != nil {
		return fmt.Errorf("applying bandwidth limit: %w", err)
	}
	return nil
}

func (e *Executor) httpRequest(ctx context.Context, target string, params map[string]string) error {
	// Runs HTTP requests from inside a container on the Docker network.
	// This works on all platforms (Windows/Mac/Linux) since the request
	// stays within the Docker bridge network.

	// Resolve target URL
	url := target
	if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		// node-1:8080/path → http://<ip>:8080/path
		parts := strings.SplitN(url, ":", 2)
		if len(parts) == 2 {
			nodeName := parts[0]
			ip, err := e.docker.GetContainerIP(ctx, nodeName, e.networkName)
			if err == nil {
				url = fmt.Sprintf("http://%s:%s", ip, parts[1])
			} else {
				url = "http://" + target
			}
		} else {
			url = "http://" + target
		}
	}

	method := strings.ToUpper(params["method"])
	if method == "" {
		method = "GET"
	}

	// Pick a running container to exec from (stays within Docker network)
	runner, err := e.pickRunningNode(ctx)
	if err != nil {
		return err
	}

	body := params["body"]

	// Build headers string for the request
	var headers []string
	for k, v := range params {
		if strings.HasPrefix(k, "header.") {
			headerName := strings.TrimPrefix(k, "header.")
			headers = append(headers, fmt.Sprintf("%s: %s", headerName, v))
		}
	}
	if body != "" {
		hasContentType := false
		for _, h := range headers {
			if strings.HasPrefix(strings.ToLower(h), "content-type:") {
				hasContentType = true
				break
			}
		}
		if !hasContentType {
			headers = append(headers, "Content-Type: application/json")
		}
	}

	// Use BusyBox wget for GET/POST (available on all Alpine images).
	// For other methods, fall back to a raw shell HTTP request.
	headerFlags := ""
	for _, h := range headers {
		headerFlags += " --header=" + shellQuote(h)
	}

	var cmd string
	switch method {
	case "GET":
		cmd = fmt.Sprintf("wget -q -O - -T 10 %s 2>&1", shellQuote(url))
	case "POST":
		cmd = fmt.Sprintf("wget -q -O - -T 10%s --post-data=%s %s 2>&1",
			headerFlags, shellQuote(body), shellQuote(url))
	default:
		// PUT/DELETE/PATCH: busybox wget cannot set the method, so use curl,
		// installing it only if it is genuinely missing.
		cmd = "if ! command -v curl >/dev/null 2>&1; then " +
			"apk add --no-cache curl >/dev/null 2>&1 || " +
			"(apt-get update >/dev/null 2>&1 && apt-get install -y curl >/dev/null 2>&1); fi; "
		cmd += fmt.Sprintf("curl -s -X %s -m 10", shellQuote(method))
		for _, h := range headers {
			cmd += " -H " + shellQuote(h)
		}
		if body != "" {
			cmd += " -d " + shellQuote(body)
		}
		cmd += fmt.Sprintf(" %s 2>&1", shellQuote(url))
	}

	// As root: the fallback path may need to install curl, and the harness is
	// privileged by design.
	output, err := e.execRoot(ctx, runner, []string{"sh", "-c", cmd})
	if err != nil {
		return fmt.Errorf("http %s %s: %s", method, url, strings.TrimSpace(output))
	}

	// Check expected status (for wget we can't easily get status codes, so we rely on exit code)
	// wget exits 0 on 2xx/3xx, non-zero on 4xx/5xx — errors are caught above

	// Check response contains expected string
	if contains, ok := params["expect_body"]; ok {
		if !strings.Contains(output, contains) {
			return fmt.Errorf("http %s %s: response missing %q", method, url, contains)
		}
	}

	return nil
}

// pickRunningNode returns the name of any running nodetester container.
func (e *Executor) pickRunningNode(ctx context.Context) (string, error) {
	nodes, err := e.docker.ListNodes(ctx)
	if err != nil {
		return "", fmt.Errorf("listing nodes: %w", err)
	}
	for _, n := range nodes {
		if n.State == "running" {
			return n.Name, nil
		}
	}
	return "", fmt.Errorf("no running containers available to execute HTTP request")
}

func (e *Executor) partition(ctx context.Context, target string, params map[string]string) error {
	fromPattern, ok := params["from"]
	if !ok || fromPattern == "" {
		return fmt.Errorf("partition action requires 'from' parameter")
	}

	groupA, err := e.resolveTargets(ctx, target)
	if err != nil {
		return fmt.Errorf("resolving partition group A: %w", err)
	}
	groupB, err := e.resolveTargets(ctx, fromPattern)
	if err != nil {
		return fmt.Errorf("resolving partition group B: %w", err)
	}

	if len(groupA) == 0 {
		return fmt.Errorf("partition group A matched no containers (target=%q)", target)
	}
	if len(groupB) == 0 {
		return fmt.Errorf("partition group B matched no containers (from=%q)", fromPattern)
	}

	ipsA, err := e.resolveIPs(ctx, groupA)
	if err != nil {
		return err
	}
	ipsB, err := e.resolveIPs(ctx, groupB)
	if err != nil {
		return err
	}

	allNodes := append(groupA, groupB...)
	for _, node := range allNodes {
		if err := e.ensureIptables(ctx, node); err != nil {
			return err
		}
	}

	for _, node := range groupA {
		for _, ip := range ipsB {
			if err := e.blockIP(ctx, node, ip); err != nil {
				return err
			}
		}
	}

	for _, node := range groupB {
		for _, ip := range ipsA {
			if err := e.blockIP(ctx, node, ip); err != nil {
				return err
			}
		}
	}

	return nil
}

func (e *Executor) heal(ctx context.Context, target string) error {
	targets, err := e.resolveTargets(ctx, target)
	if err != nil {
		return err
	}
	if len(targets) == 0 {
		return fmt.Errorf("no containers matched target %q for heal", target)
	}

	for _, node := range targets {
		// Drop partition rules...
		_, _ = e.execRoot(ctx, node, []string{"sh", "-c",
			"iptables -F NODETESTER 2>/dev/null; iptables -D INPUT -j NODETESTER 2>/dev/null; iptables -D OUTPUT -j NODETESTER 2>/dev/null; iptables -X NODETESTER 2>/dev/null; true"})

		// ...and every tc impairment. heal previously only undid iptables, so
		// latency, loss, corruption, and bandwidth caps were permanent for the
		// life of the container: there was no way to express "recover" in a
		// scenario, which rules out testing exactly the half of a chaos run
		// people care most about.
		_, _ = e.execRoot(ctx, node, []string{"sh", "-c",
			"tc qdisc del dev eth0 root 2>/dev/null; true"})
		e.mu.Lock()
		delete(e.netem, node)
		e.mu.Unlock()
	}

	return nil
}

func (e *Executor) resolveIPs(ctx context.Context, names []string) ([]string, error) {
	ips := make([]string, 0, len(names))
	for _, name := range names {
		ip, err := e.docker.GetContainerIP(ctx, name, e.networkName)
		if err != nil {
			return nil, fmt.Errorf("getting IP for %s: %w", name, err)
		}
		ips = append(ips, ip)
	}
	return ips, nil
}

func (e *Executor) ensureIptables(ctx context.Context, node string) error {
	return e.ensurePackage(ctx, node, "iptables", "iptables")
}

func (e *Executor) blockIP(ctx context.Context, node, ip string) error {
	setup := fmt.Sprintf(
		"iptables -N NODETESTER 2>/dev/null || true; " +
			"iptables -C INPUT -j NODETESTER 2>/dev/null || iptables -A INPUT -j NODETESTER; " +
			"iptables -C OUTPUT -j NODETESTER 2>/dev/null || iptables -A OUTPUT -j NODETESTER",
	)
	if _, err := e.execRoot(ctx, node, []string{"sh", "-c", setup}); err != nil {
		return fmt.Errorf("setting up iptables chain on %s: %w", node, err)
	}

	drop := fmt.Sprintf(
		"iptables -A NODETESTER -s %s -j DROP; iptables -A NODETESTER -d %s -j DROP", ip, ip,
	)
	if _, err := e.execRoot(ctx, node, []string{"sh", "-c", drop}); err != nil {
		return fmt.Errorf("blocking %s on %s: %w", ip, node, err)
	}

	return nil
}

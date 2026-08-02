# nodetester

A chaos-testing CLI tool for distributed node systems. Spin up real Docker containers, execute failure scenarios, and collect results — all driven by simple YAML configs.

Built for testing blockchain networks, consensus protocols, and P2P applications under adverse conditions.

![nodetester demo](demo.gif)

## Features

- **Container orchestration** — Spin up 1–50 Docker containers with a single command
- **14 chaos actions** — stop/restart, latency, packet loss, corruption, reordering, duplication,
  bandwidth caps, network partitions, healing, CPU/memory/IO stress, DNS failure, HTTP probes
- **5 devnet presets** — `tornode`, `ethereum` (Clique PoA), `bitcoin` (regtest), `cosmos`
  (simapp), `solana` (test-validator)
- **Assertions** — check container state or exec output at any point, with a non-zero exit code
  when they fail
- **Scheduling** — repeat with `every`/`count`/`until`, run events in parallel, target
  `random(N)` nodes, and gate events on conditions with `if`
- **Custom binary injection** — test your own P2P node implementation inside containers
- **Flexible targeting** — one node (`node-2`), several (`node-1,node-3`), or a glob (`node-*`)
- **Live TUI** — phased progress, event timeline, and live per-node CPU/memory/network, powered by
  [Bubble Tea](https://github.com/charmbracelet/bubbletea) and [Lip Gloss](https://github.com/charmbracelet/lipgloss)
- **CI mode** — `--ci` drops the TUI for structured stdout
- **JSON reporting** — node states, event outcomes, assertion results, and a resource-usage
  time series

## Quick Start

### Prerequisites

- Docker running and accessible
- Go 1.26+ (to build from source)

### Install

```bash
git clone https://github.com/tijnverbeek2004/TorNODE.git
```

```bash
cd TorNODE/go-nodes-simulator && go build -o nodetester .
```

### Run a scenario

```bash
nodetester run examples/basic-stop.yaml
```

## Usage

```
nodetester run <scenario.yaml> [flags]   Execute a chaos scenario
  -r, --report <path>   JSON report output           (default report.json)
      --html <path>     Also write a self-contained HTML report
      --ci              No TUI; structured stdout
      --keep            Leave containers up afterwards, for debugging
      --timeout <dur>   Abort the run after this long (e.g. 5m)

nodetester validate <scenario.yaml...>   Check scenarios without Docker
nodetester logs [node...] [-n <lines>]   Show node logs from inside containers
nodetester status                        Show nodetester containers
nodetester cleanup [--network <name>]    Remove containers and the network
```

`run` displays a live TUI: each phase as it completes, a real-time event timeline, live per-node
resource stats, and a results table at the end. `--ci` swaps that for plain lines.

**Exit codes.** `run` exits non-zero if any assertion fails, in both TUI and CI mode, so it drops
into a pipeline without a wrapper.

## Scenario Format

Scenarios are YAML files with two sections: `nodes` (what to spin up) and `events` (what to do to them).

### Basic example

```yaml
nodes:
  image: alpine
  count: 3

events:
  - at: 5s
    action: stop
    target: node-2

  - at: 10s
    action: restart
    target: node-2
```

### Ethereum devnet example

```yaml
nodes:
  preset: ethereum
  count: 4
  ethereum:
    chain_id: 1337
    block_time: 5

events:
  - at: 30s
    action: stop
    target: node-2

  - at: 45s
    action: stop
    target: node-3

  - at: 60s
    action: restart
    target: node-2

  - at: 75s
    action: latency
    target: node-1,node-4
    params:
      ms: "500"
```

## Chaos Actions

| Action | Description | Params |
|---|---|---|
| `stop` | Stop a running container | — |
| `restart` | Restart a container | — |
| `latency` | Network delay via `tc netem` | `ms`, optional `jitter` |
| `loss` | Drop a percentage of packets | `percent` |
| `corrupt` | Corrupt a percentage of packets | `percent` |
| `reorder` | Reorder a percentage of packets | `percent`, optional `delay` |
| `duplicate` | Duplicate a percentage of packets | `percent` |
| `bandwidth` | Throttle throughput via `tc tbf` | `rate`, optional `burst`, `latency` |
| `partition` | Bidirectional split via `iptables` | `from` (the other group) |
| `heal` | Remove partitions **and** all `tc` impairments | — |
| `stress` | Burn CPU/memory/IO with `stress-ng` | one of `cpu`/`vm`/`io`/`hdd`, optional `vm-bytes`, `duration` |
| `dns-fail` | Break DNS resolution | — |
| `dns-restore` | Restore DNS | — |
| `http` | Fire an HTTP request from inside the network | optional `method`, `body`, `header.*`, `expect_body` |

Network impairments **compose**: applying `latency` and then `loss` to the same node leaves it
with both. `heal` clears everything, so recovery is expressible:

```yaml
events:
  - at: 10s
    action: latency
    target: node-1
    params: { ms: "200" }

  - at: 20s
    action: loss          # node-1 now has 200ms delay AND 10% loss
    target: node-1
    params: { percent: "10" }

  - at: 30s
    action: heal          # back to a clean link
    target: node-1
```

A `bandwidth` cap uses a different qdisc and therefore replaces any netem impairment.

Chaos actions exec as root inside the container, so they work against images that run their
process as an unprivileged user.

## Resource limits

A chaos tool is the program most likely to take down its own host: `count: 50` with an unbounded
`stress` action was previously limited only by the machine.

```yaml
nodes:
  image: alpine
  count: 10
  resources:
    memory: 512m     # "512m", "1g", "1.5g". Unset = unlimited.
    cpus: "0.5"      # fractional cores. Unset = unlimited.
    pids: 256        # process cap. Defaults to 512; -1 disables.
```

Memory and CPU are **unlimited by default** — a real devnet image (geth, solana) legitimately
needs a lot, and a surprise default would break working scenarios. The process cap is the one
limit that defaults to on: no node needs hundreds of processes, and an unbounded process count is
what turns a misconfigured `stress` into a fork bomb.

Bad values are rejected when the scenario loads, not after the image has been pulled.

## Capabilities

`NET_ADMIN` lets a process reconfigure the container's networking. It is required for `tc` and
`iptables`, so it is granted **only when the scenario actually uses a network-chaos action**
(`latency`, `loss`, `corrupt`, `reorder`, `duplicate`, `bandwidth`, `partition`, `heal`,
`dns-fail`). A plain stop/restart scenario runs without it.

Override when you need it for something nodetester cannot see — an `exec` assertion that runs `tc`
itself, say:

```yaml
nodes:
  image: alpine
  count: 3
  net_admin: true
```

## Assertions

Check state or command output at a point in time. A failing assertion fails the run.

```yaml
assertions:
  - at: 10s
    type: state
    target: node-*
    expect: running

  - at: 30s
    type: exec
    target: node-1
    command: "curl -fsS http://127.0.0.1:8545/status"
    contains: '"is_validator":true'

  - at: 40s
    type: exec
    target: node-3
    command: "nslookup example.com"
    expect: failure          # and `contains:` still matches the failed output
```

## Scheduling

```yaml
events:
  # Repeat: every 5s, three times (5s, 10s, 15s).
  - at: 5s
    action: latency
    target: node-1
    params: { ms: "100" }
    every: 5s
    count: 3

  # Or repeat until a deadline instead of a count.
  - at: 30s
    action: stress
    target: random(1)      # pick 1 random *running* node
    params: { cpu: "1", duration: "8s" }
    every: 10s
    until: 50s

  # Events sharing a timestamp run in parallel.
  - at: 10s
    action: stop
    target: node-4
  - at: 10s
    action: loss
    target: node-5
    params: { percent: "20" }

  # Conditional: only fire if the condition holds.
  - at: 25s
    action: restart
    target: node-4
    if: "node-4.state == exited"
```

## Devnet Presets

| Preset | What it runs | Config keys |
|---|---|---|
| `tornode` | TorNODE PoA devnet (see [../blockchain](../blockchain)) | `chain_id`, `block_time`, `validators` |
| `ethereum` | geth Clique PoA, all nodes sealing | `chain_id`, `block_time` |
| `bitcoin` | bitcoind regtest, peers connected | `block_time` |
| `cosmos` | Cosmos SDK simapp localnet | `chain_id`, `block_time` |
| `solana` | solana-test-validator + RPC watchers | `slots_per_epoch` |

### tornode

The image is published to GHCR, so the preset needs no setup — `nodetester run` pulls it like any
other. (GHCR is free and unlimited for public repos, so this stays zero-cost.)

To run a locally modified node instead, build with the same tag; the engine skips the pull when
the image is already present:

```bash
docker build -f docker/Dockerfile -t ghcr.io/tijnverbeek2004/tornode:latest ../blockchain
```

```yaml
nodes:
  preset: tornode
  count: 4
  tornode:
    chain_id: 7777
    block_time: 1.0
    validators: 4      # optional; defaults to all nodes. Lower it for non-sealing peers.
```

Each container derives the whole validator set from a fixed seed, so there is no genesis file to
distribute and no key ceremony — containers can be stopped and restarted in any order.

Because tornode rotates proposal by **time slot** rather than block height, killing a validator
costs you its slots and nothing more; the chain keeps producing and recovers by itself.
[examples/tornode-devnet.yaml](examples/tornode-devnet.yaml) asserts exactly that.

## Custom Binary Injection

Test your own node implementation by injecting a Linux/amd64 binary:

```yaml
nodes:
  image: alpine
  count: 3
  binary:
    path: ./build/my-p2p-node
    args: ["--listen", "0.0.0.0:9000"]

events:
  - at: 10s
    action: stop
    target: node-1
```

The binary is copied to `/usr/local/bin/` inside each container and started automatically.

## Report Output

After execution, a JSON report is written with node states and event outcomes:

```json
{
  "nodes": [
    { "name": "node-1", "container_id": "abc123", "state": "running", "restart_count": 2 }
  ],
  "events": [
    { "timestamp": "2026-08-02T21:30:05Z", "action": "stop", "target": "node-2", "success": true }
  ],
  "assertions": [
    { "timestamp": "2026-08-02T21:30:08Z", "type": "state", "target": "node-2",
      "success": true, "message": "node-2 is exited" }
  ],
  "stats": [
    { "timestamp": "2026-08-02T21:30:07Z",
      "nodes": { "node-1": { "cpu_percent": 1.4, "mem_usage_bytes": 20971520,
                             "net_rx_bytes": 4096, "net_tx_bytes": 8192 } } }
  ]
}
```

`restart_count` counts restarts nodetester performed plus any triggered by a container's restart
policy. (Docker's own counter only records the latter, which is why this used to read 0.)

### HTML report

`--html report.html` renders the same data as a page you can actually read: a pass/fail summary,
CPU and memory over time with chaos events marked on the charts, and a single timeline that
interleaves events and assertions so "we stopped node-2, and *then* that assertion failed" is
visible rather than inferred.

```bash
nodetester run examples/tornode-devnet.yaml --ci --html report.html
```

The file is entirely self-contained — no CDN, no web fonts, no charting library — so it opens from
a `file://` URL on a machine with no network. Series colours come from a palette validated for
colour-vision separation in both light and dark mode, and every series is identified by a legend
entry, a direct label, and a table row rather than by colour alone.

## Project Structure

```
├── cmd/              # CLI commands (run, status, cleanup)
├── internal/
│   ├── engine/       # The run loop: phases, timeline, cleanup. One implementation.
│   ├── ci/           # Reporter: plain stdout
│   ├── ui/           # Reporter: Bubble Tea TUI
│   ├── chaos/        # Chaos action executors
│   ├── assert/       # Assertion evaluation
│   ├── devnet/       # Preset orchestration (tornode, ethereum, bitcoin, cosmos, solana)
│   ├── docker/       # Docker client, the API interface, and a Fake for tests
│   ├── metrics/      # Event/assertion recording, resource stats, JSON report
│   └── scenario/     # YAML config parser and validation
├── pkg/types/        # Shared data types
└── examples/         # Example scenario files

`ui` and `ci` are both Reporters over `engine`; neither contains any logic for *running* a
scenario. That split exists because they were previously a copy-paste fork that had drifted into
disagreeing about the exit code.
```

## Debugging a failed run

Containers are removed when a run ends, including on Ctrl-C. To keep them for inspection:

```bash
nodetester run scenario.yaml --keep
```

```bash
nodetester logs node-1
```

Presets start their node process in the background and write to a log file inside the container
(`/tmp/tornode.log`, `/data/geth.log`, `/data/simd.log`, …); `logs` finds whichever exists.
Clean up afterwards with `nodetester cleanup`.

## License

MIT

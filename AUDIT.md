# TorNODE — Product Audit

Date: 2026-08-02 · Branch: `claude/blockchain-node-tester-audit-6d2604` · Commit: `d7ab36b`

**Method.** Full read of all 40 source files (22 Go, 18 Python), `go build`/`go vet`/`go test`,
`go mod tidy` diff, a targeted `-race` probe, and a full Python install + `pytest` + `ruff` +
CLI smoke test. **Docker was not running on this machine, so no scenario was executed
end-to-end.** Everything below about runtime behaviour is derived from the code, not observed.
The Docker-dependent findings are marked ⚠ where I could not empirically confirm them.

---

## 1. Verdict

You have **one real product and one empty shell**.

| | LOC | State |
|---|---|---|
| `go-nodes-simulator/` (`nodetester`) | ~3,400 Go | **Real and substantial.** Builds clean, vets clean. 14 chaos actions, 4 devnet presets, assertions, scheduling, a TUI, JSON reports. |
| `blockchain/` (`tornode`) | ~150 Python | **Scaffolding only.** Every method is `raise NotImplementedError`. The CLI crashes on invocation. |

The README's headline promise — *"nodetester drives devnets made of tornode nodes"* — is
**0% built**. There is no `tornode` preset in `presets.go`, no tornode image, no wiring at all.
The two halves of this repo do not touch each other anywhere.

So "finish this product" is really two separate questions, and they have very different answers:

- **`nodetester` is ~80% of a shippable tool** held back by ~8 real bugs, zero tests, and
  badly out-of-date docs.
- **`tornode` is 0% built** and is a multi-week project on its own (consensus + P2P + two RPC
  shims + persistence).

My recommendation, stated up front: **ship `nodetester` as the product.** It is genuinely good
and nothing else on the market does exactly this. Treat `tornode` as a later add-on preset,
not as a co-equal half of v1. More on this in §8.

---

## 2. What actually works (verified)

- `go build ./...` — clean. `go vet ./...` — clean. Go 1.26.1.
- Python package installs, `pytest` passes (1 trivial test), `ruff check` passes.
- Scenario YAML parsing and validation (`internal/scenario/parser.go`) is genuinely thorough —
  per-action required-param checks, repeat/loop field consistency, assertion validation.
- The chaos action set is broad and the `tc netem` / `iptables` implementations look correct
  in isolation: latency, loss, corrupt, reorder, duplicate, bandwidth, partition, heal,
  stress, dns-fail/restore, stop, restart, http.
- Timeline execution with same-timestamp parallel grouping, `every`/`count`/`until` repeats,
  `random(N)` targeting, and `if: node-X.state == exited` conditionals is a nice design.
- The Clique PoA Ethereum devnet (`internal/devnet/ethereum.go`) is the most impressive part:
  account generation, genesis construction with correct `extradata` sealer encoding, `geth init`,
  background start, enode discovery, full-mesh `admin.addPeer`. That is real work.

---

## 3. Correctness bugs

Ranked by how likely they are to bite a user. File:line references are to this commit.

### 3.1 Data race on the assertions slice — **confirmed with `-race`**

`internal/metrics/collector.go:99-100` reads `c.assertions` **outside the mutex**, while
`RecordAssertion` (line 46) writes it under the lock from parallel timeline goroutines. The
`events` slice two lines above is done correctly, which is what makes this an obvious slip.

I reproduced it with a throwaway probe test:

```
WARNING: DATA RACE
Write at 0x00c000037228 by goroutine 9:
  ...metrics.(*Collector).RecordAssertion()  collector.go:49
Previous read at 0x00c000037228 by goroutine 8:
  [the unlocked read pattern from collector.go:99-100]
```

Any scenario with two assertions at the same timestamp can hit this. Fix is two lines.

### 3.2 `RESTARTS` is always `0`, everywhere

`Collector.Snapshot` → `docker.ListNodes` (`internal/docker/client.go:165`), which builds
`NodeStatus` **without `RestartCount`**. The only code that populates it is `InspectNode`
(line 151) — **which has zero callers**. So the `RESTARTS` column in `nodetester status`, in
the TUI results table, in the CI results table, and the `restart_count` field in every
`report.json` is permanently `0`. This is a headline metric for a chaos tool.

### 3.3 The TUI exits `0` even when assertions fail

`internal/ui/run.go:42-46` returns `final.err`, which is only ever set by hard infrastructure
errors. Failed assertions live in `m.assertions` and never reach the exit code. Meanwhile
`internal/ci/runner.go:142-146` correctly returns `ErrAssertionsFailed`.

So `nodetester run scenario.yaml` exits 0 on a failing test and `nodetester run --ci
scenario.yaml` exits 1 on the same test. Two commands, two truths.

### 3.4 Ctrl-C leaks every container and the network ⚠

Both runners install `signal.NotifyContext(..., os.Interrupt)`. On Ctrl-C the context cancels,
`executeTimeline` returns `ctx.Err()`, and both paths **return early past the `cleanup()` call**
(`ci/runner.go:117-119`, `ui/run.go:162-166`). Containers and `nodetester-net` survive.

In the TUI it's worse: `q`/`ctrl+c` calls `tea.Quit` immediately (`ui/model.go:111-113`) while
the scenario goroutine keeps running against Docker with nobody reading its channel.

`nodetester cleanup` exists as the manual escape hatch, but a chaos tool that leaves debris on
interrupt will annoy people fast. Needs a deferred cleanup that runs on a fresh, uncancelled
context.

### 3.5 Panic risk: send on closed channel ⚠

`internal/ui/run.go`. Defers run LIFO: `defer close(ch)` is registered first (line 50) so it
runs **last**; `defer statsCancel()` (line 147) runs before it. But `statsCancel()` only
*signals* — `StatsCollector.loop` may already be inside `poll()` → `onUpdate(...)` →
`ch <- statsUpdateMsg` (line 149). Nothing waits for that goroutine to exit. If it lands after
`close(ch)`, the process panics.

`StatsCollector` has no `Stop()`/`Wait()` and no `sync.WaitGroup`. Small window, real crash.

### 3.6 `expect: failure` + `contains` can never pass

`docker.Exec` returns `"", err` on a non-zero exit code (`internal/docker/client.go:341`) —
it **throws away stdout on failure**. `assert.checkExec` then does the `a.Contains` check
against that empty string (`internal/assert/checker.go:129`). So this assertion is unsatisfiable:

```yaml
- type: exec
  target: node-1
  command: "my-node status"
  expect: failure
  contains: "consensus stalled"
```

Checking *what a failing command printed* is exactly the interesting case for a chaos tool.

### 3.7 Chaos actions silently clobber each other, and there's no way to undo them

Three related problems in `internal/chaos/actions.go`:

- `applyNetem` (line 160) falls back to `tc qdisc change ... netem`, which **replaces the whole
  netem config**. `latency` at 5s then `loss` at 10s gives you loss with *no* latency. The
  comment acknowledges this; the user isn't told.
- `bandwidth` (line 331) runs `tc qdisc del dev eth0 root` first, wiping any netem. And once
  `tbf` is the root qdisc, a later `latency` fails both `add` *and* `change netem` → hard error
  mid-scenario.
- **`heal` only flushes `iptables`** (line 533). There is no action that removes a `tc` qdisc.
  Once you inject latency or loss, it is permanent for the life of the container.

For a tool whose whole job is composable network chaos, this is the biggest *design* bug.

### 3.8 Package-install one-liners always run the install

`ensureIproute2` (line 150), `ensureIptables` (line 553), and the `stress-ng` install (line 253)
all use this shape:

```sh
which tc >/dev/null 2>&1 || apk add --no-cache iproute2 2>/dev/null || apt-get update && apt-get install -y iproute2 2>/dev/null || true
```

`sh` parses `||` and `&&` left-to-right at equal precedence, so this is
`((((which || apk) || apt-get update) && apt-get install) || true)`. When `which tc` **succeeds**,
the left side is true and `apt-get install` **still runs**. On Alpine it fails harmlessly into
`|| true`; on a Debian-based image it runs an unnecessary install with no preceding `apt-get
update`. Every chaos action pays this cost on every invocation.

### 3.9 Custom network is never cleaned up

`cleanup()` hardcodes `"nodetester-net"` in all three places (`ci/runner.go:384`,
`ui/run.go:205`, `cmd/cleanup.go:50`) but `NodeSpec.Network` lets a scenario name its own.
Set `nodes.network: my-net` and the network leaks on every run.

### 3.10 Bitcoin `block_time` is dead config

`BitcoinConfig.BlockTime` is parsed, defaulted to 10 (`internal/devnet/bitcoin.go:25`), and
**never read again**. `examples/bitcoin-regtest.yaml` sets `block_time: 5` and it does nothing.

Worse, the preset mines 101 blocks once during setup (line 168) and then **never mines again** —
there is no miner loop. The example's stated premise, *"Tests block production and peer
connectivity under chaos,"* is false: the chain is frozen for the entire scenario.

### 3.11 Shell injection in the `http` action

`internal/chaos/actions.go:343-431`. The body gets single-quote escaping; **header values do
not** (`--header='%s'` at line 410, `-H '%s'` at line 426), and neither does `url`. A `'` in a
header value breaks out of the quoting into `sh -c`.

Low severity — the YAML is author-written and it's a local test tool — but it's the kind of
thing a security reviewer flags in five seconds, and this is a tool people will point at
CI pipelines.

### 3.12 `cleanup()` at startup nukes *other* runs

Both runners call `cleanup(ctx, dc)` before starting, and it removes **every** container
carrying the `nodetester` label globally. Two concurrent `nodetester run` invocations destroy
each other. Also `ListNodes` matches on key presence only (`client.go:175`), ignoring the value.
Needs a per-run ID label.

---

## 4. Architecture

### 4.1 `ci/runner.go` and `ui/run.go` are a copy-paste fork, and they've already drifted

These two files duplicate ~200 lines: `conditionPattern`, `timelineItem`, `expandEvents`,
`executeTimeline`, `runItem`, `evaluateCondition`, `injectBinary`, `cleanup`, `formatDuration`.
Not "similar" — near-identical.

The drift has already started, which is the proof this hurts:

- `ui/run.go:213` stats the binary before copying it; **`ci/runner.go:354` does not** — CI mode
  gives you a confusing Docker error instead of "file not found".
- §3.3's exit-code inconsistency is the same disease.

This is the single highest-leverage refactor in the codebase: extract one `internal/engine`
package with a small reporter interface (`OnPhase`, `OnEvent`, `OnAssert`), and let `ui` and
`ci` be two implementations of it. Everything else gets easier afterwards — including adding
a web UI, which becomes a third reporter rather than a third fork.

### 4.2 Zero tests

```
?  github.com/tijnverbeek2004/nodetester        [no test files]
?  .../internal/assert                          [no test files]
?  .../internal/chaos                           [no test files]
?  .../internal/ci                              [no test files]
?  .../internal/devnet                          [no test files]
?  .../internal/docker                          [no test files]
?  .../internal/metrics                         [no test files]
?  .../internal/scenario                        [no test files]
?  .../internal/ui                              [no test files]
?  .../pkg/types                                [no test files]
```

Eleven packages, zero test files. Several are trivially testable with no Docker at all:
`scenario.Load`/`validate`, `expandEvents`, `buildGenesis`/`buildExtraData`,
`parseAddressFromKeystoreFile`, `resolveTargets`, `evaluateCondition`, `formatBytes`,
`Duration.UnmarshalYAML`. That's a solid afternoon for maybe 60% coverage of the pure logic.

`docker.Client` is a concrete struct, not an interface, so `chaos`, `assert`, `devnet`, and
`metrics` cannot be tested without a live daemon. Extracting a narrow interface unlocks all of them.

### 4.3 Preset state is thrown away between `Setup` and `WaitForBlocks`

`devnet.WaitForBlocks` (`presets.go:48`) constructs a **brand new** devnet object and re-derives
node names, discarding everything `Setup` learned (eth addresses, container IPs). It works today
only because `WaitForBlocks` happens to need nothing else. `SetupPreset` should return the
devnet, or the interface should be a single stateful object.

### 4.4 Dead code

`InspectNode`, `Collector.WriteReport`, `StatsCollector.Latest()`, and `model.width` all have
zero callers. `m.width` is the telling one — the TUI captures the terminal width and then
lays out everything at hardcoded widths anyway.

### 4.5 Untidy module

`go mod tidy` moves `bubbletea`, `bubbles`, and `lipgloss` out of the indirect block — they're
imported directly by `internal/ui`. Cosmetic, but it means tidy hasn't been run since the TUI
was written. Also 20 uses of `lipgloss.Style.Copy()` in `ui/model.go`, deprecated in lipgloss v1
(Style is a value type; just assign).

### 4.6 Security / resource posture

- Every container gets `CapAdd: NET_ADMIN` unconditionally (`docker/client.go:114`), even for
  scenarios with no network chaos. Should be opt-in based on the actions actually used.
- No CPU/memory limits on any container. `count: 50` plus the `stress` action can take down the
  host, and `stress` has no cgroup cap at all.
- Bitcoin RPC creds are hardcoded `nodetester:nodetester` with `-rpcallowip=0.0.0.0/0`
  (`devnet/bitcoin.go:72-73`). Fine on an isolated bridge network, bad if anyone ever binds it
  to a host port.

---

## 5. The `blockchain/` half

Blunt version: **there is nothing here yet.** ~150 lines, and every method that does work raises:

- `Transaction.hash`, `Transaction.is_valid` — `NotImplementedError`
- `Block.hash` — `NotImplementedError`
- `ChainState.apply_block` — `NotImplementedError`
- `ProofOfAuthority.propose_block`, `.validate_block` — `NotImplementedError`
- `GossipNetwork.start`, `.connect`, `.broadcast` — `NotImplementedError`
- `Node.run` — `NotImplementedError`
- `cli.main` — `NotImplementedError` (verified: the installed `tornode-node` entrypoint crashes)
- `eth_compat.py` / `sol_compat.py` — an empty `APIRouter()` each, zero routes

The module boundaries and the docstrings explaining *why* PoA and *why* flood gossip are good —
that's real design thinking and worth keeping. But `blockchain/README.md` saying "Scaffolding
only" undersells how far off this is. Realistically: core types + PoA + gossip + eth RPC subset +
multi-node run is **2–4 weeks of focused work**, and that's before persistence.

Two concrete issues in what does exist:

- **`blockchain/docker/Dockerfile` can't be built the obvious way.** It does
  `COPY blockchain/pyproject.toml blockchain/`, so the build context must be the **repo root**,
  not the Dockerfile's directory: `docker build -f blockchain/docker/Dockerfile .`. That's
  documented nowhere. And the resulting image's entrypoint crashes immediately (see above).
- **`pyproject.toml` declares `pytest-asyncio` but sets no `asyncio_mode`.** Every async test
  you write will be silently skipped until you add `[tool.pytest.ini_options] asyncio_mode = "auto"`.
  Worth fixing now, before you write the tests that would be skipped.

---

## 6. Docs and CI

**The `nodetester` README documents roughly a third of the tool.** It lists **5** chaos actions;
there are **14**. Completely absent from the docs:

- 9 chaos actions: `loss`, `corrupt`, `reorder`, `duplicate`, `stress`, `dns-fail`,
  `dns-restore`, `bandwidth`, `http`
- The entire **assertions** system
- **CI mode** (`--ci`) and its exit-code contract
- Event **scheduling**: `every`, `count`, `until`, `if`, `random(N)`
- Three of four **presets** — bitcoin, cosmos, solana are invisible
- **Resource stats** collection and the `stats` block in the report

Other doc problems:

- Install instructions clone `github.com/tijnverbeek2004/go-nodes-simulator`, which is now a
  subtree of this repo. Broken as written.
- The sample `report.json` shows `"restarts"`; the actual JSON tag is `"restart_count"`.
  (And per §3.2 it's always 0 anyway.)
- Root `README.md` and `ROADMAP.md` describe the tornode↔nodetester integration as the point of
  the project. A visitor reading top-down hits the empty half first. That ordering costs you.

**CI:** `.github/workflows/blockchain-ci.yml` covers `blockchain/**` only — ruff + one trivial
pytest. **There is no Go CI at all.** The 3,400-line half that actually works has no build check,
no vet, no `-race`, no lint. That's exactly backwards, and it's why §3.1 shipped.

---

## 7. Product gaps

Missing pieces that separate "my tool" from "a tool":

| Gap | Why it matters |
|---|---|
| No `heal` for `tc` (§3.7) | Can't run recovery scenarios — the most interesting half of chaos testing |
| No scenario `name`/`description` field | Reports have no identity; can't tell two `report.json`s apart |
| No `nodetester validate <file>` | Can't lint a scenario without spinning up Docker |
| No `nodetester logs <node>` | Node logs go to `/data/geth.log` etc. and die with the container |
| No `--keep` / `--no-cleanup` | Can't post-mortem a failed run; cleanup is unconditional |
| No global `--timeout` | A wedged scenario hangs forever |
| No HTML report | `.gitignore` already lists `report.html` and `internal/report/*.tmp` — you clearly intended this |
| No `nodetester init` | Nothing to bootstrap a first scenario from |
| `http` action can't assert status codes | Comment at `actions.go:439` admits it; only exit-code granularity |
| Report has no timeline/duration | You collect timestamps but never compute elapsed or correlate stats to events |

---

## 8. On adding UI

You asked for UI. Three honest observations before you pick a direction:

**The TUI is already good.** Phased progress, live event timeline, live per-node CPU/mem/net,
formatted results tables. It's not the weak part of this product. Its real limitations are
narrow: no `tea.WithAltScreen()`, no viewport/scrolling (a 50-node run with 30 events overflows
the terminal and thrashes on redraw), fixed column widths ignoring `m.width`, and no
post-run interactivity.

**The highest-value UI is the HTML report, not a dashboard.** You already collect everything it
needs — per-node stats time series, event records with timestamps, assertion results. A
self-contained `report.html` with a timeline chart, chaos events as annotations, and a
pass/fail summary would be *the* artifact people paste into a PR or a Slack channel. Your own
`.gitignore` says you were already thinking this. It's also the cheapest: one template, one
`--format html` flag, no server, no new runtime surface.

**A live web dashboard is a bigger commitment than it looks** — an HTTP server, a WebSocket
event stream, a JS build step, and CORS/port/lifecycle handling. Worth doing *after* the §4.1
engine refactor, because then it's a third reporter implementation instead of a third fork of
the timeline loop. Doing it before means writing that loop a third time.

So: **§4.1 refactor → HTML report → (optional) live dashboard.** Happy to go straight at the
dashboard if that's what you want, but I'd be doing the refactor first regardless.

---

## 9. Recommended sequence

**Phase 1 — stop the bleeding (~1 day).** The bugs that make it look unfinished.
1. Fix the data race (§3.1) — two lines
2. Populate `RestartCount` (§3.2) — makes a headline metric real
3. Make the TUI exit non-zero on assertion failure (§3.3)
4. Cleanup on interrupt, via a deferred uncancelled context (§3.4)
5. `StatsCollector.Stop()` with a `WaitGroup`; close `ch` only after it returns (§3.5)
6. Add a Go CI workflow: `build`, `vet`, `test -race`. **Do this first** — it's what catches the next §3.1.

**Phase 2 — make it trustworthy (~2 days).**
7. Extract `internal/engine`; `ui` and `ci` become reporters (§4.1)
8. Extract a `docker.API` interface for testability (§4.2)
9. Tests for the pure logic — parser, `expandEvents`, genesis, target resolution
10. `go mod tidy`, drop the deprecated `.Copy()` calls

**Phase 3 — make it composable (~2 days).**
11. `heal` that also removes `tc` qdiscs; make netem actions compose instead of clobber (§3.7)
12. Preserve stdout on failed `Exec` so `expect: failure` + `contains` works (§3.6)
13. Fix the `||`/`&&` install one-liners (§3.8)
14. Per-run label instead of a global `nodetester` label (§3.12)
15. Custom-network cleanup (§3.9)

**Phase 4 — make it a product (~3 days).**
16. Rewrite the README to cover all 14 actions, assertions, CI mode, scheduling, all 4 presets
17. HTML report (§8)
18. `validate`, `logs`, `--keep`, `--timeout`, scenario `name`
19. Either implement bitcoin's miner loop or drop the dead `block_time` and fix the example's claim (§3.10)

**Phase 5 — `tornode`, as its own project.** Follow the existing ROADMAP order. Do not block
any of Phases 1–4 on it.

---

## 10. Two things I could not verify

1. **No end-to-end run.** Docker wasn't running on this machine. Every runtime claim about
   container behaviour, the devnet presets, and the chaos actions is from reading the code.
   The preset setups in particular (geth/bitcoind/simd/solana-test-validator command lines,
   image tags, version compatibility) need a live run to confirm — that's where I'd expect to
   find bugs I couldn't see statically.
2. **Whether the four presets still work against current upstream images.**
   `ruimarinho/bitcoin-core:latest` and `ghcr.io/cosmos/simapp:latest` are unpinned `latest`
   tags — those *will* break silently as upstream moves. `ethereum/client-go:v1.13.15` and
   `solanalabs/solana:v1.18.26` are pinned, which is correct; do the same for the other two.

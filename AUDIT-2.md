# TorNODE — second audit

Date: 2026-08-03 · Commit: `2e2467e`

The [first audit](AUDIT.md) covered inherited code. This one covers what was
built since — including, mostly, my own work, which is where the unexamined risk
now lives. Findings are ranked; every one was verified, not inferred.

## Where the project stands

| | Then | Now |
|---|---|---|
| Go (non-test) | ~3,400 | 6,471 |
| Go tests | **0 lines** | 1,227 |
| Python (non-test) | ~150 (all stubs) | 2,836 |
| Python tests | 4 lines | 1,954 |
| CI | Python only | Python + Go + image publish |

Go coverage by package:

```
internal/report    88.5%      internal/metrics   49.0%
internal/assert    82.1%      internal/engine    19.8%
pkg/types          78.0%      cmd / ci / devnet / docker / scenario / ui   0.0%
internal/chaos     63.7%
```

Both halves work and are connected. The gaps below are real but none of them
block using the thing.

---

## Findings

### 1. Chart colours cycle after 5 series — `internal/report`

`maxChartSeries = 8` but the palette defines five CSS slots, and the JS indexes
with `COLORS[i % COLORS.length]`. A 6th node is drawn in slot 1's colour: two
lines the same colour, a legend that cannot disambiguate them.

This is the exact anti-pattern the palette guidance names — *assign categorical
hues in fixed order, never cycled*. The reference palette has eight validated
slots; only five were transcribed.

**Fix:** add slots 6–8 (green `#008300`, violet `#4a3aa7`/`#9085e9`, red
`#e34948`/`#e66767`) to both light and dark blocks, or drop `maxChartSeries` to
5. Adding them is right — the palette validates all eight on the adjacent
pairlist, which is what a line chart uses.

### 2. Impairment state races — `internal/chaos/actions.go`

`mutateNetem` computes the new state under the mutex and then calls `applyNetem`
**outside** it:

```go
e.mu.Lock()
state := e.netem[target]
mutate(&state)
e.netem[target] = state
e.mu.Unlock()

return e.applyNetem(ctx, target, state.args()...)   // <- unguarded
```

The engine deliberately runs same-timestamp timeline items in parallel, so two
actions on one node interleave: A computes `{delay}`, B computes `{delay,loss}`,
B applies, then A applies `{delay}` last — silently discarding the loss. Both
actions report success.

This is the same class of bug as the original audit's §3.1, reintroduced by the
fix for §3.7.

**Fix:** hold the lock across the apply, or serialise per target. A per-target
mutex is better than one global lock, since applying netem shells into a
container and is slow.

### 3. Reference client livelocks on a redundant sync response

`examples/refclient`, `blocks` handler: it re-requests whenever the response was
non-empty, regardless of whether the height advanced. A peer that returns blocks
we already have puts the client in a tight request/response loop, spamming the
peer forever.

**Fix:** only re-request when the height actually moved.

```go
before, _, _, _ := c.snapshot()
for _, b := range p.Blocks { c.accept(b) }
after, _, _, _ := c.snapshot()
if after > before { /* request again */ }
```

Worth adding to PROTOCOL.md §4 too — it is the mirror of the gap-detection
warning already there, and equally easy to get wrong.

### 4. Every error prints twice

```
$ nodetester validate bad.yaml
Error: 1 of 1 scenario(s) failed validation
1 of 1 scenario(s) failed validation
```

Cobra prints the error, then `cmd.Execute()` prints it again. `SilenceErrors` is
set only inside `run`'s handler for the assertion case.

**Fix:** set `SilenceErrors: true` on `rootCmd` and let `Execute` be the only
thing that prints.

### 5. `--timeout` reports a Go internal, not a user message

Aborting shows `context deadline exceeded`. Correct, unhelpful.

**Fix:** in `engine.Run`, wrap the deadline case as
`run exceeded the --timeout of 8s`.

### 6. Reference client's backoff never resets

`run()` doubles the redial delay and never resets it after a successful session,
so a client that reconnects repeatedly ends up at the 10s ceiling permanently.
Cosmetic, but it is a reference implementation — people will copy it.

### 7. Engine mutates the scenario it is given

`engine.run` writes `sc.Nodes.Image` and `sc.Nodes.NetAdmin` on the caller's
struct. Harmless for a one-shot CLI; it means `Engine.Run` cannot be called
twice, and a future server mode or table-driven test would see leakage.

### 8. Six packages still have no tests

`cmd`, `ci`, `ui`, `devnet`, `docker`, `scenario` — 0.0%. `scenario` is the
worst omission: it is pure validation logic with no Docker dependency, it is the
first thing every run touches, and it is trivially testable. `devnet` is now
testable too via `docker.Fake`.

`internal/engine` at 19.8% is misleading — the timeline logic is covered, the
orchestration in `Run` is not.

### 9. Carried over, still open

- The other four presets (`ethereum`, `bitcoin`, `cosmos`, `solana`) lose their
  node process on `docker restart`. Only `tornode` was converted, deliberately:
  the mechanism is backward-compatible and converting presets blind is how
  working things break.
- Concurrent runs collide on container **names**, not just the label.
- Solana's account model.
- `devnet.WaitForBlocks` rebuilds each preset from scratch, discarding `Setup`'s
  state (first audit §4.3).
- Scenarios have no `name`/`description`, so two reports are indistinguishable.
- TUI is fixed-width with no scrolling; `model.width` is captured and unused.
- `Collector.WriteReport` and `StatsCollector.Latest()` have no callers.

### 10. Not verified

- **CI status on `2e2467e`** — GitHub's API rate-limited unauthenticated
  polling. Everything was verified locally; CI itself is unconfirmed for this
  commit.
- **The GHCR package is still private** until someone flips it in the repo's
  Packages settings. `preset: tornode` works for the repo owner and nobody else
  until then.
- **The image-publish workflow has never completed** in view — the multi-arch
  arm64 build under QEMU is slow and has not been observed succeeding.

---

## Suggested order

**A — correctness, half a day.** Findings 2, 3, 4, 5, 6. Two are silent-wrong-
answer bugs; the other three are papercuts on paths users hit on their first
mistake.

**B — the chart, an hour.** Finding 1. Self-contained.

**C — tests, a day.** Finding 8, starting with `scenario` and `devnet`.

**D — the restart fix for the remaining presets, a day.** Mechanical per preset,
but each needs verifying against its real image. `ethereum` and `bitcoin` are
testable locally; `cosmos` and `solana` pull large images.

**E — the structural one, a day or two.** Concurrent runs (per-run name
prefixing). Changes how scenarios name targets, so it wants a deliberate design
pass rather than a patch.

# Roadmap

## blockchain/ (tornode, Python)

1. **Done** — Core types: `Transaction`, `Block`, `ChainState.apply_block`, genesis config.
   Ethereum-native crypto (secp256k1 + keccak-256 + 20-byte addresses) so the RPC shim is a
   pass-through rather than a lossy translation.
2. **Done** — Proof-of-Authority: block proposal on a timer, signature validation, fork choice.
   Rotation is by **time slot rather than block height**, so a dead validator's turn lapses
   instead of halting the chain forever. See [blockchain/README.md](blockchain/README.md#design-choices).
3. **Done** — P2P gossip: peer connect/handshake (with genesis-hash matching), block & tx
   propagation, static bootnode list, backoff redial, and chain sync for late joiners.
4. **Done** — RPC: `eth_*` covering blockNumber, getBalance, getTransactionCount,
   sendRawTransaction (legacy *and* EIP-1559), getTransactionByHash, getTransactionReceipt,
   getBlockByNumber/Hash, plus `net_*`/`web3_*`. Verified end to end against stock `web3.py`.
5. **Partial** — Solana RPC. The chain-level methods (getSlot, getBlockHeight, getLatestBlockhash,
   getHealth, getVersion, getEpochInfo, …) are implemented and read real state. The account-level
   methods (getBalance, getAccountInfo, sendTransaction) return an explicit "not implemented"
   error, because they need Solana's base58/ed25519 account model — which is a real design
   decision (second account model in the chain, vs. a lossy address mapping that would make
   `getBalance` and `eth_getBalance` disagree), not a coding task.
6. **Done** — Multi-node local run: 3–4 validators via Docker or plain processes; blocks propagate
   and every node converges on one head. Covered by `tests/test_network.py` and a CI smoke test
   that stands up a real 3-container devnet.
7. **Done** — Persistence: opt-in sqlite store behind `--data-dir` (stdlib, no new dependency).
   Replayed blocks are re-validated rather than trusted, and a data directory is bound to its
   chain's genesis hash so pointing a node at the wrong one fails loudly instead of producing a
   node that silently rejects every block it receives. Verified by restarting a single-node
   container with no peers available to sync from.

## go-nodes-simulator/ (nodetester, Go)

Findings from the full audit in [AUDIT.md](AUDIT.md) — bug references below point there.

### Correctness — **all done**

Every item below is fixed and verified; several were confirmed against live Docker rather than
only in tests.

1. **Done** — Go CI (`build`, `vet`, `test -race`, tidy check). There was none; a data race
   shipped as a direct result.
2. **Done** — `go mod tidy` (bubbletea/bubbles/lipgloss were mislabelled indirect).
3. **Done** — Data race on the assertions slice (AUDIT §3.1).
4. **Done** — `RESTARTS` always 0 (AUDIT §3.2). Two bugs in one: `Snapshot` never read the
   inspect data, *and* Docker's `RestartCount` only counts restart-**policy** restarts, never an
   explicit `docker restart`. nodetester now counts its own and adds Docker's on top.
5. **Done** — TUI exits non-zero on failing assertions (AUDIT §3.3), matching `--ci`.
6. **Done** — Cleanup on interrupt (AUDIT §3.4) and an ordered stats-collector shutdown
   (AUDIT §3.5).
7. **Done** — Exec output preserved on failure, so `expect: failure` + `contains:` works
   (AUDIT §3.6); install one-liner precedence (§3.8); custom-network cleanup (§3.9); http
   quoting (§3.11).
8. **Done** — Chaos actions run as root, so network chaos works against images that drop
   privileges. Found by running the tornode preset, whose image runs unprivileged.

### Structure — **done**

9. **Done** — One `internal/engine`; `ui` and `ci` are reporters over it (AUDIT §4.1).
10. **Done** — `docker.API` interface plus a `Fake`, so `chaos`/`assert`/`metrics`/`engine` have
    real unit tests (AUDIT §4.2).
11. **Done** — netem impairments compose instead of clobbering, and `heal` clears `tc` qdiscs
    (AUDIT §3.7).

### tornode integration — **done**

12. **Done** — `tornode` preset in
    [internal/devnet/tornode.go](go-nodes-simulator/internal/devnet/tornode.go), wired into
    `DefaultImageForPreset`, `SetupPreset`, and `WaitForBlocks`.
13. **Done** — [examples/tornode-devnet.yaml](go-nodes-simulator/examples/tornode-devnet.yaml):
    kills two of four validators, asserts the chain is still *advancing*, restarts one, layers
    latency and loss, heals, and finishes with a real `eth_chainId` call. 6/6 assertions pass.
14. **Done** — Custom binary injection against a real client: see item 20.
14b. **Done** — Preset nodes now survive `docker restart`. They are started by exec'ing into an
    already-running container, so a restart brought back the idle keep-alive command and *not*
    the chain process: the container reported `running` while the node inside it was gone, and
    every restart assertion in every preset scenario passed against a dead node. Presets now
    write a start script the container's own command execs, so a restart relaunches the node.
    Currently wired for `tornode`; the mechanism is backward-compatible, so the other four
    presets are unaffected until each is converted and verified.

### Product & safety — done

15. **Done** — HTML report via `--html` (AUDIT §8): summary tiles, CPU/memory charts with chaos
    events marked on them, and a merged event/assertion timeline. Self-contained — no CDN, no
    fonts, no charting library — so it opens from `file://` with no network.
16. **Done** — `nodetester validate`, `nodetester logs`, `--timeout`, `--keep` (AUDIT §7).
17. **Done** — Bitcoin mines on a `block_time` loop. It previously froze at height 101 after
    setup, which made `block_time` dead config and any "block production under chaos" assertion
    measure nothing (AUDIT §3.10).
18. **Done** — Per-container resource limits (`nodes.resources`) with a default process cap, and
    `NET_ADMIN` granted only to scenarios that use a network-chaos action rather than to every
    container unconditionally (AUDIT §4.6).
19. **Done** — The tornode image is published to GHCR by CI, so `preset: tornode` needs no manual
    build step. Free and unlimited for public repositories.

### Bring your own client — done

20. **Done** — Bring your own node client. [blockchain/PROTOCOL.md](blockchain/PROTOCOL.md)
    specifies the wire protocol; `tests/test_protocol_spec.py` re-implements every hashing rule
    from the document and fails the build if spec and code drift;
    [refclient](blockchain/examples/refclient) is an independent client written against the
    document alone; and `examples/tornode-conformance.yaml` injects it into a devnet, kills
    validators and its bootnode, degrades the link, and asserts it stayed synced with zero
    rejected blocks. 5/5.

    Writing it found three real bugs: a client that ignores non-consecutive gossiped blocks wedges
    permanently (now called out in §4), preset nodes did not survive `docker restart` (see below),
    and binary injection silently started nothing on non-root images.
### Still open

21. Concurrent runs collide (AUDIT §3.12). Containers are named `node-1..N`, so two simultaneous
    runs clash on the names themselves, not merely the shared label. The real fix is per-run name
    prefixing, which changes how scenarios reference targets — worth doing deliberately rather
    than patching around.
22. Solana's account model (blockchain item 5 above).
23. The other four presets (`ethereum`, `bitcoin`, `cosmos`, `solana`) still lose their node
    process on `docker restart` — see 14b. The fix is mechanical (write a start script instead of
    exec'ing the launch command) but each needs verifying against its real image, and converting
    presets blind is how working things break.
24. Smaller leftovers: `devnet.WaitForBlocks` still rebuilds each preset from scratch, discarding
    what `Setup` learned (AUDIT §4.3); scenarios have no `name`/`description`, so two reports are
    indistinguishable; the TUI is fixed-width with no scrolling (`model.width` is captured and
    unused); `Collector.WriteReport` and `StatsCollector.Latest()` have no callers; `cmd`, `ci`,
    `ui`, `devnet`, `docker`, and `scenario` still have no tests.

## Hosting a public devnet for free

Not started — deliberately deferred. No paid infra, ever. Candidates to revisit once there's
something worth keeping online:

- Scheduled short-lived devnets on free GitHub Actions minutes (public repo = unlimited), good for
  demos and CI, not 24/7
- A free-tier always-on VM (e.g. Oracle Cloud's free tier) for a persistent public devnet
- Self-hosting on a machine you already own

## Integration goal

A working loop of: write a node client → point it at a local tornode devnet → run it through
nodetester chaos scenarios → see how it holds up under stop/restart/latency/partition.

**This loop now works.** `nodetester run examples/tornode-devnet.yaml` builds a four-validator
tornode devnet, kills validators, degrades links, and asserts the chain survives it — including a
stock Ethereum JSON-RPC call against a node mid-chaos.

One half of the loop is still missing, though. "Point *your* client at it" works today for an
Ethereum RPC client — stock `web3.py` drives a devnet unmodified — but not for a client that wants
to *join* the network as a peer, because the gossip protocol has no spec. That is item 20, and
it is the last structural gap between what this repo does and what the first paragraph promises.

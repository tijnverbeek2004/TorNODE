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
7. **Not started** — Persistence: swap in-memory state for a simple on-disk store (sqlite) so nodes
   survive restarts from disk rather than re-syncing from peers.

## go-nodes-simulator/ (nodetester, Go)

Findings from the full audit in [AUDIT.md](AUDIT.md) — bug references below point there.

### Correctness (do first)

1. **Done** — Add Go CI (`build`, `vet`, `test -race`, tidy check). There was none; a data race
   shipped as a direct result.
2. **Done** — `go mod tidy` (bubbletea/bubbles/lipgloss were mislabelled indirect).
3. Fix the data race on the assertions slice (AUDIT §3.1) — unguarded read in
   `internal/metrics/collector.go:99`.
4. Populate `RestartCount` (AUDIT §3.2). `InspectNode` is the only thing that sets it and has zero
   callers, so `RESTARTS` reads 0 everywhere — **confirmed against a live run**.
5. Make the TUI exit non-zero when assertions fail (AUDIT §3.3); today `--ci` and the TUI disagree.
6. Clean up containers on interrupt (AUDIT §3.4) and stop the stats collector before closing the
   TUI channel (AUDIT §3.5).

### Structure

7. Extract one `internal/engine` package; `ui` and `ci` become reporters over it. They are
   currently a ~200-line copy-paste fork that has already drifted (AUDIT §4.1).
8. Extract a `docker.API` interface so `chaos`/`assert`/`devnet`/`metrics` are testable without a
   daemon; add tests for the pure logic (AUDIT §4.2). Eleven packages, zero test files today.
9. Make netem chaos actions compose instead of clobber, and give `heal` a way to remove `tc`
   qdiscs — right now injected latency is permanent (AUDIT §3.7).

### tornode integration

10. Add a `tornode` preset mirroring the existing `ethereum`/`bitcoin`/`cosmos`/`solana` presets in
    [internal/devnet/presets.go](go-nodes-simulator/internal/devnet/presets.go), wired into
    `DefaultImageForPreset` and `SetupPreset`. The node image and its no-coordination bootstrap
    (`--dev-validators N --node-index I`) already exist.
11. `WaitForBlocks` for the preset — poll `GET /status` and wait for `height > 0`.
12. Scenario examples running chaos against a tornode devnet.
13. (Later) custom binary injection pointed at a user's own client speaking tornode's RPC/gossip.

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

Steps 1–4 and 6 of the blockchain half are done, so the devnet end of that loop exists today. What
remains is wiring nodetester to drive it (Go items 10–12).

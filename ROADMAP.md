# Roadmap

## blockchain/ (tornode, Python)

1. Core types: `Transaction`, `Block`, `ChainState.apply_block`, genesis config
2. Proof-of-Authority: block proposal on a timer, signature validation, fork choice (longest valid chain from the fixed validator rotation)
3. P2P gossip: peer connect/handshake, block & tx propagation, basic peer discovery (static bootnode list first)
4. RPC: implement enough of `eth_*` (blockNumber, getBalance, sendRawTransaction, getTransactionByHash, getBlockByNumber) to satisfy a basic Ethereum client
5. RPC: implement enough of Solana's RPC (getBalance, getSlot, getLatestBlockhash, sendTransaction) to satisfy a basic Solana client
6. Multi-node local run: docker-compose or plain processes, 3-4 validators, confirm blocks propagate and finalize
7. Persistence: swap in-memory state for a simple on-disk store (sqlite or leveldb) so nodes survive restarts

## go-nodes-simulator/ (nodetester, Go)

1. Add a `tornode` preset (mirrors the existing `ethereum`/`bitcoin`/`cosmos`/`solana` presets in
   [go-nodes-simulator/internal/devnet/presets.go](go-nodes-simulator/internal/devnet/presets.go)):
   a Docker image running `tornode-node`, wired into `DefaultImageForPreset` and `SetupPreset`
2. `WaitForBlocks` support for the `tornode` preset, so scenarios can wait for the PoA chain to start producing blocks
3. Scenario examples under `go-nodes-simulator/examples/` that run chaos against a tornode devnet
4. (Later) custom binary injection pointed at a user's own node client speaking tornode's RPC/gossip protocol

## Hosting a public devnet for free

Not started — deliberately deferred. No paid infra. Candidate options to revisit once there's
something worth keeping online:

- Run scheduled short-lived devnets via free GitHub Actions minutes (public repo = unlimited free minutes), good for demos/CI, not 24/7
- A free-tier always-on VM (e.g. Oracle Cloud's free tier) if/when we want a persistent public devnet
- Self-hosting on a machine you already own

## Integration goal

A working loop of: write a node client → point it at a local tornode devnet → run it through
nodetester chaos scenarios → see how it holds up under stop/restart/latency/partition.

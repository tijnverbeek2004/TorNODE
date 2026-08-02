# TorNODE

A free, always-improving playground for testing your own blockchain node clients.

TorNODE has two parts that live together in this repo:

- **[blockchain/](blockchain/)** — `tornode`, a small Proof-of-Authority blockchain written in
  Python. It's the network you test against: bring your own Ethereum- or Solana-style node
  client and point it at a TorNODE devnet.
- **[go-nodes-simulator/](go-nodes-simulator/)** — `nodetester`, a Go CLI that spins up Docker
  containers running node clients (yours, or presets like `ethereum`/`bitcoin`/`cosmos`/`solana`)
  and throws chaos at them — stop/restart, latency, network partitions — while collecting results.

The plan: `nodetester` drives devnets made of `tornode` nodes (and eventually your custom node
binaries), so you get a real, if small, network to develop and chaos-test a client against —
without needing to run real Ethereum/Solana infrastructure or spend any money.

## Why

Testing a from-scratch node implementation against mainnet or a heavyweight testnet is slow,
resource-hungry, and often costs money (RPC providers, cloud VMs). TorNODE aims to be small
enough to run for free (a laptop, a free-tier VM, GitHub Actions) while still being a real,
running, multi-node network with actual consensus and gossip — not a mock.

Everything here is free by construction: MIT/Apache dependencies, freely-pullable images, and a
footprint that fits on hardware you already have or can get for nothing.

## Try it in 30 seconds

Bring up a real 3-validator devnet:

```bash
cd blockchain && docker build -f docker/Dockerfile -t tornode:latest .
```

```bash
docker network create tornode-net && for i in 0 1 2; do docker run -d --name tor-$i --network tornode-net -p $((8545+i)):8545 tornode:latest --node-id node-$i --listen 0.0.0.0:26656 --rpc 0.0.0.0:8545 --dev-validators 3 --node-index $i --block-time 1.0 $(for j in 0 1 2; do [ $i -ne $j ] && echo -n "--bootnode tor-$j:26656 "; done); done
```

Then point anything that speaks Ethereum JSON-RPC at `http://127.0.0.1:8545`:

```bash
curl -s -X POST http://127.0.0.1:8545 -H 'content-type: application/json' -d '{"jsonrpc":"2.0","id":1,"method":"eth_blockNumber","params":[]}'
```

Tear it down with:

```bash
docker rm -f tor-0 tor-1 tor-2 && docker network rm tornode-net
```

## Status

**`blockchain/` (tornode) — working.** Multi-node PoA consensus, WebSocket gossip, chain sync,
and an Ethereum JSON-RPC verified end to end against stock `web3.py`. A validator can be killed
and the chain keeps producing; restart it and it resyncs. 138 tests. Solana RPC is partially
implemented and says so explicitly rather than guessing. Persistence is still to do.

**`go-nodes-simulator/` (nodetester) — working, with known bugs.** ~3,400 lines of real chaos
tooling: 14 chaos actions, 4 devnet presets, assertions, scheduling, a TUI, JSON reports. A full
audit is in [AUDIT.md](AUDIT.md); the findings are sequenced into [ROADMAP.md](ROADMAP.md). CI now
covers it (it previously had none).

**Not yet connected.** nodetester cannot drive a tornode devnet yet — that's the next milestone
(ROADMAP, Go items 10–12). The node image and its zero-coordination bootstrap already exist, so
it is mostly wiring.

See [ROADMAP.md](ROADMAP.md) for the full picture.

## Repo layout

```
TorNODE/
  blockchain/            # tornode: the Python PoA blockchain
  go-nodes-simulator/    # nodetester: the Go chaos-testing CLI (full history preserved)
  AUDIT.md               # full audit of both halves
  ROADMAP.md
```

## License

MIT — see [LICENSE](LICENSE).

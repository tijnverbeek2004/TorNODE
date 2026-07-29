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

## Status

Early scaffolding — see [ROADMAP.md](ROADMAP.md) for what's built vs. planned.

## Repo layout

```
TorNODE/
  blockchain/            # tornode: the Python PoA blockchain
  go-nodes-simulator/    # nodetester: the Go chaos-testing CLI (full history preserved)
  ROADMAP.md
```

## License

MIT — see [LICENSE](LICENSE).

# tornode (Python blockchain)

A small, runnable blockchain used as a target for testing hand-written Ethereum/Solana-style
node clients. It is not meant to compete with real chains — it's meant to be simple enough to
read end-to-end, cheap enough to run for free, and compatible enough (via RPC shims) that
existing tooling can point at it.

## Design choices

- **Consensus:** Proof-of-Authority to start ([tornode/consensus/poa.py](tornode/consensus/poa.py)) — a
  fixed validator set takes turns proposing blocks on a timer. No staking/mining, deterministic,
  cheap to run on free-tier hardware.
- **Networking:** flood-gossip over WebSockets ([tornode/network/p2p.py](tornode/network/p2p.py)), sized
  for devnets (a handful to a few dozen nodes), not internet-scale.
- **RPC:** a FastAPI server exposing subsets of the Ethereum JSON-RPC
  ([tornode/rpc/eth_compat.py](tornode/rpc/eth_compat.py)) and Solana JSON-RPC
  ([tornode/rpc/sol_compat.py](tornode/rpc/sol_compat.py)) APIs, so existing client code and
  [go-nodes-simulator](../go-nodes-simulator)'s `ethereum` preset can talk to a tornode devnet
  with no changes on their end.

## Layout

```
tornode/
  core/        # Block, Transaction, ChainState, Mempool
  consensus/   # Proof-of-Authority block proposal/validation
  network/     # Gossip P2P layer, Node process
  rpc/         # FastAPI server + eth/sol-compatible endpoint shims
  cli.py       # `tornode-node` entrypoint
```

## Status

Scaffolding only — types and module boundaries are in place, core logic is not implemented yet.
See the root [ROADMAP.md](../ROADMAP.md) for build order.

## Dev setup

```bash
cd blockchain
python -m venv .venv && .venv/Scripts/activate   # or source .venv/bin/activate on Linux/Mac
pip install -e ".[dev]"
pytest
```

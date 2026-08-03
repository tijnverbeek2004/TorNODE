# tornode (Python blockchain)

A small, runnable blockchain used as a target for testing hand-written Ethereum/Solana-style
node clients. It is not meant to compete with real chains — it's meant to be simple enough to
read end-to-end, cheap enough to run for free, and compatible enough (via RPC shims) that
existing tooling can point at it.

**It runs.** A multi-node devnet produces blocks, gossips them, survives validators dying, and
serves an Ethereum JSON-RPC that stock `web3.py` drives with no middleware and no patches.

## Quick start

Three validators, no config files, no key distribution:

```bash
docker build -f docker/Dockerfile -t tornode:latest .
```

```bash
docker network create tornode-net && for i in 0 1 2; do docker run -d --name tor-$i --network tornode-net -p $((8545+i)):8545 tornode:latest --node-id node-$i --listen 0.0.0.0:26656 --rpc 0.0.0.0:8545 --dev-validators 3 --node-index $i --block-time 1.0 $(for j in 0 1 2; do [ $i -ne $j ] && echo -n "--bootnode tor-$j:26656 "; done); done
```

```bash
curl -s http://127.0.0.1:8545/status
```

```json
{"node_id":"node-0","address":"0x4317…","chain_id":7777,"height":10,
 "head":"0x42cd9bfc…","peers":2,"pending":0,"is_validator":true}
```

Or without Docker:

```bash
tornode-node --node-id node-0 --dev-validators 1 --node-index 0
```

To prove Ethereum compatibility end to end — three node processes driven by real `web3.py`:

```bash
python examples/web3_demo.py
```

## Writing your own node client

[PROTOCOL.md](PROTOCOL.md) is the full P2P wire spec — handshake, message
envelope, gossip, sync, and the exact hashing and signing rules. Every hashing
claim in it is checked against the implementation by
[tests/test_protocol_spec.py](tests/test_protocol_spec.py), which re-implements
the spec from the document text and fails the build if the two drift.

[examples/refclient](examples/refclient) is a ~350-line client written against
that document and nothing else — separate Go module, no shared code, hand-rolled
RLP and keccak. It is evidence the spec is followable: if the document were
wrong, that program could not sync.

To chaos-test your own client, point
[tornode-conformance.yaml](../go-nodes-simulator/examples/tornode-conformance.yaml)
at your binary instead.

## Design choices

- **Consensus:** Proof-of-Authority ([tornode/consensus/poa.py](tornode/consensus/poa.py)) — a fixed
  validator set takes turns proposing blocks. No staking or mining, deterministic, cheap on
  free-tier hardware.

  Rotation is by **time slot, not block height**. Height-based rotation
  (`validators[height % n]`) deadlocks permanently the moment the validator whose turn it is goes
  offline. Slot-based rotation gives each validator a wall-clock window; a missed window simply
  lapses and the next validator takes the following one. That is what makes "kill one of four
  validators and watch the chain keep going at 3/4 rate" an observable, testable property.

- **Networking:** flood-gossip over WebSockets ([tornode/network/p2p.py](tornode/network/p2p.py)),
  sized for devnets (a handful to a few dozen nodes), not internet-scale. The handshake compares
  genesis hashes and refuses mismatched peers outright, and dialling retries with backoff forever
  so a container restart re-forms the mesh on its own.

- **Accounts and signatures are Ethereum's, exactly.** secp256k1 keys, keccak-256, and
  last-20-bytes-of-keccak(pubkey) addresses. Anything else would make the RPC shim a translation
  layer that cannot round-trip, and a transaction hash that does not match what the client
  computed makes every client think its transaction vanished.

- **No gas, no fees, no EVM.** The chain exists to exercise a client's consensus, gossip, and RPC
  handling. `eth_estimateGas` and `eth_gasPrice` answer so clients build sane transactions, but
  nothing is ever charged.

- **Zero cost by construction.** Every dependency is MIT/Apache and free; a devnet runs on a
  laptop, a free-tier VM, or GitHub Actions minutes.

## RPC

Both APIs are served at the **root path**, because neither Ethereum nor Solana clients let you
configure a path prefix. Requests are routed by method name — Ethereum methods are all
`eth_*`/`net_*`/`web3_*`, Solana's are bare camelCase — so one URL serves both. `/eth` and `/sol`
exist as explicit aliases.

### Ethereum — implemented and client-verified

`eth_chainId`, `eth_blockNumber`, `eth_getBalance`, `eth_getTransactionCount` (incl. `pending`),
`eth_sendRawTransaction` (legacy **and** EIP-1559 typed), `eth_getTransactionByHash`,
`eth_getTransactionReceipt`, `eth_getBlockByNumber`, `eth_getBlockByHash`,
`eth_getBlockTransactionCountByNumber`, `eth_gasPrice`, `eth_maxPriorityFeePerGas`,
`eth_estimateGas`, `eth_call`, `eth_syncing`, `eth_accounts`, `eth_coinbase`,
`net_version`, `net_listening`, `net_peerCount`, `web3_clientVersion`.

> **`extraData` and PoA middleware.** Real Clique chains put the 65-byte proposer seal in a
> block's `extraData`, and `web3.py` raises `ExtraDataLengthError` on anything over 32 bytes
> unless you install `ExtraDataToPOAMiddleware`. tornode defaults to an empty `extraData` and
> exposes the seal as `sealerSignature`, so stock clients work unmodified. Pass
> `--clique-extradata` to reproduce the real Clique layout deliberately — that quirk is worth
> testing your client against.

### Solana — partial, and honest about it

**Working** (these read real chain state): `getHealth`, `getVersion`, `getSlot`, `getBlockHeight`,
`getLatestBlockhash`, `getGenesisHash`, `getEpochInfo`, `getBlockTime`, `getTransactionCount`,
`getFirstAvailableBlock`, `getIdentity`.

**Not implemented**, returning an explicit JSON-RPC error rather than a wrong answer:
`getBalance`, `getAccountInfo`, `sendTransaction`, `getSignatureStatuses`, `requestAirdrop`.

Solana accounts are base58 ed25519 public keys; tornode accounts are 20-byte secp256k1 Ethereum
addresses. Bridging them needs either a second account model in the chain or a lossy mapping that
would make `getBalance` and `eth_getBalance` disagree about the same account. A shim that looks
like it works but silently reports wrong balances is worse than one that says "not yet", so this
half waits for its own design pass (ROADMAP item 5).

## CLI

```
tornode-node --node-id NAME [options]

  --listen ADDR              P2P listen address        (default 0.0.0.0:26656)
  --rpc ADDR                 RPC listen address        (default 0.0.0.0:8545)
  --bootnode ADDR            Peer to dial (repeatable)

  --dev-validators N         Derive N validators deterministically
  --node-index I             Which dev validator this node is (omit = non-validator)
  --genesis PATH             Use a genesis JSON file instead
  --validator-key HEX        32-byte key, with --genesis

  --data-dir PATH            On-disk chain storage (omit = in-memory)

  --chain-id N               Chain id                  (default 7777)
  --block-time SECS          Seconds per slot          (default 2.0)
  --clique-extradata         Put the seal in extraData, like real Clique
  --log-level LEVEL          debug|info|warning|error
```

`--dev-validators N --node-index I` derives the whole validator set from a fixed seed, so N
containers start independently — no shared volume, no coordinator, no key ceremony. That is what
makes a devnet one command per container. The keys are obviously not secret; these chains hold
nothing.

## Persistence

By default a node keeps everything in memory and re-syncs from peers after a restart. That is fine
on a multi-node devnet and useless when you want to test a node coming back with its state intact —
or restart the last node standing, where there is nobody left to sync from.

```bash
tornode-node --node-id node-0 --dev-validators 1 --node-index 0 --data-dir ./data
```

Blocks go to one sqlite file (standard library — no new dependency, no server). On startup the node
replays them and **re-validates each one** rather than trusting the file: a truncated write would
otherwise put the node on a chain nobody else shares, and failing loudly at startup beats never
agreeing with your peers.

The directory is bound to its chain's genesis hash, so pointing a node at another network's data is
refused with an explanation instead of producing a node that silently rejects every block it
receives.

In Docker, mount a volume at `/data` — the image pre-creates it owned by the node user, so a named
volume is writable despite the container running unprivileged:

```bash
docker run -d -v tordata:/data tornode:latest --node-id node-0 --dev-validators 1 --node-index 0 --data-dir /data
```

## Layout

```
tornode/
  core/        crypto, Transaction, Block, ChainState, Mempool, genesis
  consensus/   Proof-of-Authority proposal/validation/fork-choice
  network/     Gossip P2P layer, Node process + block production loop
  rpc/         JSON-RPC plumbing, FastAPI server, eth/sol shims
  storage.py   Optional sqlite block store
  cli.py       `tornode-node` entrypoint
examples/
  web3_demo.py End-to-end proof: 3 node processes driven by stock web3.py
```

## Status

Working: ROADMAP items 1–4, 6, and 7. Partial: item 5 (Solana, see above).

147 tests cover crypto, transaction encoding, state transitions, consensus rotation and liveness,
the RPC surface, on-disk persistence, and real multi-node gossip over sockets.

## Dev setup

```bash
cd blockchain && python -m venv .venv && source .venv/bin/activate && pip install -e ".[dev]"
```

On Windows use `.venv\Scripts\activate` instead.

```bash
pytest
```

```bash
ruff check .
```

The multi-node tests in `tests/test_network.py` bind real sockets and depend on wall-clock slot
timing, so they take ~18s. To skip them while iterating:

```bash
pytest --ignore=tests/test_network.py
```

# refclient — a minimal TorNODE peer

A ~350-line client written against [PROTOCOL.md](../../PROTOCOL.md) and nothing
else. It exists to prove the spec is followable: it does not import tornode,
share code with it, or consult the Python implementation. **If the spec is wrong
or incomplete, this program cannot work** — which is the point of shipping it.

It is a separate Go module for the same reason. Sharing a `go.mod` with
nodetester would let a shared dependency quietly paper over a gap in the
document.

## What it implements

Everything in PROTOCOL.md §11 ("minimum viable client"), plus verification:

- §1 the JSON envelope, ignoring unknown message types
- §2 the handshake, in both directions, with the `reply` flag
- §3 gossiped `block` messages, deduplicated on `hash`
- §4 `get_blocks`/`blocks` sync, re-requesting until it stops advancing
- §7 block hashing — hand-rolled RLP and keccak-256, so the encoding is visible
  rather than hidden behind a library
- §8 proposer-seal recovery via secp256k1
- §9 reconnect with exponential backoff

It deliberately does **not** produce blocks, gossip transactions, or verify state
roots. Those are optional on top of the minimum, and leaving them out keeps the
file readable.

`go-ethereum` would have supplied keccak, RLP, and ecrecover in three imports —
and produced a 10MB binary that pulls in a ZKVM runtime. Writing the ~60 lines by
hand keeps the dependency list at two and makes the encoding legible, which
matters more in a reference implementation than in a real one.

## Run it against a devnet

```bash
docker run -d --name tor-0 -p 8545:8545 -p 26656:26656 ghcr.io/tijnverbeek2004/tornode:latest --node-id tor-0 --listen 0.0.0.0:26656 --rpc 0.0.0.0:8545 --dev-validators 1 --node-index 0 --block-time 1.0
```

```bash
go run . --bootnode 127.0.0.1:26656
```

```bash
curl -s localhost:9545/status
```

```json
{"head":"0xd23a832897…","height":56,"node_id":"refclient-…","peers":1,"rejected":0}
```

`rejected` counts blocks whose hash or seal failed verification. On a healthy
devnet it stays at 0, and `head` matches what `eth_getBlockByNumber` reports for
the same height on the node itself.

## Flags

```
--bootnode host:port   peer to dial (repeatable, at least one required)
--node-id NAME         peer id (default: refclient-<hostname>)
--listen ADDR          advertised P2P address     (default 0.0.0.0:26657)
--status ADDR          address for /status        (default 0.0.0.0:9545)
--verify               check hashes and seals     (default true)
```

`--node-id` defaults to the hostname because nodetester gives every injected
binary the same argv, and peers are keyed by id — a fixed default would have
every client on the network claiming to be the same peer.

## Chaos-test it

Build for the container platform and let nodetester inject it:

```bash
GOOS=linux GOARCH=amd64 go build -o ../../../go-nodes-simulator/build/refclient .
```

```bash
cd ../../../go-nodes-simulator && ./nodetester run examples/tornode-conformance.yaml
```

That scenario runs the client alongside a four-validator devnet, kills
validators, degrades the network, and asserts the client stayed synced and never
rejected a block. It is the template for testing your own client: swap
`binary.path` for your executable and keep the assertions.

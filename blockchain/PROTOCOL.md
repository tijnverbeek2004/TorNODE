# TorNODE P2P protocol

Everything a client needs to join a TorNODE devnet as a peer: receive gossiped
blocks and transactions, sync history, and — if it wants to — validate what it
receives.

This describes protocol **version 1**, as implemented in
[tornode/network/p2p.py](tornode/network/p2p.py). Where the implementation and
this document disagree, the implementation is right and this is a bug; please
say so.

> **You may not need this.** If you only want to *query* a devnet, use the
> Ethereum JSON-RPC on port 8545 — stock `web3.py` and `ethers.js` work
> unmodified, and that is a far smaller surface. This document is for writing
> something that participates in the network.

---

## 1. Transport

WebSocket, default port **26656**. Every frame is a UTF-8 JSON **text** frame.
Binary frames are not used.

Each frame is one message in this envelope:

```json
{ "type": "<message type>", "payload": { } }
```

Unknown `type` values are ignored, not errors — that is the forward-compatibility
mechanism, so a future message type will not disconnect an older client.
Malformed JSON is dropped and the connection stays open.

There is no length prefix, no compression, and no encryption. These are devnets
on a Docker bridge network; TLS would be cost without benefit.

## 2. Handshake

**The dialler sends `hello` first, immediately on connect.** No other message is
processed before the handshake completes — anything else that arrives first is
silently ignored.

```json
{
  "type": "hello",
  "payload": {
    "version": 1,
    "node_id": "node-1",
    "listen_addr": "node-1:26656",
    "genesis_hash": "0x42cd9bfc…",
    "chain_id": 7777,
    "height": 12
  }
}
```

| Field | Type | Meaning |
|---|---|---|
| `version` | int | Protocol version. Currently `1`. |
| `node_id` | string | Unique name. Must not equal the receiver's own id. |
| `listen_addr` | string | Where to dial this node back, `host:port`. |
| `genesis_hash` | string | `0x` + 64 hex. Block 0's hash. |
| `chain_id` | int | Network id. |
| `height` | int | Current head height. |
| `reply` | bool | Present and `false` on the response only. See below. |

### Receiver rules, in order

1. **No `node_id`, or `node_id` equals your own** → close the connection. This is
   the self-connection guard: a node dialling its own advertised address would
   otherwise peer with itself.
2. **`genesis_hash` differs** (when both sides advertise one) → close. A peer on
   another chain that is quietly accepted just never syncs, which is a horrible
   thing to debug; failing at connect time is the whole point.
3. **`chain_id` differs** (when both sides advertise one) → close. This check is
   *not* redundant with the previous one: `chain_id` is not committed to in the
   genesis block, so two networks differing only by chain id produce an
   identical genesis hash.
4. Otherwise **register the peer** and reply with your own `hello` payload plus
   `"reply": false`. The flag stops the two sides answering each other forever.
   Do not reply to a `hello` that carries `"reply": false`.
5. If the peer's `height` is greater than yours, send a `get_blocks` (§4) for
   everything you are missing.

A client that only *consumes* the chain still has to answer inbound handshakes,
or peers will not know it exists.

## 3. Gossip: `block` and `tx`

Flood gossip: on accepting a new block or transaction, a node forwards it to
**every** connected peer, including the one it came from.

That obviously loops, so **every gossip payload carries a `hash` field** and each
node keeps a cache of recently-seen hashes (8192 entries, FIFO). A message whose
hash is already in the cache is dropped without processing or forwarding. **A
client that re-broadcasts without deduplicating will melt the network.**

```json
{
  "type": "block",
  "payload": {
    "hash": "0x9f2c…",
    "header": { },
    "transactions": [ ]
  }
}
```

`tx` is the same shape: `hash` plus the transaction fields from §6.

The `hash` is a transport-level deduplication key. Do not trust it — recompute
it from the contents (§7) before acting on the message.

## 4. Sync: `get_blocks` and `blocks`

```json
{ "type": "get_blocks", "payload": { "from_index": 13, "limit": 128 } }
```

| Field | Default | Notes |
|---|---|---|
| `from_index` | `1` | First height wanted. Height 0 (genesis) is never served — derive it from config. |
| `limit` | `128` | Clamped to **512** by the responder. |

The responder answers with the blocks it has in that range, or sends nothing at
all if it has none:

```json
{ "type": "blocks", "payload": { "blocks": [ { "header": {}, "transactions": [] } ] } }
```

Two quirks worth knowing, both current behaviour:

- Blocks in a `blocks` response **do not carry the `hash` field** that gossiped
  blocks do, and they **bypass the seen-cache**. Handle them by height.
- The response is capped by `limit`, so catching up across a large gap needs
  repeated requests. Ask again from your new height until you stop advancing.

### Gaps: request them, do not wait them out

**If a gossiped block's `index` is greater than your height + 1, you have a gap,
and you must send `get_blocks` to fill it.**

This is the single easiest way to write a client that appears to work and then
silently wedges. Gossip only ever carries new heads — nobody re-sends history —
so the moment you miss a stretch (a peer restarting is enough), every subsequent
block is also ahead of you, and a client that just ignores non-consecutive
blocks stops following the chain permanently while still looking healthy:
connected, peered, no errors.

The reference client had exactly this bug. It only surfaced under the
conformance scenario, which stops the node the client is dialling.

## 5. Block JSON

```json
{
  "header": {
    "index": 12,
    "parent_hash": "0x…64 hex",
    "state_root": "0x…64 hex",
    "tx_root": "0x…64 hex",
    "timestamp": 1704067224,
    "proposer": "0x…40 hex",
    "signature": "0x…130 hex"
  },
  "transactions": []
}
```

- `timestamp` is **integer** seconds. Never a float — a float would hash
  differently across platforms and break block hashes between nodes.
- `proposer` is a lowercase, `0x`-prefixed 20-byte address.
- `signature` is the 65-byte `r ‖ s ‖ v` proposer seal, or `null` if unsealed.
  Genesis is unsealed and has `proposer` set to the zero address.

## 6. Transaction JSON

```json
{
  "sender": "0x…40 hex",
  "recipient": "0x…40 hex",
  "amount": 1000000000000000000,
  "nonce": 3,
  "signature": "0x…130 hex",
  "data": "",
  "chain_id": 7777,
  "raw": "02f86e820e61…"
}
```

⚠️ **`data` and `raw` are hex *without* a `0x` prefix**, unlike every other hex
field in the protocol. That is an inconsistency in the current wire format, kept
because changing it would break existing nodes. Strip/add prefixes accordingly.

`raw` is the original signed Ethereum transaction, present when the transaction
arrived via `eth_sendRawTransaction` and `null` otherwise. It matters for
hashing — see §7.

`amount` is an unbounded integer in JSON. In a language with 64-bit ints this
**will** overflow: balances are denominated at 18 decimals, so a single default
validator balance (1000 × 10¹⁸) already exceeds `int64`. Use a big-integer type.

## 7. Hashing and signing

All hashing is **keccak-256** (Ethereum's, *not* SHA3-256 — they differ).
Encoding is **RLP**. Signatures are secp256k1 over a 32-byte digest, producing
65 bytes `r ‖ s ‖ v`. Addresses are the last 20 bytes of
`keccak(uncompressed_pubkey[1:])` — identical to Ethereum, so an existing
Ethereum crypto library gives you all of this for free.

### Transaction hash

```
signing_bytes = RLP([nonce, sender_bytes, recipient_bytes, amount, data, chain_id])

hash = keccak(raw)            if raw is present
     = keccak(signing_bytes)  otherwise
```

The `raw` branch is not an optimisation. A client that submitted a transaction
over the Ethereum RPC computed its hash from the raw bytes and will poll for
*that* hash; rehashing the decoded fields would give a different value and the
transaction would look like it vanished.

### Block hash and seal

```
signing_bytes = RLP([index, parent_hash, state_root, tx_root, timestamp, proposer])
                     (hashes and the address as raw bytes, not hex strings)

signing_hash  = keccak(signing_bytes)
seal          = secp256k1_sign(signing_hash, proposer_private_key)
block_hash    = keccak(signing_bytes ‖ seal_bytes)     (seal_bytes empty if unsealed)
```

Recover the proposer with `ecrecover(signing_hash, signature)` and check it
equals `header.proposer`.

### Roots

```
tx_root    = 0x00…00 (32 bytes)          if there are no transactions
           = keccak(tx_hash_1 ‖ tx_hash_2 ‖ …)   otherwise

state_root = keccak(RLP([[addr_bytes, balance, nonce], …]))
```

For `state_root`, entries are **sorted by address**, and any account with
`balance == 0 and nonce == 0` is **omitted** — a never-touched account and one
spent down to zero are indistinguishable, which is correct.

`tx_root` is a flat hash of concatenated transaction hashes, not a Merkle tree.
There are no light clients here and nothing ever needs an inclusion proof, but
ordering is still bound, which is what the seal relies on.

## 8. Validating what you receive

A client can just track heads. To actually validate, apply these in order.

**Consensus.** Proposal rotates by **wall-clock time slot**, not block height:

```
slot     = (timestamp - genesis_timestamp) // block_time
proposer = validators[slot % len(validators)]
```

1. `header.proposer` is in the validator set.
2. `header.signature` is present and recovers to `header.proposer`.
3. `proposer == validators[slot(header.timestamp) % len(validators)]`.
4. `slot(header.timestamp) > slot(parent.timestamp)` — one block per slot.
   Exempt when the parent is genesis, which is not slot-aligned.

Because a missed slot simply lapses, a chain with a dead validator keeps
producing at a reduced rate. Do not assume consecutive heights arrive at a fixed
interval.

**State transition.**

5. `header.index == parent.index + 1` and `header.parent_hash == parent_hash`.
6. `header.timestamp >= parent.timestamp`.
7. `tx_root` matches the transaction list.
8. Every transaction: signature recovers to `sender`; `nonce` equals the
   sender's current nonce; `balance >= amount`.
9. `state_root` matches the state after applying them all.

Apply the whole block atomically: a block that fails any check leaves state
untouched.

**There are no fees and no gas.** `amount` moves in full. The `eth_*` RPC reports
gas figures so clients build sane transactions, but nothing is ever charged.

## 9. Reconnection

nodetester exists to stop and restart containers, so links must heal.

- Redial bootnodes forever with exponential backoff: **0.5s doubling to 10s**.
- On reconnect, handshake again and sync from your current height.
- A peer address is a container name (`node-2:26656`), not an IP. Docker's DNS
  resolves it, and unlike an IP it survives the container being recreated.

## 10. Genesis

Every node must derive a **byte-identical** genesis block or they will disagree
about block 1's parent and never converge.

```
index        = 0
parent_hash  = 0x00…00
state_root   = state_root(alloc, {})        // §7
tx_root      = 0x00…00
timestamp    = genesis config timestamp     // a constant, NOT time.time()
proposer     = 0x00…00
signature    = null
```

The timestamp is a configured constant. Stamping genesis at process start is the
single most common way to get this wrong: nodes launched a second apart fork
immediately.

Dev networks derive validator keys deterministically, so containers agree with no
key distribution:

```
private_key_i = keccak("tornode-dev-validator-" + str(i))     // i is 0-based
```

Obviously not secret. These chains hold nothing.

## 11. Minimum viable client

To be a useful peer:

1. Dial a bootnode, send `hello`, handle the reply.
2. Answer inbound `hello` messages (with `"reply": false`).
3. Send `get_blocks` when a peer reports a greater height; handle `blocks`.
4. Handle gossiped `block` messages, **deduplicating on `hash`**.
5. **Send `get_blocks` whenever a gossiped block is ahead of your height + 1.**
   Skipping this is the classic wedge — see §4.
6. Redial with backoff, and resync after every reconnect (§9).
7. Re-broadcast what you accept.

Transaction gossip, validation, and block production are all optional on top.

## 12. Testing your client

Bring up a devnet and point your client at it:

```bash
docker run -d --name tor-0 -p 8545:8545 -p 26656:26656 ghcr.io/tijnverbeek2004/tornode:latest --node-id tor-0 --listen 0.0.0.0:26656 --rpc 0.0.0.0:8545 --dev-validators 1 --node-index 0 --block-time 1.0
```

Then run it through chaos with
[nodetester](../go-nodes-simulator)'s `binary:` injection, which copies a
`linux/amd64` executable into each container and starts it:

```yaml
nodes:
  preset: tornode
  count: 3
  binary:
    path: ./build/my-node
    args: ["--bootnode", "node-1:26656"]

events:
  - at: 20s
    action: stop
    target: node-2
  - at: 35s
    action: latency
    target: node-1
    params: { ms: "300" }
```

`GET /status` on any node returns `{"height": …, "head": "0x…", "peers": …}`,
which is what assertions compare against.

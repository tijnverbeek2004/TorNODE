"""Subset of the Ethereum JSON-RPC API (eth_blockNumber, eth_getBalance,
eth_sendRawTransaction, eth_getTransactionByHash, ...) implemented on top of
TorNODE's own chain state. Lets existing Ethereum node/client code, and
nodetester's `ethereum` preset, talk to a TorNODE devnet without changes.

Two notes on fidelity:

* **Block and receipt objects carry fields tornode has no concept of** — log
  blooms, uncles, gas used, difficulty. They are present with inert values because
  clients deserialize into fixed structs and raise on missing keys. Omitting them
  would be more honest and would also break web3.py.
* **Gas is reported, never charged.** ``eth_estimateGas`` answers 21000 and
  ``eth_gasPrice`` answers 0, so clients build sane transactions, but the chain
  never deducts a fee (see ``core.chainstate``).
"""

from __future__ import annotations

from typing import Any

from tornode.core.block import Block
from tornode.core.crypto import ZERO_ADDRESS, is_address, normalize_address
from tornode.core.transaction import InvalidTransaction, Transaction
from tornode.rpc.jsonrpc import INVALID_PARAMS, MethodRegistry, RpcError, from_hex, to_hex

__all__ = ["registry"]

registry = MethodRegistry()

CLIENT_VERSION = "tornode/v0.1.0"
EMPTY_HASH = "0x" + "00" * 32
# keccak256(rlp([])) — the canonical "no uncles" value every client expects.
SHA3_UNCLES = "0x1dcc4de8dec75d7aab85b567b6ccd41ad312451b948a7413f0a142fd40d49347"
EMPTY_BLOOM = "0x" + "00" * 256
FIXED_GAS = 21_000


# --- helpers -----------------------------------------------------------------


def _require_address(value: Any, name: str = "address") -> str:
    if not is_address(value):
        raise RpcError(f"{name} is not a valid 20-byte hex address: {value!r}", INVALID_PARAMS)
    return normalize_address(value)


def _clique(node) -> bool:
    """Whether this node was asked to mimic Clique's oversized extraData."""
    return bool(getattr(node, "clique_extradata", False))


def _resolve_block_tag(node, tag: Any) -> Block | None:
    """Map a block number or tag ('latest', 'earliest', 'pending') to a block."""
    if tag is None:
        return node.chain.head
    if isinstance(tag, str):
        lowered = tag.lower()
        if lowered in ("latest", "pending", "safe", "finalized"):
            return node.chain.head
        if lowered == "earliest":
            return node.chain.blocks[0]
    return node.chain.block_by_index(from_hex(tag, "block number"))


def _tx_to_rpc(tx: Transaction, block: Block | None, index: int | None) -> dict:
    return {
        "hash": tx.hash(),
        "nonce": to_hex(tx.nonce),
        "blockHash": block.hash() if block else None,
        "blockNumber": to_hex(block.header.index) if block else None,
        "transactionIndex": to_hex(index) if index is not None else None,
        "from": tx.sender,
        "to": tx.recipient,
        "value": to_hex(tx.amount),
        "gas": to_hex(FIXED_GAS),
        "gasPrice": "0x0",
        "input": "0x" + tx.data.hex(),
        "chainId": to_hex(tx.chain_id),
        "type": "0x0",
        "v": "0x0",
        "r": EMPTY_HASH,
        "s": EMPTY_HASH,
    }


def _block_to_rpc(block: Block, full_transactions: bool, clique_extradata: bool = False) -> dict:
    """Render a block the way Ethereum clients expect it.

    ``extraData`` is the subtle one. Real Clique chains stuff the 65-byte proposer
    seal in there, and web3.py rejects any extraData over 32 bytes unless the
    caller installs ExtraDataToPOAMiddleware — so mirroring Clique exactly would
    break every stock client on its first ``get_block``.

    Default is therefore an empty extraData with the seal exposed alongside as the
    non-standard ``sealerSignature`` (clients ignore unknown fields). Pass
    ``clique_extradata`` to reproduce the real Clique layout on purpose — useful
    precisely *because* it is the quirk that trips clients up, which makes it worth
    testing a node client against.
    """
    header = block.header
    transactions = (
        [_tx_to_rpc(tx, block, i) for i, tx in enumerate(block.transactions)]
        if full_transactions
        else [tx.hash() for tx in block.transactions]
    )
    seal = header.signature or "0x"
    return {
        "sealerSignature": seal,
        "number": to_hex(header.index),
        "hash": block.hash(),
        "parentHash": header.parent_hash,
        "nonce": "0x0000000000000000",
        "sha3Uncles": SHA3_UNCLES,
        "logsBloom": EMPTY_BLOOM,
        "transactionsRoot": header.tx_root,
        "stateRoot": header.state_root,
        "receiptsRoot": EMPTY_HASH,
        "miner": header.proposer,
        "difficulty": "0x0",
        "totalDifficulty": "0x0",
        "extraData": seal if clique_extradata else "0x",
        "size": to_hex(len(block.transactions) * 110 + 512),
        "gasLimit": to_hex(FIXED_GAS * 1000),
        "gasUsed": to_hex(FIXED_GAS * len(block.transactions)),
        "timestamp": to_hex(header.timestamp),
        "transactions": transactions,
        "uncles": [],
        "baseFeePerGas": "0x0",
    }


# --- chain metadata ----------------------------------------------------------


@registry.method("web3_clientVersion")
async def web3_client_version(node) -> str:
    return CLIENT_VERSION


@registry.method("eth_chainId")
async def eth_chain_id(node) -> str:
    return to_hex(node.chain_id)


@registry.method("net_version")
async def net_version(node) -> str:
    # net_version is decimal, unlike almost everything else here.
    return str(node.chain_id)


@registry.method("net_listening")
async def net_listening(node) -> bool:
    return True


@registry.method("net_peerCount")
async def net_peer_count(node) -> str:
    return to_hex(node.network.peer_count)


@registry.method("eth_syncing")
async def eth_syncing(node) -> bool:
    return False


@registry.method("eth_accounts")
async def eth_accounts(node) -> list[str]:
    # tornode never holds user keys; clients sign locally and send raw.
    return []


@registry.method("eth_coinbase")
async def eth_coinbase(node) -> str:
    return node.address or ZERO_ADDRESS


@registry.method("eth_gasPrice")
async def eth_gas_price(node) -> str:
    return "0x0"


@registry.method("eth_maxPriorityFeePerGas")
async def eth_max_priority_fee(node) -> str:
    return "0x0"


@registry.method("eth_estimateGas")
async def eth_estimate_gas(node, *_args) -> str:
    return to_hex(FIXED_GAS)


@registry.method("eth_call")
async def eth_call(node, *_args) -> str:
    # No EVM: a call can never return data, and pretending otherwise would be worse.
    return "0x"


# --- chain state -------------------------------------------------------------


@registry.method("eth_blockNumber")
async def eth_block_number(node) -> str:
    return to_hex(node.chain.height)


@registry.method("eth_getBalance")
async def eth_get_balance(node, address: str, block: Any = "latest") -> str:
    return to_hex(node.chain.balance_of(_require_address(address)))


@registry.method("eth_getTransactionCount")
async def eth_get_transaction_count(node, address: str, block: Any = "latest") -> str:
    """Nonce for this account's next transaction.

    For the ``pending`` tag we add what is already queued in the mempool —
    otherwise a client sending two transactions back to back reuses a nonce and
    the second is silently dropped.
    """
    addr = _require_address(address)
    nonce = node.chain.nonce_of(addr)
    if isinstance(block, str) and block.lower() == "pending":
        nonce += sum(1 for tx in node.mempool.all_pending() if tx.sender == addr)
    return to_hex(nonce)


@registry.method("eth_getBlockByNumber")
async def eth_get_block_by_number(node, tag: Any = "latest", full: bool = False) -> dict | None:
    block = _resolve_block_tag(node, tag)
    return _block_to_rpc(block, bool(full), _clique(node)) if block else None


@registry.method("eth_getBlockByHash")
async def eth_get_block_by_hash(node, block_hash: str, full: bool = False) -> dict | None:
    block = node.chain.block_by_hash(block_hash)
    return _block_to_rpc(block, bool(full), _clique(node)) if block else None


@registry.method("eth_getBlockTransactionCountByNumber")
async def eth_get_block_tx_count(node, tag: Any = "latest") -> str | None:
    block = _resolve_block_tag(node, tag)
    return to_hex(len(block.transactions)) if block else None


@registry.method("eth_getTransactionByHash")
async def eth_get_transaction_by_hash(node, tx_hash: str) -> dict | None:
    found = node.chain.transaction_by_hash(tx_hash)
    if found is not None:
        tx, block, index = found
        return _tx_to_rpc(tx, block, index)

    # Still in the mempool: report it with null block fields, which is how a client
    # distinguishes "accepted but not yet mined" from "never heard of it".
    pending = node.mempool.get(tx_hash)
    return _tx_to_rpc(pending, None, None) if pending else None


@registry.method("eth_getTransactionReceipt")
async def eth_get_transaction_receipt(node, tx_hash: str) -> dict | None:
    """Receipts only exist once mined — this is what ``wait_for_transaction_receipt`` polls."""
    found = node.chain.transaction_by_hash(tx_hash)
    if found is None:
        return None
    tx, block, index = found
    return {
        "transactionHash": tx.hash(),
        "transactionIndex": to_hex(index),
        "blockHash": block.hash(),
        "blockNumber": to_hex(block.header.index),
        "from": tx.sender,
        "to": tx.recipient,
        "cumulativeGasUsed": to_hex(FIXED_GAS * (index + 1)),
        "gasUsed": to_hex(FIXED_GAS),
        "effectiveGasPrice": "0x0",
        "contractAddress": None,
        "logs": [],
        "logsBloom": EMPTY_BLOOM,
        "status": "0x1",
        "type": "0x0",
    }


@registry.method("eth_sendRawTransaction")
async def eth_send_raw_transaction(node, raw: str) -> str:
    if not isinstance(raw, str):
        raise RpcError("raw transaction must be a hex string", INVALID_PARAMS)
    try:
        payload = bytes.fromhex(raw[2:] if raw.lower().startswith("0x") else raw)
    except ValueError as exc:
        raise RpcError(f"raw transaction is not valid hex: {exc}", INVALID_PARAMS) from exc

    try:
        tx = Transaction.from_raw_ethereum(payload, expected_chain_id=node.chain_id)
        return await node.submit_transaction(tx)
    except InvalidTransaction as exc:
        # -32000 rather than -32602: the request was well-formed, the chain
        # declined it. Clients surface this text to the user.
        raise RpcError(str(exc)) from exc

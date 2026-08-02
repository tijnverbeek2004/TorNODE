"""Subset of the Solana JSON-RPC API (getSlot, getLatestBlockhash, getBlockHeight,
...) implemented on top of TorNODE's own chain state.

**Scope, stated plainly.** The *chain-level* methods here are real: slot, block
height, health, version, blockhash and epoch info all read genuine tornode state
and are correct. The *account-level* methods (getBalance, getAccountInfo,
sendTransaction) are not implemented, and return an explicit JSON-RPC error saying
so.

That split is deliberate. Solana accounts are base58-encoded ed25519 public keys;
tornode accounts are 20-byte secp256k1 Ethereum addresses. Bridging them means
either a second account model inside the chain or a lossy address mapping that
would make ``getBalance`` and ``eth_getBalance`` disagree about the same account.
A shim that looks like it works but silently reports wrong balances is far worse
than one that says "not yet" — so this half waits for ROADMAP item 5, where the
ed25519/base58 account model gets designed properly.
"""

from __future__ import annotations

from tornode.rpc.jsonrpc import METHOD_NOT_FOUND, MethodRegistry, RpcError

__all__ = ["registry"]

registry = MethodRegistry()

SOLANA_CORE_VERSION = "1.18.26"


def _context(node) -> dict:
    """Solana wraps most results in an {context: {slot}, value: ...} envelope."""
    return {"apiVersion": SOLANA_CORE_VERSION, "slot": node.chain.height}


def _not_yet(method: str) -> RpcError:
    return RpcError(
        f"{method} is not implemented: it needs Solana's ed25519/base58 account "
        f"model, which tornode does not have yet (ROADMAP item 5). The chain-level "
        f"Solana methods (getSlot, getBlockHeight, getLatestBlockhash, getHealth, "
        f"getVersion, getEpochInfo) do work, as does the full eth_* API.",
        METHOD_NOT_FOUND,
    )


# --- implemented: chain-level ------------------------------------------------


@registry.method("getHealth")
async def get_health(node) -> str:
    return "ok"


@registry.method("getVersion")
async def get_version(node) -> dict:
    return {"solana-core": SOLANA_CORE_VERSION, "feature-set": 0}


@registry.method("getSlot")
async def get_slot(node, config: dict | None = None) -> int:
    # tornode has one block per slot, so slot and height coincide.
    return node.chain.height


@registry.method("getBlockHeight")
async def get_block_height(node, config: dict | None = None) -> int:
    return node.chain.height


@registry.method("getFirstAvailableBlock")
async def get_first_available_block(node) -> int:
    return 0


@registry.method("getGenesisHash")
async def get_genesis_hash(node) -> str:
    return node.chain.blocks[0].hash()


@registry.method("getLatestBlockhash")
async def get_latest_blockhash(node, config: dict | None = None) -> dict:
    return {
        "context": _context(node),
        "value": {
            "blockhash": node.chain.head.hash(),
            # Nothing expires on a devnet; keep clients from retrying forever.
            "lastValidBlockHeight": node.chain.height + 150,
        },
    }


@registry.method("getEpochInfo")
async def get_epoch_info(node, config: dict | None = None) -> dict:
    height = node.chain.height
    slots_per_epoch = 50
    return {
        "absoluteSlot": height,
        "blockHeight": height,
        "epoch": height // slots_per_epoch,
        "slotIndex": height % slots_per_epoch,
        "slotsInEpoch": slots_per_epoch,
        "transactionCount": sum(len(b.transactions) for b in node.chain.blocks),
    }


@registry.method("getBlockTime")
async def get_block_time(node, slot: int) -> int | None:
    block = node.chain.block_by_index(int(slot))
    return block.header.timestamp if block else None


@registry.method("getTransactionCount")
async def get_transaction_count(node, config: dict | None = None) -> int:
    return sum(len(b.transactions) for b in node.chain.blocks)


@registry.method("getIdentity")
async def get_identity(node) -> dict:
    return {"identity": node.address or ""}


# --- not implemented: account-level ------------------------------------------
#
# Registered explicitly so callers get a precise reason rather than a bare
# "method not found" that reads like a typo.


@registry.method("getBalance")
async def get_balance(node, *_args, **_kwargs):
    raise _not_yet("getBalance")


@registry.method("getAccountInfo")
async def get_account_info(node, *_args, **_kwargs):
    raise _not_yet("getAccountInfo")


@registry.method("sendTransaction")
async def send_transaction(node, *_args, **_kwargs):
    raise _not_yet("sendTransaction")


@registry.method("getSignatureStatuses")
async def get_signature_statuses(node, *_args, **_kwargs):
    raise _not_yet("getSignatureStatuses")


@registry.method("requestAirdrop")
async def request_airdrop(node, *_args, **_kwargs):
    raise _not_yet("requestAirdrop")

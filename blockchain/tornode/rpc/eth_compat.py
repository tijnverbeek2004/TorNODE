"""Subset of the Ethereum JSON-RPC API (eth_blockNumber, eth_getBalance,
eth_sendRawTransaction, eth_getTransactionByHash, ...) implemented on top of
TorNODE's own chain state. Lets existing Ethereum node/client code, and
nodetester's `ethereum` preset, talk to a TorNODE devnet without changes.
"""

from fastapi import APIRouter

router = APIRouter()

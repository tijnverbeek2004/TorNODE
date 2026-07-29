"""Subset of the Solana JSON-RPC API (getBalance, getSlot, getLatestBlockhash,
sendTransaction, ...) implemented on top of TorNODE's own chain state. Lets
existing Solana node/client code talk to a TorNODE devnet without changes.
"""

from fastapi import APIRouter

router = APIRouter()

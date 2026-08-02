"""Cryptographic primitives.

We deliberately use Ethereum's exact primitives — keccak-256 hashing, secp256k1
signatures, and last-20-bytes-of-keccak(pubkey) addresses — rather than something
simpler. The whole point of TorNODE is that unmodified client tooling (web3.py,
ethers.js, a hand-written node) can point at a devnet and have it just work, and
that only holds if the address and signature formats are byte-identical to the
real thing.
"""

from __future__ import annotations

from eth_keys import keys
from eth_keys.exceptions import BadSignature
from eth_utils import keccak as _keccak

__all__ = [
    "ZERO_ADDRESS",
    "address_from_private_key",
    "is_address",
    "keccak",
    "normalize_address",
    "recover_hash",
    "sign_hash",
]

ZERO_ADDRESS = "0x" + "00" * 20


def keccak(data: bytes) -> bytes:
    """keccak-256, the hash Ethereum uses everywhere (not SHA3-256)."""
    return _keccak(data)


def normalize_address(address: str) -> str:
    """Return a 0x-prefixed lowercase 20-byte hex address.

    Accepts input with or without the 0x prefix and in any case. We normalize
    rather than checksum because addresses are used as dict keys throughout the
    state, and a single canonical form avoids an entire class of lookup misses.
    """
    if not isinstance(address, str):
        raise TypeError(f"address must be a string, got {type(address).__name__}")
    raw = address[2:] if address.lower().startswith("0x") else address
    if len(raw) != 40:
        raise ValueError(f"address must be 20 bytes (40 hex chars), got {len(raw)}: {address!r}")
    try:
        int(raw, 16)
    except ValueError as exc:
        raise ValueError(f"address is not valid hex: {address!r}") from exc
    return "0x" + raw.lower()


def is_address(address: object) -> bool:
    """True if the value is a well-formed 20-byte hex address."""
    if not isinstance(address, str):
        return False
    try:
        normalize_address(address)
    except (TypeError, ValueError):
        return False
    return True


def address_from_private_key(private_key: bytes) -> str:
    """Derive the Ethereum address for a 32-byte secp256k1 private key."""
    if len(private_key) != 32:
        raise ValueError(f"private key must be 32 bytes, got {len(private_key)}")
    pk = keys.PrivateKey(private_key)
    return normalize_address(pk.public_key.to_address())


def sign_hash(message_hash: bytes, private_key: bytes) -> str:
    """Sign a 32-byte digest, returning a 0x-prefixed 65-byte r||s||v signature.

    Used for validator block seals. Transactions are signed by clients using the
    standard Ethereum transaction encoding instead — see core.transaction.
    """
    if len(message_hash) != 32:
        raise ValueError(f"message hash must be 32 bytes, got {len(message_hash)}")
    pk = keys.PrivateKey(private_key)
    return "0x" + pk.sign_msg_hash(message_hash).to_bytes().hex()


def recover_hash(message_hash: bytes, signature: str) -> str:
    """Recover the signer address from a 65-byte r||s||v signature.

    Raises ValueError if the signature is malformed or does not recover — callers
    treat any failure as "this block/message is not authentic".
    """
    if len(message_hash) != 32:
        raise ValueError(f"message hash must be 32 bytes, got {len(message_hash)}")
    raw = signature[2:] if signature.lower().startswith("0x") else signature
    try:
        sig_bytes = bytes.fromhex(raw)
    except ValueError as exc:
        raise ValueError(f"signature is not valid hex: {signature!r}") from exc
    if len(sig_bytes) != 65:
        raise ValueError(f"signature must be 65 bytes, got {len(sig_bytes)}")
    try:
        sig = keys.Signature(signature_bytes=sig_bytes)
        public_key = sig.recover_public_key_from_msg_hash(message_hash)
    except (BadSignature, ValueError) as exc:
        raise ValueError(f"could not recover signer: {exc}") from exc
    return normalize_address(public_key.to_address())

"""Transactions.

A tornode transaction is a plain value transfer: sender, recipient, amount, nonce.
There is no EVM and no gas accounting — the chain exists to exercise a node client's
consensus, gossip, and RPC handling, not to run contracts.

Transactions can arrive two ways:

1. **Natively**, constructed and signed against tornode's own encoding.
2. **As a raw Ethereum transaction** through ``eth_sendRawTransaction``.

For case 2 we keep the original wire bytes in ``raw`` and derive the hash from them.
That matters more than it looks: a client that submits a raw transaction gets back a
hash and then immediately polls ``eth_getTransactionByHash`` with it. If we rehashed
the decoded fields the hash would not match, and every client would think its
transaction had vanished.
"""

from __future__ import annotations

from dataclasses import dataclass, replace

import rlp
from eth_account import Account
from eth_account._utils.legacy_transactions import Transaction as _LegacyTx
from eth_account.typed_transactions import TypedTransaction
from hexbytes import HexBytes

from tornode.core.crypto import keccak, normalize_address, recover_hash, sign_hash

__all__ = ["InvalidTransaction", "Transaction"]


class InvalidTransaction(ValueError):
    """Raised when a transaction cannot be decoded or fails validation."""


@dataclass(frozen=True, slots=True)
class Transaction:
    sender: str
    recipient: str
    amount: int
    nonce: int
    signature: str | None = None
    data: bytes = b""
    chain_id: int = 0
    raw: bytes | None = None

    def __post_init__(self) -> None:
        object.__setattr__(self, "sender", normalize_address(self.sender))
        object.__setattr__(self, "recipient", normalize_address(self.recipient))
        if self.amount < 0:
            raise InvalidTransaction(f"amount must be non-negative, got {self.amount}")
        if self.nonce < 0:
            raise InvalidTransaction(f"nonce must be non-negative, got {self.nonce}")

    # --- hashing -------------------------------------------------------------

    def signing_bytes(self) -> bytes:
        """Deterministic encoding of everything except the signature."""
        return rlp.encode(
            [
                self.nonce,
                bytes.fromhex(self.sender[2:]),
                bytes.fromhex(self.recipient[2:]),
                self.amount,
                self.data,
                self.chain_id,
            ]
        )

    def signing_hash(self) -> bytes:
        return keccak(self.signing_bytes())

    def hash(self) -> str:
        """0x-prefixed transaction hash.

        For transactions that came in over the Ethereum RPC this is keccak of the
        original wire bytes, so it matches what the submitting client computed.
        """
        if self.raw is not None:
            return "0x" + keccak(self.raw).hex()
        return "0x" + keccak(self.signing_bytes()).hex()

    # --- signing / validation ------------------------------------------------

    def sign(self, private_key: bytes) -> Transaction:
        """Return a signed copy. Transactions are frozen, so this is not in-place."""
        return replace(self, signature=sign_hash(self.signing_hash(), private_key))

    def is_valid(self) -> bool:
        """True if the signature is present and recovers to ``sender``."""
        if self.signature is None:
            return False
        if self.raw is not None:
            # Came off the wire as an Ethereum transaction; re-verify against the
            # original bytes rather than our re-encoding of the decoded fields.
            try:
                return normalize_address(Account.recover_transaction(self.raw)) == self.sender
            except Exception:
                return False
        try:
            return recover_hash(self.signing_hash(), self.signature) == self.sender
        except ValueError:
            return False

    # --- Ethereum interop ----------------------------------------------------

    @classmethod
    def from_raw_ethereum(cls, raw: bytes, expected_chain_id: int | None = None) -> Transaction:
        """Decode a signed Ethereum transaction (legacy or EIP-1559 typed).

        Raises InvalidTransaction with a client-readable reason on any problem, so
        the RPC layer can turn it straight into a JSON-RPC error.
        """
        if not raw:
            raise InvalidTransaction("empty transaction payload")

        try:
            sender = normalize_address(Account.recover_transaction(raw))
        except Exception as exc:
            raise InvalidTransaction(f"could not recover sender: {exc}") from exc

        try:
            fields = _decode_eth_fields(raw)
        except InvalidTransaction:
            raise
        except Exception as exc:
            raise InvalidTransaction(f"could not decode transaction: {exc}") from exc

        to = fields["to"]
        if not to:
            raise InvalidTransaction(
                "contract creation is not supported — tornode has no EVM, "
                "transactions must have a `to` address"
            )

        chain_id = fields["chain_id"]
        if expected_chain_id is not None and chain_id is not None and chain_id != expected_chain_id:
            raise InvalidTransaction(
                f"wrong chain id: transaction is signed for {chain_id}, "
                f"this network is {expected_chain_id}"
            )

        return cls(
            sender=sender,
            recipient=normalize_address(to.hex() if isinstance(to, bytes) else to),
            amount=fields["value"],
            nonce=fields["nonce"],
            signature=fields["signature"],
            data=fields["data"],
            chain_id=chain_id if chain_id is not None else (expected_chain_id or 0),
            raw=bytes(raw),
        )

    # --- serialization (gossip / storage) ------------------------------------

    def to_dict(self) -> dict:
        return {
            "sender": self.sender,
            "recipient": self.recipient,
            "amount": self.amount,
            "nonce": self.nonce,
            "signature": self.signature,
            "data": self.data.hex(),
            "chain_id": self.chain_id,
            "raw": self.raw.hex() if self.raw is not None else None,
        }

    @classmethod
    def from_dict(cls, d: dict) -> Transaction:
        try:
            return cls(
                sender=d["sender"],
                recipient=d["recipient"],
                amount=int(d["amount"]),
                nonce=int(d["nonce"]),
                signature=d.get("signature"),
                data=bytes.fromhex(d.get("data") or ""),
                chain_id=int(d.get("chain_id", 0)),
                raw=bytes.fromhex(d["raw"]) if d.get("raw") else None,
            )
        except (KeyError, TypeError, ValueError) as exc:
            raise InvalidTransaction(f"malformed transaction payload: {exc}") from exc


def _decode_eth_fields(raw: bytes) -> dict:
    """Pull the fields we care about out of a signed Ethereum transaction.

    Handles both typed (EIP-2718/1559) and legacy encodings. Modern tooling defaults
    to type-2, so supporting only legacy would break most clients out of the box.
    """
    # eth-account's decoders insist on HexBytes rather than plain bytes.
    payload = HexBytes(raw)

    if payload[0] <= 0x7F:
        decoded = TypedTransaction.from_bytes(payload).as_dict()
        chain_id = decoded.get("chainId")
        v, r, s = decoded.get("v"), decoded.get("r"), decoded.get("s")
    else:
        tx = _LegacyTx.from_bytes(payload)
        decoded = {f: getattr(tx, f) for f in ("nonce", "to", "value", "data")}
        v, r, s = tx.v, tx.r, tx.s
        # EIP-155 folds the chain id into v as chain_id * 2 + 35 + parity.
        chain_id = (v - 35) // 2 if v >= 35 else None

    signature = int(r).to_bytes(32, "big") + int(s).to_bytes(32, "big") + bytes([int(v) & 0xFF])

    return {
        "nonce": int(decoded["nonce"]),
        "to": decoded.get("to"),
        "value": int(decoded["value"]),
        "data": bytes(decoded.get("data") or b""),
        "chain_id": int(chain_id) if chain_id is not None else None,
        "signature": "0x" + signature.hex(),
    }

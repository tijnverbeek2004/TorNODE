"""Blocks and block headers.

The header commits to three things that matter: the parent (chain linkage), the
transaction set (``tx_root``), and the resulting account state (``state_root``).
The proposer then signs that commitment. Without a ``tx_root`` the seal would say
nothing about the block's contents and a peer could swap the transaction list
freely — so it is part of the header even though it makes the struct slightly
bigger than the original sketch.
"""

from __future__ import annotations

from dataclasses import dataclass, field, replace

import rlp

from tornode.core.crypto import keccak, normalize_address, recover_hash, sign_hash
from tornode.core.transaction import Transaction

__all__ = ["EMPTY_ROOT", "Block", "BlockHeader", "compute_tx_root"]

EMPTY_ROOT = "0x" + "00" * 32


def compute_tx_root(transactions: list[Transaction]) -> str:
    """Commitment to an ordered transaction list.

    This is keccak over the concatenated transaction hashes rather than a Merkle
    tree. tornode has no light clients and nothing ever needs an inclusion proof,
    so a tree would be cost without benefit — but the ordering is still bound,
    which is the property the seal actually relies on.
    """
    if not transactions:
        return EMPTY_ROOT
    joined = b"".join(bytes.fromhex(tx.hash()[2:]) for tx in transactions)
    return "0x" + keccak(joined).hex()


@dataclass(slots=True)
class BlockHeader:
    index: int
    parent_hash: str
    state_root: str
    tx_root: str
    timestamp: int
    proposer: str
    signature: str | None = None

    def __post_init__(self) -> None:
        self.proposer = normalize_address(self.proposer)
        # Timestamps are seconds, and integers specifically: a float would hash
        # differently across platforms and break block hashes between nodes.
        self.timestamp = int(self.timestamp)

    def signing_bytes(self) -> bytes:
        """Deterministic encoding of the header without its seal."""
        return rlp.encode(
            [
                self.index,
                bytes.fromhex(self.parent_hash[2:]),
                bytes.fromhex(self.state_root[2:]),
                bytes.fromhex(self.tx_root[2:]),
                self.timestamp,
                bytes.fromhex(self.proposer[2:]),
            ]
        )

    def signing_hash(self) -> bytes:
        return keccak(self.signing_bytes())

    def to_dict(self) -> dict:
        return {
            "index": self.index,
            "parent_hash": self.parent_hash,
            "state_root": self.state_root,
            "tx_root": self.tx_root,
            "timestamp": self.timestamp,
            "proposer": self.proposer,
            "signature": self.signature,
        }

    @classmethod
    def from_dict(cls, d: dict) -> BlockHeader:
        return cls(
            index=int(d["index"]),
            parent_hash=d["parent_hash"],
            state_root=d["state_root"],
            tx_root=d["tx_root"],
            timestamp=int(d["timestamp"]),
            proposer=d["proposer"],
            signature=d.get("signature"),
        )


@dataclass(slots=True)
class Block:
    header: BlockHeader
    transactions: list[Transaction] = field(default_factory=list)

    def hash(self) -> str:
        """0x-prefixed block hash, over the *sealed* header.

        Including the seal means the hash only stabilizes once the block is
        signed, which is what we want — an unsealed proposal is not yet a block.
        """
        seal = bytes.fromhex(self.header.signature[2:]) if self.header.signature else b""
        return "0x" + keccak(self.header.signing_bytes() + seal).hex()

    def seal(self, private_key: bytes) -> Block:
        """Attach the proposer's signature over the header."""
        self.header.signature = sign_hash(self.header.signing_hash(), private_key)
        return self

    def recover_proposer(self) -> str | None:
        """Address that sealed this block, or None if unsealed/malformed."""
        if not self.header.signature:
            return None
        try:
            return recover_hash(self.header.signing_hash(), self.header.signature)
        except ValueError:
            return None

    def is_sealed_by_proposer(self) -> bool:
        """True if the seal recovers to the address named in ``header.proposer``."""
        return self.recover_proposer() == self.header.proposer

    def has_valid_tx_root(self) -> bool:
        return self.header.tx_root == compute_tx_root(self.transactions)

    def unsealed(self) -> Block:
        """A copy with the seal stripped — used when re-deriving the signing hash."""
        return Block(replace(self.header, signature=None), list(self.transactions))

    def to_dict(self) -> dict:
        return {
            "header": self.header.to_dict(),
            "transactions": [tx.to_dict() for tx in self.transactions],
        }

    @classmethod
    def from_dict(cls, d: dict) -> Block:
        return cls(
            header=BlockHeader.from_dict(d["header"]),
            transactions=[Transaction.from_dict(t) for t in d.get("transactions", [])],
        )

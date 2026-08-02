"""Chain state: the accepted block chain plus the account state it produces.

This class owns *state-transition* validity — linkage, nonces, balances, roots. It
deliberately knows nothing about who was allowed to propose a block; that is the
consensus layer's job (see ``tornode.consensus.poa``). Keeping the two apart means
the state machine can be tested exhaustively without any validator setup.

There are no transaction fees. A fee market would add a whole pricing surface to
reason about and buys nothing for a devnet whose purpose is to exercise a client's
consensus, gossip, and RPC paths.
"""

from __future__ import annotations

import rlp

from tornode.core.block import Block, compute_tx_root
from tornode.core.crypto import keccak, normalize_address
from tornode.core.transaction import Transaction

__all__ = ["ChainState", "InvalidBlock", "compute_state_root"]


class InvalidBlock(ValueError):
    """Raised when a block cannot be applied to the current state."""


def compute_state_root(balances: dict[str, int], nonces: dict[str, int]) -> str:
    """Deterministic commitment to the full account state.

    Sorted by address so every node derives an identical root regardless of the
    order accounts happened to be touched. Accounts that are empty *and* have never
    sent a transaction are omitted, so a never-touched address and one spent down
    to zero with nonce 0 hash the same — which is correct, they are
    indistinguishable.
    """
    addresses = sorted(set(balances) | set(nonces))
    items = []
    for addr in addresses:
        balance = balances.get(addr, 0)
        nonce = nonces.get(addr, 0)
        if balance == 0 and nonce == 0:
            continue
        items.append([bytes.fromhex(addr[2:]), balance, nonce])
    return "0x" + keccak(rlp.encode(items)).hex()


class ChainState:
    """In-memory chain of accepted blocks plus account balances/nonces."""

    def __init__(self, genesis: Block, alloc: dict[str, int] | None = None) -> None:
        self.blocks: list[Block] = [genesis]
        self.balances: dict[str, int] = {}
        self.nonces: dict[str, int] = {}

        for addr, amount in (alloc or {}).items():
            self.balances[normalize_address(addr)] = int(amount)

        self._by_hash: dict[str, Block] = {genesis.hash(): genesis}
        # tx hash -> (block index, position within that block)
        self._tx_index: dict[str, tuple[int, int]] = {}

    # --- accessors -----------------------------------------------------------

    @property
    def head(self) -> Block:
        return self.blocks[-1]

    @property
    def height(self) -> int:
        return len(self.blocks) - 1

    def balance_of(self, address: str) -> int:
        return self.balances.get(normalize_address(address), 0)

    def nonce_of(self, address: str) -> int:
        return self.nonces.get(normalize_address(address), 0)

    def state_root(self) -> str:
        return compute_state_root(self.balances, self.nonces)

    def block_by_index(self, index: int) -> Block | None:
        if index < 0 or index >= len(self.blocks):
            return None
        return self.blocks[index]

    def block_by_hash(self, block_hash: str) -> Block | None:
        return self._by_hash.get(block_hash)

    def transaction_by_hash(self, tx_hash: str) -> tuple[Transaction, Block, int] | None:
        """Return (transaction, containing block, position) or None."""
        located = self._tx_index.get(tx_hash)
        if located is None:
            return None
        block_index, position = located
        block = self.blocks[block_index]
        return block.transactions[position], block, position

    # --- state transition ----------------------------------------------------

    def validate_block(self, block: Block) -> None:
        """Check a block against the current head. Raises InvalidBlock on failure.

        Pure: makes no modifications regardless of outcome.
        """
        header = block.header

        if header.index != self.height + 1:
            raise InvalidBlock(f"expected block at height {self.height + 1}, got {header.index}")
        if header.parent_hash != self.head.hash():
            raise InvalidBlock(
                f"parent hash mismatch at height {header.index}: "
                f"block points at {header.parent_hash}, our head is {self.head.hash()}"
            )
        if not block.has_valid_tx_root():
            raise InvalidBlock(
                f"tx_root mismatch at height {header.index}: header says {header.tx_root}, "
                f"transactions hash to {compute_tx_root(block.transactions)}"
            )
        if header.timestamp < self.head.header.timestamp:
            raise InvalidBlock(
                f"timestamp {header.timestamp} is before parent's {self.head.header.timestamp}"
            )

        balances, nonces = self.simulate(block.transactions, header.index)

        expected_root = compute_state_root(balances, nonces)
        if header.state_root != expected_root:
            raise InvalidBlock(
                f"state_root mismatch at height {header.index}: "
                f"header says {header.state_root}, we computed {expected_root}"
            )

    def apply_block(self, block: Block) -> None:
        """Validate and append a block, committing its state changes.

        Atomic: state is only mutated once every check has passed, so a rejected
        block leaves the node exactly as it was.
        """
        self.validate_block(block)

        balances, nonces = self.simulate(block.transactions, block.header.index)
        self.balances = balances
        self.nonces = nonces
        self.blocks.append(block)
        self._by_hash[block.hash()] = block
        for position, tx in enumerate(block.transactions):
            self._tx_index[tx.hash()] = (block.header.index, position)

    def simulate(
        self, transactions: list[Transaction], height: int
    ) -> tuple[dict[str, int], dict[str, int]]:
        """Apply transactions to copies of the state, returning the new maps.

        Public because a proposer needs it to derive the state root for a block it
        is building, not just to validate one it received.
        """
        balances = dict(self.balances)
        nonces = dict(self.nonces)

        for position, tx in enumerate(transactions):
            reason = self._reject_reason(tx, balances, nonces)
            if reason is not None:
                raise InvalidBlock(
                    f"transaction {position} ({tx.hash()}) in block {height} is invalid: {reason}"
                )
            balances[tx.sender] = balances.get(tx.sender, 0) - tx.amount
            balances[tx.recipient] = balances.get(tx.recipient, 0) + tx.amount
            nonces[tx.sender] = nonces.get(tx.sender, 0) + 1

        return balances, nonces

    @staticmethod
    def _reject_reason(
        tx: Transaction, balances: dict[str, int], nonces: dict[str, int]
    ) -> str | None:
        if not tx.is_valid():
            return "signature does not recover to sender"
        expected_nonce = nonces.get(tx.sender, 0)
        if tx.nonce != expected_nonce:
            return f"nonce {tx.nonce} but account is at {expected_nonce}"
        available = balances.get(tx.sender, 0)
        if available < tx.amount:
            return f"balance {available} is less than amount {tx.amount}"
        return None

    def can_apply(self, tx: Transaction) -> str | None:
        """Reject reason for a transaction against current state, or None if OK.

        Used by the mempool and the RPC layer to reject junk early rather than
        letting a proposer build a block that will fail validation everywhere.
        """
        return self._reject_reason(tx, self.balances, self.nonces)

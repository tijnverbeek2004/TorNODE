"""Pending transaction pool.

Two decisions worth flagging:

**Selection is non-destructive.** The original sketch popped transactions out of the
pool when building a block. That loses them if the block is then rejected, or if this
node's proposal is not the one the network accepts. Instead the proposer *selects* a
batch, and transactions are only dropped once a block containing them is actually
applied (``remove_included``).

**Selection simulates before it returns.** A sender with nonces 5 and 6 pending must
have them included in that order, and a sender who cannot afford all their pending
transactions must have the unaffordable ones left behind. Filtering here means a
proposer never builds a block that its own peers will reject.
"""

from __future__ import annotations

from tornode.core.chainstate import ChainState
from tornode.core.transaction import Transaction

__all__ = ["DEFAULT_MAX_PENDING", "Mempool"]

# A devnet does not need a big pool, and an unbounded dict is a trivial way for a
# chaos test to exhaust a node's memory.
DEFAULT_MAX_PENDING = 4096


class Mempool:
    """Pending transactions not yet included in a block."""

    def __init__(self, max_pending: int = DEFAULT_MAX_PENDING) -> None:
        self._pending: dict[str, Transaction] = {}
        self.max_pending = max_pending

    def add(self, tx: Transaction) -> bool:
        """Add a transaction. Returns False if it was rejected or already known."""
        if not tx.is_valid():
            return False
        tx_hash = tx.hash()
        if tx_hash in self._pending:
            return False
        if len(self._pending) >= self.max_pending:
            return False
        self._pending[tx_hash] = tx
        return True

    def contains(self, tx_hash: str) -> bool:
        return tx_hash in self._pending

    def get(self, tx_hash: str) -> Transaction | None:
        return self._pending.get(tx_hash)

    def all_pending(self) -> list[Transaction]:
        return list(self._pending.values())

    def select_batch(self, limit: int, state: ChainState) -> list[Transaction]:
        """Pick up to ``limit`` transactions that apply cleanly, in order.

        Does not modify the pool — see the module docstring.
        """
        if limit <= 0:
            return []

        # Group by sender so each account's transactions are considered in nonce
        # order; without this a nonce-6 could be evaluated before its nonce-5.
        by_sender: dict[str, list[Transaction]] = {}
        for tx in self._pending.values():
            by_sender.setdefault(tx.sender, []).append(tx)
        for txs in by_sender.values():
            txs.sort(key=lambda t: t.nonce)

        balances = dict(state.balances)
        nonces = dict(state.nonces)
        selected: list[Transaction] = []

        # Round-robin across senders so one busy account cannot starve the others.
        senders = sorted(by_sender)
        position = 0
        while len(selected) < limit:
            progressed = False
            for sender in senders:
                if len(selected) >= limit:
                    break
                queue = by_sender[sender]
                if position >= len(queue):
                    continue
                tx = queue[position]
                if tx.nonce != nonces.get(sender, 0):
                    continue
                if balances.get(sender, 0) < tx.amount:
                    continue
                selected.append(tx)
                balances[sender] = balances.get(sender, 0) - tx.amount
                balances[tx.recipient] = balances.get(tx.recipient, 0) + tx.amount
                nonces[sender] = nonces.get(sender, 0) + 1
                progressed = True
            if not progressed:
                break
            position += 1

        return selected

    def remove_included(self, transactions: list[Transaction]) -> None:
        """Drop transactions that have been included in an applied block."""
        for tx in transactions:
            self._pending.pop(tx.hash(), None)

    def drop_stale(self, state: ChainState) -> int:
        """Evict transactions that can never apply (nonce already passed).

        Returns the number dropped. Called after each block so that transactions
        superseded by a competing one from the same sender do not sit forever.
        """
        stale = [
            tx_hash
            for tx_hash, tx in self._pending.items()
            if tx.nonce < state.nonce_of(tx.sender)
        ]
        for tx_hash in stale:
            del self._pending[tx_hash]
        return len(stale)

    def __len__(self) -> int:
        return len(self._pending)

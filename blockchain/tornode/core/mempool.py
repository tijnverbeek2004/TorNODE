from tornode.core.transaction import Transaction


class Mempool:
    """Pending transactions not yet included in a block."""

    def __init__(self) -> None:
        self._pending: dict[str, Transaction] = {}

    def add(self, tx: Transaction) -> None:
        self._pending[tx.hash()] = tx

    def pop_batch(self, limit: int) -> list[Transaction]:
        batch = list(self._pending.values())[:limit]
        for tx in batch:
            self._pending.pop(tx.hash(), None)
        return batch

    def __len__(self) -> int:
        return len(self._pending)

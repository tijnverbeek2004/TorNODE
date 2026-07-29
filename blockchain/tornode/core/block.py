from dataclasses import dataclass, field

from tornode.core.transaction import Transaction


@dataclass(slots=True)
class BlockHeader:
    index: int
    parent_hash: str
    state_root: str
    timestamp: float
    proposer: str
    signature: str | None = None


@dataclass(slots=True)
class Block:
    header: BlockHeader
    transactions: list[Transaction] = field(default_factory=list)

    def hash(self) -> str:
        raise NotImplementedError

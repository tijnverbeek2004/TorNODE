from tornode.core.block import Block


class ChainState:
    """In-memory chain of accepted blocks plus account balances/nonces."""

    def __init__(self, genesis: Block) -> None:
        self.blocks: list[Block] = [genesis]
        self.balances: dict[str, int] = {}
        self.nonces: dict[str, int] = {}

    @property
    def head(self) -> Block:
        return self.blocks[-1]

    @property
    def height(self) -> int:
        return len(self.blocks) - 1

    def apply_block(self, block: Block) -> None:
        raise NotImplementedError

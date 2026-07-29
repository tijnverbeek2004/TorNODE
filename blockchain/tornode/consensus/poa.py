"""Proof-of-Authority consensus: a fixed validator set takes turns proposing
blocks on a timer. Chosen as the starting point because it needs no staking
or mining infra, runs on free/low-resource hosts, and is deterministic —
which is exactly what makes it easy to chaos-test against.
"""

from tornode.core.block import Block


class ProofOfAuthority:
    def __init__(self, validators: list[str], block_time_secs: float = 2.0) -> None:
        self.validators = validators
        self.block_time_secs = block_time_secs

    def current_proposer(self, height: int) -> str:
        return self.validators[height % len(self.validators)]

    def propose_block(self, height: int, parent: Block) -> Block:
        raise NotImplementedError

    def validate_block(self, block: Block, parent: Block) -> bool:
        raise NotImplementedError

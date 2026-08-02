"""Proof-of-Authority consensus: a fixed validator set takes turns proposing
blocks on a timer. Chosen as the starting point because it needs no staking
or mining infra, runs on free/low-resource hosts, and is deterministic —
which is exactly what makes it easy to chaos-test against.

**Rotation is by time slot, not by block height.** This is the one non-obvious
choice here, and it is deliberate. Height-based rotation (``validators[height % n]``)
deadlocks the moment the validator whose turn it is goes offline: nobody else is
allowed to produce that height, so the chain stops forever and never recovers even
after the node comes back. Slot-based rotation gives each validator a window in
wall-clock time; if it misses its window, the slot simply passes and the next
validator takes the following one.

That property is the whole point for a chaos-testing target. Kill one of four
validators and block production continues at 3/4 rate; kill all of them and it
halts; bring one back and it resumes on its own. A tester can assert on any of
those, and none of them are observable with a height-locked rotation.
"""

from __future__ import annotations

import time

from tornode.core.block import Block, BlockHeader, compute_tx_root
from tornode.core.chainstate import ChainState, InvalidBlock, compute_state_root
from tornode.core.crypto import address_from_private_key, normalize_address
from tornode.core.transaction import Transaction

__all__ = ["ConsensusError", "ProofOfAuthority"]

# How many transactions a proposer will pack into one block. Small on purpose:
# devnet blocks should stay readable when you dump them.
DEFAULT_MAX_TXS_PER_BLOCK = 64


class ConsensusError(InvalidBlock):
    """Raised when a block is well-formed but violates the consensus rules.

    Subclasses InvalidBlock so callers that only care "was this block acceptable"
    can catch a single type.
    """


class ProofOfAuthority:
    def __init__(
        self,
        validators: list[str],
        block_time_secs: float = 2.0,
        genesis_timestamp: int = 0,
        max_txs_per_block: int = DEFAULT_MAX_TXS_PER_BLOCK,
    ) -> None:
        if not validators:
            raise ValueError("proof-of-authority needs at least one validator")
        if block_time_secs <= 0:
            raise ValueError(f"block_time_secs must be positive, got {block_time_secs}")

        self.validators = [normalize_address(v) for v in validators]
        if len(set(self.validators)) != len(self.validators):
            raise ValueError(f"duplicate validators: {self.validators}")

        self.block_time_secs = block_time_secs
        self.genesis_timestamp = int(genesis_timestamp)
        self.max_txs_per_block = max_txs_per_block

    # --- rotation ------------------------------------------------------------

    def slot_for(self, timestamp: float) -> int:
        """Which time slot a timestamp falls in. Slot 0 starts at genesis."""
        return int((int(timestamp) - self.genesis_timestamp) // self.block_time_secs)

    def slot_start(self, slot: int) -> int:
        """Wall-clock second at which ``slot`` opens."""
        return int(self.genesis_timestamp + slot * self.block_time_secs)

    def proposer_for_slot(self, slot: int) -> str:
        return self.validators[slot % len(self.validators)]

    def proposer_at(self, timestamp: float) -> str:
        """The only validator permitted to seal a block stamped at this time."""
        return self.proposer_for_slot(self.slot_for(timestamp))

    def current_proposer(self, timestamp: float | None = None) -> str:
        return self.proposer_at(time.time() if timestamp is None else timestamp)

    def is_validator(self, address: str) -> bool:
        try:
            return normalize_address(address) in self.validators
        except (TypeError, ValueError):
            return False

    def is_my_slot(self, address: str, timestamp: float | None = None) -> bool:
        ts = time.time() if timestamp is None else timestamp
        try:
            return self.proposer_at(ts) == normalize_address(address)
        except (TypeError, ValueError):
            return False

    # --- proposing -----------------------------------------------------------

    def propose_block(
        self,
        state: ChainState,
        transactions: list[Transaction],
        private_key: bytes,
        timestamp: float | None = None,
    ) -> Block:
        """Build and seal the next block on top of ``state``.

        The caller is responsible for selecting transactions that actually apply
        (``Mempool.select_batch`` does this); we re-simulate here anyway to derive
        the state root, which surfaces any mistake immediately rather than shipping
        a block the whole network will reject.
        """
        proposer = address_from_private_key(private_key)
        ts = int(time.time() if timestamp is None else timestamp)

        if not self.is_validator(proposer):
            raise ConsensusError(f"{proposer} is not in the validator set")
        expected = self.proposer_at(ts)
        if expected != proposer:
            raise ConsensusError(
                f"not {proposer}'s slot at t={ts}: slot {self.slot_for(ts)} belongs to {expected}"
            )

        # A block must never be stamped at or before its parent or validation
        # rejects it downstream. Clamp forward rather than fail: the caller asked
        # to propose now, and a one-second nudge is the least surprising fix.
        parent_ts = state.head.header.timestamp
        if ts <= parent_ts:
            ts = parent_ts + 1

        txs = list(transactions)[: self.max_txs_per_block]
        balances, nonces = state.simulate(txs, state.height + 1)

        header = BlockHeader(
            index=state.height + 1,
            parent_hash=state.head.hash(),
            state_root=compute_state_root(balances, nonces),
            tx_root=compute_tx_root(txs),
            timestamp=ts,
            proposer=proposer,
        )
        return Block(header, txs).seal(private_key)

    # --- validating ----------------------------------------------------------

    def validate_block(self, block: Block, state: ChainState) -> None:
        """Full check of an incoming block: consensus rules, then state transition.

        Raises ConsensusError for authority problems and InvalidBlock for state
        problems. Returns None when the block is acceptable.
        """
        header = block.header

        if not self.is_validator(header.proposer):
            raise ConsensusError(
                f"block {header.index} proposed by {header.proposer}, "
                f"which is not in the validator set"
            )

        if not header.signature:
            raise ConsensusError(f"block {header.index} is unsealed")

        if not block.is_sealed_by_proposer():
            raise ConsensusError(
                f"block {header.index} claims proposer {header.proposer} but its seal "
                f"recovers to {block.recover_proposer()}"
            )

        expected = self.proposer_at(header.timestamp)
        if expected != header.proposer:
            raise ConsensusError(
                f"block {header.index} was sealed by {header.proposer} but slot "
                f"{self.slot_for(header.timestamp)} belongs to {expected}"
            )

        # One block per slot, so a single validator cannot emit a burst inside its
        # own window. Genesis is exempt: it is not slot-aligned.
        parent = state.head
        if parent.header.index > 0 and self.slot_for(header.timestamp) <= self.slot_for(
            parent.header.timestamp
        ):
            raise ConsensusError(
                f"block {header.index} is in slot {self.slot_for(header.timestamp)}, "
                f"which is not after its parent's slot {self.slot_for(parent.header.timestamp)}"
            )

        state.validate_block(block)

    def is_acceptable(self, block: Block, state: ChainState) -> bool:
        """Boolean form of validate_block, for gossip paths that just want a filter."""
        try:
            self.validate_block(block, state)
        except InvalidBlock:
            return False
        return True

    # --- fork choice ---------------------------------------------------------

    def better_chain(self, ours: list[Block], theirs: list[Block]) -> bool:
        """True if ``theirs`` should replace ``ours`` as the canonical chain.

        Longest chain wins. Equal-length chains are broken by the lower head hash —
        arbitrary, but every node applies the same rule, so a partition that split
        the validator set converges on one branch instead of oscillating between them.
        """
        if len(theirs) != len(ours):
            return len(theirs) > len(ours)
        if not theirs or not ours:
            return False
        return theirs[-1].hash() < ours[-1].hash()

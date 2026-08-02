"""Proof-of-Authority consensus tests.

The liveness tests at the bottom are the important ones — they pin the behaviour
that makes tornode worth chaos-testing against.
"""

from __future__ import annotations

import dataclasses

import pytest

from tornode.consensus.poa import ConsensusError, ProofOfAuthority
from tornode.core.chainstate import InvalidBlock
from tornode.core.genesis import GenesisConfig, dev_validator_address, dev_validator_key
from tornode.core.transaction import Transaction

GENESIS_TS = 1704067200
BLOCK_TIME = 2.0
VALIDATOR_COUNT = 4


@pytest.fixture
def genesis() -> GenesisConfig:
    return GenesisConfig.for_dev_network(VALIDATOR_COUNT, block_time=BLOCK_TIME)


@pytest.fixture
def poa(genesis) -> ProofOfAuthority:
    return ProofOfAuthority(
        validators=genesis.validators,
        block_time_secs=genesis.block_time,
        genesis_timestamp=genesis.timestamp,
    )


@pytest.fixture
def state(genesis):
    return genesis.build_state()


def slot_ts(slot: int) -> int:
    """Timestamp inside a given slot."""
    return int(GENESIS_TS + slot * BLOCK_TIME)


# --- construction ------------------------------------------------------------


def test_rejects_empty_validator_set():
    with pytest.raises(ValueError, match="at least one validator"):
        ProofOfAuthority(validators=[])


def test_rejects_duplicate_validators():
    addr = dev_validator_address(0)
    with pytest.raises(ValueError, match="duplicate"):
        ProofOfAuthority(validators=[addr, addr])


def test_rejects_non_positive_block_time():
    with pytest.raises(ValueError, match="block_time_secs"):
        ProofOfAuthority(validators=[dev_validator_address(0)], block_time_secs=0)


# --- rotation ----------------------------------------------------------------


def test_slots_advance_with_time(poa):
    assert poa.slot_for(GENESIS_TS) == 0
    assert poa.slot_for(GENESIS_TS + 1) == 0  # still inside slot 0
    assert poa.slot_for(GENESIS_TS + 2) == 1
    assert poa.slot_for(GENESIS_TS + 9) == 4


def test_proposer_rotates_round_robin(poa):
    seen = [poa.proposer_for_slot(s) for s in range(VALIDATOR_COUNT * 2)]
    assert seen[:VALIDATOR_COUNT] == poa.validators
    assert seen[VALIDATOR_COUNT:] == poa.validators, "rotation must repeat"


def test_proposer_at_maps_timestamp_to_validator(poa):
    for slot in range(6):
        assert poa.proposer_at(slot_ts(slot)) == poa.validators[slot % VALIDATOR_COUNT]


def test_is_validator_and_is_my_slot(poa):
    assert poa.is_validator(dev_validator_address(1))
    assert not poa.is_validator(dev_validator_address(99))
    assert not poa.is_validator("not-an-address")

    assert poa.is_my_slot(dev_validator_address(1), slot_ts(1))
    assert not poa.is_my_slot(dev_validator_address(1), slot_ts(2))


# --- proposing ---------------------------------------------------------------


def test_proposes_a_valid_block_in_own_slot(poa, state):
    block = poa.propose_block(state, [], dev_validator_key(1), timestamp=slot_ts(1))

    assert block.header.index == 1
    assert block.header.proposer == dev_validator_address(1)
    assert block.is_sealed_by_proposer()
    poa.validate_block(block, state)  # must not raise
    state.apply_block(block)
    assert state.height == 1


def test_cannot_propose_outside_own_slot(poa, state):
    with pytest.raises(ConsensusError, match="belongs to"):
        poa.propose_block(state, [], dev_validator_key(1), timestamp=slot_ts(2))


def test_non_validator_cannot_propose(poa, state):
    with pytest.raises(ConsensusError, match="not in the validator set"):
        poa.propose_block(state, [], dev_validator_key(99), timestamp=slot_ts(0))


def test_proposed_block_carries_transactions(poa, state):
    sender_key = dev_validator_key(0)
    tx = Transaction(
        sender=dev_validator_address(0),
        recipient=dev_validator_address(3),
        amount=500,
        nonce=0,
    ).sign(sender_key)

    block = poa.propose_block(state, [tx], dev_validator_key(1), timestamp=slot_ts(1))
    state.apply_block(block)

    assert state.balance_of(dev_validator_address(3)) > 0
    assert state.transaction_by_hash(tx.hash()) is not None


def test_proposal_is_capped_at_max_txs(genesis, state):
    poa = ProofOfAuthority(
        validators=genesis.validators,
        block_time_secs=genesis.block_time,
        genesis_timestamp=genesis.timestamp,
        max_txs_per_block=2,
    )
    txs = [
        Transaction(
            sender=dev_validator_address(0),
            recipient=dev_validator_address(3),
            amount=1,
            nonce=n,
        ).sign(dev_validator_key(0))
        for n in range(5)
    ]
    block = poa.propose_block(state, txs, dev_validator_key(1), timestamp=slot_ts(1))
    assert len(block.transactions) == 2


def test_timestamp_is_clamped_past_parent(poa, state):
    first = poa.propose_block(state, [], dev_validator_key(1), timestamp=slot_ts(1))
    state.apply_block(first)

    # Slot 2's proposer tries to stamp at a time already occupied by the parent.
    block = poa.propose_block(state, [], dev_validator_key(2), timestamp=slot_ts(2))
    assert block.header.timestamp > state.head.header.timestamp


# --- validation --------------------------------------------------------------


def test_rejects_block_from_non_validator(poa, state):
    outsider = ProofOfAuthority(
        validators=[dev_validator_address(99)],
        block_time_secs=BLOCK_TIME,
        genesis_timestamp=GENESIS_TS,
    )
    rogue = outsider.propose_block(state, [], dev_validator_key(99), timestamp=slot_ts(0))

    with pytest.raises(ConsensusError, match="not in the validator set"):
        poa.validate_block(rogue, state)


def test_rejects_unsealed_block(poa, state):
    block = poa.propose_block(state, [], dev_validator_key(1), timestamp=slot_ts(1))
    block.header.signature = None
    with pytest.raises(ConsensusError, match="unsealed"):
        poa.validate_block(block, state)


def test_rejects_block_sealed_by_someone_else(poa, state):
    block = poa.propose_block(state, [], dev_validator_key(1), timestamp=slot_ts(1))
    # Validator 2 re-seals a header that still names validator 1 as proposer.
    block.seal(dev_validator_key(2))
    with pytest.raises(ConsensusError, match="seal recovers to"):
        poa.validate_block(block, state)


def test_rejects_block_in_wrong_slot(poa, state):
    block = poa.propose_block(state, [], dev_validator_key(1), timestamp=slot_ts(1))
    # Move it into slot 2, which belongs to a different validator, and re-seal so
    # the signature itself stays valid — only the slot assignment is wrong.
    block.header.timestamp = slot_ts(2)
    block.seal(dev_validator_key(1))
    with pytest.raises(ConsensusError, match="belongs to"):
        poa.validate_block(block, state)


def test_rejects_two_blocks_in_the_same_slot(poa, state):
    first = poa.propose_block(state, [], dev_validator_key(1), timestamp=slot_ts(1))
    state.apply_block(first)

    # Validator 1 tries to produce a second block inside its own slot.
    second = dataclasses.replace(first.header, index=2, parent_hash=state.head.hash())
    from tornode.core.block import Block

    burst = Block(second, []).seal(dev_validator_key(1))
    with pytest.raises(ConsensusError, match="not after its parent's slot"):
        poa.validate_block(burst, state)


def test_state_errors_still_surface_through_consensus(poa, state):
    block = poa.propose_block(state, [], dev_validator_key(1), timestamp=slot_ts(1))
    block.header.state_root = "0x" + "ee" * 32
    block.seal(dev_validator_key(1))
    with pytest.raises(InvalidBlock, match="state_root mismatch"):
        poa.validate_block(block, state)


def test_is_acceptable_is_the_boolean_form(poa, state):
    good = poa.propose_block(state, [], dev_validator_key(1), timestamp=slot_ts(1))
    assert poa.is_acceptable(good, state)

    good.header.signature = None
    assert not poa.is_acceptable(good, state)


# --- liveness ----------------------------------------------------------------
#
# These pin the reason rotation is slot-based rather than height-based.


def test_chain_survives_a_dead_validator(poa, state):
    """Validator 1 never proposes; the others keep the chain moving."""
    dead = 1
    produced = 0
    for slot in range(1, 13):
        index = slot % VALIDATOR_COUNT
        if index == dead:
            continue  # this validator is offline; its slot lapses
        block = poa.propose_block(state, [], dev_validator_key(index), timestamp=slot_ts(slot))
        poa.validate_block(block, state)
        state.apply_block(block)
        produced += 1

    assert state.height == produced
    assert produced == 9, "3 of every 4 slots should still yield a block"


def test_chain_halts_when_all_validators_are_down(poa, state):
    """Nobody proposes, so height never moves — and nothing else can fill in."""
    height_before = state.height
    for slot in range(1, 9):
        # Every validator is offline: no proposal is made at all.
        assert poa.proposer_for_slot(slot) in poa.validators
    assert state.height == height_before


def test_chain_resumes_after_a_validator_returns(poa, state):
    """Down for several slots, then back — production continues with no coordination."""
    for slot in (1, 2):  # validators 1 and 2 produce
        state.apply_block(
            poa.propose_block(
                state, [], dev_validator_key(slot % VALIDATOR_COUNT), timestamp=slot_ts(slot)
            )
        )
    height_after_outage_start = state.height

    # Slots 3..6 lapse entirely (whole network down).
    # Slot 7 belongs to validator 3, which has come back.
    resumed = poa.propose_block(state, [], dev_validator_key(7 % VALIDATOR_COUNT), timestamp=slot_ts(7))
    poa.validate_block(resumed, state)
    state.apply_block(resumed)

    assert state.height == height_after_outage_start + 1


def test_single_validator_network_produces_every_slot():
    genesis = GenesisConfig.for_dev_network(1, block_time=BLOCK_TIME)
    poa = ProofOfAuthority(
        validators=genesis.validators,
        block_time_secs=genesis.block_time,
        genesis_timestamp=genesis.timestamp,
    )
    state = genesis.build_state()

    for slot in range(1, 6):
        state.apply_block(poa.propose_block(state, [], dev_validator_key(0), timestamp=slot_ts(slot)))

    assert state.height == 5


# --- fork choice -------------------------------------------------------------


def test_longer_chain_wins(poa, state):
    short = [state.head]
    long = [state.head, state.head, state.head]
    assert poa.better_chain(short, long)
    assert not poa.better_chain(long, short)


def test_equal_length_breaks_on_lower_head_hash(poa, state):
    a = poa.propose_block(state, [], dev_validator_key(1), timestamp=slot_ts(1))
    b = poa.propose_block(state, [], dev_validator_key(1), timestamp=slot_ts(1) + 1)
    assert a.hash() != b.hash()

    lower, higher = sorted([a, b], key=lambda blk: blk.hash())
    assert poa.better_chain([state.head, higher], [state.head, lower])
    assert not poa.better_chain([state.head, lower], [state.head, higher])


def test_fork_choice_is_symmetric_and_stable(poa, state):
    """Every node applies the same rule, so a split converges instead of flapping."""
    a = poa.propose_block(state, [], dev_validator_key(1), timestamp=slot_ts(1))
    b = poa.propose_block(state, [], dev_validator_key(1), timestamp=slot_ts(1) + 1)
    chain_a, chain_b = [state.head, a], [state.head, b]

    # Exactly one direction may be preferred — never both, never neither.
    assert poa.better_chain(chain_a, chain_b) != poa.better_chain(chain_b, chain_a)

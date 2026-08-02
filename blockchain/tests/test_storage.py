"""On-disk storage tests: a node must come back with its chain intact."""

from __future__ import annotations

import pytest

from tornode.consensus.poa import ProofOfAuthority
from tornode.core.genesis import GenesisConfig, dev_validator_key
from tornode.storage import BlockStore, StorageMismatch

BLOCK_TIME = 2.0


@pytest.fixture
def genesis() -> GenesisConfig:
    return GenesisConfig.for_dev_network(2, block_time=BLOCK_TIME)


@pytest.fixture
def poa(genesis) -> ProofOfAuthority:
    return ProofOfAuthority(
        validators=genesis.validators,
        block_time_secs=genesis.block_time,
        genesis_timestamp=genesis.timestamp,
    )


def mine(chain, poa, slot: int):
    block = poa.propose_block(
        chain, [], dev_validator_key(slot % 2), timestamp=poa.slot_start(slot)
    )
    chain.apply_block(block)
    return block


def test_blocks_survive_a_restart(tmp_path, genesis, poa):
    path = tmp_path / "chain.sqlite"

    chain = genesis.build_state()
    with BlockStore(path) as store:
        store.bind_genesis(chain.blocks[0].hash())
        for slot in range(1, 5):
            store.append(mine(chain, poa, slot))
        original_head = chain.head.hash()
        original_height = chain.height

    # Fresh process: rebuild from genesis and replay what was stored.
    restored = genesis.build_state()
    with BlockStore(path) as store:
        for block in store.load_all():
            restored.apply_block(block)

    assert restored.height == original_height
    assert restored.head.hash() == original_head


def test_replayed_blocks_still_validate_under_consensus(tmp_path, genesis, poa):
    path = tmp_path / "chain.sqlite"
    chain = genesis.build_state()
    with BlockStore(path) as store:
        for slot in range(1, 4):
            store.append(mine(chain, poa, slot))

    restored = genesis.build_state()
    with BlockStore(path) as store:
        for block in store.load_all():
            # Full consensus validation, not a bare state apply — corrupted
            # storage must not put a node on a chain nobody else shares.
            poa.validate_block(block, restored)
            restored.apply_block(block)

    assert restored.height == 3


def test_state_is_reconstructed_not_just_the_blocks(tmp_path, genesis, poa):
    from tornode.core.genesis import dev_validator_address
    from tornode.core.transaction import Transaction

    path = tmp_path / "chain.sqlite"
    sender, recipient = dev_validator_address(0), dev_validator_address(1)
    tx = Transaction(sender=sender, recipient=recipient, amount=500, nonce=0).sign(
        dev_validator_key(0)
    )

    chain = genesis.build_state()
    block = poa.propose_block(chain, [tx], dev_validator_key(1), timestamp=poa.slot_start(1))
    chain.apply_block(block)
    with BlockStore(path) as store:
        store.append(block)
    expected_balance = chain.balance_of(recipient)

    restored = genesis.build_state()
    with BlockStore(path) as store:
        for b in store.load_all():
            restored.apply_block(b)

    assert restored.balance_of(recipient) == expected_balance
    assert restored.nonce_of(sender) == 1
    # And the transaction is findable again, which is what the RPC needs.
    assert restored.transaction_by_hash(tx.hash()) is not None


def test_height_tracks_appends(tmp_path, genesis, poa):
    chain = genesis.build_state()
    with BlockStore(tmp_path / "chain.sqlite") as store:
        assert store.height() == 0
        store.append(mine(chain, poa, 1))
        store.append(mine(chain, poa, 2))
        assert store.height() == 2


def test_appending_the_same_block_twice_is_idempotent(tmp_path, genesis, poa):
    chain = genesis.build_state()
    block = mine(chain, poa, 1)
    with BlockStore(tmp_path / "chain.sqlite") as store:
        store.append(block)
        store.append(block)
        assert len(store.load_all()) == 1


def test_genesis_binding_rejects_another_chains_directory(tmp_path, genesis):
    path = tmp_path / "chain.sqlite"
    other = GenesisConfig.for_dev_network(5, block_time=BLOCK_TIME)
    assert other.build_block().hash() != genesis.build_block().hash()

    with BlockStore(path) as store:
        store.bind_genesis(genesis.build_block().hash())

    with BlockStore(path) as store, pytest.raises(StorageMismatch, match="different --data-dir"):
        store.bind_genesis(other.build_block().hash())


def test_genesis_binding_is_idempotent_for_the_same_chain(tmp_path, genesis):
    path = tmp_path / "chain.sqlite"
    for _ in range(3):
        with BlockStore(path) as store:
            store.bind_genesis(genesis.build_block().hash())  # must not raise


def test_store_creates_missing_directories(tmp_path):
    nested = tmp_path / "a" / "b" / "chain.sqlite"
    with BlockStore(nested) as store:
        assert store.height() == 0
    assert nested.exists()


def test_empty_store_loads_nothing(tmp_path):
    with BlockStore(tmp_path / "chain.sqlite") as store:
        assert store.load_all() == []
        assert store.height() == 0

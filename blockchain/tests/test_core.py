"""Core type tests: crypto, transactions, blocks, state transition, genesis, mempool."""

from __future__ import annotations

import dataclasses

import pytest
from eth_account import Account
from eth_utils import to_checksum_address

from tornode.core.block import EMPTY_ROOT, Block, BlockHeader, compute_tx_root
from tornode.core.chainstate import ChainState, InvalidBlock, compute_state_root
from tornode.core.crypto import (
    address_from_private_key,
    is_address,
    keccak,
    normalize_address,
    recover_hash,
    sign_hash,
)
from tornode.core.genesis import GenesisConfig, dev_validator_address, dev_validator_key
from tornode.core.mempool import Mempool
from tornode.core.transaction import InvalidTransaction, Transaction

ALICE_KEY = b"\x11" * 32
BOB_KEY = b"\x22" * 32
CAROL_KEY = b"\x33" * 32


@pytest.fixture
def alice() -> str:
    return address_from_private_key(ALICE_KEY)


@pytest.fixture
def bob() -> str:
    return address_from_private_key(BOB_KEY)


@pytest.fixture
def carol() -> str:
    return address_from_private_key(CAROL_KEY)


# --- crypto ------------------------------------------------------------------


def test_keccak_matches_known_vector():
    # keccak-256("") — the canonical empty-input digest. Guards against someone
    # swapping in SHA3-256, which differs and would silently break eth compat.
    assert keccak(b"").hex() == "c5d2460186f7233c927e7db2dcc703c0e500b653ca82273b7bfad8045d85a470"


def test_normalize_address_accepts_variants(alice):
    assert normalize_address(alice.upper().replace("0X", "0x")) == alice
    assert normalize_address(alice[2:]) == alice
    assert normalize_address(to_checksum_address(alice)) == alice


@pytest.mark.parametrize("bad", ["0x1234", "", "0x" + "zz" * 20, "0x" + "11" * 19])
def test_normalize_address_rejects_malformed(bad):
    assert not is_address(bad)
    with pytest.raises(ValueError):
        normalize_address(bad)


def test_sign_and_recover_round_trip(alice):
    digest = keccak(b"a block header")
    assert recover_hash(digest, sign_hash(digest, ALICE_KEY)) == alice


def test_recover_rejects_wrong_digest(alice):
    sig = sign_hash(keccak(b"one"), ALICE_KEY)
    assert recover_hash(keccak(b"two"), sig) != alice


@pytest.mark.parametrize("bad_sig", ["0xdeadbeef", "0x" + "11" * 64, "not hex"])
def test_recover_rejects_malformed_signature(bad_sig):
    with pytest.raises(ValueError):
        recover_hash(keccak(b"x"), bad_sig)


# --- transactions ------------------------------------------------------------


def test_native_transaction_signs_and_validates(alice, bob):
    tx = Transaction(sender=alice, recipient=bob, amount=100, nonce=0).sign(ALICE_KEY)
    assert tx.is_valid()


def test_unsigned_transaction_is_invalid(alice, bob):
    assert not Transaction(sender=alice, recipient=bob, amount=100, nonce=0).is_valid()


@pytest.mark.parametrize("field,value", [("amount", 999), ("nonce", 7), ("recipient", None)])
def test_tampering_invalidates_signature(alice, bob, carol, field, value):
    tx = Transaction(sender=alice, recipient=bob, amount=100, nonce=0).sign(ALICE_KEY)
    tampered = dataclasses.replace(tx, **{field: carol if value is None else value})
    assert not tampered.is_valid()


def test_transaction_rejects_negative_values(alice, bob):
    with pytest.raises(InvalidTransaction):
        Transaction(sender=alice, recipient=bob, amount=-1, nonce=0)
    with pytest.raises(InvalidTransaction):
        Transaction(sender=alice, recipient=bob, amount=1, nonce=-1)


def test_transaction_dict_round_trip(alice, bob):
    tx = Transaction(sender=alice, recipient=bob, amount=5, nonce=2, chain_id=7777).sign(ALICE_KEY)
    restored = Transaction.from_dict(tx.to_dict())
    assert restored == tx
    assert restored.hash() == tx.hash()


def test_from_dict_rejects_garbage():
    with pytest.raises(InvalidTransaction):
        Transaction.from_dict({"sender": "nope"})


# --- Ethereum interop --------------------------------------------------------


def _sign_eth(tx_dict: dict, key: bytes = ALICE_KEY):
    return Account.sign_transaction(tx_dict, key)


@pytest.mark.parametrize(
    "extra",
    [
        {"maxFeePerGas": 10**9, "maxPriorityFeePerGas": 10**9, "type": 2},  # EIP-1559
        {"gasPrice": 10**9},  # legacy / EIP-155
    ],
    ids=["eip1559", "legacy"],
)
def test_raw_ethereum_transaction_decodes(alice, bob, extra):
    signed = _sign_eth(
        {"to": to_checksum_address(bob), "value": 10**18, "gas": 21000,
         "nonce": 3, "chainId": 7777, **extra}
    )
    tx = Transaction.from_raw_ethereum(bytes(signed.raw_transaction), expected_chain_id=7777)

    assert tx.sender == alice
    assert tx.recipient == bob
    assert tx.amount == 10**18
    assert tx.nonce == 3
    assert tx.chain_id == 7777
    assert tx.is_valid()


@pytest.mark.parametrize(
    "extra",
    [
        {"maxFeePerGas": 10**9, "maxPriorityFeePerGas": 10**9, "type": 2},
        {"gasPrice": 10**9},
    ],
    ids=["eip1559", "legacy"],
)
def test_tx_hash_matches_what_the_client_computed(bob, extra):
    """The client polls getTransactionByHash with *its* hash — ours must match."""
    signed = _sign_eth(
        {"to": to_checksum_address(bob), "value": 1, "gas": 21000,
         "nonce": 0, "chainId": 7777, **extra}
    )
    tx = Transaction.from_raw_ethereum(bytes(signed.raw_transaction), expected_chain_id=7777)
    assert tx.hash() == "0x" + signed.hash.hex().removeprefix("0x")


def test_wrong_chain_id_is_rejected(bob):
    signed = _sign_eth(
        {"to": to_checksum_address(bob), "value": 1, "gas": 21000, "nonce": 0,
         "chainId": 1, "maxFeePerGas": 10**9, "maxPriorityFeePerGas": 10**9, "type": 2}
    )
    with pytest.raises(InvalidTransaction, match="wrong chain id"):
        Transaction.from_raw_ethereum(bytes(signed.raw_transaction), expected_chain_id=7777)


def test_contract_creation_is_rejected_with_a_clear_reason():
    signed = _sign_eth(
        {"value": 0, "gas": 100000, "nonce": 0, "chainId": 7777, "data": b"\x60\x60",
         "maxFeePerGas": 10**9, "maxPriorityFeePerGas": 10**9, "type": 2}
    )
    with pytest.raises(InvalidTransaction, match="no EVM"):
        Transaction.from_raw_ethereum(bytes(signed.raw_transaction), expected_chain_id=7777)


@pytest.mark.parametrize("payload", [b"", b"\xff\xff\xff", b"\x02garbage"])
def test_malformed_raw_payloads_raise_invalid_transaction(payload):
    with pytest.raises(InvalidTransaction):
        Transaction.from_raw_ethereum(payload, expected_chain_id=7777)


# --- blocks ------------------------------------------------------------------


def _header(index=1, parent="0x" + "00" * 32, state_root=EMPTY_ROOT, tx_root=EMPTY_ROOT,
            timestamp=1704067202, proposer=None) -> BlockHeader:
    return BlockHeader(
        index=index,
        parent_hash=parent,
        state_root=state_root,
        tx_root=tx_root,
        timestamp=timestamp,
        proposer=proposer or address_from_private_key(ALICE_KEY),
    )


def test_block_seal_recovers_to_proposer(alice):
    block = Block(_header(proposer=alice)).seal(ALICE_KEY)
    assert block.recover_proposer() == alice
    assert block.is_sealed_by_proposer()


def test_block_sealed_by_wrong_key_is_detected(alice):
    block = Block(_header(proposer=alice)).seal(BOB_KEY)
    assert not block.is_sealed_by_proposer()


def test_unsealed_block_has_no_proposer(alice):
    assert Block(_header(proposer=alice)).recover_proposer() is None


def test_block_hash_changes_with_seal(alice):
    unsealed = Block(_header(proposer=alice))
    before = unsealed.hash()
    unsealed.seal(ALICE_KEY)
    assert unsealed.hash() != before


def test_tx_root_binds_transaction_order(alice, bob):
    t1 = Transaction(sender=alice, recipient=bob, amount=1, nonce=0).sign(ALICE_KEY)
    t2 = Transaction(sender=alice, recipient=bob, amount=2, nonce=1).sign(ALICE_KEY)
    assert compute_tx_root([t1, t2]) != compute_tx_root([t2, t1])
    assert compute_tx_root([]) == EMPTY_ROOT


def test_swapping_transactions_breaks_the_tx_root(alice, bob):
    txs = [Transaction(sender=alice, recipient=bob, amount=1, nonce=0).sign(ALICE_KEY)]
    block = Block(_header(tx_root=compute_tx_root(txs)), txs)
    assert block.has_valid_tx_root()

    block.transactions = [Transaction(sender=alice, recipient=bob, amount=999, nonce=0).sign(ALICE_KEY)]
    assert not block.has_valid_tx_root()


def test_block_dict_round_trip(alice, bob):
    txs = [Transaction(sender=alice, recipient=bob, amount=1, nonce=0).sign(ALICE_KEY)]
    block = Block(_header(tx_root=compute_tx_root(txs)), txs).seal(ALICE_KEY)
    restored = Block.from_dict(block.to_dict())
    assert restored.hash() == block.hash()
    assert restored.transactions == block.transactions


def test_header_timestamp_is_coerced_to_int(alice):
    assert BlockHeader(1, "0x" + "00" * 32, EMPTY_ROOT, EMPTY_ROOT, 1704067202.9, alice).timestamp == 1704067202


# --- genesis -----------------------------------------------------------------


def test_dev_validators_are_deterministic():
    assert dev_validator_key(0) == dev_validator_key(0)
    assert dev_validator_address(0) != dev_validator_address(1)
    # The property the whole no-coordination devnet bootstrap rests on.
    assert address_from_private_key(dev_validator_key(2)) == dev_validator_address(2)


def test_genesis_block_is_identical_across_independent_builds():
    a = GenesisConfig.for_dev_network(4).build_block()
    b = GenesisConfig.for_dev_network(4).build_block()
    assert a.hash() == b.hash()


def test_genesis_differs_by_validator_count_and_chain_id():
    base = GenesisConfig.for_dev_network(3).build_block().hash()
    assert GenesisConfig.for_dev_network(4).build_block().hash() != base
    # chain_id is not in the block, but the alloc is — so a differing validator set is what moves it
    assert GenesisConfig.for_dev_network(3, chain_id=999).build_block().hash() == base


def test_genesis_validation_rejects_bad_config():
    with pytest.raises(ValueError, match="at least one validator"):
        GenesisConfig(validators=[])
    with pytest.raises(ValueError, match="duplicate"):
        GenesisConfig(validators=[dev_validator_address(0), dev_validator_address(0)])
    with pytest.raises(ValueError, match="block_time"):
        GenesisConfig(validators=[dev_validator_address(0)], block_time=0)


def test_genesis_json_round_trip(tmp_path):
    cfg = GenesisConfig.for_dev_network(3, chain_id=1234, block_time=0.5)
    path = tmp_path / "genesis.json"
    cfg.save(path)
    restored = GenesisConfig.load(path)
    assert restored.to_dict() == cfg.to_dict()
    assert restored.build_block().hash() == cfg.build_block().hash()


def test_genesis_state_is_funded():
    cfg = GenesisConfig.for_dev_network(2)
    state = cfg.build_state()
    assert state.height == 0
    assert state.balance_of(dev_validator_address(0)) > 0
    assert state.head.header.state_root == state.state_root()


# --- state transition --------------------------------------------------------


@pytest.fixture
def state() -> ChainState:
    cfg = GenesisConfig(
        validators=[address_from_private_key(ALICE_KEY)],
        alloc={address_from_private_key(ALICE_KEY): 1000},
    )
    return cfg.build_state()


def _next_block(state: ChainState, txs: list[Transaction], proposer_key=ALICE_KEY) -> Block:
    """Build a correctly-formed child of the current head."""
    balances, nonces = state.simulate(txs, state.height + 1)
    header = BlockHeader(
        index=state.height + 1,
        parent_hash=state.head.hash(),
        state_root=compute_state_root(balances, nonces),
        tx_root=compute_tx_root(txs),
        timestamp=state.head.header.timestamp + 2,
        proposer=address_from_private_key(proposer_key),
    )
    return Block(header, txs).seal(proposer_key)


def test_apply_empty_block_advances_height(state):
    state.apply_block(_next_block(state, []))
    assert state.height == 1


def test_apply_block_moves_balance(state, alice, bob):
    tx = Transaction(sender=alice, recipient=bob, amount=250, nonce=0).sign(ALICE_KEY)
    state.apply_block(_next_block(state, [tx]))

    assert state.balance_of(alice) == 750
    assert state.balance_of(bob) == 250
    assert state.nonce_of(alice) == 1


def test_transaction_is_indexed_after_application(state, alice, bob):
    tx = Transaction(sender=alice, recipient=bob, amount=1, nonce=0).sign(ALICE_KEY)
    block = _next_block(state, [tx])
    state.apply_block(block)

    found = state.transaction_by_hash(tx.hash())
    assert found is not None
    located_tx, located_block, position = found
    assert located_tx == tx
    assert located_block.hash() == block.hash()
    assert position == 0
    assert state.block_by_hash(block.hash()) is block
    assert state.block_by_index(1) is block


def test_rejects_wrong_height(state):
    block = _next_block(state, [])
    block.header.index = 5
    with pytest.raises(InvalidBlock, match="expected block at height"):
        state.apply_block(block)


def test_rejects_wrong_parent(state):
    block = _next_block(state, [])
    block.header.parent_hash = "0x" + "ab" * 32
    with pytest.raises(InvalidBlock, match="parent hash mismatch"):
        state.apply_block(block)


def test_rejects_tampered_tx_root(state, alice, bob):
    tx = Transaction(sender=alice, recipient=bob, amount=1, nonce=0).sign(ALICE_KEY)
    block = _next_block(state, [tx])
    block.header.tx_root = EMPTY_ROOT
    with pytest.raises(InvalidBlock, match="tx_root mismatch"):
        state.apply_block(block)


def test_rejects_wrong_state_root(state):
    block = _next_block(state, [])
    block.header.state_root = "0x" + "cd" * 32
    with pytest.raises(InvalidBlock, match="state_root mismatch"):
        state.apply_block(block)


def test_rejects_backwards_timestamp(state):
    block = _next_block(state, [])
    block.header.timestamp = state.head.header.timestamp - 1
    with pytest.raises(InvalidBlock, match="before parent"):
        state.apply_block(block)


def test_rejects_overspend(state, alice, bob):
    tx = Transaction(sender=alice, recipient=bob, amount=5000, nonce=0).sign(ALICE_KEY)
    with pytest.raises(InvalidBlock, match="less than amount"):
        state.apply_block(_next_block(state, [tx]))


def test_rejects_bad_nonce(state, alice, bob):
    tx = Transaction(sender=alice, recipient=bob, amount=1, nonce=9).sign(ALICE_KEY)
    with pytest.raises(InvalidBlock, match="nonce 9 but account is at 0"):
        state.apply_block(_next_block(state, [tx]))


def test_rejects_unsigned_transaction(state, alice, bob):
    tx = Transaction(sender=alice, recipient=bob, amount=1, nonce=0)
    with pytest.raises(InvalidBlock, match="signature"):
        state.apply_block(_next_block(state, [tx]))


def test_rejected_block_leaves_state_untouched(state, alice, bob):
    good = Transaction(sender=alice, recipient=bob, amount=10, nonce=0).sign(ALICE_KEY)
    bad = Transaction(sender=alice, recipient=bob, amount=10**9, nonce=1).sign(ALICE_KEY)

    before_root, before_height = state.state_root(), state.height
    with pytest.raises(InvalidBlock):
        state.apply_block(_next_block(state, [good, bad]))

    assert state.height == before_height
    assert state.state_root() == before_root
    assert state.balance_of(alice) == 1000  # the good tx must not have landed either


def test_state_root_is_order_independent():
    a = compute_state_root({"0x" + "11" * 20: 5, "0x" + "22" * 20: 7}, {})
    b = compute_state_root({"0x" + "22" * 20: 7, "0x" + "11" * 20: 5}, {})
    assert a == b


def test_can_apply_reports_reason(state, alice, bob):
    assert state.can_apply(
        Transaction(sender=alice, recipient=bob, amount=1, nonce=0).sign(ALICE_KEY)
    ) is None
    assert "less than amount" in state.can_apply(
        Transaction(sender=alice, recipient=bob, amount=10**9, nonce=0).sign(ALICE_KEY)
    )


# --- mempool -----------------------------------------------------------------


def test_mempool_rejects_invalid_and_duplicate(state, alice, bob):
    pool = Mempool()
    tx = Transaction(sender=alice, recipient=bob, amount=1, nonce=0).sign(ALICE_KEY)

    assert pool.add(tx) is True
    assert pool.add(tx) is False  # duplicate
    assert pool.add(Transaction(sender=alice, recipient=bob, amount=1, nonce=1)) is False  # unsigned
    assert len(pool) == 1


def test_mempool_respects_capacity(state, alice, bob):
    pool = Mempool(max_pending=2)
    for nonce in range(5):
        pool.add(Transaction(sender=alice, recipient=bob, amount=1, nonce=nonce).sign(ALICE_KEY))
    assert len(pool) == 2


def test_select_batch_orders_by_nonce_and_is_non_destructive(state, alice, bob):
    pool = Mempool()
    # Added out of order on purpose.
    for nonce in (2, 0, 1):
        pool.add(Transaction(sender=alice, recipient=bob, amount=1, nonce=nonce).sign(ALICE_KEY))

    batch = pool.select_batch(10, state)
    assert [t.nonce for t in batch] == [0, 1, 2]
    assert len(pool) == 3  # nothing consumed


def test_select_batch_skips_nonce_gaps(state, alice, bob):
    pool = Mempool()
    pool.add(Transaction(sender=alice, recipient=bob, amount=1, nonce=0).sign(ALICE_KEY))
    pool.add(Transaction(sender=alice, recipient=bob, amount=1, nonce=5).sign(ALICE_KEY))

    assert [t.nonce for t in pool.select_batch(10, state)] == [0]


def test_select_batch_stops_at_insufficient_balance(state, alice, bob):
    pool = Mempool()
    pool.add(Transaction(sender=alice, recipient=bob, amount=800, nonce=0).sign(ALICE_KEY))
    pool.add(Transaction(sender=alice, recipient=bob, amount=800, nonce=1).sign(ALICE_KEY))

    # Alice has 1000: the first fits, the second cannot.
    assert [t.amount for t in pool.select_batch(10, state)] == [800]


def test_selected_batch_always_forms_a_valid_block(state, alice, bob):
    pool = Mempool()
    for nonce in range(4):
        pool.add(Transaction(sender=alice, recipient=bob, amount=100, nonce=nonce).sign(ALICE_KEY))

    batch = pool.select_batch(10, state)
    state.apply_block(_next_block(state, batch))  # must not raise
    assert state.nonce_of(alice) == len(batch)


def test_remove_included_and_drop_stale(state, alice, bob):
    pool = Mempool()
    txs = [
        Transaction(sender=alice, recipient=bob, amount=1, nonce=n).sign(ALICE_KEY)
        for n in range(3)
    ]
    for tx in txs:
        pool.add(tx)

    state.apply_block(_next_block(state, txs[:2]))
    pool.remove_included(txs[:2])
    assert len(pool) == 1

    # A leftover transaction whose nonce the chain has passed is unusable.
    pool.add(Transaction(sender=alice, recipient=bob, amount=1, nonce=0).sign(ALICE_KEY))
    assert pool.drop_stale(state) == 1


def test_select_batch_is_fair_across_senders(alice, bob, carol):
    cfg = GenesisConfig(validators=[alice], alloc={alice: 1000, bob: 1000})
    st = cfg.build_state()

    pool = Mempool()
    for nonce in range(5):
        pool.add(Transaction(sender=alice, recipient=carol, amount=1, nonce=nonce).sign(ALICE_KEY))
    for nonce in range(5):
        pool.add(Transaction(sender=bob, recipient=carol, amount=1, nonce=nonce).sign(BOB_KEY))

    batch = pool.select_batch(4, st)
    senders = {t.sender for t in batch}
    assert senders == {alice, bob}, "one busy sender should not starve the other"

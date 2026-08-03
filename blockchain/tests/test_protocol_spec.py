"""Conformance tests for PROTOCOL.md.

Every hashing and encoding rule in the spec is re-implemented here **from the
document text**, using only rlp/keccak/secp256k1 primitives — deliberately not
calling tornode's own helpers. Then the two are compared.

The point is that a published protocol spec rots the moment someone changes an
encoding without touching the document, and a wrong spec is worse than none: it
sends an implementer down a path that cannot work. These tests fail the build
instead.

If one of these fails, decide which side is wrong before "fixing" it. Changing an
encoding is a wire-breaking change for every client already written against it.
"""

from __future__ import annotations

import rlp
from eth_account import Account
from eth_keys import keys
from eth_utils import keccak, to_checksum_address

from tornode.consensus.poa import ProofOfAuthority
from tornode.core.genesis import GenesisConfig, dev_validator_address, dev_validator_key
from tornode.core.transaction import Transaction

CHAIN_ID = 7777
BLOCK_TIME = 2.0


def unhex(value: str) -> bytes:
    return bytes.fromhex(value[2:] if value.startswith("0x") else value)


# --- the spec, re-implemented from PROTOCOL.md §7 ----------------------------


def spec_tx_signing_bytes(tx) -> bytes:
    return rlp.encode(
        [tx.nonce, unhex(tx.sender), unhex(tx.recipient), tx.amount, tx.data, tx.chain_id]
    )


def spec_tx_hash(tx) -> str:
    if tx.raw is not None:
        return "0x" + keccak(tx.raw).hex()
    return "0x" + keccak(spec_tx_signing_bytes(tx)).hex()


def spec_block_signing_bytes(header) -> bytes:
    return rlp.encode(
        [
            header.index,
            unhex(header.parent_hash),
            unhex(header.state_root),
            unhex(header.tx_root),
            header.timestamp,
            unhex(header.proposer),
        ]
    )


def spec_block_hash(block) -> str:
    seal = unhex(block.header.signature) if block.header.signature else b""
    return "0x" + keccak(spec_block_signing_bytes(block.header) + seal).hex()


def spec_tx_root(transactions) -> str:
    if not transactions:
        return "0x" + "00" * 32
    return "0x" + keccak(b"".join(unhex(t.hash()) for t in transactions)).hex()


def spec_state_root(balances: dict, nonces: dict) -> str:
    addresses = sorted(set(balances) | set(nonces))
    items = [
        [unhex(a), balances.get(a, 0), nonces.get(a, 0)]
        for a in addresses
        if not (balances.get(a, 0) == 0 and nonces.get(a, 0) == 0)
    ]
    return "0x" + keccak(rlp.encode(items)).hex()


def spec_dev_key(index: int) -> bytes:
    return keccak(f"tornode-dev-validator-{index}".encode())


def spec_slot(timestamp: int, genesis_timestamp: int, block_time: float) -> int:
    return int((timestamp - genesis_timestamp) // block_time)


# --- fixtures ----------------------------------------------------------------


def make_chain():
    genesis = GenesisConfig.for_dev_network(3, chain_id=CHAIN_ID, block_time=BLOCK_TIME)
    poa = ProofOfAuthority(genesis.validators, genesis.block_time, genesis.timestamp)
    return genesis, poa, genesis.build_state()


def native_tx():
    return Transaction(
        sender=dev_validator_address(0),
        recipient=dev_validator_address(2),
        amount=42,
        nonce=0,
        chain_id=CHAIN_ID,
    ).sign(dev_validator_key(0))


def raw_eth_tx():
    signed = Account.sign_transaction(
        {
            "to": to_checksum_address(dev_validator_address(2)),
            "value": 7,
            "gas": 21000,
            "maxFeePerGas": 10**9,
            "maxPriorityFeePerGas": 10**9,
            "nonce": 0,
            "chainId": CHAIN_ID,
            "type": 2,
        },
        dev_validator_key(0),
    )
    return Transaction.from_raw_ethereum(bytes(signed.raw_transaction), expected_chain_id=CHAIN_ID)


# --- §7 hashing ---------------------------------------------------------------


def test_spec_transaction_hash_matches_native():
    tx = native_tx()
    assert spec_tx_hash(tx) == tx.hash()


def test_spec_transaction_hash_matches_raw_ethereum():
    tx = raw_eth_tx()
    assert spec_tx_hash(tx) == tx.hash()


def test_spec_block_hash_matches():
    _, poa, chain = make_chain()
    block = poa.propose_block(chain, [native_tx()], dev_validator_key(1), timestamp=poa.slot_start(1))
    assert spec_block_hash(block) == block.hash()


def test_spec_tx_root_matches():
    _, poa, chain = make_chain()
    tx = native_tx()
    block = poa.propose_block(chain, [tx], dev_validator_key(1), timestamp=poa.slot_start(1))
    assert spec_tx_root([tx]) == block.header.tx_root
    assert spec_tx_root([]) == "0x" + "00" * 32


def test_spec_state_root_matches_before_and_after_a_block():
    genesis, poa, chain = make_chain()
    assert spec_state_root(dict(genesis.alloc), {}) == chain.blocks[0].header.state_root

    block = poa.propose_block(chain, [native_tx()], dev_validator_key(1), timestamp=poa.slot_start(1))
    chain.apply_block(block)
    assert spec_state_root(chain.balances, chain.nonces) == block.header.state_root


def test_spec_seal_recovers_to_proposer():
    _, poa, chain = make_chain()
    block = poa.propose_block(chain, [], dev_validator_key(1), timestamp=poa.slot_start(1))

    sig = keys.Signature(signature_bytes=unhex(block.header.signature))
    digest = keccak(spec_block_signing_bytes(block.header))
    recovered = sig.recover_public_key_from_msg_hash(digest).to_address().lower()
    assert recovered == block.header.proposer


# --- §8 consensus ---------------------------------------------------------------


def test_spec_slot_rotation_matches():
    genesis, poa, _ = make_chain()
    for slot in range(8):
        ts = poa.slot_start(slot)
        expected = genesis.validators[
            spec_slot(ts, genesis.timestamp, genesis.block_time) % len(genesis.validators)
        ]
        assert expected == poa.proposer_at(ts)


# --- §10 genesis ------------------------------------------------------------------


def test_spec_dev_validator_key_derivation_matches():
    for i in range(4):
        assert spec_dev_key(i) == dev_validator_key(i)


def test_spec_genesis_block_matches():
    _, _, chain = make_chain()
    assert spec_block_hash(chain.blocks[0]) == chain.blocks[0].hash()
    assert chain.blocks[0].header.parent_hash == "0x" + "00" * 32
    assert chain.blocks[0].header.tx_root == "0x" + "00" * 32
    assert chain.blocks[0].header.proposer == "0x" + "00" * 20
    assert chain.blocks[0].header.signature is None


# --- §5/§6 wire encoding ----------------------------------------------------------


def test_spec_hex_prefix_conventions():
    """§6 documents that data/raw are unprefixed while everything else is not.

    It is an inconsistency, but it is the *documented* inconsistency — a client
    that strips a prefix that is not there gets the wrong bytes.
    """
    d = native_tx().to_dict()
    assert not d["data"].startswith("0x"), "data is documented as unprefixed hex"
    assert d["signature"].startswith("0x"), "signature is documented as 0x-prefixed"
    assert d["sender"].startswith("0x")
    assert d["recipient"].startswith("0x")

    raw = raw_eth_tx().to_dict()
    assert not raw["raw"].startswith("0x"), "raw is documented as unprefixed hex"


def test_spec_block_header_fields_are_present_and_typed():
    _, poa, chain = make_chain()
    block = poa.propose_block(chain, [], dev_validator_key(1), timestamp=poa.slot_start(1))
    header = block.to_dict()["header"]

    for field in ("index", "parent_hash", "state_root", "tx_root", "timestamp", "proposer",
                  "signature"):
        assert field in header, f"PROTOCOL.md §5 documents {field}"
    assert isinstance(header["timestamp"], int), "§5: timestamps are integer seconds, never float"
    assert isinstance(header["index"], int)


def test_spec_amount_needs_a_bignum():
    """§6 warns that amount overflows int64. Keep that warning honest."""
    genesis = GenesisConfig.for_dev_network(1)
    assert genesis.alloc[dev_validator_address(0)] > 2**63 - 1

"""JSON-RPC tests, driven the way a real client drives the node.

The Ethereum tests deliberately build transactions with ``eth_account`` — the same
library web3.py signs with — rather than tornode's native constructor, so they
exercise the actual compatibility path end to end.
"""

from __future__ import annotations

import pytest
from eth_account import Account
from eth_utils import to_checksum_address
from fastapi.testclient import TestClient

from tornode.consensus.poa import ProofOfAuthority
from tornode.core.genesis import GenesisConfig, dev_validator_address, dev_validator_key
from tornode.network.node import Node
from tornode.network.p2p import GossipNetwork
from tornode.rpc.server import create_app

CHAIN_ID = 7777
BLOCK_TIME = 2.0
VALIDATORS = 3


@pytest.fixture
def genesis() -> GenesisConfig:
    return GenesisConfig.for_dev_network(VALIDATORS, chain_id=CHAIN_ID, block_time=BLOCK_TIME)


@pytest.fixture
def node(genesis) -> Node:
    chain = genesis.build_state()
    consensus = ProofOfAuthority(
        validators=genesis.validators,
        block_time_secs=genesis.block_time,
        genesis_timestamp=genesis.timestamp,
    )
    network = GossipNetwork("rpc-test", "127.0.0.1:0", chain.blocks[0].hash(), genesis.chain_id)
    return Node("rpc-test", chain, consensus, network, dev_validator_key(0), chain_id=CHAIN_ID)


@pytest.fixture
def client(node) -> TestClient:
    return TestClient(create_app(node))


def call(client: TestClient, method: str, params=None, path: str = "/", request_id=1):
    response = client.post(
        path, json={"jsonrpc": "2.0", "id": request_id, "method": method, "params": params or []}
    )
    assert response.status_code == 200, response.text
    return response.json()


def result(client: TestClient, method: str, params=None, path: str = "/"):
    body = call(client, method, params, path)
    assert "error" not in body, f"{method} returned {body['error']}"
    return body["result"]


def mine(node: Node, slot: int, transactions=None):
    """Seal one block in the given slot, using whichever validator owns it."""
    index = slot % VALIDATORS
    block = node.consensus.propose_block(
        node.chain,
        transactions or [],
        dev_validator_key(index),
        timestamp=node.consensus.slot_start(slot),
    )
    node.chain.apply_block(block)
    return block


# --- envelope ----------------------------------------------------------------


def test_unknown_method_returns_method_not_found(client):
    body = call(client, "eth_thisDoesNotExist")
    assert body["error"]["code"] == -32601


def test_malformed_json_returns_parse_error(client):
    response = client.post("/", content=b"{not json")
    assert response.json()["error"]["code"] == -32700


def test_request_id_is_echoed(client):
    assert call(client, "eth_blockNumber", request_id="abc-123")["id"] == "abc-123"


def test_batch_requests(client):
    response = client.post(
        "/",
        json=[
            {"jsonrpc": "2.0", "id": 1, "method": "eth_blockNumber", "params": []},
            {"jsonrpc": "2.0", "id": 2, "method": "eth_chainId", "params": []},
        ],
    )
    body = response.json()
    assert [item["id"] for item in body] == [1, 2]
    assert body[1]["result"] == hex(CHAIN_ID)


def test_notification_gets_no_body(client):
    """A request without an id is a notification: run it, answer nothing."""
    response = client.post("/", json={"jsonrpc": "2.0", "method": "eth_blockNumber"})
    assert response.status_code == 204


def test_wrong_param_count_is_invalid_params(client):
    body = call(client, "eth_getBalance", [])
    assert body["error"]["code"] == -32602


# --- routing -----------------------------------------------------------------


def test_eth_and_sol_share_the_root_endpoint(client):
    """A real client cannot be told to use a path prefix, so both must work at /."""
    assert result(client, "eth_chainId") == hex(CHAIN_ID)
    assert result(client, "getHealth") == "ok"


def test_explicit_prefixes_still_work(client):
    assert result(client, "eth_chainId", path="/eth") == hex(CHAIN_ID)
    assert result(client, "getHealth", path="/sol") == "ok"


def test_health_and_status_endpoints(client, node):
    assert client.get("/health").json()["status"] == "ok"
    status = client.get("/status").json()
    assert status["chain_id"] == CHAIN_ID
    assert status["is_validator"] is True


# --- eth: metadata -----------------------------------------------------------


def test_chain_metadata(client):
    assert result(client, "eth_chainId") == hex(CHAIN_ID)
    assert result(client, "net_version") == str(CHAIN_ID)  # decimal, not hex
    assert result(client, "web3_clientVersion").startswith("tornode/")
    assert result(client, "eth_syncing") is False
    assert result(client, "eth_accounts") == []
    assert result(client, "eth_gasPrice") == "0x0"


def test_block_number_tracks_the_chain(client, node):
    assert result(client, "eth_blockNumber") == "0x0"
    mine(node, 1)
    mine(node, 2)
    assert result(client, "eth_blockNumber") == "0x2"


# --- eth: accounts -----------------------------------------------------------


def test_get_balance_of_funded_validator(client):
    balance = int(result(client, "eth_getBalance", [dev_validator_address(0), "latest"]), 16)
    assert balance == 1000 * 10**18


def test_get_balance_of_unknown_account_is_zero(client):
    assert result(client, "eth_getBalance", ["0x" + "ab" * 20, "latest"]) == "0x0"


def test_get_balance_rejects_bad_address(client):
    body = call(client, "eth_getBalance", ["not-an-address", "latest"])
    assert body["error"]["code"] == -32602


def test_get_balance_accepts_checksummed_address(client):
    """Clients send EIP-55 checksummed addresses; lowercase-only lookup would miss."""
    checksummed = to_checksum_address(dev_validator_address(0))
    assert int(result(client, "eth_getBalance", [checksummed, "latest"]), 16) > 0


def test_transaction_count_is_the_next_nonce(client):
    assert result(client, "eth_getTransactionCount", [dev_validator_address(0), "latest"]) == "0x0"


# --- eth: blocks -------------------------------------------------------------


def test_get_block_by_number_and_tags(client, node):
    mine(node, 1)
    latest = result(client, "eth_getBlockByNumber", ["latest", False])
    by_number = result(client, "eth_getBlockByNumber", ["0x1", False])
    earliest = result(client, "eth_getBlockByNumber", ["earliest", False])

    assert latest["hash"] == by_number["hash"]
    assert latest["number"] == "0x1"
    assert earliest["number"] == "0x0"


def test_get_block_by_hash(client, node):
    block = mine(node, 1)
    fetched = result(client, "eth_getBlockByHash", [block.hash(), False])
    assert fetched["number"] == "0x1"


def test_unknown_block_returns_null(client):
    assert result(client, "eth_getBlockByNumber", ["0x999", False]) is None
    assert result(client, "eth_getBlockByHash", ["0x" + "11" * 32, False]) is None


def test_block_object_has_the_fields_clients_expect(client):
    """web3.py deserializes into a fixed struct and raises on missing keys."""
    block = result(client, "eth_getBlockByNumber", ["latest", False])
    for field in (
        "number", "hash", "parentHash", "nonce", "sha3Uncles", "logsBloom",
        "transactionsRoot", "stateRoot", "receiptsRoot", "miner", "difficulty",
        "totalDifficulty", "extraData", "size", "gasLimit", "gasUsed",
        "timestamp", "transactions", "uncles", "baseFeePerGas",
    ):
        assert field in block, f"block object is missing {field}"


# --- eth: the full send/mine/receipt cycle -----------------------------------


def _signed_transfer(to: str, nonce: int = 0, value: int = 10**18, chain_id: int = CHAIN_ID):
    return Account.sign_transaction(
        {
            "to": to_checksum_address(to),
            "value": value,
            "gas": 21000,
            "maxFeePerGas": 10**9,
            "maxPriorityFeePerGas": 10**9,
            "nonce": nonce,
            "chainId": chain_id,
            "type": 2,
        },
        dev_validator_key(0),
    )


def test_send_raw_transaction_then_mine_then_receipt(client, node):
    recipient = dev_validator_address(2)
    signed = _signed_transfer(recipient)

    tx_hash = result(client, "eth_sendRawTransaction", ["0x" + signed.raw_transaction.hex()])
    assert tx_hash == "0x" + signed.hash.hex().removeprefix("0x")

    # Before mining: visible as pending, with no receipt yet.
    pending = result(client, "eth_getTransactionByHash", [tx_hash])
    assert pending["blockNumber"] is None
    assert result(client, "eth_getTransactionReceipt", [tx_hash]) is None

    mine(node, 1, node.mempool.select_batch(10, node.chain))

    mined = result(client, "eth_getTransactionByHash", [tx_hash])
    assert mined["blockNumber"] == "0x1"
    assert mined["from"] == dev_validator_address(0)
    assert mined["to"] == recipient

    receipt = result(client, "eth_getTransactionReceipt", [tx_hash])
    assert receipt["status"] == "0x1"
    assert receipt["blockNumber"] == "0x1"

    # And the balance actually moved.
    balance = int(result(client, "eth_getBalance", [recipient, "latest"]), 16)
    assert balance == 1000 * 10**18 + 10**18


def test_nonce_advances_after_mining(client, node):
    sender = dev_validator_address(0)
    signed = _signed_transfer(dev_validator_address(2))
    result(client, "eth_sendRawTransaction", ["0x" + signed.raw_transaction.hex()])
    mine(node, 1, node.mempool.select_batch(10, node.chain))

    assert result(client, "eth_getTransactionCount", [sender, "latest"]) == "0x1"


def test_pending_nonce_accounts_for_the_mempool(client, node):
    """Back-to-back sends must not reuse a nonce."""
    sender = dev_validator_address(0)
    signed = _signed_transfer(dev_validator_address(2), nonce=0)
    result(client, "eth_sendRawTransaction", ["0x" + signed.raw_transaction.hex()])

    assert result(client, "eth_getTransactionCount", [sender, "latest"]) == "0x0"
    assert result(client, "eth_getTransactionCount", [sender, "pending"]) == "0x1"


def test_send_raw_rejects_wrong_chain_id(client):
    signed = _signed_transfer(dev_validator_address(2), chain_id=1)
    body = call(client, "eth_sendRawTransaction", ["0x" + signed.raw_transaction.hex()])
    assert body["error"]["code"] == -32000
    assert "chain id" in body["error"]["message"]


def test_send_raw_rejects_overspend(client):
    signed = _signed_transfer(dev_validator_address(2), value=10**30)
    body = call(client, "eth_sendRawTransaction", ["0x" + signed.raw_transaction.hex()])
    assert body["error"]["code"] == -32000
    assert "balance" in body["error"]["message"]


def test_send_raw_rejects_malformed_hex(client):
    body = call(client, "eth_sendRawTransaction", ["0xnothex"])
    assert body["error"]["code"] == -32602


def test_unknown_transaction_returns_null(client):
    assert result(client, "eth_getTransactionByHash", ["0x" + "cd" * 32]) is None


# --- solana ------------------------------------------------------------------


def test_solana_chain_level_methods_are_real(client, node):
    mine(node, 1)
    mine(node, 2)

    assert result(client, "getHealth") == "ok"
    assert result(client, "getSlot") == 2
    assert result(client, "getBlockHeight") == 2
    assert result(client, "getVersion")["solana-core"]
    assert result(client, "getGenesisHash") == node.chain.blocks[0].hash()


def test_solana_latest_blockhash_matches_head(client, node):
    mine(node, 1)
    value = result(client, "getLatestBlockhash")["value"]
    assert value["blockhash"] == node.chain.head.hash()
    assert value["lastValidBlockHeight"] > node.chain.height


def test_solana_epoch_info(client, node):
    mine(node, 1)
    info = result(client, "getEpochInfo")
    assert info["blockHeight"] == 1
    assert info["slotsInEpoch"] > 0


@pytest.mark.parametrize(
    "method", ["getBalance", "getAccountInfo", "sendTransaction", "requestAirdrop"]
)
def test_solana_account_methods_fail_loudly_rather_than_lying(client, method):
    """Half-working compat is worse than an explicit 'not yet' — see sol_compat."""
    body = call(client, method, ["someBase58Address"])
    assert body["error"]["code"] == -32601
    assert "ed25519" in body["error"]["message"]


# --- PoA extraData compatibility ---------------------------------------------
#
# Regression guard for a real failure found by pointing stock web3.py at a live
# node: web3 raises ExtraDataLengthError on any extraData over 32 bytes, which is
# exactly what a Clique-style 65-byte seal produces.


def test_extradata_is_web3_safe_by_default(client, node):
    mine(node, 1)
    block = result(client, "eth_getBlockByNumber", ["latest", False])
    extra_bytes = len(bytes.fromhex(block["extraData"].removeprefix("0x")))
    assert extra_bytes <= 32, "web3.py rejects extraData over 32 bytes"


def test_seal_is_still_exposed_when_not_in_extradata(client, node):
    block_obj = mine(node, 1)
    block = result(client, "eth_getBlockByNumber", ["latest", False])
    assert block["sealerSignature"] == block_obj.header.signature
    assert len(bytes.fromhex(block["sealerSignature"].removeprefix("0x"))) == 65


def test_clique_mode_reproduces_the_oversized_extradata(client, node):
    """Opt-in, because reproducing the quirk is a legitimate thing to test against."""
    node.clique_extradata = True
    block_obj = mine(node, 1)
    block = result(client, "eth_getBlockByNumber", ["latest", False])
    assert block["extraData"] == block_obj.header.signature
    assert len(bytes.fromhex(block["extraData"].removeprefix("0x"))) == 65

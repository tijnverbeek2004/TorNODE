"""Multi-node integration tests: real WebSocket gossip between real nodes.

These are the tests that actually prove the thing works. Everything else checks a
component in isolation; here three independent nodes with independent chain states
have to agree, over a socket, with no shared memory.

They run against real ports and real timing, so they are slower than the rest of
the suite — a few seconds each. Block time is turned down to 0.4s to keep that
bounded.
"""

from __future__ import annotations

import asyncio
import socket

import pytest
from eth_account import Account
from eth_utils import to_checksum_address

from tornode.consensus.poa import ProofOfAuthority
from tornode.core.genesis import GenesisConfig, dev_validator_address, dev_validator_key
from tornode.core.transaction import Transaction
from tornode.network.node import Node
from tornode.network.p2p import GossipNetwork

CHAIN_ID = 7777
BLOCK_TIME = 0.4


def free_port() -> int:
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def build_node(index: int, genesis: GenesisConfig, port: int, validator: bool = True) -> Node:
    chain = genesis.build_state()
    consensus = ProofOfAuthority(
        validators=genesis.validators,
        block_time_secs=genesis.block_time,
        genesis_timestamp=genesis.timestamp,
    )
    network = GossipNetwork(
        node_id=f"node-{index}",
        listen_addr=f"127.0.0.1:{port}",
        genesis_hash=chain.blocks[0].hash(),
        chain_id=genesis.chain_id,
    )
    return Node(
        node_id=f"node-{index}",
        chain=chain,
        consensus=consensus,
        network=network,
        validator_key=dev_validator_key(index) if validator else None,
        chain_id=genesis.chain_id,
    )


async def wait_for(predicate, timeout: float = 12.0, interval: float = 0.05) -> bool:
    """Poll until predicate() is true. Returns False on timeout."""
    loop = asyncio.get_running_loop()
    deadline = loop.time() + timeout
    while loop.time() < deadline:
        if predicate():
            return True
        await asyncio.sleep(interval)
    return False


class Cluster:
    """A set of nodes wired into a full mesh, torn down reliably."""

    def __init__(self, nodes: list[Node], ports: list[int]) -> None:
        self.nodes = nodes
        self.ports = ports

    async def start(self) -> None:
        for node in self.nodes:
            await node.start()
        # Dial every other node so the mesh does not depend on discovery.
        for i, node in enumerate(self.nodes):
            for j, port in enumerate(self.ports):
                if i != j:
                    node.network.dial_forever(f"127.0.0.1:{port}")

    async def stop(self) -> None:
        await asyncio.gather(*(n.stop() for n in self.nodes), return_exceptions=True)

    def heights(self) -> list[int]:
        return [n.chain.height for n in self.nodes]

    def heads(self) -> set[str]:
        return {n.chain.head.hash() for n in self.nodes}


@pytest.fixture
def genesis() -> GenesisConfig:
    return GenesisConfig.for_dev_network(3, chain_id=CHAIN_ID, block_time=BLOCK_TIME)


@pytest.fixture
async def cluster(genesis):
    ports = [free_port() for _ in range(3)]
    nodes = [build_node(i, genesis, ports[i]) for i in range(3)]
    c = Cluster(nodes, ports)
    await c.start()
    try:
        yield c
    finally:
        await c.stop()


# --- connectivity ------------------------------------------------------------


async def test_peers_discover_each_other(cluster):
    connected = await wait_for(lambda: all(n.network.peer_count >= 2 for n in cluster.nodes))
    assert connected, f"peer counts: {[n.network.peer_count for n in cluster.nodes]}"


async def test_handshake_refuses_a_node_on_a_different_chain(genesis):
    """A peer with a different genesis must be rejected, not half-accepted."""
    ports = [free_port(), free_port()]
    ours = build_node(0, genesis, ports[0])

    other_genesis = GenesisConfig.for_dev_network(3, chain_id=CHAIN_ID, block_time=BLOCK_TIME)
    other_genesis.alloc[dev_validator_address(0)] += 1  # different genesis state root
    stranger = build_node(1, other_genesis, ports[1])

    assert ours.chain.blocks[0].hash() != stranger.chain.blocks[0].hash()

    await ours.start()
    await stranger.start()
    try:
        await stranger.network.connect(f"127.0.0.1:{ports[0]}")
        # Give the refusal time to land, then confirm neither side kept the peer.
        stayed_disconnected = await wait_for(
            lambda: ours.network.peer_count == 0 and stranger.network.peer_count == 0,
            timeout=3.0,
        )
        assert stayed_disconnected, "a peer on a different chain must not be accepted"
    finally:
        await ours.stop()
        await stranger.stop()


# --- block propagation -------------------------------------------------------


async def test_blocks_propagate_to_every_node(cluster):
    produced = await wait_for(lambda: min(cluster.heights()) >= 3)
    assert produced, f"heights stalled at {cluster.heights()}"

    # Let one more slot settle, then every node must agree on the same head.
    await asyncio.sleep(BLOCK_TIME * 2)
    converged = await wait_for(lambda: len(cluster.heads()) == 1, timeout=6.0)
    assert converged, f"nodes disagree: {[n.chain.head.hash()[:12] for n in cluster.nodes]}"


async def test_every_validator_takes_a_turn(cluster):
    """Rotation must actually rotate — not one node sealing everything."""
    assert await wait_for(lambda: min(cluster.heights()) >= 6)

    chain = cluster.nodes[0].chain
    proposers = {b.header.proposer for b in chain.blocks[1:]}
    assert len(proposers) == 3, f"only {len(proposers)} validator(s) produced blocks"


async def test_chain_is_valid_on_every_node(cluster):
    """Re-validate each chain from genesis — catches state that only looks right."""
    assert await wait_for(lambda: min(cluster.heights()) >= 3)

    for node in cluster.nodes:
        replay = node.chain.blocks[0]
        state = GenesisConfig(
            chain_id=CHAIN_ID,
            validators=[dev_validator_address(i) for i in range(3)],
            block_time=BLOCK_TIME,
            alloc={dev_validator_address(i): 1000 * 10**18 for i in range(3)},
        ).build_state()
        assert state.head.hash() == replay.hash()

        for block in node.chain.blocks[1:]:
            node.consensus.validate_block(block, state)
            state.apply_block(block)


# --- transactions ------------------------------------------------------------


async def test_transaction_gossips_and_gets_mined_everywhere(cluster):
    sender_key = dev_validator_key(0)
    recipient = dev_validator_address(2)
    before = cluster.nodes[1].chain.balance_of(recipient)

    signed = Account.sign_transaction(
        {
            "to": to_checksum_address(recipient),
            "value": 12345,
            "gas": 21000,
            "maxFeePerGas": 10**9,
            "maxPriorityFeePerGas": 10**9,
            "nonce": 0,
            "chainId": CHAIN_ID,
            "type": 2,
        },
        sender_key,
    )
    tx = Transaction.from_raw_ethereum(bytes(signed.raw_transaction), expected_chain_id=CHAIN_ID)

    # Submit to node-1 only; gossip has to carry it to whichever node is proposing.
    assert await wait_for(lambda: cluster.nodes[1].network.peer_count >= 2)
    await cluster.nodes[1].submit_transaction(tx)

    mined_everywhere = await wait_for(
        lambda: all(n.chain.transaction_by_hash(tx.hash()) is not None for n in cluster.nodes)
    )
    assert mined_everywhere, "transaction did not reach every node's chain"

    for node in cluster.nodes:
        assert node.chain.balance_of(recipient) == before + 12345


async def test_transaction_hash_is_stable_across_nodes(cluster):
    """The hash a client got back must be the one every node indexes it under."""
    recipient = dev_validator_address(1)
    signed = Account.sign_transaction(
        {
            "to": to_checksum_address(recipient),
            "value": 7,
            "gas": 21000,
            "maxFeePerGas": 10**9,
            "maxPriorityFeePerGas": 10**9,
            "nonce": 0,
            "chainId": CHAIN_ID,
            "type": 2,
        },
        dev_validator_key(2),
    )
    client_hash = "0x" + signed.hash.hex().removeprefix("0x")
    tx = Transaction.from_raw_ethereum(bytes(signed.raw_transaction), expected_chain_id=CHAIN_ID)

    assert await wait_for(lambda: cluster.nodes[0].network.peer_count >= 2)
    await cluster.nodes[0].submit_transaction(tx)

    assert await wait_for(
        lambda: all(n.chain.transaction_by_hash(client_hash) is not None for n in cluster.nodes)
    )


# --- resilience --------------------------------------------------------------


async def test_chain_keeps_producing_when_a_validator_dies(cluster):
    """The property that makes slot-based rotation worth it."""
    assert await wait_for(lambda: min(cluster.heights()) >= 2)

    await cluster.nodes[2].stop()
    survivors = cluster.nodes[:2]
    height_at_death = max(n.chain.height for n in survivors)

    kept_going = await wait_for(
        lambda: min(n.chain.height for n in survivors) > height_at_death + 1,
        timeout=10.0,
    )
    assert kept_going, (
        f"chain stalled after losing one of three validators: "
        f"{[n.chain.height for n in survivors]}"
    )


async def test_a_late_node_catches_up(genesis):
    """A node started after the others must sync the chain it missed."""
    ports = [free_port() for _ in range(3)]
    first_two = [build_node(i, genesis, ports[i]) for i in range(2)]
    cluster = Cluster(first_two, ports[:2])
    await cluster.start()

    latecomer = None
    try:
        assert await wait_for(lambda: min(cluster.heights()) >= 3), "seed nodes never produced"
        missed = max(cluster.heights())

        latecomer = build_node(2, genesis, ports[2])
        await latecomer.start()
        for port in ports[:2]:
            latecomer.network.dial_forever(f"127.0.0.1:{port}")

        caught_up = await wait_for(lambda: latecomer.chain.height >= missed, timeout=12.0)
        assert caught_up, (
            f"latecomer stuck at height {latecomer.chain.height}, needed {missed}"
        )
        # And it synced the *same* chain, not a private fork.
        assert latecomer.chain.blocks[missed].hash() == first_two[0].chain.blocks[missed].hash()
    finally:
        if latecomer is not None:
            await latecomer.stop()
        await cluster.stop()


async def test_handshake_refuses_a_peer_on_a_different_chain_id(genesis):
    """chain_id is not committed to in the genesis block.

    Two networks differing only by chain id therefore produce an *identical*
    genesis hash, so the genesis check alone lets them peer — and then they
    exchange blocks whose transactions were signed for a different network.
    """
    ports = [free_port(), free_port()]

    other = GenesisConfig.for_dev_network(3, chain_id=CHAIN_ID + 1, block_time=BLOCK_TIME)
    assert other.build_block().hash() == genesis.build_block().hash(), (
        "this test is only meaningful while chain_id stays outside the genesis hash"
    )

    ours = build_node(0, genesis, ports[0])
    stranger = build_node(1, other, ports[1])

    await ours.start()
    await stranger.start()
    try:
        await stranger.network.connect(f"127.0.0.1:{ports[0]}")
        stayed_apart = await wait_for(
            lambda: ours.network.peer_count == 0 and stranger.network.peer_count == 0,
            timeout=3.0,
        )
        assert stayed_apart, "a peer on a different chain id must not be accepted"
    finally:
        await ours.stop()
        await stranger.stop()

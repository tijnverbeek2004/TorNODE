"""A single running node: chain state, mempool, consensus, and gossip, plus the
block-production loop that drives them.

The loop is slot-aligned rather than a fixed-interval sleep. Sleeping
``block_time`` seconds between attempts drifts — every iteration accumulates the
cost of the work done inside it — and drifted validators start missing their slots
for no reason. Waking at the *next slot boundary* keeps every node on the same
schedule no matter how long an individual round took.
"""

from __future__ import annotations

import asyncio
import contextlib
import logging
import time

from tornode.consensus.poa import ProofOfAuthority
from tornode.core.block import Block
from tornode.core.chainstate import ChainState, InvalidBlock
from tornode.core.crypto import address_from_private_key
from tornode.core.mempool import Mempool
from tornode.core.transaction import InvalidTransaction, Transaction
from tornode.network.p2p import MSG_BLOCK, MSG_TX, GossipNetwork
from tornode.storage import BlockStore

__all__ = ["Node"]

log = logging.getLogger("tornode.node")


class Node:
    """Ties together chain state, mempool, consensus, and the gossip network
    for a single running node process.
    """

    def __init__(
        self,
        node_id: str,
        chain: ChainState,
        consensus: ProofOfAuthority,
        network: GossipNetwork,
        validator_key: bytes | None = None,
        chain_id: int = 0,
        clique_extradata: bool = False,
        store: BlockStore | None = None,
    ) -> None:
        self.node_id = node_id
        self.chain = chain
        self.consensus = consensus
        self.network = network
        self.chain_id = chain_id
        # Mimic Clique's 65-byte extraData seal. Off by default because stock
        # web3.py rejects it; see rpc.eth_compat._block_to_rpc.
        self.clique_extradata = clique_extradata
        # Optional on-disk store. None keeps the node entirely in memory.
        self.store = store
        self.mempool = Mempool()
        self.validator_key = validator_key
        self.address = address_from_private_key(validator_key) if validator_key else None

        # Guards the chain against concurrent mutation: the proposal loop and any
        # number of inbound gossip handlers all want to apply blocks.
        self._lock = asyncio.Lock()
        self._last_proposed_slot: int | None = None
        self._running = False
        self._task: asyncio.Task | None = None

        network.on_block = self._on_gossip_block
        network.on_transaction = self._on_gossip_transaction
        network.height_provider = lambda: self.chain.height
        network.blocks_provider = self._blocks_from

    # --- introspection -------------------------------------------------------

    @property
    def is_validator(self) -> bool:
        return self.address is not None and self.consensus.is_validator(self.address)

    def status(self) -> dict:
        return {
            "node_id": self.node_id,
            "address": self.address,
            "chain_id": self.chain_id,
            "height": self.chain.height,
            "head": self.chain.head.hash(),
            "peers": self.network.peer_count,
            "pending": len(self.mempool),
            "is_validator": self.is_validator,
        }

    def _blocks_from(self, start: int, limit: int) -> list[dict]:
        end = min(start + limit, self.chain.height + 1)
        return [self.chain.blocks[i].to_dict() for i in range(max(start, 1), end)]

    # --- lifecycle -----------------------------------------------------------

    async def run(self, bootnodes: list[str] | None = None) -> None:
        """Start the network, dial bootnodes, and produce blocks until stopped."""
        await self.start(bootnodes)
        if self._task is not None:
            with contextlib.suppress(asyncio.CancelledError):
                await self._task

    async def start(self, bootnodes: list[str] | None = None) -> None:
        await self.network.start()
        for addr in bootnodes or []:
            self.network.dial_forever(addr)

        self._running = True
        self._task = asyncio.create_task(self._production_loop())

    async def stop(self) -> None:
        self._running = False
        if self._task is not None:
            self._task.cancel()
            with contextlib.suppress(asyncio.CancelledError):
                await self._task
            self._task = None
        await self.network.close()

    # --- block production ----------------------------------------------------

    async def _production_loop(self) -> None:
        while self._running:
            try:
                await self._tick()
            except asyncio.CancelledError:
                raise
            except Exception:
                # A validator that dies on one bad round is worse than one that
                # logs it and tries again next slot.
                log.exception("block production round failed")
            await self._sleep_until_next_slot()

    async def _tick(self) -> None:
        if not self.is_validator or self.validator_key is None:
            return

        now = time.time()
        slot = self.consensus.slot_for(now)

        if slot == self._last_proposed_slot:
            return
        if self.consensus.proposer_at(now) != self.address:
            return
        # Someone already filled this slot — nothing to add.
        if self.consensus.slot_for(self.chain.head.header.timestamp) >= slot:
            return

        async with self._lock:
            batch = self.mempool.select_batch(self.consensus.max_txs_per_block, self.chain)
            try:
                block = self.consensus.propose_block(self.chain, batch, self.validator_key, now)
                self.consensus.validate_block(block, self.chain)
                self.chain.apply_block(block)
            except InvalidBlock as exc:
                log.warning("could not propose at slot %d: %s", slot, exc)
                return

            self._last_proposed_slot = slot
            self._persist(block)
            self.mempool.remove_included(block.transactions)
            self.mempool.drop_stale(self.chain)

        log.info(
            "sealed block %d (%s) with %d tx",
            block.header.index,
            block.hash()[:12],
            len(block.transactions),
        )
        await self.network.broadcast(MSG_BLOCK, {"hash": block.hash(), **block.to_dict()})

    async def _sleep_until_next_slot(self) -> None:
        now = time.time()
        next_slot = self.consensus.slot_for(now) + 1
        delay = self.consensus.slot_start(next_slot) - now
        # Guard against a zero/negative delay busy-looping if the clock jumps.
        await asyncio.sleep(max(delay, 0.05))

    def _persist(self, block: Block) -> None:
        """Write an accepted block to disk, if this node has a store.

        A storage failure must not take the node down: it is still a correct
        participant with its state in memory, and crashing here would turn a
        full disk into a consensus outage.
        """
        if self.store is None:
            return
        try:
            self.store.append(block)
        except Exception:
            log.exception("could not persist block %d", block.header.index)

    # --- inbound gossip ------------------------------------------------------

    async def _on_gossip_block(self, payload: dict) -> None:
        try:
            block = Block.from_dict(payload)
        except (KeyError, TypeError, ValueError, InvalidTransaction) as exc:
            log.debug("dropping malformed block: %s", exc)
            return

        async with self._lock:
            if block.header.index <= self.chain.height:
                return  # we already have this height
            try:
                self.consensus.validate_block(block, self.chain)
                self.chain.apply_block(block)
            except InvalidBlock as exc:
                log.debug("rejecting block %d: %s", block.header.index, exc)
                return
            self._persist(block)
            self.mempool.remove_included(block.transactions)
            self.mempool.drop_stale(self.chain)

        log.info("accepted block %d (%s)", block.header.index, block.hash()[:12])
        await self.network.broadcast(MSG_BLOCK, {"hash": block.hash(), **block.to_dict()})

    async def _on_gossip_transaction(self, payload: dict) -> None:
        try:
            tx = Transaction.from_dict(payload)
        except InvalidTransaction as exc:
            log.debug("dropping malformed transaction: %s", exc)
            return
        with contextlib.suppress(InvalidTransaction):
            await self.submit_transaction(tx, rebroadcast=True)

    # --- local submission ----------------------------------------------------

    async def submit_transaction(self, tx: Transaction, rebroadcast: bool = True) -> str:
        """Accept a transaction into the mempool and gossip it. Returns its hash.

        Raises InvalidTransaction when it can never apply, so the RPC layer can
        return a useful error rather than silently swallowing it.
        """
        if not tx.is_valid():
            raise InvalidTransaction("signature does not recover to sender")

        reason = self.chain.can_apply(tx)
        # A future nonce is fine — the transaction just waits its turn in the pool.
        if reason is not None and "nonce" not in reason:
            raise InvalidTransaction(reason)

        added = self.mempool.add(tx)
        if added and rebroadcast:
            await self.network.broadcast(MSG_TX, {"hash": tx.hash(), **tx.to_dict()})
        return tx.hash()

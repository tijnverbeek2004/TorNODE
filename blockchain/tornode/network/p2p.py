"""Peer-to-peer gossip: block/transaction propagation and peer discovery
over WebSockets. Deliberately simple (flood gossip, static or bootnode-based
peer list) rather than a Kademlia DHT — this network is meant to run at
devnet scale (a handful to a few dozen nodes) inside nodetester, not at
mainnet scale.

Three things here are load-bearing for chaos testing:

* **The handshake compares genesis hashes.** A peer on a different chain is
  refused rather than half-accepted, so a misconfigured node fails loudly at
  connect time instead of silently never syncing.
* **Dialling retries forever with backoff.** nodetester's whole job is stopping
  and restarting containers; a peer link that did not heal after a restart would
  make every partition test a one-way trip.
* **Every outbound send is individually guarded.** One dead peer must not stop a
  block reaching the others, so broadcast failures are isolated per peer.
"""

from __future__ import annotations

import asyncio
import contextlib
import json
import logging
from collections import OrderedDict
from collections.abc import Awaitable, Callable

import websockets
from websockets.asyncio.client import connect as ws_connect
from websockets.asyncio.server import serve as ws_serve

__all__ = ["PROTOCOL_VERSION", "GossipNetwork", "Peer"]

log = logging.getLogger("tornode.p2p")

PROTOCOL_VERSION = 1

MSG_HELLO = "hello"
MSG_BLOCK = "block"
MSG_TX = "tx"
MSG_GET_BLOCKS = "get_blocks"
MSG_BLOCKS = "blocks"

# How many recently-seen message ids to remember. Flood gossip re-sends the same
# block to every peer, so without this a 4-node network amplifies each block into
# an endless loop. Sized well above any plausible devnet block/tx rate.
SEEN_CACHE_SIZE = 8192

RECONNECT_MIN_DELAY = 0.5
RECONNECT_MAX_DELAY = 10.0


class Peer:
    def __init__(self, node_id: str, address: str, websocket=None) -> None:
        self.node_id = node_id
        self.address = address
        self.websocket = websocket
        self.height = 0

    def __repr__(self) -> str:  # pragma: no cover - debugging aid
        return f"<Peer {self.node_id} @ {self.address} h={self.height}>"


class GossipNetwork:
    def __init__(
        self,
        node_id: str,
        listen_addr: str,
        genesis_hash: str = "",
        chain_id: int = 0,
    ) -> None:
        self.node_id = node_id
        self.listen_addr = listen_addr
        self.genesis_hash = genesis_hash
        self.chain_id = chain_id
        self.peers: dict[str, Peer] = {}

        # Wired up by the Node that owns this network.
        self.on_block: Callable[[dict], Awaitable[None]] | None = None
        self.on_transaction: Callable[[dict], Awaitable[None]] | None = None
        self.height_provider: Callable[[], int] = lambda: 0
        self.blocks_provider: Callable[[int, int], list[dict]] = lambda _start, _limit: []

        self._server = None
        self._tasks: set[asyncio.Task] = set()
        self._seen: OrderedDict[str, None] = OrderedDict()
        self._closing = False

    # --- lifecycle -----------------------------------------------------------

    async def start(self) -> None:
        """Begin accepting inbound peer connections."""
        host, _, port = self.listen_addr.rpartition(":")
        self._server = await ws_serve(self._handle_inbound, host or "0.0.0.0", int(port))
        log.info("p2p listening on %s", self.listen_addr)

    async def close(self) -> None:
        """Stop the server, cancel dial loops, and drop every peer.

        Cancels and *awaits* its tasks rather than only signalling them — a task
        still mid-send while the loop shuts down produces exactly the kind of noisy
        teardown that makes a chaos run hard to read.
        """
        self._closing = True

        for task in list(self._tasks):
            task.cancel()
        if self._tasks:
            await asyncio.gather(*self._tasks, return_exceptions=True)
        self._tasks.clear()

        for peer in list(self.peers.values()):
            if peer.websocket is not None:
                with contextlib.suppress(Exception):
                    await peer.websocket.close()
        self.peers.clear()

        if self._server is not None:
            self._server.close()
            with contextlib.suppress(Exception):
                await self._server.wait_closed()
            self._server = None

    def _spawn(self, coro) -> asyncio.Task:
        task = asyncio.create_task(coro)
        self._tasks.add(task)
        task.add_done_callback(self._tasks.discard)
        return task

    # --- dialling ------------------------------------------------------------

    async def connect(self, peer_addr: str) -> None:
        """Dial a peer once. Raises on failure — see ``dial_forever`` for retries."""
        url = peer_addr if peer_addr.startswith("ws") else f"ws://{peer_addr}"
        websocket = await ws_connect(url, open_timeout=5, ping_interval=20)
        await self._send(websocket, MSG_HELLO, self._hello_payload())
        self._spawn(self._read_loop(websocket, peer_addr))

    def dial_forever(self, peer_addr: str) -> asyncio.Task:
        """Keep a link to ``peer_addr`` alive for the lifetime of the network."""
        return self._spawn(self._dial_loop(peer_addr))

    async def _dial_loop(self, peer_addr: str) -> None:
        delay = RECONNECT_MIN_DELAY
        while not self._closing:
            try:
                await self.connect(peer_addr)
                delay = RECONNECT_MIN_DELAY
                # connect() hands the socket to a read loop; wait for the link to
                # drop before considering a redial.
                while not self._closing and self._peer_at(peer_addr) is not None:
                    await asyncio.sleep(RECONNECT_MIN_DELAY)
            except asyncio.CancelledError:
                raise
            except Exception as exc:
                log.debug("dial %s failed: %s", peer_addr, exc)

            if self._closing:
                return
            await asyncio.sleep(delay)
            delay = min(delay * 2, RECONNECT_MAX_DELAY)

    def _peer_at(self, addr: str) -> Peer | None:
        for peer in self.peers.values():
            if peer.address == addr:
                return peer
        return None

    # --- inbound -------------------------------------------------------------

    async def _handle_inbound(self, websocket) -> None:
        await self._read_loop(websocket, address=str(getattr(websocket, "remote_address", "")))

    async def _read_loop(self, websocket, address: str) -> None:
        peer_id: str | None = None
        try:
            async for raw in websocket:
                try:
                    message = json.loads(raw)
                    msg_type = message.get("type")
                    payload = message.get("payload") or {}
                except (json.JSONDecodeError, AttributeError):
                    log.debug("dropping malformed frame from %s", address)
                    continue

                if msg_type == MSG_HELLO:
                    peer_id = await self._on_hello(websocket, address, payload)
                    if peer_id is None:
                        return  # handshake refused; _on_hello closed the socket
                    continue

                if peer_id is None:
                    log.debug("ignoring %s from %s before handshake", msg_type, address)
                    continue

                await self._dispatch(msg_type, payload, websocket, peer_id)
        except (websockets.ConnectionClosed, asyncio.IncompleteReadError):
            pass
        except asyncio.CancelledError:
            raise
        except Exception as exc:
            log.debug("read loop for %s ended: %s", peer_id or address, exc)
        finally:
            if peer_id is not None:
                self.peers.pop(peer_id, None)
                log.info("peer %s disconnected (%d remaining)", peer_id, len(self.peers))

    async def _on_hello(self, websocket, address: str, payload: dict) -> str | None:
        peer_id = payload.get("node_id")
        if not peer_id or peer_id == self.node_id:
            with contextlib.suppress(Exception):
                await websocket.close()
            return None

        # Refuse peers on a different chain outright. A node that silently accepts
        # them just never syncs, which is a miserable thing to debug.
        their_genesis = payload.get("genesis_hash", "")
        if self.genesis_hash and their_genesis and their_genesis != self.genesis_hash:
            log.warning(
                "refusing peer %s: genesis %s does not match ours %s",
                peer_id,
                their_genesis,
                self.genesis_hash,
            )
            with contextlib.suppress(Exception):
                await websocket.close()
            return None

        # The genesis hash alone is not enough. chain_id is not committed to in
        # the genesis block, so two networks that differ *only* by chain id
        # produce an identical genesis hash and would otherwise peer happily —
        # exchanging blocks whose transactions were signed for a different
        # network. Check it explicitly.
        their_chain_id = int(payload.get("chain_id", 0) or 0)
        if self.chain_id and their_chain_id and their_chain_id != self.chain_id:
            log.warning(
                "refusing peer %s: chain id %d does not match ours %d",
                peer_id,
                their_chain_id,
                self.chain_id,
            )
            with contextlib.suppress(Exception):
                await websocket.close()
            return None

        peer = Peer(peer_id, payload.get("listen_addr") or address, websocket)
        peer.height = int(payload.get("height", 0))
        self.peers[peer_id] = peer
        log.info("peer %s connected at height %d", peer_id, peer.height)

        # Answer inbound handshakes so the dialler learns about us too.
        if payload.get("reply") is not False:
            await self._send(websocket, MSG_HELLO, {**self._hello_payload(), "reply": False})

        # If they are ahead, ask for what we are missing.
        if peer.height > self.height_provider():
            await self._send(
                websocket,
                MSG_GET_BLOCKS,
                {"from_index": self.height_provider() + 1, "limit": 128},
            )

        return peer_id

    async def _dispatch(self, msg_type: str, payload: dict, websocket, peer_id: str) -> None:
        if msg_type == MSG_BLOCK:
            await self._on_gossip(payload, self.on_block)
        elif msg_type == MSG_TX:
            await self._on_gossip(payload, self.on_transaction)
        elif msg_type == MSG_GET_BLOCKS:
            start = int(payload.get("from_index", 1))
            limit = min(int(payload.get("limit", 128)), 512)
            blocks = self.blocks_provider(start, limit)
            if blocks:
                await self._send(websocket, MSG_BLOCKS, {"blocks": blocks})
        elif msg_type == MSG_BLOCKS:
            for block in payload.get("blocks", []):
                if self.on_block is not None:
                    await self.on_block(block)
        else:
            log.debug("unknown message type %r from %s", msg_type, peer_id)

    async def _on_gossip(self, payload: dict, handler) -> None:
        if handler is None:
            return
        message_id = payload.get("hash")
        if message_id and self._already_seen(message_id):
            return
        await handler(payload)

    def _already_seen(self, message_id: str) -> bool:
        if message_id in self._seen:
            return True
        self._seen[message_id] = None
        if len(self._seen) > SEEN_CACHE_SIZE:
            self._seen.popitem(last=False)
        return False

    # --- outbound ------------------------------------------------------------

    def _hello_payload(self) -> dict:
        return {
            "version": PROTOCOL_VERSION,
            "node_id": self.node_id,
            "listen_addr": self.listen_addr,
            "genesis_hash": self.genesis_hash,
            "chain_id": self.chain_id,
            "height": self.height_provider(),
        }

    async def broadcast(self, topic: str, payload: dict) -> None:
        """Send to every connected peer, isolating per-peer failures.

        A peer stopped mid-scenario will raise here; that must not prevent the
        block reaching the peers that are still up.
        """
        message_id = payload.get("hash")
        if message_id:
            self._already_seen(message_id)

        for peer in list(self.peers.values()):
            if peer.websocket is None:
                continue
            try:
                await self._send(peer.websocket, topic, payload)
            except Exception as exc:
                log.debug("broadcast to %s failed: %s", peer.node_id, exc)

    @staticmethod
    async def _send(websocket, msg_type: str, payload: dict) -> None:
        await websocket.send(json.dumps({"type": msg_type, "payload": payload}))

    @property
    def peer_count(self) -> int:
        return len(self.peers)

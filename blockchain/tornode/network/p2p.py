"""Peer-to-peer gossip: block/transaction propagation and peer discovery
over WebSockets. Deliberately simple (flood gossip, static or bootnode-based
peer list) rather than a Kademlia DHT — this network is meant to run at
devnet scale (a handful to a few dozen nodes) inside nodetester, not at
mainnet scale.
"""


class Peer:
    def __init__(self, node_id: str, address: str) -> None:
        self.node_id = node_id
        self.address = address


class GossipNetwork:
    def __init__(self, node_id: str, listen_addr: str) -> None:
        self.node_id = node_id
        self.listen_addr = listen_addr
        self.peers: dict[str, Peer] = {}

    async def start(self) -> None:
        raise NotImplementedError

    async def connect(self, peer_addr: str) -> None:
        raise NotImplementedError

    async def broadcast(self, topic: str, payload: dict) -> None:
        raise NotImplementedError

from tornode.consensus.poa import ProofOfAuthority
from tornode.core.chainstate import ChainState
from tornode.core.mempool import Mempool
from tornode.network.p2p import GossipNetwork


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
    ) -> None:
        self.node_id = node_id
        self.chain = chain
        self.consensus = consensus
        self.network = network
        self.mempool = Mempool()

    async def run(self) -> None:
        raise NotImplementedError

import argparse


def main() -> None:
    parser = argparse.ArgumentParser(prog="tornode-node")
    parser.add_argument("--node-id", required=True)
    parser.add_argument("--listen", default="0.0.0.0:26656", help="P2P listen address")
    parser.add_argument("--rpc", default="0.0.0.0:8545", help="RPC listen address")
    parser.add_argument("--bootnode", action="append", default=[], help="Peer address to dial on startup")
    parser.add_argument("--validators", required=True, help="Comma-separated validator node IDs")
    parser.parse_args()

    raise NotImplementedError("wire up ChainState + ProofOfAuthority + GossipNetwork + RPC server here")


if __name__ == "__main__":
    main()

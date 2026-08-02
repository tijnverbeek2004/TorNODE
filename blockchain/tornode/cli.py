"""``tornode-node`` — run a single node: consensus, gossip, and RPC in one process.

The default mode is ``--dev-validators N --node-index I``, which derives the whole
validator set deterministically (see ``core.genesis``) so N containers can be
started independently with no shared files, no key distribution, and no
coordinator. That is what makes a nodetester devnet a one-liner per container.

``--genesis`` takes over for anything real, where you want your own validator set
and allocations.
"""

from __future__ import annotations

import argparse
import asyncio
import contextlib
import logging
import signal
import sys
from pathlib import Path

import uvicorn

from tornode.consensus.poa import ProofOfAuthority
from tornode.core.chainstate import InvalidBlock
from tornode.core.genesis import DEFAULT_CHAIN_ID, GenesisConfig, dev_validator_key
from tornode.network.node import Node
from tornode.network.p2p import GossipNetwork
from tornode.rpc.server import create_app
from tornode.storage import BlockStore, StorageError

log = logging.getLogger("tornode")


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        prog="tornode-node",
        description="Run a TorNODE proof-of-authority node.",
    )
    parser.add_argument("--node-id", required=True, help="Unique name for this node")
    parser.add_argument("--listen", default="0.0.0.0:26656", help="P2P listen address")
    parser.add_argument("--rpc", default="0.0.0.0:8545", help="RPC listen address")
    parser.add_argument(
        "--bootnode",
        action="append",
        default=[],
        help="Peer address to dial on startup (repeatable), e.g. node-1:26656",
    )
    parser.add_argument(
        "--data-dir",
        help=(
            "Directory for on-disk chain storage. Without it the node keeps "
            "everything in memory and re-syncs from peers after a restart."
        ),
    )

    keys = parser.add_argument_group("validator set")
    keys.add_argument(
        "--genesis",
        help="Path to a genesis JSON file. Mutually exclusive with --dev-validators.",
    )
    keys.add_argument(
        "--dev-validators",
        type=int,
        help="Run a dev network with N deterministically derived validators.",
    )
    keys.add_argument(
        "--node-index",
        type=int,
        help="Which dev validator this node is (0-based). Omit to run as a non-validator.",
    )
    keys.add_argument(
        "--validator-key",
        help="Hex-encoded 32-byte private key, when using --genesis.",
    )

    tuning = parser.add_argument_group("chain parameters")
    tuning.add_argument("--chain-id", type=int, default=DEFAULT_CHAIN_ID)
    tuning.add_argument("--block-time", type=float, default=2.0, help="Seconds per slot")
    tuning.add_argument(
        "--clique-extradata",
        action="store_true",
        help=(
            "Return the 65-byte proposer seal in a block's extraData, the way real "
            "Clique chains do. Off by default because stock web3.py rejects it "
            "without ExtraDataToPOAMiddleware — turn it on to test that your client "
            "handles the real-world PoA quirk."
        ),
    )
    tuning.add_argument(
        "--log-level",
        default="info",
        choices=["debug", "info", "warning", "error"],
    )
    return parser


def _resolve_config(args: argparse.Namespace) -> tuple[GenesisConfig, bytes | None]:
    """Turn CLI arguments into a genesis config plus this node's validator key."""
    if args.genesis and args.dev_validators is not None:
        raise SystemExit("--genesis and --dev-validators are mutually exclusive")

    if args.genesis:
        genesis = GenesisConfig.load(args.genesis)
        key = None
        if args.validator_key:
            raw = args.validator_key.removeprefix("0x")
            try:
                key = bytes.fromhex(raw)
            except ValueError as exc:
                raise SystemExit(f"--validator-key is not valid hex: {exc}") from exc
            if len(key) != 32:
                raise SystemExit(f"--validator-key must be 32 bytes, got {len(key)}")
        return genesis, key

    if args.dev_validators is None:
        raise SystemExit("one of --genesis or --dev-validators is required")
    if args.dev_validators < 1:
        raise SystemExit("--dev-validators must be at least 1")

    genesis = GenesisConfig.for_dev_network(
        args.dev_validators, chain_id=args.chain_id, block_time=args.block_time
    )
    key = None
    if args.node_index is not None:
        if not 0 <= args.node_index < args.dev_validators:
            raise SystemExit(
                f"--node-index {args.node_index} is out of range for "
                f"--dev-validators {args.dev_validators}"
            )
        key = dev_validator_key(args.node_index)
    return genesis, key


def _open_store(args: argparse.Namespace, chain) -> BlockStore | None:
    """Open the on-disk store, if requested, and replay it into ``chain``.

    Replayed blocks are re-validated rather than trusted. They were written by
    this node, so in the normal case the check passes — but a truncated write or
    a hand-edited file would otherwise put the node on a chain nobody else
    shares, and a node that fails loudly at startup beats one that quietly never
    agrees with its peers.
    """
    if not args.data_dir:
        return None

    try:
        store = BlockStore(Path(args.data_dir) / "chain.sqlite")
    except StorageError as exc:
        raise SystemExit(str(exc)) from exc

    try:
        store.bind_genesis(chain.blocks[0].hash())
    except StorageError as exc:
        store.close()
        raise SystemExit(str(exc)) from exc

    replayed = 0
    for block in store.load_all():
        try:
            chain.apply_block(block)
        except InvalidBlock as exc:
            log.error(
                "stored block %d is not valid (%s) — resuming from height %d and "
                "re-syncing the rest from peers",
                block.header.index, exc, chain.height,
            )
            break
        replayed += 1

    if replayed:
        log.info("replayed %d block(s) from %s, at height %d",
                 replayed, args.data_dir, chain.height)
    return store


async def run_node(args: argparse.Namespace) -> None:
    genesis, validator_key = _resolve_config(args)

    chain = genesis.build_state()
    store = _open_store(args, chain)
    consensus = ProofOfAuthority(
        validators=genesis.validators,
        block_time_secs=genesis.block_time,
        genesis_timestamp=genesis.timestamp,
    )
    network = GossipNetwork(
        node_id=args.node_id,
        listen_addr=args.listen,
        genesis_hash=chain.blocks[0].hash(),
        chain_id=genesis.chain_id,
    )
    node = Node(
        node_id=args.node_id,
        chain=chain,
        consensus=consensus,
        network=network,
        validator_key=validator_key,
        chain_id=genesis.chain_id,
        clique_extradata=args.clique_extradata,
        store=store,
    )

    rpc_host, _, rpc_port = args.rpc.rpartition(":")
    server = uvicorn.Server(
        uvicorn.Config(
            create_app(node),
            host=rpc_host or "0.0.0.0",
            port=int(rpc_port),
            log_level=args.log_level,
            access_log=False,
        )
    )

    log.info(
        "starting %s | chain %d | %d validators | block time %ss | %s",
        args.node_id,
        genesis.chain_id,
        len(genesis.validators),
        genesis.block_time,
        f"validator {node.address}" if node.is_validator else "non-validator",
    )
    log.info("genesis %s", chain.blocks[0].hash())

    await node.start(bootnodes=args.bootnode)
    rpc_task = asyncio.create_task(server.serve())

    # Shut down cleanly on SIGTERM as well as SIGINT: nodetester stops containers
    # with SIGTERM, and a node that only handles Ctrl-C would be killed hard every
    # single time, making every restart look like a crash in the logs.
    stop = asyncio.Event()
    loop = asyncio.get_running_loop()
    for sig in (signal.SIGINT, signal.SIGTERM):
        with contextlib.suppress(NotImplementedError):  # not available on Windows
            loop.add_signal_handler(sig, stop.set)

    try:
        await stop.wait()
    finally:
        log.info("shutting down")
        server.should_exit = True
        with contextlib.suppress(asyncio.CancelledError):
            await rpc_task
        await node.stop()
        if store is not None:
            store.close()


def main() -> None:
    args = build_parser().parse_args()
    logging.basicConfig(
        level=getattr(logging, args.log_level.upper()),
        format="%(asctime)s %(levelname)-5s %(name)s: %(message)s",
        stream=sys.stdout,
    )
    try:
        asyncio.run(run_node(args))
    except KeyboardInterrupt:  # pragma: no cover - interactive path
        pass


if __name__ == "__main__":
    main()

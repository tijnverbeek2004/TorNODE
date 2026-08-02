"""Genesis configuration.

Every node must derive a byte-identical genesis block or they will disagree about
the parent hash of block 1 and never converge. That is why the genesis timestamp is
a *configured constant* rather than ``time.time()`` — the single most common way to
get this wrong is to stamp genesis at startup and wonder why nodes launched a second
apart fork immediately.

``dev_validator_key`` exists for the same reason. Standing up a multi-node devnet
normally needs a key-generation-and-distribution ceremony; deriving each validator's
key deterministically from its index means N containers can start independently,
with no shared volume and no coordinator, and still agree on the validator set.
It is obviously not secret — that is fine, these chains hold nothing.
"""

from __future__ import annotations

import json
from dataclasses import dataclass, field
from pathlib import Path

from tornode.core.block import EMPTY_ROOT, Block, BlockHeader
from tornode.core.chainstate import ChainState, compute_state_root
from tornode.core.crypto import ZERO_ADDRESS, address_from_private_key, keccak, normalize_address

__all__ = ["DEFAULT_CHAIN_ID", "GenesisConfig", "dev_validator_address", "dev_validator_key"]

DEFAULT_CHAIN_ID = 7777

# Fixed point in time (2024-01-01T00:00:00Z) so genesis is reproducible.
DEFAULT_GENESIS_TIMESTAMP = 1704067200

# 1000 TOR, in the smallest unit (18 decimals, matching Ethereum's wei scale so
# that balances rendered by Ethereum tooling look sane).
DEFAULT_VALIDATOR_BALANCE = 1000 * 10**18


def dev_validator_key(index: int) -> bytes:
    """Deterministic 32-byte private key for dev validator ``index`` (0-based)."""
    if index < 0:
        raise ValueError(f"validator index must be non-negative, got {index}")
    return keccak(f"tornode-dev-validator-{index}".encode())


def dev_validator_address(index: int) -> str:
    return address_from_private_key(dev_validator_key(index))


@dataclass(slots=True)
class GenesisConfig:
    chain_id: int = DEFAULT_CHAIN_ID
    validators: list[str] = field(default_factory=list)
    block_time: float = 2.0
    alloc: dict[str, int] = field(default_factory=dict)
    timestamp: int = DEFAULT_GENESIS_TIMESTAMP

    def __post_init__(self) -> None:
        self.validators = [normalize_address(v) for v in self.validators]
        self.alloc = {normalize_address(a): int(b) for a, b in self.alloc.items()}
        self.timestamp = int(self.timestamp)
        self.validate()

    def validate(self) -> None:
        if not self.validators:
            raise ValueError("genesis must define at least one validator")
        if len(set(self.validators)) != len(self.validators):
            raise ValueError(f"duplicate validators in genesis: {self.validators}")
        if self.block_time <= 0:
            raise ValueError(f"block_time must be positive, got {self.block_time}")
        if self.chain_id <= 0:
            raise ValueError(f"chain_id must be positive, got {self.chain_id}")
        if any(b < 0 for b in self.alloc.values()):
            raise ValueError("genesis alloc balances must be non-negative")

    # --- construction --------------------------------------------------------

    @classmethod
    def for_dev_network(
        cls,
        validator_count: int,
        chain_id: int = DEFAULT_CHAIN_ID,
        block_time: float = 2.0,
        balance: int = DEFAULT_VALIDATOR_BALANCE,
    ) -> GenesisConfig:
        """A ready-to-run genesis with deterministically derived validators.

        This is what lets `tornode-node --dev-validators N --node-index I` bring up a
        working network with no configuration files and no key distribution.
        """
        if validator_count < 1:
            raise ValueError(f"validator_count must be at least 1, got {validator_count}")
        validators = [dev_validator_address(i) for i in range(validator_count)]
        return cls(
            chain_id=chain_id,
            validators=validators,
            block_time=block_time,
            alloc={v: balance for v in validators},
        )

    def build_block(self) -> Block:
        """The genesis block. Identical on every node given identical config."""
        return Block(
            header=BlockHeader(
                index=0,
                parent_hash="0x" + "00" * 32,
                state_root=compute_state_root(dict(self.alloc), {}),
                tx_root=EMPTY_ROOT,
                timestamp=self.timestamp,
                proposer=ZERO_ADDRESS,
                signature=None,
            ),
            transactions=[],
        )

    def build_state(self) -> ChainState:
        return ChainState(self.build_block(), alloc=dict(self.alloc))

    # --- serialization -------------------------------------------------------

    def to_dict(self) -> dict:
        return {
            "chain_id": self.chain_id,
            "validators": list(self.validators),
            "block_time": self.block_time,
            # JSON has no integer size limit but many parsers do; balances are
            # written as strings for the same reason Ethereum genesis files do it.
            "alloc": {a: str(b) for a, b in self.alloc.items()},
            "timestamp": self.timestamp,
        }

    @classmethod
    def from_dict(cls, d: dict) -> GenesisConfig:
        try:
            return cls(
                chain_id=int(d.get("chain_id", DEFAULT_CHAIN_ID)),
                validators=list(d["validators"]),
                block_time=float(d.get("block_time", 2.0)),
                alloc={a: int(b) for a, b in (d.get("alloc") or {}).items()},
                timestamp=int(d.get("timestamp", DEFAULT_GENESIS_TIMESTAMP)),
            )
        except (KeyError, TypeError, ValueError) as exc:
            raise ValueError(f"malformed genesis config: {exc}") from exc

    def save(self, path: str | Path) -> None:
        Path(path).write_text(json.dumps(self.to_dict(), indent=2) + "\n", encoding="utf-8")

    @classmethod
    def load(cls, path: str | Path) -> GenesisConfig:
        try:
            raw = json.loads(Path(path).read_text(encoding="utf-8"))
        except json.JSONDecodeError as exc:
            raise ValueError(f"genesis file {path} is not valid JSON: {exc}") from exc
        return cls.from_dict(raw)

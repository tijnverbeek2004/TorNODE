"""On-disk block storage.

Without this a restarted node starts from genesis and re-syncs its whole chain
from peers. That is fine on a four-node devnet, and useless the moment you want
to test what a client does when a node comes back with state intact — or run the
last node standing through a restart, where there is nobody left to sync from.

**sqlite, from the standard library.** No new dependency, no server to run, one
file per node. leveldb or rocksdb would be a better fit for a real chain's write
volume; at devnet block rates the difference is unmeasurable and the pip install
is not free in the sense that matters here.

Persistence is opt-in (``--data-dir``). The default stays in-memory so the
zero-config path needs no volume and tests stay fast.
"""

from __future__ import annotations

import json
import logging
import sqlite3
from pathlib import Path

from tornode.core.block import Block

__all__ = ["BlockStore", "StorageError", "StorageMismatch"]

log = logging.getLogger("tornode.storage")

SCHEMA_VERSION = 1


class StorageError(RuntimeError):
    """Raised when the on-disk store cannot be opened."""


class StorageMismatch(StorageError):
    """Raised when a data directory belongs to a different chain."""


class BlockStore:
    """Append-only block storage for one node."""

    def __init__(self, path: str | Path) -> None:
        self.path = Path(path)
        self.path.parent.mkdir(parents=True, exist_ok=True)
        # check_same_thread=False: the RPC server and the block-production loop
        # run on the same asyncio loop but not necessarily the same thread.
        # Writes are serialised by the Node's lock.
        try:
            self._db = sqlite3.connect(self.path, check_same_thread=False)
        except sqlite3.OperationalError as exc:
            # Overwhelmingly this is a permissions problem on a mounted volume,
            # and a bare "unable to open database file" traceback says nothing
            # about how to fix it.
            raise StorageError(
                f"cannot open the chain database at {self.path}: {exc}. "
                f"If this is a Docker volume, check it is writable by the container's "
                f"user (the tornode image runs as uid 10001)."
            ) from exc
        self._db.execute("PRAGMA journal_mode=WAL")
        self._create_schema()

    def _create_schema(self) -> None:
        with self._db:
            self._db.execute(
                """
                CREATE TABLE IF NOT EXISTS blocks (
                    height INTEGER PRIMARY KEY,
                    hash   TEXT NOT NULL UNIQUE,
                    body   TEXT NOT NULL
                )
                """
            )
            self._db.execute(
                "CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)"
            )
            self._db.execute(
                "INSERT OR IGNORE INTO meta (key, value) VALUES ('schema_version', ?)",
                (str(SCHEMA_VERSION),),
            )

    # --- metadata ------------------------------------------------------------

    def get_meta(self, key: str) -> str | None:
        row = self._db.execute("SELECT value FROM meta WHERE key = ?", (key,)).fetchone()
        return row[0] if row else None

    def set_meta(self, key: str, value: str) -> None:
        with self._db:
            self._db.execute(
                "INSERT INTO meta (key, value) VALUES (?, ?) "
                "ON CONFLICT(key) DO UPDATE SET value = excluded.value",
                (key, value),
            )

    def bind_genesis(self, genesis_hash: str) -> None:
        """Record which chain this directory holds, or verify it matches.

        Pointing a node at another chain's data directory would otherwise
        produce a node that silently rejects every block its peers send, which
        is a genuinely hard failure to diagnose.
        """
        existing = self.get_meta("genesis_hash")
        if existing is None:
            self.set_meta("genesis_hash", genesis_hash)
            return
        if existing != genesis_hash:
            raise StorageMismatch(
                f"{self.path} holds chain {existing}, but this node's genesis is "
                f"{genesis_hash}. Use a different --data-dir, or delete this one."
            )

    # --- blocks --------------------------------------------------------------

    def height(self) -> int:
        row = self._db.execute("SELECT MAX(height) FROM blocks").fetchone()
        return row[0] if row and row[0] is not None else 0

    def append(self, block: Block) -> None:
        with self._db:
            self._db.execute(
                "INSERT OR REPLACE INTO blocks (height, hash, body) VALUES (?, ?, ?)",
                (block.header.index, block.hash(), json.dumps(block.to_dict())),
            )

    def load_all(self) -> list[Block]:
        """Every stored block above genesis, in height order."""
        rows = self._db.execute(
            "SELECT body FROM blocks WHERE height > 0 ORDER BY height ASC"
        ).fetchall()
        blocks = []
        for (body,) in rows:
            blocks.append(Block.from_dict(json.loads(body)))
        return blocks

    def close(self) -> None:
        self._db.close()

    def __enter__(self) -> BlockStore:
        return self

    def __exit__(self, *exc) -> None:
        self.close()

"""The RPC server.

**Both APIs live at the root path.** Ethereum and Solana clients each POST
JSON-RPC to the bare node URL — neither lets you configure a path prefix — so
serving them under ``/eth`` and ``/sol`` would mean no real client could reach
either without modification, which defeats the point of having shims at all.

Routing by method name works instead because the two namespaces do not collide:
Ethereum methods are all ``eth_*``/``net_*``/``web3_*``, and Solana's are bare
camelCase. So one endpoint can serve both, and you can point web3.py and a Solana
client at the same devnet URL. ``/eth`` and ``/sol`` remain as explicit aliases.
"""

from __future__ import annotations

import json

from fastapi import FastAPI, Request
from fastapi.responses import JSONResponse, Response

from tornode.network.node import Node
from tornode.rpc import eth_compat, sol_compat
from tornode.rpc.jsonrpc import PARSE_ERROR, MethodRegistry, error_response, handle_payload

__all__ = ["create_app"]

ETH_PREFIXES = ("eth_", "net_", "web3_")


def _combined_registry() -> MethodRegistry:
    combined = MethodRegistry()
    combined.update(sol_compat.registry)
    combined.update(eth_compat.registry)
    return combined


def _registry_for(payload: object) -> MethodRegistry:
    """Pick a namespace from the first method name in the payload."""
    first = payload[0] if isinstance(payload, list) and payload else payload
    method = first.get("method", "") if isinstance(first, dict) else ""
    if isinstance(method, str) and method.startswith(ETH_PREFIXES):
        return eth_compat.registry
    if isinstance(method, str) and method in sol_compat.registry:
        return sol_compat.registry
    return _combined_registry()


def create_app(node: Node) -> FastAPI:
    app = FastAPI(title="tornode", version="0.1.0")
    app.state.node = node

    async def _rpc(request: Request, registry: MethodRegistry | None = None) -> Response:
        raw = await request.body()
        try:
            payload = json.loads(raw)
        except json.JSONDecodeError as exc:
            return JSONResponse(error_response(None, PARSE_ERROR, f"invalid JSON: {exc}"))

        chosen = registry if registry is not None else _registry_for(payload)
        result = await handle_payload(chosen, node, payload)
        if result is None:
            # All notifications: JSON-RPC says answer with no content.
            return Response(status_code=204)
        return JSONResponse(result)

    @app.post("/")
    async def rpc_root(request: Request) -> Response:
        return await _rpc(request)

    @app.post("/eth")
    async def rpc_eth(request: Request) -> Response:
        return await _rpc(request, eth_compat.registry)

    @app.post("/sol")
    async def rpc_sol(request: Request) -> Response:
        return await _rpc(request, sol_compat.registry)

    @app.get("/health")
    async def health() -> dict:
        return {"status": "ok", "height": node.chain.height}

    @app.get("/status")
    async def status() -> dict:
        """Human/tooling-friendly view of the node — used by nodetester probes."""
        return node.status()

    @app.get("/rpc/methods")
    async def methods() -> dict:
        return {"eth": eth_compat.registry.names(), "sol": sol_compat.registry.names()}

    return app

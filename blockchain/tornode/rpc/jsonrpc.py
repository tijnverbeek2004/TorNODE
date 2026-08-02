"""JSON-RPC 2.0 plumbing shared by the Ethereum and Solana shims.

Kept separate from the method implementations because both shims need identical
envelope handling — batching, error codes, id echoing — and because getting the
envelope subtly wrong is a great way to make a client fail in a way that looks
like a chain bug.
"""

from __future__ import annotations

from collections.abc import Awaitable, Callable
from typing import Any

__all__ = [
    "INTERNAL_ERROR",
    "INVALID_PARAMS",
    "INVALID_REQUEST",
    "METHOD_NOT_FOUND",
    "PARSE_ERROR",
    "SERVER_ERROR",
    "MethodRegistry",
    "RpcError",
    "error_response",
    "from_hex",
    "success_response",
    "to_hex",
]

PARSE_ERROR = -32700
INVALID_REQUEST = -32600
METHOD_NOT_FOUND = -32601
INVALID_PARAMS = -32602
INTERNAL_ERROR = -32603
# Ethereum's convention for application-level failures (bad nonce, low balance…).
SERVER_ERROR = -32000


class RpcError(Exception):
    """A JSON-RPC error to return to the caller, rather than a 500."""

    def __init__(self, message: str, code: int = SERVER_ERROR, data: Any = None) -> None:
        super().__init__(message)
        self.message = message
        self.code = code
        self.data = data


def to_hex(value: int) -> str:
    """Encode a quantity the way JSON-RPC expects: minimal hex, never zero-padded.

    ``0`` is ``"0x0"``, not ``"0x"`` or ``"0x00"`` — clients reject the other two.
    """
    if value < 0:
        raise ValueError(f"cannot hex-encode a negative quantity: {value}")
    return hex(value)


def from_hex(value: str | int, name: str = "value") -> int:
    """Decode a hex quantity, accepting plain ints for lenient callers."""
    if isinstance(value, int):
        return value
    if not isinstance(value, str):
        raise RpcError(f"{name} must be a hex string, got {type(value).__name__}", INVALID_PARAMS)
    try:
        return int(value, 16)
    except ValueError as exc:
        raise RpcError(f"{name} is not valid hex: {value!r}", INVALID_PARAMS) from exc


def success_response(request_id: Any, result: Any) -> dict:
    return {"jsonrpc": "2.0", "id": request_id, "result": result}


def error_response(request_id: Any, code: int, message: str, data: Any = None) -> dict:
    error: dict[str, Any] = {"code": code, "message": message}
    if data is not None:
        error["data"] = data
    return {"jsonrpc": "2.0", "id": request_id, "error": error}


Handler = Callable[..., Awaitable[Any]]


class MethodRegistry:
    """Name -> handler map with a decorator for registration."""

    def __init__(self) -> None:
        self._methods: dict[str, Handler] = {}

    def method(self, name: str) -> Callable[[Handler], Handler]:
        def register(fn: Handler) -> Handler:
            self._methods[name] = fn
            return fn

        return register

    def __contains__(self, name: object) -> bool:
        return name in self._methods

    def get(self, name: str) -> Handler | None:
        return self._methods.get(name)

    def names(self) -> list[str]:
        return sorted(self._methods)

    def update(self, other: MethodRegistry) -> None:
        self._methods.update(other._methods)


async def dispatch(registry: MethodRegistry, context: Any, request: dict) -> dict | None:
    """Run a single JSON-RPC call. Returns None for notifications (no id)."""
    if not isinstance(request, dict):
        return error_response(None, INVALID_REQUEST, "request must be an object")

    request_id = request.get("id")
    method = request.get("method")
    params = request.get("params", [])

    if not isinstance(method, str):
        return error_response(request_id, INVALID_REQUEST, "method must be a string")
    if params is None:
        params = []
    if not isinstance(params, list | dict):
        return error_response(request_id, INVALID_PARAMS, "params must be an array or object")

    handler = registry.get(method)
    if handler is None:
        return error_response(
            request_id, METHOD_NOT_FOUND, f"the method {method} does not exist / is not available"
        )

    try:
        result = await (handler(context, **params) if isinstance(params, dict)
                        else handler(context, *params))
    except RpcError as exc:
        return error_response(request_id, exc.code, exc.message, exc.data)
    except TypeError as exc:
        # Almost always the caller passing the wrong number of params.
        return error_response(request_id, INVALID_PARAMS, f"invalid params for {method}: {exc}")
    except Exception as exc:
        # Deliberately broad: a bug in one handler must not take down the RPC
        # server for every other caller.
        return error_response(request_id, INTERNAL_ERROR, f"{type(exc).__name__}: {exc}")

    # A request with no "id" is a notification: run it, but send nothing back.
    if "id" not in request:
        return None
    return success_response(request_id, result)


async def handle_payload(registry: MethodRegistry, context: Any, payload: Any) -> Any:
    """Handle a single call or a batch, per the JSON-RPC 2.0 spec."""
    if isinstance(payload, list):
        if not payload:
            return error_response(None, INVALID_REQUEST, "batch must not be empty")
        responses = [await dispatch(registry, context, item) for item in payload]
        kept = [r for r in responses if r is not None]
        # An all-notification batch gets no response body at all.
        return kept or None
    return await dispatch(registry, context, payload)

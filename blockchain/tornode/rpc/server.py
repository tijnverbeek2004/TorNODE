from fastapi import FastAPI

from tornode.network.node import Node
from tornode.rpc.eth_compat import router as eth_router
from tornode.rpc.sol_compat import router as sol_router


def create_app(node: Node) -> FastAPI:
    app = FastAPI(title="tornode")
    app.state.node = node
    app.include_router(eth_router, prefix="/eth")
    app.include_router(sol_router, prefix="/sol")

    @app.get("/health")
    def health() -> dict:
        return {"status": "ok", "height": node.chain.height}

    return app

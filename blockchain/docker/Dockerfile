FROM python:3.12-slim

WORKDIR /app
COPY blockchain/pyproject.toml blockchain/
COPY blockchain/tornode blockchain/tornode
RUN pip install --no-cache-dir ./blockchain

EXPOSE 8545 26656
ENTRYPOINT ["tornode-node"]

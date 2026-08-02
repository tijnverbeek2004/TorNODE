# Build from the blockchain/ directory:
#   docker build -f docker/Dockerfile -t tornode:latest .
#
# The previous version used repo-root-relative COPY paths, which meant the build
# only worked from the parent directory with an -f flag and no documentation
# saying so. Context is now blockchain/ — the directory the Dockerfile describes.

FROM python:3.12-slim AS build

WORKDIR /src
# Copy the manifest first so dependency installation is cached independently of
# source edits — a code change should not re-resolve the whole dependency tree.
COPY pyproject.toml README.md ./
COPY tornode ./tornode
RUN pip install --no-cache-dir --prefix=/install .

FROM python:3.12-slim

# curl serves the HEALTHCHECK below and lets chaos scenarios poke the RPC from
# inside the container. iproute2 (tc) and iptables are preinstalled so
# nodetester's network-chaos actions work immediately: it can install them at
# run time, but that costs a package fetch per container and fails outright on
# a host with no network.
RUN apt-get update \
    && apt-get install -y --no-install-recommends curl iproute2 iptables \
    && rm -rf /var/lib/apt/lists/*

COPY --from=build /install /usr/local

# Run unprivileged. Nothing here needs root, and a chaos harness that execs into
# containers should not be handing out a root shell by default.
RUN useradd --create-home --uid 10001 tornode

# Create /data owned by the node user *before* dropping to it. A Docker named
# volume inherits the ownership of the image directory it covers, so without
# this a `-v tordata:/data` mount arrives root-owned and the unprivileged node
# cannot open its database.
RUN mkdir -p /data && chown tornode:tornode /data
VOLUME /data

USER tornode
WORKDIR /home/tornode

# 8545 = Ethereum-compatible JSON-RPC, 26656 = P2P gossip.
EXPOSE 8545 26656

HEALTHCHECK --interval=5s --timeout=3s --start-period=5s --retries=5 \
    CMD curl -fsS http://127.0.0.1:8545/health || exit 1

ENTRYPOINT ["tornode-node"]
CMD ["--help"]

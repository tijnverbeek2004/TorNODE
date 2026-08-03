// Separate module on purpose: the reference client must not share code or
// dependencies with tornode or nodetester, or it would stop being independent
// evidence that PROTOCOL.md is implementable on its own.
module github.com/tijnverbeek2004/tornode-refclient

go 1.24.0

require (
	github.com/decred/dcrd/dcrec/secp256k1/v4 v4.0.1
	github.com/gorilla/websocket v1.5.3
	golang.org/x/crypto v0.48.0
)

require golang.org/x/sys v0.41.0 // indirect

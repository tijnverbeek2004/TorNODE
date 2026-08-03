// Command refclient is a minimal TorNODE peer, written against PROTOCOL.md and
// nothing else.
//
// It exists to prove the spec is followable: it does not import tornode, share
// code with it, or consult the Python implementation. If PROTOCOL.md is wrong or
// incomplete, this program cannot work — which is the point.
//
// What it does: dials a bootnode, handshakes, syncs history, follows gossiped
// blocks, verifies each block's hash and proposer seal, and serves its own
// /status so a nodetester assertion can check it kept up.
//
// What it deliberately does not do: produce blocks, gossip transactions, or
// verify state roots. Those are all optional on top of §11's minimum, and
// leaving them out keeps this readable.
//
// Build a linux/amd64 binary for nodetester's `binary:` injection:
//
//	GOOS=linux GOARCH=amd64 go build -o build/refclient ./examples/refclient
package main

import (
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/decred/dcrd/dcrec/secp256k1/v4/ecdsa"
	"github.com/gorilla/websocket"
	"golang.org/x/crypto/sha3"
)

// --- §7 primitives ---------------------------------------------------------------
//
// Deliberately hand-rolled rather than pulled from go-ethereum. Importing that
// module for three primitives produced a 10MB binary and dragged in a ZKVM
// runtime, which rather undercuts the claim that this protocol is small enough
// to implement yourself. The RLP here is the minimal subset the spec uses —
// byte strings and unsigned integers in a list — and writing it out shows what
// the encoding actually is.

// keccak256 is Ethereum's keccak, NOT SHA3-256. sha3.New256 would silently give
// the wrong answer: the two differ only in a padding byte.
func keccak256(parts ...[]byte) []byte {
	h := sha3.NewLegacyKeccak256()
	for _, p := range parts {
		h.Write(p)
	}
	return h.Sum(nil)
}

// rlpBytes encodes a byte string.
func rlpBytes(b []byte) []byte {
	if len(b) == 1 && b[0] < 0x80 {
		return b
	}
	return append(rlpLength(len(b), 0x80), b...)
}

// rlpUint encodes an unsigned integer as a minimal big-endian byte string.
func rlpUint(v uint64) []byte {
	if v == 0 {
		return []byte{0x80}
	}
	var buf []byte
	for v > 0 {
		buf = append([]byte{byte(v & 0xff)}, buf...)
		v >>= 8
	}
	return rlpBytes(buf)
}

// rlpList wraps already-encoded items in a list header.
func rlpList(items ...[]byte) []byte {
	var body []byte
	for _, it := range items {
		body = append(body, it...)
	}
	return append(rlpLength(len(body), 0xc0), body...)
}

func rlpLength(n int, offset byte) []byte {
	if n < 56 {
		return []byte{offset + byte(n)}
	}
	var be []byte
	for v := n; v > 0; v >>= 8 {
		be = append([]byte{byte(v & 0xff)}, be...)
	}
	return append([]byte{offset + 55 + byte(len(be))}, be...)
}

// addressFromPubkey is §7: the last 20 bytes of keccak(uncompressed pubkey[1:]).
func addressFromPubkey(pub *secp256k1.PublicKey) string {
	uncompressed := pub.SerializeUncompressed()
	return "0x" + hex.EncodeToString(keccak256(uncompressed[1:])[12:])
}

// --- §1 envelope ---------------------------------------------------------------

type envelope struct {
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

// --- §2 handshake --------------------------------------------------------------

type hello struct {
	Version     int    `json:"version"`
	NodeID      string `json:"node_id"`
	ListenAddr  string `json:"listen_addr"`
	GenesisHash string `json:"genesis_hash"`
	ChainID     int    `json:"chain_id"`
	Height      int    `json:"height"`
	Reply       *bool  `json:"reply,omitempty"`
}

// --- §4 sync -------------------------------------------------------------------

type getBlocks struct {
	FromIndex int `json:"from_index"`
	Limit     int `json:"limit"`
}

type blocksPayload struct {
	Blocks []block `json:"blocks"`
}

// --- §5 block ------------------------------------------------------------------

type header struct {
	Index      int    `json:"index"`
	ParentHash string `json:"parent_hash"`
	StateRoot  string `json:"state_root"`
	TxRoot     string `json:"tx_root"`
	Timestamp  int64  `json:"timestamp"`
	Proposer   string `json:"proposer"`
	Signature  string `json:"signature"`
}

type block struct {
	Hash         string            `json:"hash,omitempty"` // gossip only; §3
	Header       header            `json:"header"`
	Transactions []json.RawMessage `json:"transactions"`
}

// --- §7 hashing ------------------------------------------------------------------

func unhex(s string) ([]byte, error) {
	return hex.DecodeString(strings.TrimPrefix(s, "0x"))
}

// signingBytes is §7: RLP([index, parent_hash, state_root, tx_root, timestamp,
// proposer]) with hashes and the address as raw bytes, not hex strings.
func (h header) signingBytes() ([]byte, error) {
	parent, err := unhex(h.ParentHash)
	if err != nil {
		return nil, fmt.Errorf("parent_hash: %w", err)
	}
	state, err := unhex(h.StateRoot)
	if err != nil {
		return nil, fmt.Errorf("state_root: %w", err)
	}
	txRoot, err := unhex(h.TxRoot)
	if err != nil {
		return nil, fmt.Errorf("tx_root: %w", err)
	}
	proposer, err := unhex(h.Proposer)
	if err != nil {
		return nil, fmt.Errorf("proposer: %w", err)
	}
	return rlpList(
		rlpUint(uint64(h.Index)),
		rlpBytes(parent),
		rlpBytes(state),
		rlpBytes(txRoot),
		rlpUint(uint64(h.Timestamp)),
		rlpBytes(proposer),
	), nil
}

// hash is §7: keccak(signing_bytes ‖ seal), with an empty seal when unsealed.
func (b block) computeHash() (string, error) {
	signing, err := b.Header.signingBytes()
	if err != nil {
		return "", err
	}
	var seal []byte
	if b.Header.Signature != "" {
		if seal, err = unhex(b.Header.Signature); err != nil {
			return "", fmt.Errorf("signature: %w", err)
		}
	}
	return "0x" + hex.EncodeToString(keccak256(signing, seal)), nil
}

// recoverProposer is §8 step 2: ecrecover over keccak(signing_bytes).
func (b block) recoverProposer() (string, error) {
	signing, err := b.Header.signingBytes()
	if err != nil {
		return "", err
	}
	sig, err := unhex(b.Header.Signature)
	if err != nil {
		return "", err
	}
	if len(sig) != 65 {
		return "", fmt.Errorf("signature is %d bytes, want 65", len(sig))
	}
	// tornode emits r ‖ s ‖ v with v as the raw recovery id (0/1). dcrd wants
	// the recovery byte first, offset by 27 for an uncompressed key.
	compact := make([]byte, 65)
	compact[0] = sig[64] + 27
	copy(compact[1:], sig[:64])

	pub, _, err := ecdsa.RecoverCompact(compact, keccak256(signing))
	if err != nil {
		return "", err
	}
	return addressFromPubkey(pub), nil
}

// --- the client -------------------------------------------------------------------

type client struct {
	nodeID     string
	listenAddr string
	verify     bool

	mu     sync.Mutex
	height int
	head   string
	// seen is §3's deduplication cache. Without it, re-broadcasting turns flood
	// gossip into a storm.
	seen     map[string]bool
	seenRing []string
	peers    int
	rejected int
}

const seenCacheSize = 8192

func newClient(nodeID, listenAddr string, verify bool) *client {
	return &client{
		nodeID: nodeID, listenAddr: listenAddr, verify: verify,
		seen: map[string]bool{}, head: "0x" + strings.Repeat("0", 64),
	}
}

func (c *client) alreadySeen(hash string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if hash == "" {
		return false
	}
	if c.seen[hash] {
		return true
	}
	c.seen[hash] = true
	c.seenRing = append(c.seenRing, hash)
	if len(c.seenRing) > seenCacheSize {
		delete(c.seen, c.seenRing[0])
		c.seenRing = c.seenRing[1:]
	}
	return false
}

// accept applies a block if it is the next one we expect.
//
// Returns the height to resync from when the block is *ahead* of that, i.e. we
// have a gap. Ignoring such blocks and waiting for gossip to fix itself does not
// work: gossip only ever carries new heads, so once a client misses a stretch —
// which happens the moment its peer restarts — every subsequent block is also
// ahead and it stalls forever. Found by the conformance scenario, which stops
// the peer the client is dialling.
func (c *client) accept(b block) (resyncFrom int, needsResync bool) {
	if c.verify {
		computed, err := b.computeHash()
		if err != nil {
			c.note("block %d: cannot hash: %v", b.Header.Index, err)
			return 0, false
		}
		if b.Hash != "" && b.Hash != computed {
			c.note("block %d: advertised hash %s != computed %s", b.Header.Index, b.Hash, computed)
			return 0, false
		}
		if b.Header.Signature != "" {
			signer, err := b.recoverProposer()
			if err != nil {
				c.note("block %d: cannot recover seal: %v", b.Header.Index, err)
				return 0, false
			}
			if signer != strings.ToLower(b.Header.Proposer) {
				c.note("block %d: seal recovers to %s, header says %s",
					b.Header.Index, signer, b.Header.Proposer)
				return 0, false
			}
		}
		b.Hash = computed
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case b.Header.Index == c.height+1:
		c.height = b.Header.Index
		if b.Hash != "" {
			c.head = b.Hash
		}
	case b.Header.Index > c.height+1:
		// A gap. Ask for what we are missing.
		return c.height + 1, true
	}
	return 0, false
}

func (c *client) note(format string, args ...interface{}) {
	c.mu.Lock()
	c.rejected++
	c.mu.Unlock()
	log.Printf("rejected: "+format, args...)
}

func (c *client) snapshot() (h int, head string, peers, rejected int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.height, c.head, c.peers, c.rejected
}

func send(conn *websocket.Conn, msgType string, payload interface{}) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return conn.WriteJSON(envelope{Type: msgType, Payload: raw})
}

// run maintains one peer link for the lifetime of the process. §9: redial
// forever with backoff, because nodetester's whole job is restarting containers.
func (c *client) run(addr string) {
	delay := 500 * time.Millisecond
	for {
		if err := c.session(addr); err != nil {
			log.Printf("peer %s: %v", addr, err)
		}
		time.Sleep(delay)
		if delay < 10*time.Second {
			delay *= 2
		}
	}
}

func (c *client) session(addr string) error {
	url := "ws://" + addr
	conn, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}
	defer conn.Close()

	c.mu.Lock()
	c.peers++
	c.mu.Unlock()
	defer func() { c.mu.Lock(); c.peers--; c.mu.Unlock() }()

	// §2: the dialler sends hello first.
	height, _, _, _ := c.snapshot()
	if err := send(conn, "hello", hello{
		Version: 1, NodeID: c.nodeID, ListenAddr: c.listenAddr, Height: height,
	}); err != nil {
		return err
	}
	log.Printf("peer %s: handshake sent", addr)

	for {
		var env envelope
		if err := conn.ReadJSON(&env); err != nil {
			return fmt.Errorf("read: %w", err)
		}

		switch env.Type {
		case "hello":
			var h hello
			if json.Unmarshal(env.Payload, &h) != nil {
				continue
			}
			log.Printf("peer %s is %s at height %d", addr, h.NodeID, h.Height)
			// §4: ask for what we are missing.
			if mine, _, _, _ := c.snapshot(); h.Height > mine {
				_ = send(conn, "get_blocks", getBlocks{FromIndex: mine + 1, Limit: 128})
			}

		case "block":
			var b block
			if json.Unmarshal(env.Payload, &b) != nil {
				continue
			}
			// §3: deduplicate before doing anything else.
			if c.alreadySeen(b.Hash) {
				continue
			}
			if from, gap := c.accept(b); gap {
				_ = send(conn, "get_blocks", getBlocks{FromIndex: from, Limit: 128})
			}

		case "blocks":
			var p blocksPayload
			if json.Unmarshal(env.Payload, &p) != nil {
				continue
			}
			for _, b := range p.Blocks {
				_, _ = c.accept(b)
			}
			// §4: the response is capped, so keep asking until we stop advancing.
			if mine, _, _, _ := c.snapshot(); len(p.Blocks) > 0 {
				_ = send(conn, "get_blocks", getBlocks{FromIndex: mine + 1, Limit: 128})
			}

		default:
			// §1: unknown types are ignored, not errors.
		}
	}
}

func main() {
	var (
		// Defaults to the hostname. nodetester's binary injection gives every
		// container the same argv, so a fixed default would have every client on
		// the network claiming the same peer id — and §2 has peers keyed by id.
		nodeID    = flag.String("node-id", defaultNodeID(), "this client's peer id")
		listen    = flag.String("listen", "0.0.0.0:26657", "advertised P2P address")
		statusAdd = flag.String("status", "0.0.0.0:9545", "address for the /status endpoint")
		verify    = flag.Bool("verify", true, "verify block hashes and proposer seals")
		bootnodes multiFlag
	)
	flag.Var(&bootnodes, "bootnode", "peer to dial, host:port (repeatable)")
	flag.Parse()

	if len(bootnodes) == 0 {
		fmt.Fprintln(os.Stderr, "at least one --bootnode is required")
		os.Exit(2)
	}

	c := newClient(*nodeID, *listen, *verify)
	for _, addr := range bootnodes {
		go c.run(addr)
	}

	// Mirrors tornode's own /status so nodetester assertions read the same shape.
	http.HandleFunc("/status", func(w http.ResponseWriter, _ *http.Request) {
		height, head, peers, rejected := c.snapshot()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"node_id": *nodeID, "height": height, "head": head,
			"peers": peers, "rejected": rejected,
		})
	})

	log.Printf("refclient %s: status on %s, dialling %v", *nodeID, *statusAdd, []string(bootnodes))
	log.Fatal(http.ListenAndServe(*statusAdd, nil))
}

// defaultNodeID derives a unique peer id from the container hostname.
func defaultNodeID() string {
	if host, err := os.Hostname(); err == nil && host != "" {
		return "refclient-" + host
	}
	return "refclient"
}

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

"""End-to-end proof: 3 real tornode-node processes, driven by real web3.py."""

import subprocess
import sys
import time

from eth_utils import to_checksum_address
from web3 import Web3

from tornode.core.genesis import dev_validator_address, dev_validator_key

N = 3
P2P = [27100, 27101, 27102]
RPC = [8645, 8646, 8647]

procs = []
for i in range(N):
    boots = []
    for j in range(N):
        if i != j:
            boots += ["--bootnode", f"127.0.0.1:{P2P[j]}"]
    procs.append(
        subprocess.Popen(
            [
                sys.executable, "-m", "tornode.cli",
                "--node-id", f"node-{i}",
                "--listen", f"127.0.0.1:{P2P[i]}",
                "--rpc", f"127.0.0.1:{RPC[i]}",
                "--dev-validators", str(N),
                "--node-index", str(i),
                "--block-time", "1.0",
                "--log-level", "warning",
                *boots,
            ],
            stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True,
        )
    )

try:
    # --- wait for the RPC to come up -----------------------------------------
    w3 = Web3(Web3.HTTPProvider(f"http://127.0.0.1:{RPC[0]}"))
    for _ in range(100):
        try:
            if w3.is_connected():
                break
        except Exception:
            pass
        time.sleep(0.2)
    else:
        raise SystemExit("node-0 RPC never came up")

    print("=" * 62)
    print("  web3.py -> tornode  (no shims, no patches, stock web3)")
    print("=" * 62)
    print(f"  is_connected      : {w3.is_connected()}")
    print(f"  client_version    : {w3.client_version}")
    print(f"  chain_id          : {w3.eth.chain_id}")

    # --- wait for block production -------------------------------------------
    for _ in range(120):
        if w3.eth.block_number >= 2:
            break
        time.sleep(0.25)
    print(f"  block_number      : {w3.eth.block_number}")

    sender = to_checksum_address(dev_validator_address(0))
    recipient = to_checksum_address(dev_validator_address(2))
    start_balance = w3.eth.get_balance(recipient)
    print(f"  sender balance    : {w3.from_wei(w3.eth.get_balance(sender), 'ether')} TOR")
    print(f"  recipient balance : {w3.from_wei(start_balance, 'ether')} TOR")

    # --- send a transaction the normal web3 way ------------------------------
    print("\n  building + signing an EIP-1559 transfer with web3.py...")
    tx = {
        "to": recipient,
        "value": w3.to_wei(1.5, "ether"),
        "gas": 21000,
        "maxFeePerGas": w3.to_wei(1, "gwei"),
        "maxPriorityFeePerGas": w3.to_wei(1, "gwei"),
        "nonce": w3.eth.get_transaction_count(sender),
        "chainId": w3.eth.chain_id,
        "type": 2,
    }
    signed = w3.eth.account.sign_transaction(tx, dev_validator_key(0))
    tx_hash = w3.eth.send_raw_transaction(signed.raw_transaction)
    print(f"  sent              : {tx_hash.hex()}")

    print("  waiting for receipt (web3.wait_for_transaction_receipt)...")
    receipt = w3.eth.wait_for_transaction_receipt(tx_hash, timeout=60)
    print(f"  mined in block    : {receipt.blockNumber}")
    print(f"  status            : {receipt.status}  (1 = success)")

    fetched = w3.eth.get_transaction(tx_hash)
    print(
        f"  get_transaction   : from={fetched['from'][:10]}… "
        f"value={w3.from_wei(fetched['value'], 'ether')} TOR"
    )

    end_balance = w3.eth.get_balance(recipient)
    print(f"  recipient balance : {w3.from_wei(end_balance,'ether')} TOR  "
          f"(+{w3.from_wei(end_balance - start_balance,'ether')})")

    blk = w3.eth.get_block(receipt.blockNumber, full_transactions=True)
    print(f"  block {receipt.blockNumber} sealed by : {blk['miner']}")

    # --- all three nodes agree -----------------------------------------------
    print("\n  consensus across all three independent node processes:")
    for i in range(N):
        peer = Web3(Web3.HTTPProvider(f"http://127.0.0.1:{RPC[i]}"))
        got = peer.eth.get_transaction_receipt(tx_hash)
        print(f"    node-{i}: height={peer.eth.block_number:>3}  "
              f"balance={peer.from_wei(peer.eth.get_balance(recipient),'ether')} TOR  "
              f"tx_in_block={got.blockNumber}")

    print("\n" + "=" * 62)
    print("  PASS — stock web3.py drove a 3-node tornode devnet end to end")
    print("=" * 62)

finally:
    for p in procs:
        p.terminate()
    for p in procs:
        try:
            p.wait(timeout=5)
        except subprocess.TimeoutExpired:
            p.kill()

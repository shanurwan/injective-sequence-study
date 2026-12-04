#!/usr/bin/env python3
"""order.py OUT.json LABEL...  (needs the lab chain still up)

For each run, looks up every tx the node accepted: whether it executed in its
block and where (height, position in the block). From that it reports, per run:

  executed      updates that executed in a block with code 0
  lost          updates that did not, apart from the injected underpriced ones
  rate          executed updates per second of run
  stale_blocks  blocks where the account's ladder left resting at the end of the
                block (from its last update in that block) is older than an update
                that had already executed; Injective matches at the end of the block,
                so that is the quote the market sees
  blocks        blocks holding at least one of the run's updates
  send_to_block median ms from send to the block that holds the update
"""
import base64
import hashlib
import json
import statistics
import sys
import urllib.request

REST = "http://127.0.0.1:10337"
RPC = "http://127.0.0.1:26657"
_blocks = {}


def get(url):
    with urllib.request.urlopen(url, timeout=10) as r:
        return json.load(r)


def tx_result(h):
    try:
        r = get(f"{REST}/cosmos/tx/v1beta1/txs/{h}")["tx_response"]
        return int(r["code"]), int(r["height"])
    except Exception:
        return None, None


def block(height):
    if height not in _blocks:
        b = get(f"{RPC}/block?height={height}")["result"]["block"]
        hashes = [hashlib.sha256(base64.b64decode(t)).hexdigest().upper() for t in b["data"]["txs"] or []]
        _blocks[height] = ({h: i for i, h in enumerate(hashes)}, b["header"]["time"])
    return _blocks[height]


def analyze(label):
    ev = [json.loads(l) for l in open(f"runs/{label}.jsonl")]
    meta = next(e["meta"] for e in ev if e["kind"] == "meta")
    txs = [e for e in ev if e["kind"] == "tx"]
    injected = sum(1 for e in txs if e.get("fault"))
    executed = []
    for e in txs:
        if e.get("fault") or not e.get("hash") or e.get("code"):
            continue
        code, height = tx_result(e["hash"])
        if code != 0 or not height:
            continue
        idx, _ = block(height)
        if e["hash"] not in idx:
            raise SystemExit(f"{label}: tx {e['hash']} not found in block {height}")
        executed.append((height, idx[e["hash"]], e.get("update", 0), e))
    executed.sort(key=lambda x: x[:2])
    last_in_block = {}
    for height, _, update, _ in executed:
        last_in_block[height] = update  # sorted by position, so the last one wins
    stale, newest = 0, -1
    for height in sorted(last_in_block):
        newest = max(newest, max(u for h, _, u, _ in executed if h == height))
        if last_in_block[height] < newest:
            stale += 1
    t0 = min(e["t_send"] for e in txs)
    t1 = max(e["t_ack"] for e in txs)
    lat = [e["t_ack"] - e["t_send"] for _, _, _, e in executed if meta["mode"] == "wait" or e.get("key")]
    return {
        "label": label,
        "mode": "pool" if meta.get("pool_keys") else meta["mode"],
        "keys": meta.get("pool_keys") or 1,
        "rate_target": meta["rate"],
        "sent": len(txs),
        "injected": injected,
        "executed": len(executed),
        "lost": len(txs) - injected - len(executed),
        "rate": round(len(executed) / ((t1 - t0) / 1e9), 2),
        "stale_blocks": stale,
        "blocks": len(last_in_block),
        "send_to_block_ms_p50": round(statistics.median(lat) / 1e6) if lat else None,
    }


if __name__ == "__main__":
    out, labels = sys.argv[1], sys.argv[2:]
    rows = []
    for label in labels:
        row = analyze(label)
        rows.append(row)
        print(json.dumps(row))
    json.dump(rows, open(out, "w"), indent=1)

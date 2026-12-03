"""Turns raw quotebench runs into results/study.json for the replay page and the README tables.

Needs the devnet that produced the runs to still be up: each accepted tx is looked up on the
node (/tx) to learn whether it was included and whether it executed.

The sequence the bot records is the one its first attempt was signed with. When sdk-go retries
inside BroadcastMsg and the retry executes, the executed tx carries a different sequence, so the
sequence of every executed tx is read from the chain (seq_chain).

Outcome of each quote update:
  executed      included in a block and executed (code 0)
  failed        included, failed in execution (still uses its sequence)
  dropped       accepted by CheckTx, never included
  injected      rejected at broadcast: the tx the run deliberately underpriced
  mismatch      rejected at broadcast: account sequence mismatch
  other         rejected at broadcast for another reason

usage: export.py OUT.json LABEL...
"""
import json
import re
import sys
import urllib.request

MISMATCH = re.compile(r"account sequence mismatch, expected (\d+), got (\d+)")


def lookup(h):
    """Height, execution code and signed sequence of an included tx, or None."""
    try:
        r = json.loads(urllib.request.urlopen(f"http://127.0.0.1:10337/cosmos/tx/v1beta1/txs/{h}", timeout=3).read())
        resp = r["tx_response"]
        return int(resp["height"]), int(resp["code"]), int(r["tx"]["auth_info"]["signer_infos"][0]["sequence"])
    except Exception:
        return None


def export(label):
    ev = [json.loads(line) for line in open(f"runs/{label}.jsonl")]
    meta = next(e["meta"] for e in ev if e["kind"] == "meta")
    t0 = meta["t_start"]
    ms = lambda t: round((t - t0) / 1e6, 1)

    txs = []
    for e in (e for e in ev if e["kind"] == "tx"):
        row = {"u": e.get("update", 0), "seq": e.get("seq", 0), "send": ms(e["t_send"]), "ack": ms(e["t_ack"])}
        err = e.get("err") or ""
        if err:
            m = MISMATCH.search(err)
            if e.get("fault"):
                row["out"] = "injected"
            elif m:
                row["out"] = "mismatch"
                row["exp"], row["got"] = int(m.group(1)), int(m.group(2))
            else:
                row["out"] = "other"
            row["why"] = err[err.find("log='") + 5:].split("'")[0][:160] if "log='" in err else err[:160]
        else:
            inc = lookup(e["hash"]) if e.get("hash") else None
            if inc is None:
                row["out"] = "dropped"
            else:
                row["h"] = inc[0]
                row["out"] = "executed" if inc[1] == 0 else "failed"
                row["seq_chain"] = inc[2]
        txs.append(row)

    blocks = []
    for e in (e for e in ev if e["kind"] == "block"):
        updates = sorted({int(c.split("-")[1]) for c in e.get("booked") or []})
        blocks.append({"h": e["height"], "t": ms(e["t_recv"]), "u": updates[-1] if updates else None})

    samples = []
    for line in open(f"runs/{label}.samples.jsonl"):
        s = json.loads(line)
        if "mempool_txs" in s:
            samples.append([round((s["t"] - t0) / 1e6), s["mempool_txs"]])

    # Staleness: time between successive blocks that booked a fresh ladder from this key.
    fresh = [b["t"] for b in blocks if b["u"] is not None]
    gaps = [b - a for a, b in zip(fresh, fresh[1:])]
    count = lambda o: sum(1 for t in txs if t["out"] == o)
    summary = {o: count(o) for o in ("executed", "failed", "dropped", "injected", "mismatch", "other")}
    summary["retried"] = sum(1 for t in txs if "seq_chain" in t and t["seq_chain"] != t["seq"])
    summary["sent"] = len(txs)
    summary["lost"] = len(txs) - summary["executed"]
    summary["longest_stale_ms"] = round(max(gaps)) if gaps else None
    ack = sorted(t["ack"] - t["send"] for t in txs)
    summary["checktx_ms_p50"] = round(ack[len(ack) // 2], 1)
    summary["checktx_ms_p99"] = round(ack[min(len(ack) - 1, int(0.99 * len(ack)))], 1)
    return {"label": label, "meta": {k: meta[k] for k in ("mode", "rate", "duration_s", "gas", "gas_price",
                                                          "orders_per_side", "start_seq")},
            "summary": summary, "tx": txs, "blocks": blocks, "mempool": samples}


if __name__ == "__main__":
    out, labels = sys.argv[1], sys.argv[2:]
    runs = [export(label) for label in labels]
    json.dump({"runs": runs}, open(out, "w"), separators=(",", ":"))
    for r in runs:
        print(r["label"], json.dumps(r["summary"]))

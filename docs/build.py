"""Builds docs/index.html from docs/template.html and results/study.json.

usage: python3 docs/build.py
"""
import json
import os

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
OUTCOMES = ["executed", "failed", "dropped", "injected", "mismatch", "other"]


def compact(run):
    txs = run["tx"]
    # Next sequence the chain will accept once each block commits: last executed seq in it, plus one.
    last_in = {}
    for t in txs:
        if t["out"] in ("executed", "failed") and "h" in t:
            last_in[t["h"]] = max(last_in.get(t["h"], 0), t.get("seq_chain", t["seq"]))
    committed, nxt = [], run["meta"]["start_seq"]
    for b in run["blocks"]:
        if b["h"] in last_in:
            nxt = max(nxt, last_in[b["h"]] + 1)
        committed.append([round(b["t"]), b["h"], nxt, 1 if b["u"] is not None else 0])
    rows = []
    for t in txs:
        rows.append([t["u"], t["seq"], round(t["send"]), round(t["ack"]), OUTCOMES.index(t["out"]),
                     t.get("exp"), t.get("got"), t.get("h"), t.get("why"),
                     t["seq_chain"] if t.get("seq_chain") not in (None, t["seq"]) else None])
    label = run["label"]
    parts = label.split("-")
    return {"label": label, "mode": parts[0], "client": "v1.64.0" if "v1.64.0" in label else "pr390",
            "rate": run["meta"]["rate"], "trial": int(parts[-1][1:]), "summary": run["summary"],
            "tx": rows, "blocks": committed, "mempool": run["mempool"]}


study = json.load(open(f"{ROOT}/results/study.json", encoding="utf-8"))
data = {"outcomes": OUTCOMES, "runs": [compact(r) for r in study["runs"]]}
html = open(f"{ROOT}/docs/template.html", encoding="utf-8").read()
payload = json.dumps(data, separators=(",", ":")).replace("</", "<\\/")
open(f"{ROOT}/docs/index.html", "w", encoding="utf-8").write(html.replace("/*DATA*/null", payload))
print("wrote docs/index.html", round(len(payload) / 1024), "KiB of data")

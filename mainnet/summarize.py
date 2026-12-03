"""Turns a scan.py output into mainnet/summary.json: counts only, no addresses.

usage: python3 mainnet/summarize.py scan.json
"""
import collections
import json
import os
import statistics
import sys

d = json.load(open(sys.argv[1], encoding="utf-8"))
R, B = d["rows"], d["blocks"]
txs = {(r["h"], r["signer"], r["gw"], r["gu"], r["log"]): r for r in R}.values()  # one per tx
keys_of = collections.defaultdict(set)
for r in R:
    keys_of[r["owner"]].add(r["signer"])
per_key = collections.Counter(r["signer"] for r in txs)
per_key_block = collections.Counter((r["signer"], r["h"]) for r in txs)
busiest, busiest_n = per_key.most_common(1)[0]
batch = [r for r in txs if r["t"] == "MsgBatchUpdateOrders"]
fails = collections.Counter()
for r in txs:
    if r["code"]:
        fails["out of gas" if r["code"] == 11 else r["log"].split(": ")[-1]] += 1
oog = [{"gas_wanted": r["gw"], "gas_used": r["gu"], "type": r["t"], "authz": r["authz"]} for r in txs if r["code"] == 11]
multi = sorted((len(v) for v in keys_of.values() if len(v) > 1), reverse=True)
out = {
    "range": {"from_height": d["H"] - d["N"], "to_height": d["H"] - 1, "blocks_read": B, "all_txs": d["alltx"]},
    "order_txs": len(txs),
    "by_type": collections.Counter(r["t"] for r in R).most_common(),
    "batch_updates_via_authz_pct": round(100 * sum(r["authz"] for r in batch) / len(batch), 1),
    "owners": len(keys_of),
    "signing_keys": len(per_key),
    "owners_with_several_keys": {"count": len(multi), "keys_each": multi},
    "max_txs_on_one_key_of_largest_multi_key_owner": max(per_key[k] for k in max(keys_of.values(), key=len)),
    "busiest_key": {"txs": busiest_n, "per_second": round(busiest_n / (B * 0.617), 2),
                    "blocks_with_2_or_more": sum(1 for (k, h), v in per_key_block.items() if k == busiest and v >= 2),
                    "most_in_one_block": max(v for (k, h), v in per_key_block.items() if k == busiest)},
    "failed_in_block": dict(fails),
    "out_of_gas": oog,
    "batch_gas_wanted_median": statistics.median(r["gw"] for r in batch),
    "batch_gas_used_median": statistics.median(r["gu"] for r in batch),
    "gas_wanted_per_block_M": round(sum(r["gw"] for r in txs) / B / 1e6, 2),
    "block_seconds_assumed": 0.617,
}
path = os.path.join(os.path.dirname(os.path.abspath(__file__)), "summary.json")
json.dump(out, open(path, "w", encoding="utf-8"), indent=1)
print(json.dumps(out, indent=1))

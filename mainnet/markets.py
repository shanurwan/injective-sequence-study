"""For accounts that send batch updates through 10 or more authz keys, reads every block in which two
or more of their keys sent one, from Injective's public explorer API, and checks which markets each
key touched. Writes counts only, no addresses.

usage: python3 mainnet/markets.py scan.json out.json   (scan.json from mainnet/scan.py)
"""
import collections, json, sys, time, urllib.request

scan, out = sys.argv[1], sys.argv[2]
rows = [r for r in json.load(open(scan))["rows"] if r["t"] == "MsgBatchUpdateOrders" and r["code"] == 0]
keys = collections.defaultdict(set)
for r in rows:
    keys[r["owner"]].add(r["signer"])
owners = [o for o, s in keys.items() if len(s) >= 10]
want = collections.defaultdict(set)
for o in owners:
    by = collections.defaultdict(set)
    for r in rows:
        if r["owner"] == o:
            by[r["h"]].add(r["signer"])
    for h, s in by.items():
        if len(s) > 1:
            want[h].add(o)


def markets(m):
    ms = set()
    for k in ("spot_market_ids_to_cancel_all", "derivative_market_ids_to_cancel_all", "binary_options_market_ids_to_cancel_all"):
        ms.update(m.get(k) or [])
    for k in ("spot_orders_to_create", "derivative_orders_to_create", "binary_options_orders_to_create",
              "spot_orders_to_cancel", "derivative_orders_to_cancel", "binary_options_orders_to_cancel"):
        for o in m.get(k) or []:
            ms.add(o.get("market_id"))
    ms.discard(None)
    return ms


found = []
for h in sorted(want):
    d = None
    for _ in range(3):
        try:
            d = json.load(urllib.request.urlopen(
                f"https://sentry.explorer.grpc-web.injective.network/api/explorer/v1/blocks/{h}", timeout=30))["data"]
            break
        except Exception:
            time.sleep(2)
    if d is None:
        continue
    for t in d.get("txs") or []:
        if t["code"] != 0:
            continue
        for m in t["messages"]:
            if not m["type"].endswith("MsgExec"):
                continue
            for im in m["value"].get("msgs", []):
                if im["@type"].endswith("MsgBatchUpdateOrders") and im.get("sender") in want[h]:
                    found.append((h, im["sender"], m["value"]["grantee"], markets(im)))

summary = []
for o in sorted(owners, key=lambda o: -len(keys[o])):
    mine = [f for f in found if f[1] == o]
    if not mine:
        continue
    k2m, m2k = collections.defaultdict(set), collections.defaultdict(set)
    shared_blocks = set()
    per_block = collections.defaultdict(lambda: collections.defaultdict(set))
    for h, _, k, ms in mine:
        for mk in ms:
            k2m[k].add(mk)
            m2k[mk].add(k)
            per_block[h][mk].add(k)
    for h, mk in per_block.items():
        if any(len(s) > 1 for s in mk.values()):
            shared_blocks.add(h)
    summary.append({"keys": len(keys[o]), "blocks_with_2plus_keys": len({f[0] for f in mine}),
                    "updates": len(mine), "markets": len(m2k), "max_markets_per_key": max(map(len, k2m.values())),
                    "max_keys_per_market": max(map(len, m2k.values())),
                    "blocks_with_2plus_keys_on_one_market": len(shared_blocks)})
json.dump({"blocks_read": len(want), "accounts": summary}, open(out, "w"), indent=1)
print(json.dumps(summary, indent=1))

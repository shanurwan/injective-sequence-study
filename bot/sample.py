"""Samples node state every 250 ms into a JSONL file until killed."""
import json, signal, sys, time, urllib.request

out = open(sys.argv[1], "w")
stop = False
def handle(*_):
    global stop
    stop = True
signal.signal(signal.SIGTERM, handle)
signal.signal(signal.SIGINT, handle)

def get(url):
    with urllib.request.urlopen(url, timeout=1) as r:
        return r.read().decode()

while not stop:
    t = time.time_ns()
    row = {"kind": "sample", "t": t}
    try:
        u = json.loads(get("http://127.0.0.1:26657/num_unconfirmed_txs"))["result"]
        row["mempool_txs"] = int(u["n_txs"]); row["mempool_bytes"] = int(u["total_bytes"])
        for line in get("http://127.0.0.1:26660/metrics").splitlines():
            if line.startswith("cometbft_consensus_height{"):
                row["height"] = int(float(line.split()[-1]))
            elif line.startswith("cometbft_consensus_total_txs{"):
                row["total_txs"] = int(float(line.split()[-1]))
    except Exception as e:  # node down during a restart fault
        row["err"] = str(e)[:120]
    out.write(json.dumps(row) + "\n"); out.flush()
    time.sleep(max(0, 0.25 - (time.time_ns() - t) / 1e9))

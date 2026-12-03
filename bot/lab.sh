# Shared helpers for the run scripts. Source it.
LAB="${LAB:-$HOME/injlab}"
ACCOUNTS="$LAB/net/chain-stresser-deploy/instances/0/accounts.json"
# key N prints the hex private key of funded account N (t1..t10 hold USDT).
key() { python3 -c "import json,base64,sys;print(base64.b64decode(json.load(open(sys.argv[1]))[int(sys.argv[2])]).hex())" "$ACCOUNTS" "$1"; }
# market prints the id of the lab's INJ/USDT market.
market() { curl -s 127.0.0.1:10337/injective/exchange/v2/spot/markets | python3 -c '
import json,sys
print(next(m["market_id"] for m in json.load(sys.stdin)["markets"] if m["ticker"]=="INJ/USDT"))'; }

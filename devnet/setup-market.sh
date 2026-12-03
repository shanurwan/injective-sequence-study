#!/usr/bin/env bash
# Creates a 6-decimal quote token (tokenfactory), funds trader accounts, and
# launches an INJ/USDT spot market with mainnet INJ/USDT tick sizes.
set -euo pipefail
LAB="${LAB:-$HOME/injlab}"
export LD_LIBRARY_PATH=$LAB/bin
I=$LAB/bin/injectived
TX="--keyring-backend test --home $LAB/cli --chain-id stressinj-1337 --node tcp://127.0.0.1:26657 --gas-prices 160000000inj --gas auto --gas-adjustment 1.5 -y -o json"
ADMIN=$($I keys show admin -a --keyring-backend test --home $LAB/cli)
DENOM="factory/$ADMIN/usdt"
wait_tx() { # waits for a tx hash to land and fails on a non-zero code
  local h=$1; for _ in $(seq 1 40); do
    out=$($I q tx "$h" --node tcp://127.0.0.1:26657 -o json 2>/dev/null) && { code=$(echo "$out" | python3 -c "import json,sys;print(json.load(sys.stdin)[\"code\"])"); [ "$code" = 0 ] || { echo "tx $h failed: $(echo "$out" | python3 -c "import json,sys;print(json.load(sys.stdin)[\"raw_log\"])")"; exit 1; }; return; }
    sleep 0.5; done; echo "tx $h not found"; exit 1; }
send() { local r; r=$("$@" $TX); h=$(echo "$r" | python3 -c "import json,sys;d=json.load(sys.stdin);assert d[\"code\"]==0,d[\"raw_log\"];print(d[\"txhash\"])"); wait_tx "$h"; echo "ok $h"; }

if ! $I q tokenfactory denoms-from-creator "$ADMIN" --node tcp://127.0.0.1:26657 -o json | grep -q "$DENOM"; then
  send $I tx tokenfactory create-denom usdt "Tether USD (lab)" USDT 6 --from admin
fi
$I q bank balances "$ADMIN" --node tcp://127.0.0.1:26657 -o json | grep -q "$DENOM" || send $I tx tokenfactory mint "1000000000000000${DENOM}" "$ADMIN" --from admin
# Fund t1..t10 (imported by bootstrap.sh) with 10M USDT each.
ADDRS=""
for i in $(seq 1 10); do ADDRS="$ADDRS $($I keys show t$i -a --keyring-backend test --home $LAB/cli)"; done
send $I tx bank multi-send admin $ADDRS "10000000000000${DENOM}"
send $I tx exchange instant-spot-market-launch INJ/USDT inj "$DENOM" \
  --min-price-tick-size=0.001 --min-quantity-tick-size=0.001 --min-notional=1 \
  --base-decimals=18 --quote-decimals=6 --from admin
curl -s "127.0.0.1:10337/injective/exchange/v2/spot/markets" | python3 -c "
import json,sys
for m in json.load(sys.stdin)[\"markets\"]: print(m[\"ticker\"],m[\"market_id\"],m[\"status\"],m[\"min_price_tick_size\"],m[\"quote_denom\"])"

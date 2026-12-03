#!/usr/bin/env bash
# Stops the node, wipes chain data and restarts from genesis. The market must then be set up again.
set -euo pipefail
LAB="${LAB:-$HOME/injlab}"
H="$LAB/net/chain-stresser-deploy/validators/0"
systemctl --user stop injlab-node 2>/dev/null || true
systemctl --user reset-failed injlab-node 2>/dev/null || true
find "$H/data" -mindepth 1 -maxdepth 1 ! -name priv_validator_state.json -exec rm -rf {} +
echo '{"height":"0","round":0,"step":0}' > "$H/data/priv_validator_state.json"
: > "$LAB/node.log"
systemd-run --user --unit=injlab-node -p "Environment=LD_LIBRARY_PATH=$LAB/bin" \
  -p "StandardOutput=append:$LAB/node.log" -p "StandardError=append:$LAB/node.log" \
  "$LAB/bin/injectived" start --home "$H" --chainstream.server 127.0.0.1:19999 >/dev/null
height() { curl -s 127.0.0.1:26657/status | python3 -c 'import json,sys;print(json.load(sys.stdin)["result"]["sync_info"]["latest_block_height"])' 2>/dev/null || echo 0; }
for _ in $(seq 1 90); do
  h=$(height); [ "${h:-0}" -ge 3 ] && { echo "chain up at height $h"; exit 0; }; sleep 1
done
echo "chain did not start"; tail -5 "$LAB/node.log"; exit 1

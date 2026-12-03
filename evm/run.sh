#!/bin/bash
# Runs evmprobe against a fresh geth --dev and the lab's Injective EVM: the single probes once, then
# 3 trials x 3 nonce strategies, each geth run on a fresh node. Needs the lab from devnet/bootstrap.sh.
# usage: LAB=~/injlab ./evm/run.sh
set -euo pipefail
cd "$(dirname "$0")"
LAB="${LAB:-$HOME/injlab}"
ACCOUNTS="$LAB/net/chain-stresser-deploy/instances/0/accounts.json"
I="$LAB/bin/injectived"; export LD_LIBRARY_PATH="$LAB/bin"
CLI="--keyring-backend test --home $LAB/cli"
GETH=ethereum/client-go:v1.17.11
N=7   # lab account t7, not used by the quoting runs

K=$(python3 -c "import json,base64,sys;print(base64.b64decode(json.load(open(sys.argv[1]))[int(sys.argv[2])]).hex())" "$ACCOUNTS" $N)
ADDR=0x$($I debug addr "$($I keys show t$N -a $CLI)" | sed -n 's/^Address (hex): //p')
ADMIN=$($I keys show admin -a $CLI)
COSMOS="$I tx bank send t$N $ADMIN 1inj $CLI --chain-id stressinj-1337 --node tcp://127.0.0.1:26657 --gas-prices 160000000inj --gas 200000 -y -o json"

docker run --rm -v "$PWD":/w -w /w golang:1.27.4 bash -c "CGO_ENABLED=0 go build -o evmprobe ."

rpc() { curl -s -X POST -H "content-type: application/json" --data "$1" 127.0.0.1:18545; }
fresh_geth() {
  docker rm -f evmprobe-geth >/dev/null 2>&1 || true
  docker run -d --name evmprobe-geth --network host $GETH --dev --dev.period 1 \
    --http --http.addr 127.0.0.1 --http.port 18545 --http.api eth,net,web3 --port 30399 \
    --authrpc.port 18551 --txpool.pricelimit 20000000000 >/dev/null
  sleep 4
  dev=$(rpc '{"jsonrpc":"2.0","id":1,"method":"eth_accounts","params":[]}' | python3 -c 'import json,sys;print(json.load(sys.stdin)["result"][0])')
  rpc "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"eth_sendTransaction\",\"params\":[{\"from\":\"$dev\",\"to\":\"$ADDR\",\"value\":\"0x3635C9ADC5DEA00000\",\"gasPrice\":\"0x4A817C800\"}]}" >/dev/null
  sleep 3
}
geth_probe() { ./evmprobe -node geth-1.17.11-dev -rpc http://127.0.0.1:18545 -min-gas-price 20000000000 -key "$K" "$@"; }
inj_probe() { ./evmprobe -node injective-v1.21.0 -key "$K" "$@"; }

mkdir -p results
fresh_geth
{ geth_probe -strategies "" ; inj_probe -strategies "" -cosmos-send "$COSMOS"; } > results/single.jsonl
: > results/pipelined.jsonl
for t in 1 2 3; do
  for s in pending local local-rollback; do
    fresh_geth
    geth_probe -basic=false -strategies $s -trial $t >> results/pipelined.jsonl
    inj_probe -basic=false -strategies $s -trial $t >> results/pipelined.jsonl
  done
done
docker rm -f evmprobe-geth >/dev/null

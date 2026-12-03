#!/usr/bin/env bash
# Builds a single-validator Injective devnet with mainnet trading parameters, from nothing.
#
#   LAB=~/injlab ./devnet/bootstrap.sh
#
# Needs: docker, git, curl, python3, systemd user services. Everything listens on 127.0.0.1:
# RPC 26657, gRPC 9900, REST 10337, Chain Stream 19999, Prometheus 26660.
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
LAB="${LAB:-$HOME/injlab}"
RELEASE="v1.21.0-1794954936"
RELEASE_SHA256="7237666d823cdf53800d5e553c8a901878b34d7ee71fe3c8e6fe27e74c7eef66"
STRESSER_COMMIT="5dbbac22663ced2f4a99ceed63440de1cc25fd34"
GO_IMAGE="golang:1.27.4"
mkdir -p "$LAB/bin"
export LD_LIBRARY_PATH="$LAB/bin"
I="$LAB/bin/injectived"

echo "== injectived $RELEASE"
if [ ! -x "$I" ]; then
  curl -fsSL -o "$LAB/injectived.zip" \
    "https://github.com/InjectiveFoundation/injective-core/releases/download/$RELEASE/linux-amd64.zip"
  echo "$RELEASE_SHA256  $LAB/injectived.zip" | sha256sum -c -
  python3 - "$LAB" <<'PY'
import os, sys, zipfile
lab = sys.argv[1]
z = zipfile.ZipFile(f"{lab}/injectived.zip")
for info in z.infolist():
    name = os.path.basename(info.filename)
    if name in ("injectived", "libwasmvm.x86_64.so"):
        open(f"{lab}/bin/{name}", "wb").write(z.read(info))
        os.chmod(f"{lab}/bin/{name}", 0o755)
PY
fi
"$I" version

echo "== chain-stresser $STRESSER_COMMIT"
if [ ! -x "$LAB/chain-stresser/chain-stresser" ]; then
  rm -rf "$LAB/chain-stresser"
  git clone -q https://github.com/InjectiveLabs/chain-stresser "$LAB/chain-stresser"
  git -C "$LAB/chain-stresser" checkout -q "$STRESSER_COMMIT"
  docker run --rm -v "$LAB/chain-stresser:/src" -v injgomod:/go/pkg/mod -v injgocache:/root/.cache/go-build \
    -w /src -e CGO_ENABLED=1 "$GO_IMAGE" go build -o /src/chain-stresser ./cmd/chain-stresser
fi

echo "== genesis: 1 validator, 50 funded accounts"
systemctl --user stop injlab-node 2>/dev/null || true
rm -rf "$LAB/net"
"$LAB/chain-stresser/chain-stresser" generate --native --prod --validators 1 --sentries 0 \
  --instances 1 --accounts-num 50 --out "$LAB/net" >/dev/null
H="$LAB/net/chain-stresser-deploy/validators/0"
ACC="$LAB/net/chain-stresser-deploy/instances/0/accounts.json"

echo "== node config"
sed -i 's/0\.0\.0\.0:/127.0.0.1:/g' "$H/config/app.toml" "$H/config/config.toml"
sed -i 's/^pruning = .*/pruning = "custom"/; s/^pruning-keep-recent = .*/pruning-keep-recent = "20000"/;
        s/^pruning-interval = .*/pruning-interval = "100"/; s/^minimum-gas-prices = .*/minimum-gas-prices = "160000000inj"/' \
  "$H/config/app.toml"

echo "== keys: admin = account 0, t1..t10 = accounts 1..10"
rm -rf "$LAB/cli"
key() { python3 -c "import json,base64,sys;print(base64.b64decode(json.load(open(sys.argv[1]))[int(sys.argv[2])]).hex())" "$ACC" "$1"; }
import_key() { echo "$2" | "$I" keys unsafe-import-eth-key "$1" "$2" --keyring-backend test --home "$LAB/cli" >/dev/null; }
import_key admin "$(key 0)"
for i in $(seq 1 10); do import_key "t$i" "$(key "$i")"; done
ADMIN=$("$I" keys show admin -a --keyring-backend test --home "$LAB/cli")

echo "== genesis patch"
rm -rf "$LAB/default-home"
"$I" init default --chain-id stressinj-1337 --home "$LAB/default-home" >/dev/null 2>&1
python3 "$HERE/patch-genesis.py" "$H/config/genesis.json" "$LAB/default-home/config/genesis.json" \
  "$HERE/mainnet-params" "factory/$ADMIN/usdt"

LAB="$LAB" "$HERE/reset-chain.sh"
LAB="$LAB" "$HERE/setup-market.sh"

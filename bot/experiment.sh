#!/usr/bin/env bash
# experiment.sh LABEL CLIENT ACCOUNT [quotebench flags...]
#   CLIENT is v1.64.0 or pr390; ACCOUNT is 1..10.
# Runs one quotebench run in the Go image (host networking), with the node sampler alongside.
# Writes runs/LABEL.jsonl (tx and block events) and runs/LABEL.samples.jsonl (mempool, height).
set -euo pipefail
cd "$(dirname "$0")"
. ./lab.sh
label=$1; client=$2; account=$3; shift 3
mkdir -p runs
python3 sample.py "runs/$label.samples.jsonl" & sampler=$!
QB_KEY=$(key "$account") docker run --rm --network host -e QB_KEY \
  -v "$LAB/bin:/injbin:ro" -e LD_LIBRARY_PATH=/injbin -v "$PWD:/b" -w /b golang:1.27.4 \
  "./bin/quotebench-$client" -market "$(market)" -label "$label" "$@" || true
kill $sampler; wait $sampler 2>/dev/null || true

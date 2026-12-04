#!/usr/bin/env bash
# pool.sh LABEL CLIENT KEYS [quotebench flags...]
#   One trading account (t1) quotes through KEYS authz grantee keys (lab accounts 20, 21, ...).
#   CLIENT is v1.64.0 or pr390. Writes runs/LABEL.jsonl and runs/LABEL.samples.jsonl.
set -euo pipefail
cd "$(dirname "$0")"
. ./lab.sh
label=$1; client=$2; n=$3; shift 3
grantees=""
for i in $(seq 20 $((20 + n - 1))); do grantees="$grantees${grantees:+,}$(key "$i")"; done
mkdir -p runs
python3 sample.py "runs/$label.samples.jsonl" & sampler=$!
QB_KEY=$(key 1) QB_GRANTEE_KEYS=$grantees docker run --rm --network host -e QB_KEY -e QB_GRANTEE_KEYS \
  -v "$LAB/bin:/injbin:ro" -e LD_LIBRARY_PATH=/injbin -v "$PWD:/b" -w /b golang:1.27.4 \
  ./bin/quotebench-$client -market "$(market)" -label "$label" "$@" || true
kill $sampler; wait $sampler 2>/dev/null || true

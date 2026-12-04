#!/usr/bin/env bash
# The pool comparison: one trading account, three ways to send its quote updates.
#   pipeline-v1.64.0  one key, next tx as soon as CheckTx accepts the previous one, sdk-go as released
#   pipeline-pr390    the same with InjectiveLabs/sdk-go#390
#   pool-v1.64.0      N authz grantee keys, each waits for its block, sdk-go as released
# Each 30 s run injects two txs signed below the minimum gas price, at 10 s and 20 s.
set -uo pipefail
cd "$(dirname "$0")"
F="-duration 30s -faults underpriced@10s,underpriced@20s"
for trial in 1 2 3; do
  for rate in 20 40; do
    ./experiment.sh "cmp-pipeline-v1.64.0-r$rate-t$trial" v1.64.0 9  -mode pipeline -gas 4300000 -rate "$rate" -seed "$trial" $F
    ./experiment.sh "cmp-pipeline-pr390-r$rate-t$trial"   pr390   10 -mode pipeline -gas 4300000 -rate "$rate" -seed "$trial" $F
  done
  for keys in 4 8 16 24; do
    ./pool.sh "cmp-pool-v1.64.0-k$keys-r40-t$trial" v1.64.0 "$keys" -mode wait -gas 4500000 -rate 40 -seed "$trial" $F
  done
  ./pool.sh "cmp-pool-v1.64.0-k16-r20-t$trial" v1.64.0 16 -mode wait -gas 4500000 -rate 20 -seed "$trial" $F
done
touch runs/POOL_BATCH_DONE

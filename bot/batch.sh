#!/usr/bin/env bash
# The study's runs. Each client uses its own account, so their sequences never interact.
#   pipeline: next tx as soon as CheckTx accepts the previous one (how a market maker quotes)
#   wait:     next tx only after the previous one is in a block (the safe, slow baseline)
# Each 30 s run injects two txs signed below the minimum gas price, at 10 s and 20 s.
set -uo pipefail
cd "$(dirname "$0")"
F="-gas 4300000 -duration 30s -faults underpriced@10s,underpriced@20s"
for trial in 1 2 3; do
  for rate in 10 20 40; do
    ./experiment.sh "pipeline-v1.64.0-r$rate-t$trial" v1.64.0 9  -mode pipeline -rate "$rate" -seed "$trial" $F
    ./experiment.sh "pipeline-pr390-r$rate-t$trial"   pr390   10 -mode pipeline -rate "$rate" -seed "$trial" $F
  done
done
for client in v1.64.0 pr390; do
  acct=9; [ "$client" = pr390 ] && acct=10
  ./experiment.sh "wait-$client-r10-t1" "$client" "$acct" -mode wait -rate 10 -seed 1 $F
done
touch runs/BATCH_DONE

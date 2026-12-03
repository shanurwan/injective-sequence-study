# One rejected tx, then a pile-up

A market-making key that sends quote updates to Injective through `sdk-go` without waiting for blocks
loses a burst of updates after any CheckTx rejection. This repo measures that on a local `injectived`
v1.21.0 chain with mainnet exchange and fee parameters, and compares `sdk-go` v1.64.0 with the fix in
[InjectiveLabs/sdk-go#390](https://github.com/InjectiveLabs/sdk-go/pull/390).

**Replay of every run:** https://shanurwan.github.io/injective-sequence-study/

## Results

Each run sends one `MsgBatchUpdateOrders` (cancel all, 3 orders per side) per update for 30 s, sending
the next as soon as CheckTx accepts the previous one. At 10 s and 20 s one update is signed below the
minimum gas price, so 2 losses per run are expected. Updates lost per run, 3 runs each:

| Rate | sdk-go v1.64.0 | v1.64.0 + #390 |
|---|---|---|
| 10/s | 3, 5, 3 | 2, 2, 2 |
| 20/s | 8, 10, 9 | 2, 2, 2 |
| 40/s | 27, 34, 41 | 2, 2, 2 |

- Of the 122 extra losses with v1.64.0, 121 are `account sequence mismatch, expected N, got M` with M
  below N, and 1 is an RPC connection reset. With #390 the only losses are the 18 injected txs.
- At 40/s each rejection cost v1.64.0 11 to 18 more updates. That is about the quote rate times the
  wait until the block holding the key's pending txs commits (blocks every 514 ms here).
- Waiting for each block (`SyncBroadcastMsg`) avoids the burst with both clients, but caps the key at
  2.07 updates/s. Even then, v1.64.0 needed a retry for the update after each rejection.
- CheckTx latency and how long the book went without a fresh ladder showed no consistent difference
  between the two clients.

## Why it happens

1. The rejected tx never enters the mempool, so its sequence is still free. Injective's node reports
   the rejection as an error from `broadcast_tx_sync`
   (`broadcast error on transaction validation: ... insufficient fee`), not as a response code.
2. v1.64.0 has already moved its local sequence forward and never moves it back, so the next update
   is signed one ahead and the node answers `expected N`.
3. The retry resyncs from an account query. That returns the committed sequence, which is behind
   while the key's own txs wait in the mempool, so the retry fails too.
4. Every update fails the same way until the block holding the pending txs commits.

#390 rolls the sequence back when CheckTx rejects a tx, and resyncs to the node's `expected N`, which
counts the mempool, when a mismatch does happen.

## Setup

- One validator, all traffic on localhost (Intel i7-1265U, 12 threads), `timeout_commit` 500 ms.
- Genesis from [chain-stresser](https://github.com/InjectiveLabs/chain-stresser) 5dbbac2, patched to
  start on v1.21.0: it carries state for modules v1.21 removed (xwasm, chainlink, feemarket) and lacks
  fields v1.21 requires. See `devnet/patch-genesis.py`.
- Exchange and txfees params copied from mainnet on 3 December 2026 (`devnet/mainnet-params/`),
  fixed gas on, minimum gas price 160000000inj. Params that name mainnet contracts are reset to defaults.
- INJ/USDT spot market with mainnet tick sizes and min notional; the quote token is a 6-decimal
  tokenfactory USDT.
- The bot (`bot/main.go`) uses `ChainClientV2`, simulation off, fixed 4.3M gas (a full requote costs
  4.15M under fixed gas), and watches Chain Stream to see when each ladder is booked.
- Clients: `sdk-go` v1.64.0 as released, and v1.64.0 with the two commits of #390
  (`bot/patches/sdk-go-pr390.patch`). Each signs with its own account.

## Reproduce

Needs Linux with docker, git, curl, python3 and systemd user services.

```sh
LAB=~/injlab ./devnet/bootstrap.sh   # injectived v1.21.0 + mainnet params + market, about 1 minute
./bot/build.sh                       # both clients
LAB=~/injlab ./bot/batch.sh          # 20 runs, about 15 minutes
cd bot && python3 export.py ../results/study.json \
  $(ls runs | grep -E '[0-9]\.jsonl$' | sed 's/\.jsonl$//')   # needs the chain still up
cd .. && python3 docs/build.py       # the replay page
```

`results/raw/` holds every event the bot and the node sampler recorded; `results/study.json` is the
export the page and the tables above come from.

## Limits

Single validator, no network latency, no competing traffic, SYNC broadcasts only. On a busier chain the
wait for the commit is longer, so the burst would be too, but that is not measured here.

## License

Apache-2.0

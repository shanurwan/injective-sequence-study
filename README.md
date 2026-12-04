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
LAB=~/injlab ./bot/pool-batch.sh     # one key vs a pool of keys, 27 runs, about 20 minutes
cd bot && python3 order.py ../results/pool.json \
  $(ls runs | grep -E '^cmp-.*[0-9]\.jsonl$' | sed 's/\.jsonl$//')   # needs the chain still up
```

`results/raw/` holds every event the bot and the node sampler recorded; `results/study.json` is the
export the page and the tables above come from.

## On mainnet: how market makers quote today

`mainnet/scan.py` read every order message in 600 mainnet blocks (194,450,413 to 194,451,012, about
6 minutes on 4 December 2026) from the public LCD; `mainnet/summary.json` has the counts, without addresses.

- 3,054 order txs out of 9,513 txs. 98.5% of the 2,111 batch updates came through authz keys.
- 380 accounts placed or cancelled orders, through 449 keys. Five spread their orders over several keys
  (29, 17, 12, 11 and 5); the 29-key one sent at most 64 txs from any one key. The busiest single key sent
  764 txs (2.1/s), with 2 or more in the same block in 263 of the 600 blocks: the pipelined case above.
- 2 batch updates (cancel 2 and place 2 post-only derivative orders, through authz) asked for 936,600 gas
  and needed 1,171,558: `out of gas in location: fixed-gas batch create derivative limit order`. They
  passed CheckTx, used their sequence and paid their fee in the block, and placed no orders. Under fixed gas
  the cost is set almost entirely by what the message contains, so a shortfall could be refused at CheckTx
  instead.
- The median batch update asked for 2.05M gas and used 1.52M. Order txs asked for 12M gas per block on
  average, against the 150M block limit.

## More keys do not make one market faster

The makers above that use many keys give each market its own key. `mainnet/markets.py` read the 172
blocks in which one of them sent batch updates from two or more keys (from Injective's public explorer
API) and checked which markets each key touched (`mainnet/markets.json`, counts only):

- The 29-key account quoted 29 markets, one key each. The 17-key one quoted 32 markets, up to 3 per
  key. In every case each market was quoted by exactly one key.
- In none of those blocks did two keys of one account update the same market.

The lab shows why. `bot/pool.go` sends one market's updates for one account (t1) through N authz
grantee keys, each with its own client: a key takes the next update, sends it as a `MsgExec`, and waits
for its block before taking another. `bot/pool-batch.sh` compares that, on `sdk-go` v1.64.0 as
released, with one key sending every update (next update as soon as CheckTx accepts the previous one).
30 s per run, 2 updates signed below the minimum gas price, 3 runs each. `bot/order.py` reads where
every update executed, from the chain (`results/pool.json`, raw events in `results/pool/`):

| How one account quotes one market | Target | Updates executed per s | Lost, apart from the 2 injected | Blocks ending on an older ladder |
|---|---|---|---|---|
| 1 key, v1.64.0 | 20/s | 19.6 to 19.9 | 10, 3, 8 | 0 of 59 (each run) |
| 1 key, v1.64.0 + #390 | 20/s | 19.9 to 20.0 | 0, 0, 0 | 0 of 59 to 60 |
| 16 keys, v1.64.0 | 20/s | 19.6 to 19.7 | 0, 0, 0 | 49 to 55 of 57 to 59 |
| 1 key, v1.64.0 | 40/s | 39.3 to 39.8 | 3, 21, 12 | 0 of 55 to 59 |
| 1 key, v1.64.0 + #390 | 40/s | 40.0 | 0, 0, 0 | 0 of 58 to 59 |
| 4 keys, v1.64.0 | 40/s | 7.5 to 7.8 | 0, 0, 0 | 44 to 49 of 58 to 59 |
| 8 keys, v1.64.0 | 40/s | 15.3 to 15.5 | 0, 0, 0 | 50 to 54 of 58 to 59 |
| 16 keys, v1.64.0 | 40/s | 30.3 to 30.8 | 0, 0, 0 | 50 to 56 of 57 to 58 |
| 24 keys, v1.64.0 | 40/s | 39.2 to 39.6 | 0, 0, 0 | 50 to 55 of 57 to 58 |

- A key that waits for its block sends about 1.9 updates/s, so keeping up with 40/s took 24 keys. None
  lost an update beyond the injected ones.
- But txs from different keys execute in the order the block puts them in, not the order they were
  sent. Injective matches at the end of the block, so the ladder the market sees is the one from the
  account's last update in the block. With several keys, that was an older update than one already
  executed in 75% to 97% of blocks. When the keys kept up with the rate (24 keys at 40/s, 16 at 20/s),
  that ladder was a median 226 to 299 ms older than the newest one, and up to about 0.5 s
  (first run of each).
- One key keeps its updates in order through its sequence. With v1.64.0 it loses a run of updates after
  each rejection; with #390 it quoted 40 updates/s, lost only the 2 injected txs, and never left an older
  ladder resting.

So a market's quote rate depends on how one key handles its sequence, which is what #390 changes.

## The EVM side: geth and Injective compared

Injective also takes Ethereum txs on JSON-RPC, and the same question applies there. `evm/` asks it with
go-ethereum v1.17.11's `ethclient`, against a stock geth 1.17.11 `--dev` node (1 s blocks, minimum gas
price 20 gwei) and against the lab chain's EVM endpoint. Plain transfers, signed with lab account t7.

| | geth 1.17.11 | Injective v1.21.0 |
|---|---|---|
| Pending nonce counts txs still in the mempool | yes | yes |
| Underpriced tx rejected, nonce free for the next tx | yes | yes |
| Tx one nonce ahead | queued, runs once the gap is filled | refused: `invalid nonce` (code 3) |
| Cosmos and EVM txs from one key | n/a | share one sequence; a Cosmos tx moves the EVM nonce |

Then 300 txs at 20/s with 2 underpriced, sending each as soon as the node accepts the previous one.
Txs lost per run, 3 runs each, every geth run on a fresh node:

| Nonce strategy | geth 1.17.11 | Injective v1.21.0 |
|---|---|---|
| Ask the node for the pending nonce before each tx (go-ethereum's default) | 2, 2, 2 | 7, 6, 4 |
| Count locally, never step back, resync on a nonce error | 200, 200, 200 | 4, 4, 4 |
| Count locally, step back when the node rejects the tx (the #390 rule) | 2, 2, 2 | 2, 2, 2 |

- On geth, a client that does not step back loses every tx after the first rejection, and no call returns
  an error: geth accepts each tx into its queue, waiting for a nonce that never comes. It is the EVM form
  of the case #390 fixes.
- Injective refuses the gap, so the client hears about it and recovers in a couple of txs.
- On Injective the pending nonce sometimes misses a tx the node accepted a moment earlier, so asking for
  it before every tx resends a nonce already in use (`tx already in mempool` here, because the probe's
  txs at one nonce are identical). geth's never did in these runs.
- A key that quotes through the exchange module and also sends EVM txs has one sequence for both, so
  each client needs to know about the other's txs.

`evm/results/` holds the output of `LAB=~/injlab ./evm/run.sh` (about 10 minutes). An earlier batch with the same
probe gave the same geth numbers and, on Injective, 8, 4, 4 and 26, 4, 4 for the first two strategies.

## Limits

Single validator, no network latency, no competing traffic, SYNC broadcasts only. The EVM runs use plain
transfers and a single geth `--dev` node, not a geth network. With one validator, the same node proposes
every block; on mainnet the order of txs inside a block depends on the proposer, which is not measured. On a busier chain the
wait for the commit is longer, so the burst would be too, but that is not measured here.

## License

Apache-2.0

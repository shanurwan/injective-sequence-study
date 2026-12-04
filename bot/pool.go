package main

// Pool mode: one trading account quotes through several authz grantee keys, the
// way market makers on mainnet spread their flow. Each key has its own client
// and its own sequence, and holds at most one tx at a time: it sends one
// MsgExec(MsgBatchUpdateOrders) and waits for its block before taking the next
// update. A rejected tx then costs one update, never a run of them, and the
// account's update rate grows with the number of keys.

import (
	"context"
	"fmt"
	"math/rand"
	"strings"
	"sync"
	"time"

	rpchttp "github.com/cometbft/cometbft/rpc/client/http"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authztypes "github.com/cosmos/cosmos-sdk/x/authz"
	ethcommon "github.com/ethereum/go-ethereum/common"
	"github.com/shopspring/decimal"

	exchangev2types "github.com/InjectiveLabs/sdk-go/chain/exchange/types/v2"
	chainclient "github.com/InjectiveLabs/sdk-go/client/chain"
	"github.com/InjectiveLabs/sdk-go/client/common"
)

const batchUpdateMsgType = "/injective.exchange.v2.MsgBatchUpdateOrders"

// poolKey is one grantee key with its own client.
type poolKey struct {
	idx     int // 1-based, as recorded
	addr    sdk.AccAddress
	client  chainclient.ChainClientV2
	gasCost int64
}

// newClient builds a ChainClientV2 that signs with privKeyHex.
func newClient(network common.Network, cfg config, privKeyHex string) (chainclient.ChainClientV2, sdk.AccAddress, error) {
	tmClient, err := rpchttp.New(network.TmEndpoint)
	if err != nil {
		return nil, nil, err
	}
	addr, kb, err := chainclient.InitCosmosKeyring("", "injectived", "memory", "", "", privKeyHex, false)
	if err != nil {
		return nil, nil, err
	}
	clientCtx, err := chainclient.NewClientContext(network.ChainId, addr.String(), kb)
	if err != nil {
		return nil, nil, err
	}
	clientCtx = clientCtx.WithNodeURI(network.TmEndpoint).WithClient(tmClient).WithSimulation(cfg.simulate)
	gasPrices := fmt.Sprintf("%dinj", cfg.gasPrice)
	txf := chainclient.NewTxFactory(clientCtx).WithGas(cfg.gas).WithGasPrices(gasPrices)
	client, err := chainclient.NewChainClientV2(clientCtx, network,
		common.OptionGasPrices(gasPrices), common.OptionTxFactory(&txf))
	if err != nil {
		return nil, nil, err
	}
	return client, addr, nil
}

// grantAll gives every grantee a generic grant for MsgBatchUpdateOrders, in one tx from the granter.
func grantAll(ctx context.Context, granter chainclient.ChainClientV2, granterAddr string, keys []*poolKey) error {
	expire := time.Now().Add(24 * time.Hour)
	msgs := make([]sdk.Msg, 0, len(keys))
	for _, k := range keys {
		msgs = append(msgs, granter.BuildGenericAuthz(granterAddr, k.addr.String(), batchUpdateMsgType, expire))
	}
	poll := 100 * time.Millisecond
	res, err := granter.SyncBroadcastMsg(ctx, &poll, 100, msgs...)
	if err != nil {
		return fmt.Errorf("grant: %w", err)
	}
	if res.TxResponse.Code != 0 {
		return fmt.Errorf("grant: code %d: %s", res.TxResponse.Code, res.TxResponse.RawLog)
	}
	return nil
}

// runPool replaces quote() when -grantee-keys is set.
func runPool(ctx context.Context, cfg config, network common.Network, granter chainclient.ChainClientV2,
	sender string, subHash ethcommon.Hash, rec *recorder) error {
	var keys []*poolKey
	for i, hexKey := range cfg.granteeKeys {
		client, addr, err := newClient(network, cfg, hexKey)
		if err != nil {
			return fmt.Errorf("grantee %d: %w", i+1, err)
		}
		defer client.Close()
		keys = append(keys, &poolKey{idx: i + 1, addr: addr, client: client})
	}
	if err := grantAll(ctx, granter, sender, keys); err != nil {
		return err
	}
	addrs := make([]string, len(keys))
	for i, k := range keys {
		addrs[i] = k.addr.String()
	}
	rec.write(event{Kind: "pool", Meta: map[string]any{"keys": len(keys), "grantees": strings.Join(addrs, ",")}})

	free := make(chan *poolKey, len(keys))
	for _, k := range keys {
		free <- k
	}

	rng := rand.New(rand.NewSource(cfg.seed))
	mid := decimal.RequireFromString("25.000")
	tick := decimal.RequireFromString("0.001")

	interval := time.Duration(float64(time.Second) / cfg.rate)
	start := time.Now()
	end := start.Add(cfg.duration)
	pending := append([]fault(nil), cfg.faults...)
	var wg sync.WaitGroup
	defer wg.Wait()

	for update := 0; ; update++ {
		sched := start.Add(time.Duration(update) * interval)
		if sched.After(end) || time.Now().After(end) || ctx.Err() != nil {
			return nil
		}
		if wait := time.Until(sched); wait > 0 {
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(wait):
			}
		}
		// The next free key takes the update. When every key is busy the update waits:
		// the price it quotes is taken when a key frees up, as a maker would do.
		var k *poolKey
		select {
		case <-ctx.Done():
			return nil
		case k = <-free:
		}
		if time.Now().After(end) {
			return nil
		}

		mid = mid.Add(tick.Mul(decimal.NewFromInt(int64(rng.Intn(21) - 10)))).Round(3)
		faultKind := ""
		if len(pending) > 0 && time.Since(start) >= pending[0].at {
			faultKind = pending[0].kind
			pending = pending[1:]
		}
		batch := buildBatch(granter, cfg, sender, subHash, mid, update)
		exec := authztypes.NewMsgExec(k.addr, []sdk.Msg{batch})

		wg.Add(1)
		go func(k *poolKey, update int, faultKind string, sched time.Time) {
			defer wg.Done()
			defer func() { free <- k }()
			if faultKind == "underpriced" {
				k.client.SetGasPrice(cfg.gasPrice / 2)
				defer k.client.SetGasPrice(cfg.gasPrice)
			}
			_, seq := k.client.GetAccNonce()
			e := event{Kind: "tx", Update: update, Fault: faultKind, Seq: seq, Key: k.idx,
				TSched: sched.UnixNano(), TSend: time.Now().UnixNano()}
			poll := 50 * time.Millisecond
			res, err := k.client.SyncBroadcastMsg(ctx, &poll, 200, &exec)
			e.TAck = time.Now().UnixNano()
			fillResult(&e, res, err)
			rec.write(e)
		}(k, update, faultKind, sched)
	}
}

// buildBatch is one requote: cancel the account's orders in the market and place a fresh ladder.
func buildBatch(client chainclient.ChainClientV2, cfg config, sender string, subHash ethcommon.Hash,
	mid decimal.Decimal, update int) *exchangev2types.MsgBatchUpdateOrders {
	step := decimal.RequireFromString("0.010")
	qty := decimal.RequireFromString("1.000")
	msg := &exchangev2types.MsgBatchUpdateOrders{
		Sender:                   sender,
		SubaccountId:             subHash.Hex(),
		SpotMarketIdsToCancelAll: []string{cfg.marketID},
	}
	for i := 1; i <= cfg.ordersPerSide; i++ {
		off := step.Mul(decimal.NewFromInt(int64(i)))
		for _, side := range []struct {
			t     exchangev2types.OrderType
			price decimal.Decimal
			tag   string
		}{
			{exchangev2types.OrderType_BUY, mid.Sub(off), "b"},
			{exchangev2types.OrderType_SELL, mid.Add(off), "s"},
		} {
			msg.SpotOrdersToCreate = append(msg.SpotOrdersToCreate, client.CreateSpotOrderV2(
				subHash,
				&chainclient.SpotOrderData{
					OrderType:    int32(side.t),
					Quantity:     qty,
					Price:        side.price,
					FeeRecipient: sender,
					MarketId:     cfg.marketID,
					Cid:          cid(cfg.label, update, side.tag, i),
				}))
		}
	}
	return msg
}

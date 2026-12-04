// Command quotebench sends quote updates from one trading key to an Injective
// node through sdk-go's ChainClientV2 and records what happens to each one:
// when it was sent, when the node answered (CheckTx), with which code and
// sequence, and when its orders became visible on Chain Stream.
//
// Each update is one MsgBatchUpdateOrders that cancels the key's resting spot
// orders and places a fresh ladder around a moving mid price, the way a market
// maker requotes.
package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math/rand"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	rpchttp "github.com/cometbft/cometbft/rpc/client/http"
	txtypes "github.com/cosmos/cosmos-sdk/types/tx"
	ethcommon "github.com/ethereum/go-ethereum/common"
	"github.com/shopspring/decimal"

	exchangev2types "github.com/InjectiveLabs/sdk-go/chain/exchange/types/v2"
	chainstreamv2 "github.com/InjectiveLabs/sdk-go/chain/stream/types/v2"
	chainclient "github.com/InjectiveLabs/sdk-go/client/chain"
	"github.com/InjectiveLabs/sdk-go/client/common"
)

type config struct {
	label         string
	mode          string // "wait": SyncBroadcastMsg, one update per block round trip; "pipeline": SYNC broadcast, next update after CheckTx
	simulate      bool
	rate          float64
	duration      time.Duration
	gas           uint64
	gasPrice      int64
	ordersPerSide int
	marketID      string
	chainID       string
	privKeyHex    string
	out           string
	faults        []fault
	seed          int64
	granteeKeys   []string // pool mode: hex keys of authz grantees that send for the trading account
}

// fault is something injected at a point in the run.
type fault struct {
	at   time.Duration
	kind string // "underpriced": one update is signed with a gas price below the node minimum, so CheckTx rejects it
}

type event struct {
	Kind string `json:"kind"`

	// tx events
	Update    int    `json:"update,omitempty"`
	Fault     string `json:"fault,omitempty"`
	Seq       uint64 `json:"seq,omitempty"`
	TSched    int64  `json:"t_sched,omitempty"`
	TSend     int64  `json:"t_send,omitempty"`
	TAck      int64  `json:"t_ack,omitempty"`
	Code      uint32 `json:"code"`
	Codespace string `json:"codespace,omitempty"`
	Log       string `json:"log,omitempty"`
	Hash      string `json:"hash,omitempty"`
	Key       int    `json:"key,omitempty"` // pool mode: which grantee key sent it (1-based)
	Err       string `json:"err,omitempty"`
	Height    int64  `json:"height,omitempty"`

	// block events from Chain Stream
	BlockTime int64    `json:"block_time,omitempty"`
	TRecv     int64    `json:"t_recv,omitempty"`
	Booked    []string `json:"booked,omitempty"`

	// run metadata
	Meta map[string]any `json:"meta,omitempty"`
}

type recorder struct {
	mu  sync.Mutex
	enc *json.Encoder
	f   *os.File
}

func newRecorder(path string) (*recorder, error) {
	f, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	return &recorder{enc: json.NewEncoder(f), f: f}, nil
}

func (r *recorder) write(e event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.enc.Encode(e); err != nil {
		log.Printf("record: %v", err)
	}
}

func (r *recorder) close() error { return r.f.Close() }

func parseFaults(s string) ([]fault, error) {
	var out []fault
	if s == "" {
		return out, nil
	}
	for _, part := range strings.Split(s, ",") {
		kind, at, ok := strings.Cut(part, "@")
		if !ok {
			return nil, fmt.Errorf("fault %q: want kind@duration", part)
		}
		d, err := time.ParseDuration(at)
		if err != nil {
			return nil, fmt.Errorf("fault %q: %w", part, err)
		}
		if kind != "underpriced" {
			return nil, fmt.Errorf("fault %q: unknown kind %q", part, kind)
		}
		out = append(out, fault{at: d, kind: kind})
	}
	return out, nil
}

func main() {
	var cfg config
	var faults string
	flag.StringVar(&cfg.label, "label", "run", "name of this run")
	flag.StringVar(&cfg.mode, "mode", "pipeline", "wait | pipeline")
	flag.BoolVar(&cfg.simulate, "simulate", false, "simulate every tx before signing it")
	flag.Float64Var(&cfg.rate, "rate", 5, "target quote updates per second")
	flag.DurationVar(&cfg.duration, "duration", 60*time.Second, "run length")
	flag.Uint64Var(&cfg.gas, "gas", 1_500_000, "gas limit per tx when not simulating")
	flag.Int64Var(&cfg.gasPrice, "gas-price", 160_000_000, "gas price in inj")
	flag.IntVar(&cfg.ordersPerSide, "orders-per-side", 3, "orders on each side of the ladder")
	flag.StringVar(&cfg.marketID, "market", "", "spot market id")
	flag.StringVar(&cfg.chainID, "chain-id", "stressinj-1337", "chain id")
	flag.StringVar(&cfg.privKeyHex, "key", "", "hex private key of the trading account (or QB_KEY)")
	flag.StringVar(&cfg.out, "out", "runs", "output directory")
	flag.StringVar(&faults, "faults", "", "comma-separated faults, e.g. underpriced@20s,underpriced@40s")
	flag.Int64Var(&cfg.seed, "seed", 1, "random seed for the mid price walk")
	flag.Parse()

	if cfg.privKeyHex == "" {
		cfg.privKeyHex = os.Getenv("QB_KEY")
	}
	// Pool mode: comma-separated hex keys of grantees, from the environment so they stay off the command line.
	if g := os.Getenv("QB_GRANTEE_KEYS"); g != "" {
		cfg.granteeKeys = strings.Split(g, ",")
	}
	if cfg.marketID == "" || cfg.privKeyHex == "" {
		log.Fatal("-market and -key (or QB_KEY) are required")
	}
	var err error
	if cfg.faults, err = parseFaults(faults); err != nil {
		log.Fatal(err)
	}
	if err := run(cfg); err != nil {
		log.Fatal(err)
	}
}

func run(cfg config) error {
	if err := os.MkdirAll(cfg.out, 0o755); err != nil {
		return err
	}
	rec, err := newRecorder(filepath.Join(cfg.out, cfg.label+".jsonl"))
	if err != nil {
		return err
	}
	defer rec.close()

	// The client downloads an OFAC list on start; this lab is offline, so use an empty one.
	ofacDir, err := os.MkdirTemp("", "quotebench-ofac")
	if err != nil {
		return err
	}
	defer os.RemoveAll(ofacDir)
	chainclient.OfacListPath = ofacDir
	if err := os.WriteFile(chainclient.GetOfacListPath(), []byte("[]"), 0o600); err != nil {
		return err
	}

	network := common.LoadNetwork("local", "")
	network.ChainId = cfg.chainID
	network.TmEndpoint = "http://127.0.0.1:26657"
	network.ChainGrpcEndpoint = "127.0.0.1:9900"
	network.ChainStreamGrpcEndpoint = "127.0.0.1:19999"

	tmClient, err := rpchttp.New(network.TmEndpoint)
	if err != nil {
		return err
	}
	sender, kb, err := chainclient.InitCosmosKeyring("", "injectived", "memory", "", "", cfg.privKeyHex, false)
	if err != nil {
		return err
	}
	clientCtx, err := chainclient.NewClientContext(network.ChainId, sender.String(), kb)
	if err != nil {
		return err
	}
	clientCtx = clientCtx.WithNodeURI(network.TmEndpoint).WithClient(tmClient).WithSimulation(cfg.simulate)

	gasPrices := fmt.Sprintf("%dinj", cfg.gasPrice)
	txf := chainclient.NewTxFactory(clientCtx).WithGas(cfg.gas).WithGasPrices(gasPrices)
	client, err := chainclient.NewChainClientV2(clientCtx, network,
		common.OptionGasPrices(gasPrices), common.OptionTxFactory(&txf))
	if err != nil {
		return err
	}
	defer client.Close()

	subHash := client.DefaultSubaccount(sender)
	subaccount := subHash.Hex()
	accNum, startSeq := client.GetAccNonce()
	rec.write(event{Kind: "meta", Meta: map[string]any{
		"label": cfg.label, "mode": cfg.mode, "simulate": cfg.simulate, "rate": cfg.rate,
		"duration_s": cfg.duration.Seconds(), "gas": cfg.gas, "gas_price": cfg.gasPrice,
		"orders_per_side": cfg.ordersPerSide, "market": cfg.marketID, "sender": sender.String(),
		"subaccount": subaccount, "acc_num": accNum, "start_seq": startSeq,
		"faults": fmt.Sprint(cfg.faults), "pool_keys": len(cfg.granteeKeys), "t_start": time.Now().UnixNano(),
	}})

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	var wg sync.WaitGroup
	streamCtx, stopStream := context.WithCancel(ctx)
	wg.Add(1)
	go func() {
		defer wg.Done()
		watchStream(streamCtx, client, cfg.marketID, subaccount, rec)
	}()
	time.Sleep(500 * time.Millisecond) // let the stream attach before the first update

	if len(cfg.granteeKeys) > 0 {
		if err := runPool(ctx, cfg, network, client, sender.String(), subHash, rec); err != nil {
			stopStream()
			wg.Wait()
			return err
		}
	} else {
		quote(ctx, cfg, client, sender.String(), subHash, rec)
	}

	// Keep watching a little so the last updates can land.
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
	}
	stopStream()
	wg.Wait()
	return nil
}

// watchStream records, for every block, which of our orders Chain Stream reports as booked.
func watchStream(ctx context.Context, client chainclient.ChainClientV2, marketID, subaccount string, rec *recorder) {
	for ctx.Err() == nil {
		stream, err := client.ChainStreamV2(ctx, chainstreamv2.StreamRequest{
			SpotOrdersFilter: &chainstreamv2.OrdersFilter{MarketIds: []string{marketID}, SubaccountIds: []string{subaccount}},
		})
		if err != nil {
			rec.write(event{Kind: "stream_error", Err: err.Error(), TRecv: time.Now().UnixNano()})
			time.Sleep(time.Second)
			continue
		}
		for {
			res, err := stream.Recv()
			if err != nil {
				if ctx.Err() == nil {
					rec.write(event{Kind: "stream_error", Err: err.Error(), TRecv: time.Now().UnixNano()})
					time.Sleep(time.Second)
				}
				break
			}
			now := time.Now().UnixNano()
			var booked []string
			for _, o := range res.SpotOrders {
				if o.Status == chainstreamv2.OrderUpdateStatus_Booked {
					booked = append(booked, o.Cid)
				}
			}
			rec.write(event{Kind: "block", Height: int64(res.BlockHeight), BlockTime: res.BlockTime, TRecv: now, Booked: booked})
		}
	}
}

func quote(ctx context.Context, cfg config, client chainclient.ChainClientV2, sender string, subHash ethcommon.Hash, rec *recorder) {
	rng := rand.New(rand.NewSource(cfg.seed))
	mid := decimal.RequireFromString("25.000")
	tick := decimal.RequireFromString("0.001")
	step := decimal.RequireFromString("0.010")
	qty := decimal.RequireFromString("1.000")

	interval := time.Duration(float64(time.Second) / cfg.rate)
	start := time.Now()
	end := start.Add(cfg.duration)
	pending := append([]fault(nil), cfg.faults...)

	for update := 0; ; update++ {
		sched := start.Add(time.Duration(update) * interval)
		if sched.After(end) || time.Now().After(end) || ctx.Err() != nil {
			return
		}
		if wait := time.Until(sched); wait > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		}

		// Random walk of the mid, rounded to the tick.
		mid = mid.Add(tick.Mul(decimal.NewFromInt(int64(rng.Intn(21) - 10)))).Round(3)

		faultKind := ""
		if len(pending) > 0 && time.Since(start) >= pending[0].at {
			faultKind = pending[0].kind
			pending = pending[1:]
		}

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

		if faultKind == "underpriced" {
			client.SetGasPrice(cfg.gasPrice / 2)
		}
		_, seq := client.GetAccNonce()
		e := event{Kind: "tx", Update: update, Fault: faultKind, Seq: seq, TSched: sched.UnixNano(), TSend: time.Now().UnixNano()}

		switch cfg.mode {
		case "wait":
			poll := 50 * time.Millisecond
			res, err := client.SyncBroadcastMsg(ctx, &poll, 200, msg)
			e.TAck = time.Now().UnixNano()
			fillResult(&e, res, err)
		default:
			_, res, err := client.BroadcastMsg(ctx, txtypes.BroadcastMode_BROADCAST_MODE_SYNC, msg)
			e.TAck = time.Now().UnixNano()
			fillResult(&e, res, err)
		}
		if faultKind == "underpriced" {
			client.SetGasPrice(cfg.gasPrice)
		}
		rec.write(e)
	}
}

func fillResult(e *event, res *txtypes.BroadcastTxResponse, err error) {
	if err != nil {
		e.Err = err.Error()
	}
	if res != nil && res.TxResponse != nil {
		e.Code = res.TxResponse.Code
		e.Codespace = res.TxResponse.Codespace
		e.Hash = res.TxResponse.TxHash
		e.Height = res.TxResponse.Height
		if e.Code != 0 {
			e.Log = res.TxResponse.RawLog
		}
	}
}

// cid builds a client order id that maps an order back to its update (max 36 chars).
func cid(label string, update int, side string, level int) string {
	h := hex.EncodeToString([]byte(label))
	if len(h) > 8 {
		h = h[:8]
	}
	return h + "-" + strconv.Itoa(update) + "-" + side + strconv.Itoa(level)
}

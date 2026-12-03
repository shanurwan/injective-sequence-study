// evmprobe asks one EVM JSON-RPC endpoint how it handles nonces for a key that
// sends faster than blocks: pending nonce, a rejected tx, a nonce gap, and a
// pipelined run with two injected underpriced txs, under three nonce strategies.
package main

import (
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"flag"
	"fmt"
	"math/big"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
)

var (
	rpc     = flag.String("rpc", "http://127.0.0.1:8545", "EVM JSON-RPC")
	keyHex  = flag.String("key", "", "hex private key of a funded account")
	minGas  = flag.Int64("min-gas-price", 160000000, "node minimum gas price (wei)")
	rate    = flag.Float64("rate", 20, "sends per second in the pipelined runs")
	dur     = flag.Duration("duration", 15*time.Second, "length of each pipelined run")
	cosmos  = flag.String("cosmos-send", "", "shell command that sends one Cosmos tx from the same key (Injective only)")
	nodeTag = flag.String("node", "", "label for the output")
	basic   = flag.Bool("basic", true, "run probes 1-4")
	strats  = flag.String("strategies", "pending,local,local-rollback", "pipelined strategies to run")
	trial   = flag.Int("trial", 1, "trial number for the output")
)

type probe struct {
	c      *ethclient.Client
	key    *ecdsa.PrivateKey
	from   common.Address
	to     common.Address
	chain  *big.Int
	signer types.Signer
	price  *big.Int
}

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func (p *probe) tx(nonce uint64, price *big.Int) *types.Transaction {
	t, err := types.SignTx(types.NewTx(&types.LegacyTx{Nonce: nonce, GasPrice: price, Gas: 21000, To: &p.to, Value: big.NewInt(1)}), p.signer, p.key)
	must(err)
	return t
}

func (p *probe) send(nonce uint64, price *big.Int) (common.Hash, time.Duration, error) {
	t := p.tx(nonce, price)
	start := time.Now()
	err := p.c.SendTransaction(context.Background(), t)
	return t.Hash(), time.Since(start), err
}

func (p *probe) nonces() (uint64, uint64) {
	l, err := p.c.NonceAt(context.Background(), p.from, nil)
	must(err)
	q, err := p.c.PendingNonceAt(context.Background(), p.from)
	must(err)
	return l, q
}

// settle waits until nothing of ours is pending, or the timeout.
func (p *probe) settle(d time.Duration) {
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		l, q := p.nonces()
		if l == q {
			time.Sleep(1500 * time.Millisecond)
			if l2, q2 := p.nonces(); l2 == q2 && l2 == l {
				return
			}
		}
		time.Sleep(300 * time.Millisecond)
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	s := err.Error()
	if len(s) > 160 {
		s = s[:160]
	}
	return s
}

var out = json.NewEncoder(os.Stdout)

func emit(kind string, v map[string]any) {
	v["probe"] = kind
	v["node"] = *nodeTag
	must(out.Encode(v))
}

func main() {
	flag.Parse()
	key, err := crypto.HexToECDSA(strings.TrimPrefix(*keyHex, "0x"))
	must(err)
	c, err := ethclient.Dial(*rpc)
	must(err)
	chain, err := c.ChainID(context.Background())
	must(err)
	p := &probe{c: c, key: key, from: crypto.PubkeyToAddress(key.PublicKey),
		to: common.HexToAddress("0x000000000000000000000000000000000000dEaD"), chain: chain,
		signer: types.LatestSignerForChainID(chain), price: big.NewInt(*minGas)}
	low := big.NewInt(*minGas / 2)
	p.settle(20 * time.Second)

	if *basic {
		// 1. Does the pending nonce count txs still in the mempool?
		l0, _ := p.nonces()
		var pend []uint64
		for i := uint64(0); i < 5; i++ {
			_, _, err := p.send(l0+i, p.price)
			must(err)
			_, q := p.nonces()
			pend = append(pend, q)
		}
		l1, q1 := p.nonces()
		emit("pending_nonce", map[string]any{"latest_before": l0, "pending_after_each_send": pend, "latest_after": l1, "pending_after": q1})
		p.settle(20 * time.Second)

		// 2. A rejected tx: is its nonce free for the next tx?
		n, _ := p.nonces()
		_, _, rerr := p.send(n, low)
		_, q := p.nonces()
		_, _, nerr := p.send(n, p.price)
		emit("rejected_tx", map[string]any{"nonce": n, "reject_error": errText(rerr), "pending_after_reject": q, "same_nonce_resend_error": errText(nerr)})
		p.settle(20 * time.Second)

		// 3. A nonce gap: is a tx one ahead queued or refused, and does filling the gap release it?
		n, _ = p.nonces()
		hAhead, _, aerr := p.send(n+1, p.price)
		time.Sleep(2 * time.Second)
		_, aheadPending, _ := c.TransactionByHash(context.Background(), hAhead)
		_, _, ferr := p.send(n, p.price)
		time.Sleep(3 * time.Second)
		var aheadMined bool
		if r, err := c.TransactionReceipt(context.Background(), hAhead); err == nil && r != nil {
			aheadMined = true
		}
		emit("nonce_gap", map[string]any{"nonce": n, "ahead_error": errText(aerr), "ahead_known_pending": aheadPending, "fill_error": errText(ferr), "ahead_mined_after_fill": aheadMined})
		p.settle(30 * time.Second)

		// 4. Injective only: does a Cosmos tx from the same key use the EVM nonce?
		if *cosmos != "" {
			before, _ := p.nonces()
			o, cerr := exec.Command("bash", "-c", *cosmos).CombinedOutput()
			time.Sleep(3 * time.Second)
			after, _ := p.nonces()
			_, _, serr := p.send(before, p.price)
			emit("shared_sequence", map[string]any{"evm_nonce_before": before, "cosmos_error": errText(cerr), "cosmos_out": strings.TrimSpace(string(o))[:min(120, len(strings.TrimSpace(string(o))))],
				"evm_nonce_after": after, "stale_nonce_send_error": errText(serr)})
			p.settle(30 * time.Second)
		}

	}

	// 5. Pipelined: send at -rate for -duration, two underpriced txs at 1/3 and 2/3.
	for _, strat := range strings.Split(*strats, ",") {
		if strat == "" {
			continue
		}
		p.settle(30 * time.Second)
		n, _ := p.nonces()
		total := int(*rate * dur.Seconds())
		inj := map[int]bool{total / 3: true, 2 * total / 3: true}
		tick := time.NewTicker(time.Duration(float64(time.Second) / *rate))
		var hashes []common.Hash
		errs := map[string]int{}
		accepted := 0
		for i := 0; i < total; i++ {
			<-tick.C
			nonce := n
			if strat == "pending" {
				q, err := c.PendingNonceAt(context.Background(), p.from)
				must(err)
				nonce = q
			}
			price := p.price
			if inj[i] {
				price = low
			}
			h, _, err := p.send(nonce, price)
			if err == nil {
				accepted++
				hashes = append(hashes, h)
				n = nonce + 1
			} else {
				e := errText(err)
				if i := strings.Index(e, ":"); i > 0 && i < 60 {
					e = e[:i]
				}
				errs[e]++
				if strat == "local" {
					n = nonce + 1 // a naive client counts every send
				} else if strat == "local-rollback" {
					n = nonce
				}
				// a client that resyncs after an error: reread the pending nonce
				if strat != "pending" && strings.Contains(strings.ToLower(err.Error()), "nonce") {
					q, _ := c.PendingNonceAt(context.Background(), p.from)
					n = q
				}
			}
		}
		tick.Stop()
		p.settle(30 * time.Second)
		executed := 0
		for _, h := range hashes {
			if r, err := c.TransactionReceipt(context.Background(), h); err == nil && r != nil && r.Status == 1 {
				executed++
			}
		}
		emit("pipelined", map[string]any{"strategy": strat, "rate": *rate, "sent": total, "accepted": accepted,
			"executed": executed, "lost": total - executed, "trial": *trial, "injected": len(inj), "errors": errs})
	}
}

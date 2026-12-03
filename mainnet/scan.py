"""Reads N mainnet blocks below height H from a public Injective LCD and records every order message
(direct or inside authz MsgExec): height, type, signer, owner, code, log, gas wanted and used.

usage: python3 mainnet/scan.py H N out.json   (about 15 minutes for 600 blocks)
"""
import json,urllib.request,collections,sys,time
H=int(sys.argv[1]); N=int(sys.argv[2]); out=sys.argv[3]
rows=[]; blocks=0; alltx=0
for h in range(H-N,H):
    for attempt in range(3):
        try:
            d=json.load(urllib.request.urlopen(f"https://sentry.lcd.injective.network/cosmos/tx/v1beta1/txs?query=tx.height%3D{h}&pagination.limit=200",timeout=30)); break
        except Exception as e:
            time.sleep(2); d=None
    if d is None: continue
    blocks+=1
    for r in d.get('tx_responses',[]):
        alltx+=1
        for m in r['tx']['body']['messages']:
            msgs=[(m.get('grantee'),im) for im in m.get('msgs',[])] if m['@type'].endswith('MsgExec') else [(None,m)]
            for grantee,im in msgs:
                t=im['@type'].split('.')[-1]
                if t in('MsgBatchUpdateOrders','MsgCreateDerivativeLimitOrder','MsgCreateSpotLimitOrder','MsgCancelSpotOrder','MsgCancelDerivativeOrder','MsgBatchCancelSpotOrders','MsgBatchCancelDerivativeOrders','MsgBatchCreateSpotLimitOrders','MsgBatchCreateDerivativeLimitOrders'):
                    rows.append(dict(h=int(r['height']),t=t,authz=grantee is not None,signer=grantee or im.get('sender'),owner=im.get('sender'),code=r['code'],cs=r.get('codespace',''),log=r['raw_log'][:160],gw=int(r['gas_wanted']),gu=int(r['gas_used']),memo=r['tx']['body'].get('memo','')[:40]))
json.dump(dict(H=H,N=N,blocks=blocks,alltx=alltx,rows=rows),open(out,'w'))
print('done',blocks,alltx,len(rows))

"""Make a chain-stresser genesis start on injectived v1.21.0 with mainnet trading parameters.

chain-stresser (5dbbac2) writes a genesis that v1.21.0 refuses: it still carries state for
modules v1.21 removed (xwasm, chainlink, feemarket) and lacks fields v1.21 requires, such as
oracle.params.chainlink_data_streams_verification_gas_limit. This script:

1. drops modules the v1.21.0 default genesis does not have,
2. fills every missing field from the v1.21.0 default genesis (`injectived init`),
3. copies mainnet's exchange and txfees params (fixed gas on, mainnet fees), resetting the
   params that name mainnet-only contracts or addresses to their defaults,
4. registers min notionals for INJ and the lab quote token, which stands in for mainnet USDT.

usage: patch-genesis.py GENESIS DEFAULT_GENESIS MAINNET_PARAMS_DIR QUOTE_DENOM
"""
import json
import re
import sys

MAINNET_USDT = "peggy0xdAC17F958D2ee523a2206206994597C13D831ec7"
ADDRESS = re.compile(r"inj1[0-9a-z]{38}|0x[0-9a-fA-F]{40}")


def fill(dst, src, path, added):
    for k, v in src.items():
        if k not in dst:
            dst[k] = v
            added.append(path + k)
        elif isinstance(v, dict) and isinstance(dst[k], dict):
            fill(dst[k], v, path + k + ".", added)


def main(genesis_path, default_path, params_dir, quote_denom):
    g = json.load(open(genesis_path))
    app = g["app_state"]
    default = json.load(open(default_path))["app_state"]

    removed = [k for k in list(app) if k not in default]
    for k in removed:
        del app[k]

    added = []
    fill(app, default, "", added)

    reset = []
    for module, fname in (("exchange", "exchange-params.json"), ("txfees", "txfees-params.json")):
        params = json.load(open(f"{params_dir}/{fname}"))["params"]
        for k, v in params.items():
            if ADDRESS.search(json.dumps(v)):
                params[k] = default[module]["params"].get(k)
                reset.append(f"{module}.{k}")
        app[module]["params"] = params

    mainnet = {d["denom"]: d["min_notional"]
               for d in json.load(open(f"{params_dir}/denom-min-notionals.json"))["denom_min_notionals"]}
    app["exchange"]["denom_min_notionals"] = [
        {"denom": "inj", "min_notional": mainnet["inj"]},
        {"denom": quote_denom, "min_notional": mainnet[MAINNET_USDT]},
    ]

    json.dump(g, open(genesis_path, "w"))
    print(f"removed modules: {removed}")
    print(f"filled {len(added)} missing fields from the v1.21.0 defaults")
    print(f"mainnet params reset to defaults: {reset}")
    print(f"fixed_gas_enabled: {app['exchange']['params'].get('fixed_gas_enabled')}")


if __name__ == "__main__":
    main(*sys.argv[1:5])

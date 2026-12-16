# XDC workloads

Workloads for XDC mainnet (chain id 50), built to compare Nethermind's XDC
implementation with XDPoSChain. Both run as pruned full nodes, so every state
read targets `latest`, and historical fixtures stay in the XDPoS 2.0 range
(above block 80,370,000) that Nethermind serves. Fixture provenance is in
`rpc-calls/SOURCES.md`.

| Config | Fixtures | Default load |
|---|---|---|
| `xdc-realistic-mix.yaml` | `rpc-calls/xdc/{history,head-state,head-consensus}/` plus inline head calls | 100 rps, 64 VUs, 5 min |
| `xdc-xdpos.yaml` | `history/xdpos-xdc.jsonl`, `head-consensus/xdpos-xdc-latest.jsonl` | 50 rps, 64 VUs, 3 min |
| `xdc-debug-trace-head.yaml` | `recent/debug-trace-xdc-recent.jsonl` (minted per run) | 5 rps, 32 VUs, 2 min |

## Running against both clients

Run on each node against its own `127.0.0.1:8545` with a one-client registry,
and replay one pre-generated `requests.csv` on both (`generate-requests`, then
`calls_file`). The committed configs list `nethermind` and `xdposchain`; trim
the list to the one client in the host's registry.

Head-relative calls make results time-dependent. Run both hosts in the same
window so they serve the same head-of-chain conditions.

## Tracing

XDPoSChain has no `trace_*` namespace, so only `debug_*` is exercised. A pruned
node re-executes a block only while it still holds the parent state, so the
trace fixtures cannot be checked in. Right before the run, mint them on one node:

```bash
go run ./rpc-calls/scripts/generate-from-xdc --rpc http://127.0.0.1:8545 \
  --traces-output rpc-calls/xdc/recent/debug-trace-xdc-recent.jsonl
```

Copy the file to the other node, build `requests.csv` from it, and start both
runs at once.

## Freshness

`config/freshness/probe.xdc.yaml` sets a 2 s slot and no beacon URL. XDC has no
EIP-2935 history contract, so the state probe uses the `BLOCKHASH`
contract-creation canary (see `runner/freshness/README.md`). Review against a
public XDC node, which is not one of the tested pairs.

## Comparison

`config/compare/xdc-rules.yaml` holds the expected differences between the two
clients. Compare in two passes:

1. `--from-jsonl rpc-calls/xdc/history` — pinned history and consensus reads.
2. `--from-jsonl rpc-calls/xdc/head-state --block-override <head − 8>` — state
   reads, run immediately: XDPoSChain in `gcmode full` keeps only the last 128
   states.

Keep `head-consensus/` out of `compare`: its answers change with every block.

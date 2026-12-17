# generate-from-xdc

Mints fixtures for the XDC consensus RPCs: the `XDPoS_*` namespace and XDC's
`eth_*` extensions. `generate-from-chain` covers the ordinary block, receipt,
transaction, log and state families for XDC; this covers what it does not know.

Every candidate is executed once and kept only when the node returns a
non-null, non-empty result, so a fixture is never a benchmark of an error path.

## Quick start

From the repository root:

```bash
go run ./rpc-calls/scripts/generate-from-xdc \
  --rpc https://rpc.xinfin.network --samples 120 --epoch-samples 50 --pause 100ms
```

Right before a tracing run, on the node under test:

```bash
go run ./rpc-calls/scripts/generate-from-xdc \
  --rpc http://127.0.0.1:8545 --traces-output rpc-calls/xdc/recent/debug-trace-xdc-recent.jsonl
```

## Output

| file | contents | use |
| --- | --- | --- |
| `rpc-calls/xdc/history/xdpos-xdc.jsonl` | reads pinned to a V2 block, hash or epoch | benchmark and `runner compare` |
| `rpc-calls/xdc/head-consensus/xdpos-xdc-latest.jsonl` | current block, epoch, vote pool and candidates | benchmark only |
| `--traces-output` | `debug_traceBlockByNumber`, `debug_traceTransaction` (callTracer) over the last `--recent-blocks` blocks | minted per run, not checked in |

Pinned methods: `XDPoS_getV2BlockByNumber`/`ByHash`, `XDPoS_getSnapshot`/`AtHash`,
`XDPoS_getSigners`/`AtHash`, `XDPoS_getMasternodesByNumber`,
`XDPoS_getMissedRoundsInEpochByBlockNum`, `XDPoS_getBlockInfoByEpochNum`,
`XDPoS_getEpochNumbersBetween`, `XDPoS_getRewardByAccount`,
`XDPoS_networkInformation`, `eth_getBlockSignersByNumber`/`ByHash`,
`eth_getBlockFinalityByNumber`/`ByHash`, `eth_getRewardByHash`. Number- and
hash-addressed variants of one read are drawn as alternatives per block.

Head methods: the above at `latest`/`committed` where they take a block, plus
`eth_getCandidates`, `eth_getCandidateStatus` and `XDPoS_getLatestPoolStatus`.
`eth_getCandidates` and `eth_getCandidateStatus` read state at the epoch's
checkpoint, so a full node answers them only for the current epoch.

## Range

Sampling starts at block 80,370,001, the first XDPoS 2.0 block. Nethermind
implements V2 only and fails V1-era consensus reads by design, so anything
older is not comparable. `--head-lag` (default 1800, two epochs) keeps pinned
fixtures behind the committed block on every node.

`eth_getRewardByHash` and `XDPoS_getRewardByAccount` need rewards to have been
recorded by the node (`--store-reward` on XDPoSChain); a node that keeps none
answers `{}`, and those fixtures are dropped.

## Flags

| flag | default | meaning |
| --- | --- | --- |
| `--rpc` | `http://127.0.0.1:8545` | XDC endpoint to sample |
| `--output-dir` | `rpc-calls/xdc/history/` | pinned fixtures |
| `--head-output-dir` | `rpc-calls/xdc/head-consensus/` | head-dependent fixtures |
| `--traces-output` | *(none)* | write only recent `debug_trace*` fixtures to this file |
| `--recent-blocks` | `32` | with `--traces-output`: blocks below head to trace |
| `--traces-per-block` | `4` | with `--traces-output`: transactions sampled per block for `debug_traceTransaction` |
| `--samples` | `150` | V2 blocks to sample |
| `--epoch-samples` | `60` | V2 epochs to sample |
| `--oldest-block` | `80370001` | lowest block |
| `--head-lag` | `1800` | blocks to stay behind head |
| `--seed` | `0` | PRNG seed; `0` picks one from the clock |
| `--pause` | `0` | sleep before every request, for rate-limited public endpoints |

// generate-from-xdc samples an XDC node and mints fixtures for the XDPoS 2.0
// consensus RPCs (XDPoS_* and XDC's eth_* extensions) that generate-from-chain
// does not know about. Every candidate fixture is executed once during
// generation and kept only when the node answers it with a non-null result.
//
// Output is split by what a fixture depends on:
//
//	<output-dir>/xdpos-xdc.jsonl              pinned to a block, hash or epoch
//	<head-output-dir>/xdpos-xdc-latest.jsonl  head or current-epoch reads; load tests only
//	<traces-output>                           debug_trace* over the last few blocks
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// XDC mainnet: V1 ends at switchBlock 80,370,000 and V2 epoch numbers continue
// from switchEpoch 89,300. Nethermind serves only V2.
const (
	firstV2Block = 80370001
	firstV2Epoch = 89301
	epochRounds  = 900
)

type record struct {
	Method string `json:"method"`
	Params []any  `json:"params"`
}

type rpcError struct {
	method  string
	code    int
	message string
}

func (e *rpcError) Error() string {
	return fmt.Sprintf("%s: rpc error %d: %s", e.method, e.code, e.message)
}

type client struct {
	url      string
	http     *http.Client
	attempts int
	pause    time.Duration
}

// call retries transport faults only; an RPC error is the request's own fault.
func (c *client) call(method string, params ...any) (json.RawMessage, error) {
	var lastErr error
	for attempt := 0; attempt < c.attempts; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * 2 * time.Second)
		}
		time.Sleep(c.pause)
		res, err := c.callOnce(method, params)
		if err == nil {
			return res, nil
		}
		var rpcErr *rpcError
		if errors.As(err, &rpcErr) {
			return nil, err
		}
		lastErr = err
	}
	return nil, lastErr
}

func (c *client) callOnce(method string, params []any) (json.RawMessage, error) {
	if params == nil {
		params = []any{}
	}
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	// The public XinFin endpoints answer 403 to some default library agents.
	req.Header.Set("User-Agent", "json-bench")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("%s: HTTP %d: %s", method, resp.StatusCode, strings.TrimSpace(string(b)))
	}
	var envelope struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
		return nil, fmt.Errorf("%s: decode: %w", method, err)
	}
	if envelope.Error != nil {
		return nil, &rpcError{method: method, code: envelope.Error.Code, message: envelope.Error.Message}
	}
	return envelope.Result, nil
}

type config struct {
	outputDir     string
	headOutputDir string
	tracesOutput  string
	samples       int
	epochSamples  int
	oldestBlock   uint64
	headLag       uint64
	recentBlocks  uint64
	tracesPerBlk  int
	seed          uint64
}

type generator struct {
	c       *client
	rng     *rand.Rand
	out     map[string][]record
	dropped map[string]int
}

// try executes a candidate fixture and keeps it only when the node answers
// with a non-null, non-empty result.
func (g *generator) try(file, method string, params ...any) (json.RawMessage, bool) {
	raw, err := g.c.call(method, params...)
	if err != nil || isEmpty(raw) {
		g.dropped[method]++
		if err != nil {
			slog.Debug("dropped", "method", method, "params", params, "error", err)
		}
		return nil, false
	}
	g.out[file] = append(g.out[file], record{method, params})
	return raw, true
}

func isEmpty(raw json.RawMessage) bool {
	s := strings.TrimSpace(string(raw))
	return s == "" || s == "null" || s == "{}" || s == "[]"
}

func main() {
	rpcURL := flag.String("rpc", "http://127.0.0.1:8545", "XDC JSON-RPC endpoint to sample")
	outputDir := flag.String("output-dir", "rpc-calls/xdc/history/", "directory for the pinned fixtures")
	headOutputDir := flag.String("head-output-dir", "rpc-calls/xdc/head-consensus/", "directory for the head-dependent fixtures")
	tracesOutput := flag.String("traces-output", "", "write only debug_trace* fixtures over the last -recent-blocks blocks to this file, then exit")
	samples := flag.Int("samples", 150, "V2 blocks to sample")
	epochSamples := flag.Int("epoch-samples", 60, "V2 epochs to sample")
	oldest := flag.Uint64("oldest-block", firstV2Block, "lowest block to sample; XDC V2 starts at 80,370,001")
	headLag := flag.Uint64("head-lag", 1800, "stay this many blocks behind head so pinned fixtures are committed on every node")
	recentBlocks := flag.Uint64("recent-blocks", 32, "with -traces-output: how many blocks below head to trace")
	tracesPerBlock := flag.Int("traces-per-block", 4, "with -traces-output: transactions sampled per block for debug_traceTransaction")
	seed := flag.Uint64("seed", 0, "PRNG seed; 0 picks one from the clock")
	timeout := flag.Duration("timeout", 60*time.Second, "per-request timeout")
	attempts := flag.Int("attempts", 4, "attempts per request; only transport faults are retried")
	pause := flag.Duration("pause", 0, "sleep before every request, to stay under a public endpoint's rate limit")
	flag.Parse()

	cfg := config{
		outputDir: *outputDir, headOutputDir: *headOutputDir, tracesOutput: *tracesOutput,
		samples: *samples, epochSamples: *epochSamples, oldestBlock: *oldest, headLag: *headLag,
		recentBlocks: *recentBlocks, tracesPerBlk: *tracesPerBlock, seed: *seed,
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.IdleConnTimeout = 5 * time.Second
	c := &client{url: *rpcURL, http: &http.Client{Timeout: *timeout, Transport: transport}, attempts: *attempts, pause: *pause}

	if err := run(c, cfg); err != nil {
		slog.Error("generate", "error", err)
		os.Exit(1)
	}
}

func run(c *client, cfg config) error {
	head, err := blockNumber(c)
	if err != nil {
		return err
	}
	seed := cfg.seed
	if seed == 0 {
		seed = uint64(time.Now().UnixNano())
	}
	g := &generator{
		c:       c,
		rng:     rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15)),
		out:     map[string][]record{},
		dropped: map[string]int{},
	}

	if cfg.tracesOutput != "" {
		if err := g.recentTraces(head, cfg.recentBlocks, cfg.tracesPerBlk); err != nil {
			return err
		}
		return g.write(map[string]string{"traces": cfg.tracesOutput})
	}

	if head <= cfg.headLag || cfg.oldestBlock >= head-cfg.headLag {
		return fmt.Errorf("head %d leaves nothing to sample above %d with head-lag %d", head, cfg.oldestBlock, cfg.headLag)
	}
	top := head - cfg.headLag
	slog.Info("sampling", "head", head, "ceiling", top, "samples", cfg.samples, "seed", seed)

	masternodes, err := g.blocks(cfg, top)
	if err != nil {
		return err
	}
	if err := g.epochs(cfg, top, masternodes); err != nil {
		return err
	}
	g.try("history", "XDPoS_networkInformation")
	g.head(masternodes)

	for m, n := range g.dropped {
		slog.Info("dropped candidates the node would not answer", "method", m, "count", n)
	}
	return g.write(map[string]string{
		"history": filepath.Join(cfg.outputDir, "xdpos-xdc.jsonl"),
		"head":    filepath.Join(cfg.headOutputDir, "xdpos-xdc-latest.jsonl"),
	})
}

// blocks emits the per-block consensus reads and returns masternode addresses
// seen along the way, for the account-keyed methods.
func (g *generator) blocks(cfg config, top uint64) ([]string, error) {
	span := top - cfg.oldestBlock
	seen := map[uint64]bool{}
	masternodes := map[string]bool{}

	for n := 0; n < cfg.samples*4 && len(seen) < cfg.samples; n++ {
		height := cfg.oldestBlock + g.rng.Uint64N(span)
		if seen[height] {
			continue
		}
		seen[height] = true
		num := hexU64(height)

		raw, err := g.c.call("eth_getBlockByNumber", num, false)
		if err != nil {
			return nil, err
		}
		var b struct {
			Hash string `json:"hash"`
		}
		if json.Unmarshal(raw, &b) != nil || b.Hash == "" {
			continue
		}

		// Number- and hash-addressed forms of the same read are drawn as
		// alternatives so both lookup paths are covered without doubling the
		// file.
		pick := func(byNumber, byHash string) {
			if g.rng.IntN(2) == 0 {
				g.try("history", byNumber, num)
			} else {
				g.try("history", byHash, b.Hash)
			}
		}
		pick("XDPoS_getV2BlockByNumber", "XDPoS_getV2BlockByHash")
		pick("XDPoS_getSnapshot", "XDPoS_getSnapshotAtHash")
		pick("eth_getBlockSignersByNumber", "eth_getBlockSignersByHash")
		pick("eth_getBlockFinalityByNumber", "eth_getBlockFinalityByHash")
		g.try("history", "XDPoS_getMissedRoundsInEpochByBlockNum", num)

		if raw, ok := g.tryPick("XDPoS_getSigners", "XDPoS_getSignersAtHash", num, b.Hash); ok {
			var signers []string
			if json.Unmarshal(raw, &signers) == nil {
				for _, s := range signers {
					masternodes[strings.ToLower(s)] = true
				}
			}
		}
		g.try("history", "XDPoS_getMasternodesByNumber", num)
	}

	out := make([]string, 0, len(masternodes))
	for m := range masternodes {
		out = append(out, m)
	}
	// Map order is random; sort before shuffling so a seed reproduces the run.
	sort.Strings(out)
	g.rng.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	return out, nil
}

func (g *generator) tryPick(byNumber, byHash, num, hash string) (json.RawMessage, bool) {
	if g.rng.IntN(2) == 0 {
		return g.try("history", byNumber, num)
	}
	return g.try("history", byHash, hash)
}

// epochs emits the epoch-keyed reads. An epoch's switch block is where XDC
// pays rewards, so eth_getRewardByHash is only meaningful there.
func (g *generator) epochs(cfg config, top uint64, masternodes []string) error {
	var last uint64
	{
		raw, err := g.c.call("XDPoS_getV2BlockByNumber", hexU64(top))
		if err != nil {
			return fmt.Errorf("XDPoS_getV2BlockByNumber at the ceiling: %w", err)
		}
		var info struct {
			Round uint64 `json:"Round"`
		}
		if err := json.Unmarshal(raw, &info); err != nil {
			return err
		}
		last = firstV2Epoch - 1 + info.Round/epochRounds
	}
	firstEpoch := uint64(firstV2Epoch)
	if cfg.oldestBlock > firstV2Block {
		// Epochs are ~900 blocks; a later -oldest-block narrows the range.
		firstEpoch += (cfg.oldestBlock - firstV2Block) / epochRounds
	}
	if last <= firstEpoch {
		return fmt.Errorf("no V2 epochs between %d and %d", firstEpoch, last)
	}

	for i := 0; i < cfg.epochSamples; i++ {
		epoch := firstEpoch + g.rng.Uint64N(last-firstEpoch)
		raw, ok := g.try("history", "XDPoS_getBlockInfoByEpochNum", epoch)
		if !ok {
			continue
		}
		var info struct {
			Hash       string `json:"hash"`
			FirstBlock uint64 `json:"firstBlock"`
			LastBlock  uint64 `json:"lastBlock"`
		}
		if json.Unmarshal(raw, &info) != nil || info.Hash == "" {
			continue
		}
		g.try("history", "eth_getRewardByHash", info.Hash)

		// Ranges of one to twenty epochs: the method walks every block in the
		// range looking for epoch switches, so width is the cost driver.
		width := uint64(epochRounds) * (1 + g.rng.Uint64N(20))
		end := min(info.FirstBlock+width, top)
		g.try("history", "XDPoS_getEpochNumbersBetween", hexU64(info.FirstBlock), hexU64(end))

		if len(masternodes) > 0 {
			account := masternodes[g.rng.IntN(len(masternodes))]
			g.try("history", "XDPoS_getRewardByAccount", account, hexU64(info.FirstBlock), hexU64(min(info.LastBlock+1, top)))
		}
	}
	return nil
}

// head emits reads that depend on the current head or epoch. They are only
// fit for load tests: two nodes a block apart legitimately disagree on them.
func (g *generator) head(masternodes []string) {
	g.try("head", "XDPoS_getV2BlockByNumber", "latest")
	g.try("head", "XDPoS_getV2BlockByNumber", "committed")
	g.try("head", "XDPoS_getMasternodesByNumber", "latest")
	g.try("head", "XDPoS_getMissedRoundsInEpochByBlockNum", "latest")
	g.try("head", "XDPoS_getSnapshot", "latest")
	g.try("head", "XDPoS_getSigners", "latest")
	g.try("head", "eth_getBlockSignersByNumber", "latest")
	g.try("head", "eth_getBlockFinalityByNumber", "latest")
	g.try("head", "eth_getCandidates", "latest")
	g.try("head", "XDPoS_getLatestPoolStatus")
	for i, m := range masternodes {
		if i >= 20 {
			break
		}
		g.try("head", "eth_getCandidateStatus", m, "latest")
	}
}

// recentTraces mints debug_trace* fixtures over the last few blocks. A pruned
// node can only re-execute blocks whose parent state it still holds, so these
// go stale within hours and are minted right before the run that uses them.
// recentTraces samples transactions per block because a client replays the
// block up to each traced transaction, so tracing all of a busy block's
// transactions takes longer than a pruned node keeps the state.
func (g *generator) recentTraces(head, recent uint64, perBlock int) error {
	callTracer := map[string]any{"tracer": "callTracer"}
	for n := head - recent; n < head; n++ {
		raw, err := g.c.call("eth_getBlockByNumber", hexU64(n), true)
		if err != nil {
			return err
		}
		var b struct {
			Transactions []struct {
				Hash string `json:"hash"`
			} `json:"transactions"`
		}
		if err := json.Unmarshal(raw, &b); err != nil {
			return err
		}
		g.try("traces", "debug_traceBlockByNumber", hexU64(n), callTracer)
		g.rng.Shuffle(len(b.Transactions), func(i, j int) {
			b.Transactions[i], b.Transactions[j] = b.Transactions[j], b.Transactions[i]
		})
		for _, tx := range b.Transactions[:min(perBlock, len(b.Transactions))] {
			g.try("traces", "debug_traceTransaction", tx.Hash, callTracer)
		}
	}
	return nil
}

func (g *generator) write(paths map[string]string) error {
	for file, path := range paths {
		records := g.out[file]
		if len(records) == 0 {
			slog.Warn("no fixtures survived", "file", path)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		f, err := os.Create(path)
		if err != nil {
			return err
		}
		enc := json.NewEncoder(f)
		for _, r := range records {
			if err := enc.Encode(r); err != nil {
				f.Close()
				return err
			}
		}
		if err := f.Close(); err != nil {
			return err
		}
		fmt.Printf("%-60s %d records\n", path, len(records))
	}
	return nil
}

func blockNumber(c *client) (uint64, error) {
	raw, err := c.call("eth_blockNumber")
	if err != nil {
		return 0, err
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return 0, err
	}
	var n uint64
	_, err = fmt.Sscanf(s, "0x%x", &n)
	return n, err
}

func hexU64(n uint64) string { return fmt.Sprintf("0x%x", n) }

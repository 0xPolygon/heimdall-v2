package helper

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	ethTypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/stretchr/testify/require"

	"github.com/0xPolygon/heimdall-v2/contracts/stakemanager"
)

func TestValidatorReadAcrossBridgeRetries(t *testing.T) {
	var endEpoch atomic.Uint64
	l1 := &rpcStub{delay: 350 * time.Millisecond, result: func(string) string {
		return fmt.Sprintf(`"0x%064x%064x%064x%064x%064x%064x%064x%064x"`, big.NewInt(1e18), 0, 1, endEpoch.Load(), 0, 0x1234, 0, 1)
	}}
	inst, err := stakemanager.NewStakemanager(common.HexToAddress("0x2"), ethclient.NewClient(l1.client(t)))
	require.NoError(t, err)
	c := &ContractCaller{voteCarry: newVoteCarry(), MainChainTimeout: 2 * time.Second, MainChainClient: stakeHeadClient(t, endEpoch.Load)}
	t.Cleanup(func() { c.voteCarry.stopRetry(validatorKeyOf(inst, 7)) })
	ctx, cancel := voteCtx(250 * time.Millisecond)
	_, err = c.GetValidatorInfo(ctx, 7, inst)
	cancel()
	require.ErrorIs(t, err, context.DeadlineExceeded)
	time.Sleep(600 * time.Millisecond)
	endEpoch.Store(23)
	time.Sleep(6400 * time.Millisecond)
	ctx, cancel = voteCtx(250 * time.Millisecond)
	defer cancel()
	v, err := c.GetValidatorInfo(ctx, 7, inst)
	require.NoError(t, err)
	require.EqualValues(t, 23, v.EndEpoch)
	require.GreaterOrEqual(t, l1.calls.Load(), int32(2))
	require.Contains(t, c.voteCarry.retries, validatorKeyOf(inst, 7))
	// No new CheckTx or local vote primes the third attempt. The watch that survived
	// the previous local success must observe the new stake state on its own.
	endEpoch.Store(37)
	require.Eventually(t, func() bool {
		vc := c.voteCarry
		vc.mu.Lock()
		defer vc.mu.Unlock()
		cc := vc.calls[validatorKeyOf(inst, 7)]
		if cc == nil || !cc.finished() || cc.err != nil {
			return false
		}
		return cc.val.(stakeObservation).validator.EndEpoch == 37
	}, 8*time.Second, 20*time.Millisecond)
	third, stop := voteCtx(250 * time.Millisecond)
	defer stop()
	v, err = c.GetValidatorInfo(third, 7, inst)
	require.NoError(t, err)
	require.EqualValues(t, 37, v.EndEpoch)
}

func TestCheckpointReadAcrossBridgeRetries(t *testing.T) {
	const start, end, length, confirmations = 1, 256, 1024, 6
	header, err := json.Marshal(&ethTypes.Header{Number: big.NewInt(end + confirmations), Difficulty: big.NewInt(1)})
	require.NoError(t, err)
	var deep atomic.Bool
	var rootCalls atomic.Int32
	bor := &rpcStub{delay: 350 * time.Millisecond, result: func(method string) string {
		if method == "eth_getBlockByNumber" && deep.Load() {
			return string(header)
		}
		if method == "bor_getRootHash" {
			rootCalls.Add(1)
			return `"0x` + strings.Repeat("ab", 32) + `"`
		}
		return "null"
	}}
	c := &ContractCaller{voteCarry: newVoteCarry(), BorChainTimeout: 2 * time.Second, BorChainClient: ethclient.NewClient(bor.client(t))}
	cp := checkpointRead{start, end, length, confirmations}
	t.Cleanup(func() { c.voteCarry.stopRetry(cp.key(carryRootHash)) })
	vote := func() ([]byte, error) {
		ctx, cancel := voteCtx(250 * time.Millisecond)
		defer cancel()
		ctx = WithCheckpointRead(ctx, start, end, length, confirmations)
		ok, err := c.CheckIfBlocksExist(ctx, end+confirmations)
		if !ok || err != nil {
			return nil, err
		}
		return c.GetRootHash(ctx, start, end, length)
	}
	_, err = vote()
	require.ErrorIs(t, err, context.DeadlineExceeded)
	time.Sleep(2500 * time.Millisecond)
	require.GreaterOrEqual(t, bor.calls.Load(), int32(2))
	require.Zero(t, rootCalls.Load())
	deep.Store(true)
	time.Sleep(4500 * time.Millisecond)
	root, err := vote()
	require.NoError(t, err)
	require.Equal(t, common.FromHex(strings.Repeat("ab", 32)), root)
	require.Contains(t, c.voteCarry.retries, cp.key(carryRootHash))
}

func TestPruneVoteReadRetries(t *testing.T) {
	c := &ContractCaller{voteCarry: newVoteCarry()}
	cp := checkpointRead{12, 15, 256, 6}
	keys := []carryKey{validatorKeyOf(nil, 1), validatorKeyOf(nil, 2), cp.key(carryRootHash)}
	for _, k := range keys {
		c.voteCarry.watchRetry(k, func() {})
		t.Cleanup(func() { c.voteCarry.stopRetry(k) })
	}
	c.PruneVoteReadRetries(func(id uint64) bool { return id == 2 }, func(start uint64) bool { return start == cp.start })
	require.Len(t, c.voteCarry.retries, 1)
	require.Contains(t, c.voteCarry.retries, keys[0])
}

func TestCheckpointReadScope(t *testing.T) {
	plain := context.Background()
	require.Equal(t, plain, WithCheckpointRead(plain, 2, 8, 64, 6))
	ctx := WithCheckpointRead(WithVoteReceipts(plain), 2, 8, 64, 6)
	require.NotNil(t, checkpointForRead(ctx, blocksExistKeyOf(14)))
	require.NotNil(t, checkpointForRead(ctx, rootHashKeyOf(2, 8, 64)))
	for _, k := range []carryKey{validatorKeyOf(nil, 2), blocksExistKeyOf(8), rootHashKeyOf(1, 8, 64)} {
		require.Nil(t, checkpointForRead(ctx, k))
	}
}

func TestVoteReadRetryCapacityAndExpiry(t *testing.T) {
	vc := newVoteCarry()
	for i := range uint64(carriedMaxJoinPrefetch - 4) {
		k := validatorKeyOf(nil, i)
		vc.watchRetry(k, func() {})
		t.Cleanup(func() { vc.stopRetry(k) })
		stop := vc.retries[k]
		vc.watchRetry(k, func() {})
		require.Equal(t, stop, vc.retries[k])
	}
	k := validatorKeyOf(nil, 100)
	vc.watchRetry(k, func() {})
	require.NotContains(t, vc.retries, k)
	vc.stopRetry(validatorKeyOf(nil, 0))
	stop := make(chan struct{})
	vc.retries[k] = stop
	vc.refreshUntil(k, make(chan struct{}), time.Millisecond, func() {})
	require.Equal(t, stop, vc.retries[k], "an expired watch cannot remove its replacement")
	vc.refreshUntil(k, stop, time.Millisecond, func() {})
	require.NotContains(t, vc.retries, k)
}

func stakeHeadClient(t *testing.T, height func() uint64) *ethclient.Client {
	t.Helper()
	header := func(string) string {
		data, err := json.Marshal(&ethTypes.Header{Number: new(big.Int).SetUint64(height()), Difficulty: big.NewInt(1)})
		if err != nil {
			panic(err)
		}
		return string(data)
	}
	return ethclient.NewClient((&rpcStub{result: header}).client(t))
}

// A CheckTx read of an active validator must be invalidated even inside the six-second TTL.
func TestStakeReadInvalidatedAtVoteHead(t *testing.T) {
	var epoch atomic.Uint64
	var pinnedMu sync.Mutex
	var pinned []common.Hash
	observe := func(method string, params []json.RawMessage) {
		if method != "eth_call" || len(params) < 2 {
			return
		}
		var selector struct{ BlockHash common.Hash }
		_ = json.Unmarshal(params[1], &selector)
		pinnedMu.Lock()
		defer pinnedMu.Unlock()
		pinned = append(pinned, selector.BlockHash)
	}
	l1 := &rpcStub{onRequest: observe, result: func(string) string {
		return fmt.Sprintf(`"0x%064x%064x%064x%064x%064x%064x%064x%064x"`, big.NewInt(1e18), 0, 1, epoch.Load(), 0, 0x1234, 0, 1)
	}}
	inst, err := stakemanager.NewStakemanager(common.HexToAddress("0x02"), ethclient.NewClient(l1.client(t)))
	require.NoError(t, err)
	c := &ContractCaller{voteCarry: newVoteCarry(), MainChainTimeout: time.Second, MainChainClient: stakeHeadClient(t, epoch.Load)}
	t.Cleanup(c.CloseVoteReads)
	c.PrefetchValidatorInfo(7, inst)
	key := validatorKeyOf(inst, 7)
	<-c.voteCarry.calls[key].done
	initial := c.voteCarry.calls[key].val.(stakeObservation)
	require.True(t, stakeObserved(initial))
	require.EqualValues(t, 7, initial.validator.ValId)
	v, err := c.GetValidatorInfo(WithVoteReceipts(context.Background()), 7, inst)
	require.NoError(t, err)
	require.Zero(t, v.EndEpoch)
	require.EqualValues(t, 7, v.ValId)
	require.Positive(t, v.VotingPower)
	epoch.Store(23)
	v, err = c.GetValidatorInfo(WithVoteReceipts(context.Background()), 7, inst)
	require.NoError(t, err)
	require.EqualValues(t, 23, v.EndEpoch)
	require.EqualValues(t, 2, l1.calls.Load())
	pinnedMu.Lock()
	defer pinnedMu.Unlock()
	for i, n := range []int64{0, 23} {
		header := &ethTypes.Header{Number: big.NewInt(n), Difficulty: big.NewInt(1)}
		require.Equal(t, header.Hash(), pinned[i])
	}
}

func TestCheckpointRetryHasReservedSlot(t *testing.T) {
	c := &ContractCaller{voteCarry: newVoteCarry()}
	t.Cleanup(c.CloseVoteReads)
	vc := c.voteCarry
	for i := range uint64(carriedMaxJoinPrefetch * 2) {
		vc.watchRetry(validatorKeyOf(nil, i), func() {})
	}
	cp := checkpointRead{1, 256, 1024, 6}
	vc.watchRetry(cp.key(carryRootHash), func() {})
	require.Contains(t, vc.retries, cp.key(carryRootHash))
	require.LessOrEqual(t, len(vc.retries), carriedMaxJoinPrefetch)
}

func TestProducerDowntimeBorHeadAcrossVoteWindows(t *testing.T) {
	data, err := json.Marshal(&ethTypes.Header{Number: big.NewInt(987), Difficulty: big.NewInt(1)})
	require.NoError(t, err)
	bor := &rpcStub{delay: 350 * time.Millisecond, results: map[string]string{"eth_getBlockByNumber": string(data)}}
	c := &ContractCaller{voteCarry: newVoteCarry(), BorChainTimeout: time.Second, BorChainClient: ethclient.NewClient(bor.client(t))}
	t.Cleanup(c.CloseVoteReads)
	ctx, cancel := voteCtx(250 * time.Millisecond)
	_, err = c.GetBorChainBlock(ctx, nil)
	cancel()
	require.ErrorIs(t, err, context.DeadlineExceeded)
	time.Sleep(1800 * time.Millisecond)
	ctx, cancel = voteCtx(250 * time.Millisecond)
	defer cancel()
	head, err := c.GetBorChainBlock(ctx, nil)
	require.NoError(t, err)
	require.EqualValues(t, 987, head.Number.Uint64())
}

func (vc *voteCarry) stopRetry(k carryKey) {
	vc.mu.Lock()
	defer vc.mu.Unlock()
	if stop := vc.retries[k]; stop != nil {
		delete(vc.retries, k)
		close(stop)
	}
}

func TestStakeLegacyProviderChecksBothHeaders(t *testing.T) {
	for _, moved := range []bool{false, true} {
		t.Run(fmt.Sprint(moved), func(t *testing.T) {
			var height atomic.Uint64
			height.Store(20)
			stub := &rpcStub{
				reject: func(p []json.RawMessage) bool { return len(p) > 1 && len(p[1]) > 0 && p[1][0] == '{' },
				result: func(string) string {
					if moved {
						height.Add(1)
					}
					return fmt.Sprintf(`"0x%064x%064x%064x%064x%064x%064x%064x%064x"`, big.NewInt(1e18), 0, 1, 0, 0, 0x1234, 0, 1)
				},
			}
			inst, err := stakemanager.NewStakemanager(common.HexToAddress("0x2"), ethclient.NewClient(stub.client(t)))
			require.NoError(t, err)
			c := &ContractCaller{MainChainClient: stakeHeadClient(t, height.Load), MainChainTimeout: time.Second}
			expected, err := c.latestStakeHead(context.Background())
			require.NoError(t, err)
			v, err := c.readStakeAtHead(context.Background(), 7, inst, expected)
			if moved {
				require.ErrorIs(t, err, errStakeHeadChanged)
				return
			}
			require.NoError(t, err)
			require.EqualValues(t, 7, v.ValId)
		})
	}
}

func TestVoteReadSharesAndErrorPaths(t *testing.T) {
	c := &ContractCaller{voteCarry: newVoteCarry(), MainChainTimeout: time.Second}
	t.Cleanup(c.CloseVoteReads)
	_, err := c.voteValidatorInfo(WithVoteReceipts(context.Background()), 1, nil)
	require.ErrorContains(t, err, "missing main chain client")
	vc := c.voteCarry
	for _, tc := range []struct {
		kind  carryKind
		count int
	}{{carryValidator, 4}, {carryRootHash, 2}, {carryBorHead, 1}, {carryMainHead, 1}} {
		for i := range tc.count + 1 {
			vc.watchRetry(carryKey{kind: tc.kind, a: uint64(i)}, func() {})
		}
		require.NotContains(t, vc.retries, carryKey{kind: tc.kind, a: uint64(tc.count)})
		require.Contains(t, vc.retries, carryKey{kind: tc.kind, a: uint64(tc.count - 1)})
	}
	require.Len(t, vc.retries, carriedMaxJoinPrefetch)
}

func TestCheckpointCacheUsesObservationTime(t *testing.T) {
	c := &ContractCaller{voteCarry: newVoteCarry()}
	t.Cleanup(c.CloseVoteReads)
	cp := checkpointRead{1, 256, 1024, 6}
	ctx := WithCheckpointRead(WithVoteReceipts(context.Background()), cp.start, cp.end, cp.length, cp.confirmations)
	require.True(t, CheckpointReadTime(ctx, false).IsZero())
	depth := startCarried(c, cp.key(carryBlocksExist), true, time.Second, blocksExist, func(context.Context) (bool, error) { return true, nil })
	<-depth.done
	root := startCarried(c, cp.key(carryRootHash), true, time.Second, rootHashRead, func(context.Context) ([]byte, error) { return []byte{1}, nil })
	<-root.done
	ok, err := c.CheckIfBlocksExist(ctx, 262)
	require.NoError(t, err)
	require.True(t, ok)
	hash, err := c.GetRootHash(ctx, 1, 256, 1024)
	require.NoError(t, err)
	require.Equal(t, []byte{1}, hash)
	require.Equal(t, depth.at.UnixNano(), CheckpointReadTime(ctx, false).UnixNano())
	require.Equal(t, root.at.UnixNano(), CheckpointReadTime(ctx, true).UnixNano())
}

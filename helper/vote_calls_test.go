package helper

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	ethTypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/stretchr/testify/require"

	"github.com/0xPolygon/heimdall-v2/contracts/rootchain"
	"github.com/0xPolygon/heimdall-v2/contracts/stakemanager"
)

// slowHeaderL1 answers the root chain headerBlocks call after delay with a checkpoint for blocks
// 1..255; with empty set it answers all zeros (no checkpoint yet).
type slowHeaderL1 struct {
	delay time.Duration
	empty atomic.Bool
	calls atomic.Int32
}

func (l *slowHeaderL1) serve(t *testing.T) *rootchain.Rootchain {
	t.Helper()
	word := func(n uint64) string { return fmt.Sprintf("%064x", n) }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var q struct {
			ID json.RawMessage `json:"id"`
		}
		_ = json.Unmarshal(body, &q)
		l.calls.Add(1)
		time.Sleep(l.delay)
		out := strings.Repeat("ab", 32) + word(1) + word(255) + word(7) + word(0x1234)
		if l.empty.Load() {
			out = strings.Repeat("0", 64*5)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":"0x%s"}`, q.ID, out)
	}))
	t.Cleanup(srv.Close)
	rc, err := rpc.Dial(srv.URL)
	require.NoError(t, err)
	t.Cleanup(rc.Close)
	inst, err := rootchain.NewRootchain(common.HexToAddress("0x01"), ethclient.NewClient(rc))
	require.NoError(t, err)
	return inst
}

func voteCtx(d time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	return WithVoteReceipts(ctx), cancel
}

// A checkpoint ACK whose root chain read is slower than the vote window still gets validated: the
// read keeps running after the window, and the next try uses its result instead of starting
// over with a fresh short deadline.
func TestGetHeaderInfo_SlowReadFinishesAcrossVoteWindows(t *testing.T) {
	l1 := &slowHeaderL1{delay: 350 * time.Millisecond}
	inst := l1.serve(t)
	c := &ContractCaller{MainChainTimeout: 5 * time.Second, voteCarry: newVoteCarry()}

	ctx, cancel := voteCtx(250 * time.Millisecond)
	_, _, _, _, _, err := c.GetHeaderInfo(ctx, 1, inst, 256)
	cancel()
	require.Error(t, err, "the first window closes before the read answers")

	time.Sleep(200 * time.Millisecond)
	ctx, cancel = voteCtx(250 * time.Millisecond)
	defer cancel()
	start := time.Now()
	_, s, e, _, _, err := c.GetHeaderInfo(ctx, 1, inst, 256)
	require.NoError(t, err)
	require.Equal(t, uint64(1), s)
	require.Equal(t, uint64(255), e)
	require.Less(t, time.Since(start), 50*time.Millisecond, "the carried result is used")
	require.Equal(t, int32(1), l1.calls.Load(), "one root chain read for both tries")
}

// The read can start before the vote (CheckTx of the ACK): the vote then finds it ready.
func TestGetHeaderInfo_PrefetchBeforeTheVote(t *testing.T) {
	l1 := &slowHeaderL1{delay: 350 * time.Millisecond}
	inst := l1.serve(t)
	c := &ContractCaller{MainChainTimeout: 5 * time.Second, voteCarry: newVoteCarry()}
	c.PrefetchHeaderInfo(1, inst, 256)
	time.Sleep(400 * time.Millisecond)
	ctx, cancel := voteCtx(250 * time.Millisecond)
	defer cancel()
	_, _, e, _, _, err := c.GetHeaderInfo(ctx, 1, inst, 256)
	require.NoError(t, err)
	require.Equal(t, uint64(255), e)
	require.Equal(t, int32(1), l1.calls.Load())
}

// A checkpoint not on the root chain yet (all zeros) is not carried: the next try reads again.
// Outside a vote nothing is carried.
func TestGetHeaderInfo_EmptyResultAndNonVoteCallsAreNotCarried(t *testing.T) {
	l1 := &slowHeaderL1{}
	l1.empty.Store(true)
	inst := l1.serve(t)
	c := &ContractCaller{MainChainTimeout: 5 * time.Second, voteCarry: newVoteCarry()}
	for range 2 {
		ctx, cancel := voteCtx(time.Second)
		_, _, e, _, _, err := c.GetHeaderInfo(ctx, 1, inst, 256)
		cancel()
		require.NoError(t, err)
		require.Zero(t, e)
	}
	require.Equal(t, int32(2), l1.calls.Load())

	l1.empty.Store(false)
	for range 2 {
		_, _, _, _, _, err := c.GetHeaderInfo(context.Background(), 1, inst, 256)
		require.NoError(t, err)
	}
	require.Equal(t, int32(4), l1.calls.Load())
}

// rpcStub answers JSON-RPC methods after delay with fixed results and counts the calls.
type rpcStub struct {
	delay     time.Duration
	results   map[string]string // method -> raw JSON result
	result    func(string) string
	onRequest func(string, []json.RawMessage)
	reject    func([]json.RawMessage) bool
	calls     atomic.Int32
}

func (s *rpcStub) client(t *testing.T) *rpc.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var q struct {
			ID     json.RawMessage   `json:"id"`
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(body, &q)
		if s.reject != nil && s.reject(q.Params) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32602,"message":"invalid block selector"}}`, q.ID)
			return
		}
		s.calls.Add(1)
		if s.onRequest != nil {
			s.onRequest(q.Method, q.Params)
		}
		time.Sleep(s.delay)
		res := s.results[q.Method]
		if s.result != nil {
			res = s.result(q.Method)
		}
		if res == "" {
			res = "null"
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, q.ID, res)
	}))
	t.Cleanup(srv.Close)
	rc, err := rpc.Dial(srv.URL)
	require.NoError(t, err)
	t.Cleanup(rc.Close)
	return rc
}

// twoVoteTries runs call in a 250 ms vote window, then again 200 ms later, and returns the second
// error and how long the second try took.
func twoVoteTries(t *testing.T, call func(context.Context) error) (error, time.Duration) {
	t.Helper()
	ctx, cancel := voteCtx(250 * time.Millisecond)
	require.Error(t, call(ctx), "the first window closes before the read answers")
	cancel()
	time.Sleep(200 * time.Millisecond)
	ctx, cancel = voteCtx(250 * time.Millisecond)
	defer cancel()
	start := time.Now()
	err := call(ctx)
	return err, time.Since(start)
}

// A validator join's stake manager read slower than the vote window is carried to the next try.
func TestGetValidatorInfo_SlowReadFinishesAcrossVoteWindows(t *testing.T) {
	word := func(n uint64) string { return fmt.Sprintf("%064x", n) }
	amount := "00000000000000000000000000000000000000000000003635c9adc5dea00000" // 1000 tokens
	out := amount + word(0) + word(1) + word(0) + word(0) + word(0x1234) + word(0) + word(1)
	l1 := &rpcStub{delay: 350 * time.Millisecond, results: map[string]string{"eth_call": `"0x` + out + `"`}}
	inst, err := stakemanager.NewStakemanager(common.HexToAddress("0x02"), ethclient.NewClient(l1.client(t)))
	require.NoError(t, err)
	c := &ContractCaller{MainChainTimeout: 5 * time.Second, voteCarry: newVoteCarry(), MainChainClient: stakeHeadClient(t, func() uint64 { return 1 })}
	t.Cleanup(c.CloseVoteReads)

	err, took := twoVoteTries(t, func(ctx context.Context) error {
		v, err := c.GetValidatorInfo(ctx, 7, inst)
		if err == nil && v.ValId != 7 {
			return fmt.Errorf("wrong validator %d", v.ValId)
		}
		return err
	})
	require.NoError(t, err)
	require.Less(t, took, 50*time.Millisecond, "the carried result is used")
	require.Equal(t, int32(1), l1.calls.Load(), "one stake manager read for both tries")
}

// A new checkpoint's Bor root hash read slower than the vote window is carried to the next try,
// and a block-existence check answering "not yet" is read again.
func TestGetRootHash_SlowReadFinishesAcrossVoteWindows(t *testing.T) {
	bor := &rpcStub{delay: 350 * time.Millisecond, results: map[string]string{"bor_getRootHash": `"0x` + strings.Repeat("ab", 32) + `"`}}
	c := &ContractCaller{BorChainTimeout: 5 * time.Second, BorChainClient: ethclient.NewClient(bor.client(t)), voteCarry: newVoteCarry()}

	err, took := twoVoteTries(t, func(ctx context.Context) error {
		_, err := c.GetRootHash(ctx, 1, 256, 1024)
		return err
	})
	require.NoError(t, err)
	require.Less(t, took, 50*time.Millisecond, "the carried result is used")
	require.Equal(t, int32(1), bor.calls.Load(), "one root hash read for both tries")

	for range 2 {
		ctx, cancel := voteCtx(time.Second)
		ok, err := c.CheckIfBlocksExist(ctx, 500) // eth_getBlockByNumber -> null: not there yet
		cancel()
		require.NoError(t, err)
		require.False(t, ok)
	}
	require.Equal(t, int32(3), bor.calls.Load(), "a not-yet answer is read again")
}

// Carried results of mutable state are reused only briefly (about half an L1 block): later tries
// read again, as the base branch reads at vote time.
func TestVoteCall_StateReadsAreReusedOnlyBriefly(t *testing.T) {
	require.LessOrEqual(t, carriedTTL(carryHeader), 6*time.Second)
	require.LessOrEqual(t, carriedTTL(carryValidator), 6*time.Second)
	require.LessOrEqual(t, carriedTTL(carryRootHash), 5*time.Second, "within the 10 s merkle cache")
	require.LessOrEqual(t, carriedTTL(carryBlocksExist), 5*time.Second)
}

// A result that is ready wins over a window that has just closed.
func TestVoteCall_ReadyResultWinsOverClosedWindow(t *testing.T) {
	l1 := &slowHeaderL1{}
	inst := l1.serve(t)
	c := &ContractCaller{MainChainTimeout: 5 * time.Second, voteCarry: newVoteCarry()}
	c.PrefetchHeaderInfo(1, inst, 256)
	require.Eventually(t, func() bool { return l1.calls.Load() == 1 }, time.Second, 5*time.Millisecond)
	time.Sleep(20 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	time.Sleep(time.Millisecond)
	for range 20 {
		_, _, e, _, _, err := c.GetHeaderInfo(WithVoteReceipts(ctx), 1, inst, 256)
		require.NoError(t, err)
		require.Equal(t, uint64(255), e)
	}
}

// One validator key cannot fill the carry with CheckTx prefetches (e.g. joins for arbitrary
// validator IDs): prefetches get a share, joins a smaller one, and votes keep room.
func TestVoteCall_PrefetchCannotFillTheCarry(t *testing.T) {
	l1 := &rpcStub{delay: time.Second, results: map[string]string{}}
	inst, err := stakemanager.NewStakemanager(common.HexToAddress("0x02"), ethclient.NewClient(l1.client(t)))
	require.NoError(t, err)
	c := &ContractCaller{MainChainTimeout: 5 * time.Second, voteCarry: newVoteCarry()}
	for id := range uint64(100) {
		c.PrefetchValidatorInfo(id+1, inst)
	}
	require.LessOrEqual(t, c.carriedCountForTest(carryValidator), carriedMaxJoinPrefetch)
	for n := range uint64(100) {
		c.PrefetchCheckpointRoot(n*256, n*256+255, 1024, 6)
	}
	total := 0
	for _, k := range []carryKind{carryHeader, carryValidator, carryRootHash, carryBlocksExist} {
		total += c.carriedCountForTest(k)
	}
	require.LessOrEqual(t, total, carriedMaxPrefetch, "prefetches use only their share")
}

func TestPrefetchCheckpointRootWaitsForDepth(t *testing.T) {
	for _, height := range []uint64{0, 261, 262} {
		t.Run(fmt.Sprint(height), func(t *testing.T) {
			header := "null"
			if height != 0 {
				data, err := json.Marshal(&ethTypes.Header{Number: new(big.Int).SetUint64(height), Difficulty: big.NewInt(1)})
				require.NoError(t, err)
				header = string(data)
			}
			bor := &rpcStub{results: map[string]string{"eth_getBlockByNumber": header,
				"bor_getRootHash": `"0x` + strings.Repeat("ab", 32) + `"`}}
			c := &ContractCaller{BorChainTimeout: time.Second, BorChainClient: ethclient.NewClient(bor.client(t)), voteCarry: newVoteCarry()}
			c.PrefetchCheckpointRoot(1, 256, 1024, 6)
			c.voteCarry.mu.Lock()
			depth := c.voteCarry.calls[(checkpointRead{1, 256, 1024, 6}).key(carryBlocksExist)]
			c.voteCarry.mu.Unlock()
			require.NotNil(t, depth)
			<-depth.done
			require.NoError(t, depth.err)
			require.Equal(t, height == 262, depth.val)
			if height != 262 {
				require.Zero(t, c.carriedCountForTest(carryRootHash))
				require.EqualValues(t, 1, bor.calls.Load())
				return
			}
			c.voteCarry.mu.Lock()
			root := c.voteCarry.calls[(checkpointRead{1, 256, 1024, 6}).key(carryRootHash)]
			c.voteCarry.mu.Unlock()
			require.NotNil(t, root)
			<-root.done
			require.NoError(t, root.err)
			require.Equal(t, common.FromHex(strings.Repeat("ab", 32)), root.val)
			ctx, cancel := voteCtx(time.Second)
			defer cancel()
			_, err := c.GetRootHash(WithCheckpointRead(ctx, 1, 256, 1024, 6), 1, 256, 1024)
			require.NoError(t, err)
			require.EqualValues(t, 2, bor.calls.Load())
		})
	}
}

func TestHeaderReadDuringRefresh(t *testing.T) {
	done := make(chan struct{})
	close(done)
	old := &carriedCall{done: done, ttl: 6 * time.Second, at: time.Now().Add(-4 * time.Second), reusable: func(any) bool { return true }}
	refresh := &carriedCall{previous: old, done: make(chan struct{})}
	require.Same(t, old, old.forRequest(false))
	require.Nil(t, old.forRequest(true))
	require.Same(t, old, refresh.forRequest(false))
	old.at = time.Now().Add(-7 * time.Second)
	require.Same(t, refresh, refresh.forRequest(false))
}

func TestCheckpointPrefetchConfirmationRange(t *testing.T) {
	bor := &rpcStub{}
	c := &ContractCaller{voteCarry: newVoteCarry(), BorChainClient: ethclient.NewClient(bor.client(t)), BorChainTimeout: time.Second}
	c.PrefetchCheckpointRoot(1, ^uint64(0), 1024, 1)
	require.Zero(t, c.carriedCountForTest(carryBlocksExist))
	c.PrefetchCheckpointRoot(1, 10, 1024, 0)
	c.voteCarry.mu.Lock()
	depth := c.voteCarry.calls[(checkpointRead{1, 10, 1024, 0}).key(carryBlocksExist)]
	c.voteCarry.mu.Unlock()
	require.NotNil(t, depth)
	<-depth.done
	require.NoError(t, depth.err)
}

func TestPrefetchHeaderInfoRefreshesOnlyThePendingRead(t *testing.T) {
	l1 := &slowHeaderL1{}
	inst := l1.serve(t)
	c := &ContractCaller{voteCarry: newVoteCarry(), MainChainTimeout: time.Second}
	key := headerKeyOf(inst, 1, 256)
	var previous *carriedCall
	for range 3 {
		c.PrefetchHeaderInfo(1, inst, 256)
		c.voteCarry.mu.Lock()
		current := c.voteCarry.calls[key]
		c.voteCarry.mu.Unlock()
		require.NotNil(t, current)
		<-current.done
		require.NoError(t, current.err)
		require.Same(t, previous, current.previous)
		if previous != nil {
			require.NotSame(t, previous, current)
			require.Nil(t, previous.previous)
		}
		current.at = time.Now().Add(-4 * time.Second)
		previous = current
	}
	require.EqualValues(t, 3, l1.calls.Load())
}

func TestPrefetchCheckpointRootReservesVoteCapacity(t *testing.T) {
	header, err := json.Marshal(&ethTypes.Header{Number: big.NewInt(262), Difficulty: big.NewInt(1)})
	require.NoError(t, err)
	bor := &rpcStub{results: map[string]string{"eth_getBlockByNumber": string(header)}}
	c := &ContractCaller{BorChainTimeout: time.Second, BorChainClient: ethclient.NewClient(bor.client(t)), voteCarry: newVoteCarry()}
	for n := range uint64(carriedMaxPrefetch - 1) {
		c.voteCarry.calls[blocksExistKeyOf(n)] = &carriedCall{done: make(chan struct{})}
	}
	c.PrefetchCheckpointRoot(1, 256, 1024, 6)
	c.voteCarry.mu.Lock()
	depth := c.voteCarry.calls[(checkpointRead{1, 256, 1024, 6}).key(carryBlocksExist)]
	c.voteCarry.mu.Unlock()
	require.NotNil(t, depth)
	<-depth.done
	require.Equal(t, true, depth.val)
	require.Zero(t, c.carriedCountForTest(carryRootHash))
	require.EqualValues(t, 1, bor.calls.Load())
}

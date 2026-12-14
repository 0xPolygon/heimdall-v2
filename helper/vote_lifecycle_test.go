package helper

import (
	"context"
	"errors"
	"math/big"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cosmossdk.io/log"
	"github.com/ethereum/go-ethereum/common"
	ethTypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/stretchr/testify/require"
)

func TestInFlightReceiptUsesOriginalGeneration(t *testing.T) {
	var calls atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	h := hashN(941)
	s := newReceiptStore(func(context.Context) (uint64, error) { return 0, errNoFinalized }, func(ctx context.Context, h common.Hash) (*ethTypes.Receipt, error) {
		n := calls.Add(1)
		if n == 1 {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return &ethTypes.Receipt{TxHash: h, BlockHash: hashN(int(n)), BlockNumber: big.NewInt(int64(n))}, nil
	}, time.Second, func(s *receiptStore) {
		s.canonicalHash = func(context.Context, *big.Int) (common.Hash, error) { return hashN(99), nil }
	})
	t.Cleanup(s.close)
	s.newVote()
	first := s.request(h, laneVote)
	<-started
	s.newVote()
	require.Same(t, first, s.request(h, laneVote))
	close(release)
	r, _, err := waitFor(t, s, h, time.Second)
	require.NoError(t, err)
	require.Equal(t, hashN(2), r.BlockHash)
	require.EqualValues(t, 2, calls.Load())
}

func TestLargeFinalReceiptSurvivesMissedVote(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	s := newReceiptStore(func(context.Context) (uint64, error) { return 100, nil }, func(ctx context.Context, h common.Hash) (*ethTypes.Receipt, error) {
		calls.Add(1)
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return bigReceipt(h, receiptStoreMaxKeptBytes+1), nil
	}, time.Second)
	t.Cleanup(s.close)
	s.refreshFinalized()
	s.newVote()
	h := hashN(1)
	e := s.request(h, laneVote)
	_, _, err := waitFor(t, s, h, 20*time.Millisecond)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	close(release)
	<-e.done
	s.newVote()
	r, final, err := waitFor(t, s, h, 20*time.Millisecond)
	require.NoError(t, err)
	require.True(t, final)
	require.Len(t, r.Logs[0].Data, receiptStoreMaxKeptBytes+1)
	require.EqualValues(t, 1, calls.Load())
}

func TestFinalizedRefreshCoalescesConcurrentReads(t *testing.T) {
	var calls atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	s := &receiptStore{timeout: time.Second, fetchFinalized: func(ctx context.Context) (uint64, error) {
		if calls.Add(1) == 1 {
			close(entered)
		}
		select {
		case <-release:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
		return 99, nil
	}}
	var workers sync.WaitGroup
	workers.Go(s.refreshFinalized)
	<-entered
	workers.Go(s.refreshFinalized)
	require.Never(t, func() bool { return calls.Load() > 1 }, 50*time.Millisecond, time.Millisecond)
	close(release)
	workers.Wait()
	require.EqualValues(t, 1, calls.Load())
	n, err := s.finalized()
	require.NoError(t, err)
	require.EqualValues(t, 99, n)
}

func TestClosedCallerReleasesVoteWork(t *testing.T) {
	started := make(chan struct{})
	s := newReceiptStore(func(context.Context) (uint64, error) { return 0, nil }, func(ctx context.Context, _ common.Hash) (*ethTypes.Receipt, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}, time.Minute)
	c := &ContractCaller{receipts: s, receiptsOnce: new(sync.Once), voteCarry: newVoteCarry()}
	c.receiptsOnce.Do(func() {})
	entry := s.request(hashN(1), laneVote)
	<-started
	c.voteCarry.watchRetry(validatorKeyOf(nil, 1), func() {})
	c.CloseVoteReads()
	c.CloseVoteReads()
	<-entry.done
	require.ErrorIs(t, entry.err, context.Canceled)
	require.Empty(t, c.voteCarry.retries)
	require.Nil(t, s.request(hashN(2), laneVote))
	require.False(t, c.AllowMempoolRead("a"))
}

func TestSpeculativeAuxiliaryAdmissionAndCooldown(t *testing.T) {
	c := &ContractCaller{voteCarry: newVoteCarry()}
	t.Cleanup(c.CloseVoteReads)
	budget := c.voteCarry.admission
	budget.spec = tokenBucket{tokens: 2, burst: 2, last: time.Now()}
	budget.senderRate, budget.senderBurst = 0, 1
	require.True(t, c.AllowMempoolRead("0xA"))
	require.False(t, c.AllowMempoolRead("a"))
	require.True(t, c.AllowMempoolRead("B"))
	require.False(t, c.AllowMempoolRead("C"))
	for _, readErr := range []error{nil, errors.New("RPC unavailable")} {
		key := carryKey{kind: carryHeader, a: 1}
		if readErr != nil {
			key.a++
		}
		var calls atomic.Int32
		read := func(context.Context) (bool, error) { calls.Add(1); return false, readErr }
		first := startCarried(c, key, true, time.Second, blocksExist, read)
		<-first.done
		require.Same(t, first, startCarried(c, key, true, time.Second, blocksExist, read))
		_, err := voteCall(WithVoteReceipts(context.Background()), c, key, time.Second, blocksExist, read)
		require.ErrorIs(t, err, readErr)
		require.EqualValues(t, 2, calls.Load())
	}
}

func TestLargeFinalReceiptKeepsOnlyRequestedEvents(t *testing.T) {
	h := hashN(88)
	release := make(chan struct{})
	var calls atomic.Int32
	s := newReceiptStore(func(context.Context) (uint64, error) { return 100, nil }, func(ctx context.Context, h common.Hash) (*ethTypes.Receipt, error) {
		calls.Add(1)
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		r := bigReceipt(h, receiptStoreMaxKeptBytes+1)
		r.Logs = append(r.Logs, &ethTypes.Log{Index: 7, Data: []byte("side event")}, &ethTypes.Log{Index: 9, Data: []byte("other event")})
		return r, nil
	}, time.Second, func(s *receiptStore) { s.maxBytes = 4096 })
	c := &ContractCaller{receipts: s, receiptsOnce: new(sync.Once), prefetchMu: new(sync.RWMutex)}
	c.receiptsOnce.Do(func() {})
	t.Cleanup(c.CloseVoteReads)
	s.refreshFinalized()
	index := uint64(7)
	params := ReceiptValidationParams{TxHash: h.Bytes(), MsgBlockNumber: 90, LogIndex: &index}
	ctx, cancel := voteCtx(25 * time.Millisecond)
	defer cancel()
	s.newVote()
	e := s.request(h, laneVote)
	require.Nil(t, FetchAndValidateReceipt(ctx, c, params, log.NewNopLogger()))
	close(release)
	<-e.done
	s.newVote()
	r := FetchAndValidateReceipt(WithVoteReceipts(context.Background()), c, params, log.NewNopLogger())
	require.NotNil(t, r)
	require.Len(t, r.Logs, 1)
	require.Equal(t, []byte("side event"), r.Logs[0].Data)
	require.EqualValues(t, 1, calls.Load())
	s.mu.Lock()
	bytes := s.bytes
	s.mu.Unlock()
	require.LessOrEqual(t, bytes, 4096)
	// An unrequested log cannot be reported missing from the filtered receipt.
	index = 9
	r = FetchAndValidateReceipt(WithVoteReceipts(context.Background()), c, params, log.NewNopLogger())
	require.NotNil(t, r)
	require.EqualValues(t, 2, calls.Load())
	r, _, err, ok := s.wait(context.Background(), h)
	require.True(t, ok)
	require.NoError(t, err)
	require.Len(t, r.Logs, 3)
	require.EqualValues(t, 3, calls.Load())
}

func TestSelectedReceiptPreservesMalformedLogs(t *testing.T) {
	r := &ethTypes.Receipt{Logs: []*ethTypes.Log{{Index: 7}, nil}}
	selected := selectReceiptLogs(r, map[uint64]struct{}{7: {}})
	require.Equal(t, []*ethTypes.Log{nil}, selected.Logs)
	require.Len(t, r.Logs, 2)
}

func TestAuxiliaryAndReceiptShareTokens(t *testing.T) {
	c := newRoundCaller(t, &roundL1{receiptBlock: 80})
	c.receiptsOnce = new(sync.Once)
	c.voteCarry = newVoteCarry()
	c.MainChainURL = "http://127.0.0.1"
	t.Cleanup(c.CloseVoteReads)
	s := c.receiptStore()
	s.setSpecRate(0, 2)
	s.setSenderRate(0, 1)
	require.True(t, c.AllowMempoolRead("0xA"))
	require.False(t, c.RequestSpeculativeReceipts([]common.Hash{hashN(1)}, "a"))
	require.True(t, c.RequestSpeculativeReceipts([]common.Hash{hashN(2)}, "b"))
	require.False(t, c.AllowMempoolRead("c"))
	require.True(t, c.RequestVoteReceipts([]common.Hash{hashN(3)}, time.Now().Add(time.Second)))
}

func TestLargeFinalReceiptByteBoundaries(t *testing.T) {
	h := hashN(23)
	threshold := bigReceipt(h, receiptStoreMaxKeptBytes-receiptSize(bigReceipt(h, 0)))
	require.Equal(t, receiptStoreMaxKeptBytes, receiptSize(threshold))
	s := &receiptStore{now: time.Now, maxBytes: 2 * receiptStoreMaxKeptBytes, entries: make(map[common.Hash]*receiptEntry)}
	spec := &receiptEntry{speculative: true}
	s.recordLocked(spec, threshold, nil, true)
	require.True(t, spec.final)
	e := &receiptEntry{}
	for i := range uint64(65) {
		e.requestLog(i)
	}
	require.Len(t, e.logIndices, 64)
	s.publishReceiptLocked(h, e, threshold, nil, true)
	require.False(t, e.partial)
	require.Same(t, threshold, e.receipt)
	require.Len(t, s.entries, 0)
	s.bytes = 0
	require.True(t, s.reserveBytesLocked(s.maxBytes, false))
	require.False(t, s.reserveBytesLocked(s.maxBytes+1, false))
	e = &receiptEntry{}
	e.requestLog(7)
	large := bigReceipt(h, receiptStoreMaxKeptBytes+1)
	large.Logs = append(large.Logs, &ethTypes.Log{Index: 7})
	compact := selectReceiptLogs(large, e.logIndices)
	s.maxBytes = receiptSize(compact) + 32
	s.publishReceiptLocked(h, e, large, nil, true)
	require.Equal(t, s.maxBytes, s.bytes)
	require.True(t, s.entries[h].partial)
	require.Equal(t, s.bytes, s.entries[h].size)
	require.Empty(t, e.logIndices)
}

func TestVoteReadAdmissionForPendingWork(t *testing.T) {
	c := &ContractCaller{voteCarry: newVoteCarry()}
	t.Cleanup(c.CloseVoteReads)
	call := func(context.Context) (bool, error) { return true, nil }
	for _, k := range []carryKind{carryValidator, carryBorHead, carryMainHead, carryHeader, carryRootHash, carryBlocksExist} {
		key := carryKey{kind: k}
		trackVoteRetry(c, key, nil, time.Second, blocksExist, call)
		_, found := c.voteCarry.retries[key]
		require.Equal(t, k == carryValidator || k == carryBorHead || k == carryMainHead, found)
	}
	require.WithinDuration(t, time.Now(), CheckpointReadTime(context.Background(), false), time.Second)
	require.True(t, CheckpointReadTime(WithVoteReceipts(context.Background()), false).IsZero())
	require.GreaterOrEqual(t, voteRetryHorizon(), DefaultSHStakeUpdateInterval+time.Hour)
}

func TestVoteReadSuccessStartsPendingWatch(t *testing.T) {
	c := &ContractCaller{voteCarry: newVoteCarry()}
	t.Cleanup(c.CloseVoteReads)
	ctx := WithVoteReceipts(context.Background())
	key := validatorKeyOf(nil, 2)
	call := func(context.Context) (bool, error) { return true, nil }
	_, err := voteCall(ctx, c, key, time.Second, blocksExist, call)
	require.NoError(t, err)
	require.Contains(t, c.voteCarry.retries, key)
	cp := checkpointRead{1, 5, 16, 2}
	ctx = WithCheckpointRead(ctx, 1, 5, 16, 2)
	_, err = voteCall(ctx, c, blocksExistKeyOf(7), time.Second, blocksExist, call)
	require.NoError(t, err)
	require.Contains(t, c.voteCarry.retries, cp.key(carryRootHash))
}

func TestReceiptIdleRefresherFollowsPendingEvidence(t *testing.T) {
	calls := make(chan struct{}, 4)
	h := hashN(7)
	s := &receiptStore{timeout: time.Second, quit: make(chan struct{}), wake: make(chan struct{}, 1),
		entries:        map[common.Hash]*receiptEntry{h: {candidate: &ethTypes.Receipt{BlockHash: h, BlockNumber: big.NewInt(100)}}},
		fetchFinalized: func(context.Context) (uint64, error) { calls <- struct{}{}; return 120, nil }}
	s.proofState.head = func(context.Context) (*ethTypes.Header, error) { return nil, nil }
	s.idleAfter.Store(-1)
	done := make(chan struct{})
	go func() { defer close(done); s.refresher() }()
	defer func() { close(s.quit); <-done }()
	select {
	case <-calls:
	case <-time.After(time.Second):
		t.Fatal("outstanding receipt lost its background refresh")
	}
	s.mu.Lock()
	delete(s.entries, h)
	s.mu.Unlock()
	s.wake <- struct{}{}
	select {
	case <-calls:
		t.Fatal("idle refresher polled without pending work")
	case <-time.After(35 * time.Millisecond):
	}
}

func TestVoteReadCooldownForPartialErrors(t *testing.T) {
	c := &ContractCaller{voteCarry: newVoteCarry()}
	t.Cleanup(c.CloseVoteReads)
	key := carryKey{kind: carryHeader}
	read := func(context.Context) (bool, error) { return true, errors.New("incomplete response") }
	first := startCarried(c, key, true, time.Second, blocksExist, read)
	<-first.done
	require.Same(t, first, startCarried(c, key, true, time.Second, blocksExist, read))
	vc := c.voteCarry
	vc.mu.Lock()
	vc.roomLocked(carryHeader, true)
	_, kept := vc.calls[key]
	first.at = first.at.Add(-2 * time.Second)
	vc.roomLocked(carryHeader, true)
	_, expired := vc.calls[key]
	vc.mu.Unlock()
	require.True(t, kept)
	require.False(t, expired)
}

func TestVoteReadPinsFirstTipUntilRoundEnd(t *testing.T) {
	c := &ContractCaller{MainChainClient: scriptedStakeHeaders(t, 20, 21, 22, 23), MainChainTimeout: time.Second, prefetchMu: new(sync.RWMutex)}
	ctx := WithVoteReceipts(context.Background())
	c.BeginPrefetchRound()
	initial := c.snapshotPrefetchRound()
	for range 2 {
		head, err := c.latestHeaderForRound(ctx, initial)
		require.NoError(t, err)
		require.EqualValues(t, 20, head.Number.Uint64())
	}
	c.EndPrefetchRound()
	c.BeginPrefetchRound()
	defer c.EndPrefetchRound()
	late, err := c.latestHeaderForRound(ctx, initial)
	require.NoError(t, err)
	require.EqualValues(t, 22, late.Number.Uint64())
	require.Nil(t, c.snapshotPrefetchRound().latest)
	head, err := c.voteMainHead(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 23, head.Number.Uint64())
}

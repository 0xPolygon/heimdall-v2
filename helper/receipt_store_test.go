package helper

import (
	"context"
	"errors"
	"math/big"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	ethTypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/stretchr/testify/require"
)

type fakeL1 struct {
	mu        sync.Mutex
	finalized uint64
	block     uint64
	delay     time.Duration
	finDelay  time.Duration
	fail      bool
	slowFor   map[common.Hash]bool            // only these hashes take delay (nil: all)
	slowOnce  map[common.Hash]bool            // only the first fetch of these hashes takes delay
	delays    map[common.Hash][]time.Duration // per-call delays for a hash, used in order
	cancelled atomic.Int32                    // fetches that ended because their ctx ended
	noPrime   bool                            // start with no known finalized number
	fetched   atomic.Int32
	finCalls  atomic.Int32
}

func (f *fakeL1) store(t *testing.T) *receiptStore {
	t.Helper()
	s := newReceiptStore(
		func(ctx context.Context) (uint64, error) {
			f.finCalls.Add(1)
			f.mu.Lock()
			d := f.finDelay
			f.mu.Unlock()
			select {
			case <-time.After(d):
			case <-ctx.Done():
				return 0, ctx.Err()
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.finalized, nil
		},
		func(ctx context.Context, h common.Hash) (*ethTypes.Receipt, error) {
			f.fetched.Add(1)
			f.mu.Lock()
			delay, fail, block, slowFor := f.delay, f.fail, f.block, f.slowFor
			once := f.slowOnce != nil && f.slowOnce[h]
			if once {
				delete(f.slowOnce, h)
			}
			perCall, hasPerCall := time.Duration(0), false
			if q := f.delays[h]; len(q) > 0 {
				perCall, hasPerCall = q[0], true
				f.delays[h] = q[1:]
			}
			f.mu.Unlock()
			if hasPerCall || once || (f.slowOnce == nil && f.delays == nil && (slowFor == nil || slowFor[h])) {
				if hasPerCall {
					delay = perCall
				}
				select {
				case <-time.After(delay):
				case <-ctx.Done():
					f.cancelled.Add(1)
					return nil, ctx.Err()
				}
			}
			if fail {
				return nil, errors.New("rpc down")
			}
			return &ethTypes.Receipt{TxHash: h, BlockNumber: new(big.Int).SetUint64(block)}, nil
		},
		5*time.Second,
	)
	t.Cleanup(s.close)
	if !f.noPrime {
		s.refreshFinalized()
	}
	return s
}

func (f *fakeL1) set(fn func(f *fakeL1)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

func waitFor(t *testing.T, s *receiptStore, h common.Hash, d time.Duration) (*ethTypes.Receipt, bool, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	r, final, err, ok := s.wait(ctx, h)
	require.True(t, ok)
	return r, final, err
}

func hashN(i int) common.Hash { return common.BigToHash(big.NewInt(int64(i + 1))) }

// A vote whose window closes first must not cancel the fetch: the next height gets the receipt
// from the store, already proven final, without a new L1 call.
func TestReceiptStore_FetchOutlivesTheVoteWindow(t *testing.T) {
	l1 := &fakeL1{finalized: 100, block: 90, delay: 300 * time.Millisecond}
	s := l1.store(t)
	h := hashN(0)

	_, _, err := waitFor(t, s, h, 50*time.Millisecond)
	require.ErrorIs(t, err, context.DeadlineExceeded, "the first vote's window closes before L1 answers")

	require.Eventually(t, func() bool {
		r, final, err := waitFor(t, s, h, 10*time.Millisecond)
		return err == nil && r != nil && final
	}, 2*time.Second, 20*time.Millisecond, "the fetch keeps running and a later height reads it")
	require.Equal(t, int32(1), l1.fetched.Load(), "one L1 fetch in total")
}

func TestReceiptStore_DedupesRequests(t *testing.T) {
	l1 := &fakeL1{finalized: 100, block: 90, delay: 50 * time.Millisecond}
	s := l1.store(t)
	h := hashN(1)
	for range 20 {
		require.NotNil(t, s.request(h, laneSpeculative))
		require.NotNil(t, s.request(h, laneVote))
	}
	_, _, err := waitFor(t, s, h, time.Second)
	require.NoError(t, err)
	require.Equal(t, int32(1), l1.fetched.Load())
}

func TestReceiptStore_FetchesInParallel(t *testing.T) {
	l1 := &fakeL1{finalized: 100, block: 90, delay: 100 * time.Millisecond}
	s := l1.store(t)
	start := time.Now()
	for i := range 50 {
		require.NotNil(t, s.request(hashN(i), laneVote))
	}
	for i := range 50 {
		_, _, err := waitFor(t, s, hashN(i), 2*time.Second)
		require.NoError(t, err)
	}
	require.Less(t, time.Since(start), 600*time.Millisecond, "50 hashes at 100ms each must not be fetched one after another")
}

// One huge, slow receipt (thousands of logs) must not hold the small ones fetched with it.
func TestReceiptStore_SlowReceiptDoesNotHoldOthers(t *testing.T) {
	slow := hashN(300)
	l1 := &fakeL1{finalized: 100, block: 90, delay: 2 * time.Second, slowFor: map[common.Hash]bool{slow: true}}
	s := l1.store(t)
	require.NotNil(t, s.request(slow, laneVote))
	for i := range 10 {
		require.NotNil(t, s.request(hashN(301+i), laneVote))
	}
	for i := range 10 {
		_, _, err := waitFor(t, s, hashN(301+i), 300*time.Millisecond)
		require.NoError(t, err, "small receipts are ready while the big one is still loading")
	}
}

// A backlog of speculative work (honest mempool or spam) must not delay the block being voted on.
func TestReceiptStore_VoteLaneBeatsSpeculativeBacklog(t *testing.T) {
	l1 := &fakeL1{finalized: 100, block: 90, delay: 200 * time.Millisecond}
	s := l1.store(t)
	for i := range receiptStoreSpecQueue {
		s.request(hashN(i), laneSpeculative)
	}
	start := time.Now()
	_, _, err := waitFor(t, s, hashN(100000), 2*time.Second)
	require.NoError(t, err)
	require.Less(t, time.Since(start), 2*l1.delay, "the vote hash does not wait for the backlog")
}

// A hash first queued as speculative and then needed by the vote moves to the vote lane.
func TestReceiptStore_VotePromotesQueuedSpeculativeHash(t *testing.T) {
	l1 := &fakeL1{finalized: 100, block: 90, delay: 200 * time.Millisecond}
	s := l1.store(t)
	for i := range receiptStoreSpecQueue - 1 {
		s.request(hashN(i), laneSpeculative)
	}
	last := hashN(receiptStoreSpecQueue - 1)
	require.NotNil(t, s.request(last, laneSpeculative))

	start := time.Now()
	_, _, err := waitFor(t, s, last, 2*time.Second)
	require.NoError(t, err)
	require.Less(t, time.Since(start), 2*l1.delay, "promoted to the vote lane, not served at the end of the backlog")
}

// A vote that needs a hash still queued as speculative, when the vote lane cannot take it, is
// told to use its own path instead of waiting behind the speculative queue.
func TestReceiptStore_FailedPromotionIsRefused(t *testing.T) {
	l1 := &fakeL1{finalized: 100, block: 90, delay: time.Hour}
	s := l1.store(t)
	for i := range receiptStoreWorkers + receiptStoreVoteQueue + 50 {
		s.request(hashN(1000+i), laneVote)
	}
	spec := hashN(9000)
	require.NotNil(t, s.request(spec, laneSpeculative), "speculative lane still has room")
	require.Nil(t, s.request(spec, laneVote), "promotion impossible: the vote must fall back")
}

// Vote-only workers stay free for the vote even when every shared worker is busy with slow
// speculative calls.
func TestReceiptStore_VoteWorkersAreReserved(t *testing.T) {
	l1 := &fakeL1{finalized: 100, block: 90, delay: 300 * time.Millisecond}
	s := l1.store(t)
	for i := range receiptStoreSpecQueue {
		s.request(hashN(2000+i), laneSpeculative)
	}
	time.Sleep(20 * time.Millisecond) // let the shared workers start their slow calls
	start := time.Now()
	_, _, err := waitFor(t, s, hashN(3000), 2*time.Second)
	require.NoError(t, err)
	require.Less(t, time.Since(start), l1.delay+150*time.Millisecond, "a vote-only worker takes it at once")
}

// Vote work queued by an older vote does not delay the current vote's work.
func TestReceiptStore_OlderVoteWorkIsDemoted(t *testing.T) {
	l1 := &fakeL1{finalized: 100, block: 90, delay: 300 * time.Millisecond}
	s := l1.store(t)
	s.newVote()
	for i := range 60 {
		require.NotNil(t, s.request(hashN(4000+i), laneVote))
	}
	s.newVote()
	start := time.Now()
	_, _, err := waitFor(t, s, hashN(5000), 3*time.Second)
	require.NoError(t, err)
	// Without demotion the 60 older hashes take 4 rounds of 16 workers (~1.2s) first.
	require.Less(t, time.Since(start), 2*l1.delay+150*time.Millisecond, "older vote work is served after the current vote")
}

// A queue slot left for an entry that was finished and replaced must not claim the new entry.
func TestReceiptStore_StaleQueueItemDoesNotClaimNewEntry(t *testing.T) {
	l1 := &fakeL1{finalized: 100, block: 90}
	s := l1.store(t)
	h := hashN(6000)
	old := &receiptEntry{done: make(chan struct{})}
	fresh := &receiptEntry{done: make(chan struct{})}
	s.mu.Lock()
	s.entries[h] = fresh
	s.mu.Unlock()

	s.fetchOne(queueItem{h: h, e: old})
	s.mu.Lock()
	defer s.mu.Unlock()
	require.Equal(t, stateQueued, fresh.state, "the stale slot must not start the new entry")
	require.Equal(t, int32(0), l1.fetched.Load())
}

// A receipt above the finalized block may still be reorged out, so it is served to the current
// waiter (the side handler then rejects it as not final) but never kept.
func TestReceiptStore_NonFinalReceiptIsNotKept(t *testing.T) {
	l1 := &fakeL1{finalized: 100, block: 101}
	s := l1.store(t)
	h := hashN(2)

	r, final, err := waitFor(t, s, h, time.Second)
	require.NoError(t, err)
	require.False(t, final)
	require.Equal(t, uint64(101), r.BlockNumber.Uint64())

	s.newVote()
	_, _, err = waitFor(t, s, h, time.Second)
	require.NoError(t, err)
	require.Equal(t, int32(2), l1.fetched.Load(), "a non-final receipt must be fetched again by the next vote")
}

// Cold start: with no finalized number yet a fetch does not wait for one; the receipt is served
// without a final claim, and once the refresher has a number later fetches are final.
func TestReceiptStore_ColdStartNeverBlocks(t *testing.T) {
	l1 := &fakeL1{finalized: 100, block: 90, noPrime: true, finDelay: 300 * time.Millisecond}
	s := l1.store(t)
	start := time.Now()
	r, final, err := waitFor(t, s, hashN(3), time.Second)
	require.NoError(t, err)
	require.NotNil(t, r)
	require.False(t, final, "no finalized number yet: no final claim")
	require.Less(t, time.Since(start), 100*time.Millisecond, "the fetch does not wait for the finalized lookup")

	require.Eventually(t, func() bool {
		s.newVote() // a non-final result is kept for its vote only
		_, final, err := waitFor(t, s, hashN(4), 100*time.Millisecond)
		return err == nil && final
	}, 3*time.Second, 50*time.Millisecond)
}

// A wrong, too-high finalized number must not survive its correction: a final claim made with it
// is revoked as soon as the corrected (lower) number is known.
func TestReceiptStore_FinalClaimRevokedAfterCorrection(t *testing.T) {
	l1 := &fakeL1{finalized: 1_000_000, block: 150}
	s := l1.store(t)
	h := hashN(7000)
	_, final, err := waitFor(t, s, h, time.Second)
	require.NoError(t, err)
	require.True(t, final, "with the wrong number the receipt looks final")

	l1.set(func(f *fakeL1) { f.finalized = 100 })
	s.refreshFinalized()
	n, err := s.finalized()
	require.NoError(t, err)
	require.Equal(t, uint64(100), n, "the latest answer is used, also when lower")

	_, final, err = waitFor(t, s, h, time.Second)
	require.NoError(t, err)
	require.False(t, final, "the kept claim is re-checked and revoked")

	// The finalized height recovers past the receipt, but the canonical block at that height
	// changed: the revoked receipt must not come back as final, it is fetched again.
	l1.set(func(f *fakeL1) { f.finalized, f.block = 1_000, 160 })
	s.refreshFinalized()
	s.newVote()
	r, final, err := waitFor(t, s, h, time.Second)
	require.NoError(t, err)
	require.True(t, final)
	require.Equal(t, uint64(160), r.BlockNumber.Uint64(), "a fresh receipt, not the revoked one")
}

// A hedge result from an older vote that is not final must not be kept for a newer vote when the
// original fetch fails: only the vote that fetched it may read it.
func TestReceiptStore_OldHedgeNotAdoptedForNewerVote(t *testing.T) {
	l1 := &fakeL1{finalized: 100, block: 90}
	s := l1.store(t)
	h := hashN(70000)
	s.newVote()
	hc := &hedgeCall{done: make(chan struct{}), gen: s.voteGen.Load(), receipt: &ethTypes.Receipt{BlockNumber: big.NewInt(101)}}
	close(hc.done)
	s.newVote()
	e := &receiptEntry{done: make(chan struct{}), state: stateInFlight, fromSpeculative: true, hedge: hc, voteGen: s.voteGen.Load()}
	s.mu.Lock()
	s.entries[h] = e
	s.mu.Unlock()
	s.finish(h, e, nil, errors.New("rpc down"), 100, nil)
	s.mu.Lock()
	defer s.mu.Unlock()
	require.Error(t, e.err, "the older vote's non-final hedge is not adopted")
	require.False(t, e.keptForVote)
}

// After start, a stuck finalized endpoint must not delay any receipt: fetches use the last known
// number while the refresher keeps trying in the background.
func TestReceiptStore_StuckFinalizedDoesNotBlockReceipts(t *testing.T) {
	l1 := &fakeL1{finalized: 100, block: 90}
	s := l1.store(t)
	l1.set(func(f *fakeL1) { f.finDelay = time.Hour })

	for i := range 8 {
		require.NotNil(t, s.request(hashN(200+i), laneVote))
	}
	for i := range 8 {
		r, final, err := waitFor(t, s, hashN(200+i), 200*time.Millisecond)
		require.NoError(t, err, "receipts arrive inside a vote window")
		require.NotNil(t, r)
		require.True(t, final, "the last known finalized number still proves block 90")
	}
}

// A failed fetch absorbs repeated speculative requests (junk hashes are fetched once), while a
// vote always fetches again.
func TestReceiptStore_NegativeResultOnlyBlocksSpeculative(t *testing.T) {
	l1 := &fakeL1{finalized: 100, block: 90, fail: true}
	s := l1.store(t)
	h := hashN(4)
	e := s.request(h, laneSpeculative)
	require.NotNil(t, e)
	<-e.done
	require.Error(t, e.err)

	for range 10 {
		require.Same(t, e, s.request(h, laneSpeculative), "speculative requests reuse the negative result")
	}
	require.Equal(t, int32(1), l1.fetched.Load())

	l1.set(func(f *fakeL1) { f.fail = false })
	r, _, err := waitFor(t, s, h, time.Second)
	require.NoError(t, err, "the vote fetches again")
	require.NotNil(t, r)
}

// A vote that joined a speculative fetch which then failed (e.g. it ran before the L1 node had
// the tx) fetches once more for itself instead of voting on that error.
func TestReceiptStore_VoteRetriesFailedSpeculativeFetchOnce(t *testing.T) {
	l1 := &fakeL1{finalized: 100, block: 90, fail: true, delay: 100 * time.Millisecond}
	s := l1.store(t)
	h := hashN(8000)
	require.NotNil(t, s.request(h, laneSpeculative))
	time.Sleep(20 * time.Millisecond) // the speculative fetch is in flight with fail=true
	l1.set(func(f *fakeL1) { f.fail = false })

	r, _, err := waitFor(t, s, h, time.Second)
	require.NoError(t, err)
	require.NotNil(t, r)
	require.Equal(t, int32(2), l1.fetched.Load())
}

func TestReceiptStore_ExpiredEntryIsFetchedAgain(t *testing.T) {
	l1 := &fakeL1{finalized: 100, block: 90}
	s := l1.store(t)
	var mu sync.Mutex
	now := time.Now()
	s.mu.Lock()
	s.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	s.mu.Unlock()
	h := hashN(5)
	_, _, err := waitFor(t, s, h, time.Second)
	require.NoError(t, err)

	mu.Lock()
	now = now.Add(receiptStoreTTL + time.Second)
	mu.Unlock()
	_, _, err = waitFor(t, s, h, time.Second)
	require.NoError(t, err)
	require.Equal(t, int32(2), l1.fetched.Load())
}

// Spam guard: a full lane refuses new work instead of growing or blocking the caller, and a
// full speculative lane does not stop vote requests.
func TestReceiptStore_FullLaneRefusesWithoutBlocking(t *testing.T) {
	l1 := &fakeL1{finalized: 100, block: 90, delay: time.Hour}
	s := l1.store(t)
	start := time.Now()
	accepted := 0
	for i := range receiptStoreSpecQueue + 1000 {
		if s.request(hashN(i), laneSpeculative) != nil {
			accepted++
		}
	}
	require.Less(t, time.Since(start), time.Second, "request must never block")
	require.LessOrEqual(t, accepted, receiptStoreSpecQueue+receiptStoreWorkers)
	require.NotNil(t, s.request(hashN(999999), laneVote), "the vote lane still takes work")
}

// After the vote window closes, a receipt the store already holds is still returned, so the
// vote keeps the txs whose receipts arrived in time.
func TestReceiptStore_ReadyReceiptWinsOverExpiredCtx(t *testing.T) {
	l1 := &fakeL1{finalized: 100, block: 90}
	s := l1.store(t)
	h := hashN(400)
	_, _, err := waitFor(t, s, h, time.Second)
	require.NoError(t, err)

	expired, cancel := context.WithCancel(context.Background())
	cancel()
	for range 50 {
		r, final, err, ok := s.wait(expired, h)
		require.True(t, ok)
		require.NoError(t, err)
		require.True(t, final)
		require.NotNil(t, r)
	}
}

func bytesMatch(t *testing.T, s *receiptStore) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	sum := 0
	for _, e := range s.entries {
		if e.final {
			sum += e.size
		}
	}
	require.Equal(t, sum, s.bytes, "bytes must match the kept entries")
}

// Eviction under byte pressure must never remove the entry being completed, and the byte count
// must always equal the sizes of the kept entries.
func TestReceiptStore_EvictionKeepsCompletingEntryAndBytes(t *testing.T) {
	l1 := &fakeL1{finalized: 100, block: 90}
	s := l1.store(t)
	var mu sync.Mutex
	now := time.Now()
	s.mu.Lock()
	s.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	size := receiptSize(&ethTypes.Receipt{})
	s.maxBytes = 2*size + size/2
	s.mu.Unlock()

	for i := range 2 {
		_, final, err := waitFor(t, s, hashN(500+i), time.Second)
		require.NoError(t, err)
		require.True(t, final)
	}
	mu.Lock()
	now = now.Add(receiptStoreTTL + time.Second)
	mu.Unlock()

	h := hashN(510)
	_, final, err := waitFor(t, s, h, time.Second)
	require.NoError(t, err)
	require.True(t, final)
	s.mu.Lock()
	e, ok := s.entries[h]
	s.mu.Unlock()
	require.True(t, ok, "the completing entry must stay in the store")
	require.True(t, e.final)
	bytesMatch(t, s)
}

// Speculative receipts use at most 7/8 of the byte budget, and a vote result may evict them, so
// mempool traffic cannot stop the store from keeping the receipts votes need.
func TestReceiptStore_VoteBytesBeatSpeculative(t *testing.T) {
	l1 := &fakeL1{finalized: 100, block: 90}
	s := l1.store(t)
	size := receiptSize(&ethTypes.Receipt{})
	s.mu.Lock()
	s.maxBytes = 8 * size
	s.mu.Unlock()

	for i := range 10 {
		e := s.request(hashN(600+i), laneSpeculative)
		require.NotNil(t, e)
		<-e.done
	}
	s.mu.Lock()
	require.LessOrEqual(t, s.bytes, 7*size, "speculative receipts use at most 7/8 of the budget")
	s.mu.Unlock()

	for i := range 8 {
		_, final, err := waitFor(t, s, hashN(700+i), time.Second)
		require.NoError(t, err)
		require.True(t, final)
		s.mu.Lock()
		e, ok := s.entries[hashN(700+i)]
		s.mu.Unlock()
		require.True(t, ok && e.final, "vote receipts are kept, evicting speculative ones")
	}
	bytesMatch(t, s)
}

func TestReceiptStore_VoteCtxMarker(t *testing.T) {
	require.False(t, isVoteReceiptsCtx(context.Background()))
	require.True(t, isVoteReceiptsCtx(WithVoteReceipts(context.Background())))
}

// Speculative (mempool) fetches are capped per second: whatever enters the mempool, the
// background L1 load it causes stays bounded. Votes are never limited.
func TestReceiptStore_SpeculativeRateIsLimited(t *testing.T) {
	l1 := &fakeL1{finalized: 100, block: 90, delay: time.Hour}
	s := l1.store(t)
	s.setSpecRate(10, 5)
	accepted := 0
	for i := range 50 {
		if s.request(hashN(20000+i), laneSpeculative) != nil {
			accepted++
		}
	}
	require.LessOrEqual(t, accepted, 6, "only the burst (plus what refilled) is accepted")
	require.GreaterOrEqual(t, accepted, 5, "the burst itself is accepted")
	for i := range 20 {
		require.NotNil(t, s.request(hashN(21000+i), laneVote), "the vote lane is not rate limited")
	}
}

// A speculative result the store does not keep (not final yet, or too big for the byte budget)
// must not be fetched again by the next speculative request for the same hash: otherwise new
// mempool txs could make validators download the same (huge) receipt over and over. A vote
// still fetches it.
func TestReceiptStore_UnkeptSpeculativeResultCoolsDown(t *testing.T) {
	for name, setup := range map[string]func(f *fakeL1, s *receiptStore){
		"not final": func(f *fakeL1, _ *receiptStore) { f.block = 101 },
		"too big":   func(_ *fakeL1, s *receiptStore) { s.maxBytes = 100 },
	} {
		t.Run(name, func(t *testing.T) {
			l1 := &fakeL1{finalized: 100, block: 90}
			s := l1.store(t)
			l1.set(func(f *fakeL1) { setup(f, s) })
			h := hashN(22000)
			e := s.request(h, laneSpeculative)
			require.NotNil(t, e)
			<-e.done
			for range 10 {
				require.Nil(t, s.request(h, laneSpeculative), "cooling down: no new speculative fetch")
			}
			require.Equal(t, int32(1), l1.fetched.Load())

			_, _, err := waitFor(t, s, h, time.Second)
			require.NoError(t, err)
			require.Equal(t, int32(2), l1.fetched.Load(), "the vote fetches it")
		})
	}
}

// When the speculative queue is full (e.g. mempool spam), older vote work cannot be moved behind
// it. It must still not run before the current vote's work: stale vote work is dropped, and a
// hash the current vote asks for again gets a slot of the current vote.
func TestReceiptStore_FullSpeculativeQueueDoesNotLetOldVoteWorkFirst(t *testing.T) {
	l1 := &fakeL1{finalized: 100, block: 90, delay: 300 * time.Millisecond}
	s := l1.store(t)
	s.newVote()
	for i := range 60 {
		require.NotNil(t, s.request(hashN(23000+i), laneVote))
	}
	for i := range receiptStoreSpecQueue + receiptStoreWorkers {
		s.request(hashN(24000+i), laneSpeculative)
	}
	s.newVote()

	start := time.Now()
	_, _, err := waitFor(t, s, hashN(23000+59), 3*time.Second)
	require.NoError(t, err, "the current vote needs an old hash again")
	// Running the 59 older items first takes 4 rounds of the workers (~1.2s).
	require.Less(t, time.Since(start), 2*l1.delay+150*time.Millisecond, "served for the current vote, not after the old work")

	_, _, err = waitFor(t, s, hashN(23000+30), 3*time.Second)
	require.NoError(t, err, "a dropped stale hash is fetched again when a vote needs it")
}

// A vote that joins a speculative fetch still in flight must not depend on it alone: that call
// may be stuck (up to the 5s RPC timeout) while the vote has a ~250ms window. After a short wait
// the vote starts its own call and uses whichever answers first.
func TestReceiptStore_VoteHedgesSlowSpeculativeFetch(t *testing.T) {
	h := hashN(25000)
	l1 := &fakeL1{finalized: 100, block: 90, delay: 3 * time.Second, slowOnce: map[common.Hash]bool{h: true}}
	s := l1.store(t)
	require.NotNil(t, s.request(h, laneSpeculative))
	time.Sleep(20 * time.Millisecond) // the speculative call is in flight and stuck

	start := time.Now()
	r, final, err := waitFor(t, s, h, 250*time.Millisecond)
	require.NoError(t, err, "the vote's own call answers inside the window")
	require.NotNil(t, r)
	require.True(t, final, "finality is classified the same way")
	require.Less(t, time.Since(start), voteHedgeAfter+100*time.Millisecond)
}

// A hash queued by an older vote that the current vote needs again, when the vote queue is full
// and cannot give it a current slot: the vote must be told to use its own path, not silently
// join work that may be demoted behind the speculative queue.
func TestReceiptStore_FullVoteQueueRefusesOldVoteSlot(t *testing.T) {
	l1 := &fakeL1{finalized: 100, block: 90, delay: time.Hour}
	s := l1.store(t)
	s.newVote()
	for i := range receiptStoreWorkers {
		require.NotNil(t, s.request(hashN(26000+i), laneVote)) // every worker is busy
	}
	time.Sleep(20 * time.Millisecond)
	old := hashN(26999)
	require.NotNil(t, s.request(old, laneVote), "queued by the older vote")

	s.newVote()
	for i := range receiptStoreVoteQueue - 1 {
		require.NotNil(t, s.request(hashN(27000+i), laneVote))
	}
	require.Equal(t, receiptStoreVoteQueue, len(s.voteQ), "the vote queue is full")
	require.Less(t, len(s.specQ), receiptStoreSpecQueue, "the speculative queue has room")

	require.Nil(t, s.request(old, laneVote), "no current slot: the vote falls back to its own path")
}

// Several hashes of one block joined stuck speculative fetches. The vote's hedges start together
// when the vote registers its hashes, so all of them answer inside one shared window even though
// the side handlers read them one after another.
func TestReceiptStore_VoteHedgesAllStuckHashesTogether(t *testing.T) {
	hs := []common.Hash{hashN(28000), hashN(28001), hashN(28002)}
	l1 := &fakeL1{finalized: 100, block: 90, delays: map[common.Hash][]time.Duration{}}
	for _, h := range hs {
		l1.delays[h] = []time.Duration{3 * time.Second, 10 * time.Millisecond} // stuck, then fast
	}
	s := l1.store(t)
	for _, h := range hs {
		require.NotNil(t, s.request(h, laneSpeculative))
	}
	time.Sleep(20 * time.Millisecond) // the speculative calls are in flight and stuck

	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	s.newVote()
	deadline, _ := ctx.Deadline()
	for _, h := range hs {
		require.NotNil(t, s.requestVote(h, deadline))
	}
	for i, h := range hs { // side handlers run one after another
		r, final, err, ok := s.wait(ctx, h)
		require.True(t, ok)
		require.NoError(t, err, "hash %d answers inside the shared window", i)
		require.NotNil(t, r)
		require.True(t, final)
	}
}

// When the original fetch answers before the vote's hedge, the hedge call is cancelled at once
// instead of running until the RPC timeout.
func TestReceiptStore_LosingHedgeIsCancelled(t *testing.T) {
	h := hashN(29000)
	l1 := &fakeL1{finalized: 100, block: 90, delays: map[common.Hash][]time.Duration{
		h: {voteHedgeAfter + 100*time.Millisecond, 3 * time.Second}, // original, then hedge
	}}
	s := l1.store(t)
	require.NotNil(t, s.request(h, laneSpeculative))
	time.Sleep(20 * time.Millisecond)

	// The vote's window stays open after it read the receipt, so only an explicit cancel stops
	// the losing call before its 3s.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r, _, err, ok := s.wait(ctx, h)
	require.True(t, ok)
	require.NoError(t, err)
	require.NotNil(t, r, "the original answered first")
	require.Eventually(t, func() bool { return l1.cancelled.Load() == 1 }, 500*time.Millisecond, 10*time.Millisecond,
		"the losing hedge call is cancelled")
}

// Once the original fetch finishes, the entry drops its hedge, so a kept entry does not also
// hold a second (unaccounted) receipt.
func TestReceiptStore_HedgeDetachedWhenEntryFinishes(t *testing.T) {
	h := hashN(31000)
	l1 := &fakeL1{finalized: 100, block: 90, delays: map[common.Hash][]time.Duration{
		h: {300 * time.Millisecond, 10 * time.Millisecond}, // original, hedge
	}}
	s := l1.store(t)
	e := s.request(h, laneSpeculative)
	require.NotNil(t, e)
	time.Sleep(20 * time.Millisecond)
	r, _, err := waitFor(t, s, h, time.Second)
	require.NoError(t, err)
	require.NotNil(t, r, "the hedge answered")
	<-e.done
	s.mu.Lock()
	defer s.mu.Unlock()
	require.Nil(t, e.hedge, "the finished entry no longer holds the hedge")
}

// A hedge that already answered is used even when the vote reads it after its window closed,
// like a receipt the store already holds.
func TestReceiptStore_ReadyHedgeWinsOverExpiredCtx(t *testing.T) {
	h := hashN(32000)
	l1 := &fakeL1{finalized: 100, block: 90, delays: map[common.Hash][]time.Duration{
		h: {3 * time.Second, 10 * time.Millisecond}, // original stuck, hedge fast
	}}
	s := l1.store(t)
	require.NotNil(t, s.request(h, laneSpeculative))
	time.Sleep(20 * time.Millisecond)
	s.newVote()
	require.NotNil(t, s.requestVote(h, time.Now().Add(time.Second)))
	time.Sleep(voteHedgeAfter + 100*time.Millisecond) // the hedge has answered

	expired, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Millisecond))
	defer cancel()
	for i := range 20 {
		r, _, err, ok := s.wait(expired, h)
		require.True(t, ok)
		require.NoError(t, err, "try %d: the ready hedge result is used", i)
		require.NotNil(t, r)
	}
}

// A hedge result that was not final is used only by the vote that made it: a later vote fetches
// again (the block may have been reorged out meanwhile).
func TestReceiptStore_NonFinalHedgeNotReusedByLaterVote(t *testing.T) {
	h := hashN(33000)
	l1 := &fakeL1{finalized: 100, block: 101, delays: map[common.Hash][]time.Duration{
		h: {3 * time.Second, 10 * time.Millisecond, 10 * time.Millisecond},
	}}
	s := l1.store(t)
	require.NotNil(t, s.request(h, laneSpeculative))
	time.Sleep(20 * time.Millisecond)

	s.newVote()
	r, final, err := waitFor(t, s, h, time.Second)
	require.NoError(t, err)
	require.NotNil(t, r)
	require.False(t, final)
	require.Equal(t, int32(2), l1.fetched.Load())

	s.newVote()
	_, _, err = waitFor(t, s, h, time.Second)
	require.NoError(t, err)
	require.Equal(t, int32(3), l1.fetched.Load(), "the next vote fetches again")
}

// A hedge scheduled with a short deadline that ran out must not leave a later wait with more
// time stuck on the original: the wait schedules a new hedge.
func TestReceiptStore_ExpiredHedgeIsReplacedWhileTimeLeft(t *testing.T) {
	h := hashN(34000)
	l1 := &fakeL1{finalized: 100, block: 90, delays: map[common.Hash][]time.Duration{
		h: {3 * time.Second, 300 * time.Millisecond, 10 * time.Millisecond}, // original, short hedge, new hedge
	}}
	s := l1.store(t)
	require.NotNil(t, s.request(h, laneSpeculative))
	time.Sleep(20 * time.Millisecond)
	s.newVote()
	require.NotNil(t, s.requestVote(h, time.Now().Add(150*time.Millisecond)))

	start := time.Now()
	r, _, err := waitFor(t, s, h, 2*time.Second)
	require.NoError(t, err)
	require.NotNil(t, r)
	require.Less(t, time.Since(start), time.Second, "served by a new hedge, not the stuck original")
}

// A failed RPC can return a partly decoded receipt with its error. Neither a failed entry nor a
// failed hedge may keep it: its size is not accounted anywhere.
func TestReceiptStore_FailedFetchKeepsNoReceipt(t *testing.T) {
	big := &ethTypes.Receipt{Logs: make([]*ethTypes.Log, 1000)}
	s := newReceiptStore(
		func(context.Context) (uint64, error) { return 100, nil },
		func(context.Context, common.Hash) (*ethTypes.Receipt, error) { return big, errors.New("missing field") },
		time.Second,
	)
	t.Cleanup(s.close)
	s.refreshFinalized()
	e := s.request(hashN(37000), laneSpeculative)
	require.NotNil(t, e)
	<-e.done
	require.Error(t, e.err)
	require.Nil(t, e.receipt, "a failed entry keeps no receipt")

	hc := &hedgeCall{done: make(chan struct{})}
	entry := &receiptEntry{done: make(chan struct{}), state: stateInFlight, fromSpeculative: true}
	s.runHedge(hashN(37001), entry, hc, time.Now().Add(time.Second))
	require.Error(t, hc.err)
	require.Nil(t, hc.receipt, "a failed hedge keeps no receipt")
}

// A hedge that answered is used even when the original has failed and the window has closed
// by the time the vote looks: all three are ready, the successful result must win.
func TestHedgeCall_SuccessWinsOverFailedOriginalAndExpiredCtx(t *testing.T) {
	r := &ethTypes.Receipt{BlockNumber: big.NewInt(90)}
	hc := &hedgeCall{done: make(chan struct{}), receipt: r, final: true}
	close(hc.done)
	entryDone := make(chan struct{})
	close(entryDone)
	expired, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Millisecond))
	defer cancel()
	for i := range 50 {
		got, final, ok, _ := hc.await(expired, entryDone)
		require.True(t, ok, "try %d", i)
		require.Same(t, r, got)
		require.True(t, final)
	}
}

// A hedge started by an older vote that is still running when a newer vote waits on it: if its
// result is not final, the newer vote must not use it (the block may be reorged out) and makes
// its own call.
func TestReceiptStore_OlderVoteNonFinalHedgeNotUsedWhenItFinishesLate(t *testing.T) {
	h := hashN(38000)
	l1 := &fakeL1{finalized: 100, block: 101, delays: map[common.Hash][]time.Duration{
		h: {3 * time.Second, 300 * time.Millisecond, 10 * time.Millisecond}, // original, old vote's hedge, new hedge
	}}
	s := l1.store(t)
	require.NotNil(t, s.request(h, laneSpeculative))
	time.Sleep(20 * time.Millisecond)
	s.newVote()
	require.NotNil(t, s.requestVote(h, time.Now().Add(2*time.Second)))
	time.Sleep(voteHedgeAfter + 50*time.Millisecond) // the old vote's hedge is in flight

	s.newVote()
	r, final, err := waitFor(t, s, h, 2*time.Second)
	require.NoError(t, err)
	require.NotNil(t, r)
	require.False(t, final)
	require.Equal(t, int32(3), l1.fetched.Load(), "the newer vote made its own call")
}

// One sender (one validator key) cannot use the whole speculative budget: each sender has its
// own bucket, and other senders keep theirs.
func TestReceiptStore_PerSenderBudget(t *testing.T) {
	l1 := &fakeL1{finalized: 100, block: 90, delay: time.Hour}
	s := l1.store(t)
	s.setSenderRate(10, 5)
	accepted := 0
	for i := range 30 {
		if s.requestSpeculative(hashN(39000+i), "valA") != nil {
			accepted++
		}
	}
	require.LessOrEqual(t, accepted, 6, "sender A is limited to its own burst")
	for i := range 5 {
		require.NotNil(t, s.requestSpeculative(hashN(39500+i), "valB"), "sender B keeps its budget")
	}
}

// Tokens are charged only for admitted work: a request refused because the queue is full does
// not use up the budget.
func TestReceiptStore_RefusedSpeculativeRequestKeepsTokens(t *testing.T) {
	l1 := &fakeL1{finalized: 100, block: 90, delay: time.Hour}
	s := l1.store(t)
	s.setSpecRate(1e9, 1e9) // no limit while filling the queue
	for i := range receiptStoreSpecQueue + receiptStoreWorkers + 50 {
		s.request(hashN(40000+i), laneSpeculative)
	}
	require.Equal(t, receiptStoreSpecQueue, len(s.specQ), "the speculative queue is full")
	s.setSpecRate(1, 3)
	s.setSenderRate(1, 3)
	for i := range 10 {
		require.Nil(t, s.requestSpeculative(hashN(41000+i), "valA"))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	require.InDelta(t, 3, s.spec.tokens, 0.1, "global tokens kept")
	require.InDelta(t, 3, s.senders["vala"].tokens, 0.1, "sender tokens kept")
}

// One validator address written in different ways (case, 0x prefix) is one sender: it gets one
// budget, not one per spelling.
func TestReceiptStore_SenderSpellingsShareOneBudget(t *testing.T) {
	l1 := &fakeL1{finalized: 100, block: 90, delay: time.Hour}
	s := l1.store(t)
	s.setSenderRate(0.001, 4)
	addr := "0xAbCdEf0123456789aBcDeF0123456789AbCdEf01"
	spellings := []string{addr, strings.ToLower(addr), strings.ToUpper(addr[2:]), "0X" + addr[2:], addr[2:]}
	accepted := 0
	for i, sp := range spellings {
		for j := range 4 {
			if s.requestSpeculative(hashN(42000+i*10+j), sp) != nil {
				accepted++
			}
		}
	}
	require.Equal(t, 4, accepted, "all spellings share the one burst of 4")
}

// A hedge that succeeded before the original speculative fetch failed is not lost: the entry
// takes the hedge's result, so a vote handler that reaches the hash only after its window
// closed still finds the receipt.
func TestReceiptStore_FailedOriginalTakesSuccessfulHedge(t *testing.T) {
	h := hashN(43000)
	var calls atomic.Int32
	s := newReceiptStore(
		func(context.Context) (uint64, error) { return 100, nil },
		func(ctx context.Context, hh common.Hash) (*ethTypes.Receipt, error) {
			if calls.Add(1) == 1 { // the original: slow, then fails
				select {
				case <-time.After(400 * time.Millisecond):
				case <-ctx.Done():
				}
				return nil, errors.New("rpc down")
			}
			return &ethTypes.Receipt{TxHash: hh, BlockNumber: big.NewInt(90)}, nil
		},
		5*time.Second,
	)
	t.Cleanup(s.close)
	s.refreshFinalized()
	require.NotNil(t, s.request(h, laneSpeculative))
	time.Sleep(20 * time.Millisecond)
	s.newVote()
	require.NotNil(t, s.requestVote(h, time.Now().Add(2*time.Second)))
	time.Sleep(600 * time.Millisecond) // hedge answered (~100 ms), original failed (~400 ms)

	expired, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Millisecond))
	defer cancel()
	r, final, err, ok := s.wait(expired, h)
	require.True(t, ok)
	require.NoError(t, err)
	require.NotNil(t, r, "the hedge's receipt was kept")
	require.True(t, final)
	require.Equal(t, int32(2), calls.Load(), "no new call")
}

// One sender cannot fill the speculative part of the store: past its share it replaces its
// own oldest finished entries, and another sender can still add new hashes.
func TestReceiptStore_SenderCannotFillTheStore(t *testing.T) {
	l1 := &fakeL1{finalized: 100, block: 90}
	s := l1.store(t)
	s.setSpecRate(1e9, 1e9)
	s.setSenderRate(1e9, 1e9)
	s.mu.Lock()
	s.senderMaxEntries = 8
	s.mu.Unlock()
	for i := range 40 {
		e := s.requestSpeculative(hashN(44000+i), "valA")
		require.NotNil(t, e, "request %d: A replaces its own old entries", i)
		<-e.done
	}
	s.mu.Lock()
	n := 0
	for _, e := range s.entries {
		if e.sender == "vala" {
			n++
		}
	}
	require.LessOrEqual(t, n, 8, "A keeps at most its share")
	require.LessOrEqual(t, s.senderEntries["vala"], 8)
	s.mu.Unlock()
	require.NotNil(t, s.requestSpeculative(hashN(44500), "valB"), "B can still add a hash")
	// A vote reading one of A's hashes takes it over: it no longer counts against A.
	e := s.request(hashN(44039), laneVote)
	require.NotNil(t, e)
	s.mu.Lock()
	defer s.mu.Unlock()
	require.Empty(t, e.sender)
}

// A full store must not refuse vote requests for 10 minutes: when every entry is a live final
// receipt, a vote request replaces the oldest finished entry instead of being refused.
func TestReceiptStore_FullStoreStillTakesVotes(t *testing.T) {
	l1 := &fakeL1{finalized: 100, block: 90}
	s := l1.store(t)
	s.mu.Lock()
	now := s.now()
	for i := range receiptStoreMaxEntries {
		e := &receiptEntry{done: make(chan struct{}), state: stateDone, final: true, size: 512,
			storedAt: now.Add(time.Duration(i) * time.Millisecond), receipt: &ethTypes.Receipt{BlockNumber: big.NewInt(90)}}
		close(e.done)
		s.entries[hashN(50000+i)] = e
		s.bytes += e.size
	}
	s.mu.Unlock()
	e := s.request(hashN(60000), laneVote)
	require.NotNil(t, e, "a vote request is not refused by a full store")
	s.mu.Lock()
	defer s.mu.Unlock()
	require.LessOrEqual(t, len(s.entries), receiptStoreMaxEntries)
	_, oldest := s.entries[hashN(50000)]
	require.False(t, oldest, "the oldest finished entry made room")
}

// A non-final receipt fetched for the current vote stays in memory until the next vote, so the
// vote's handler reads it without a second L1 call (it then applies its own finality check).
// The next vote fetches it again.
func TestReceiptStore_NonFinalResultServesTheVoteThatAskedForIt(t *testing.T) {
	l1 := &fakeL1{finalized: 100, block: 101}
	s := l1.store(t)
	h := hashN(61000)
	s.newVote()
	e := s.requestVote(h, time.Now().Add(time.Second))
	require.NotNil(t, e)
	<-e.done
	r, final, err := waitFor(t, s, h, time.Second)
	require.NoError(t, err)
	require.NotNil(t, r)
	require.False(t, final)
	require.Equal(t, int32(1), l1.fetched.Load(), "the handler reads the vote's result from memory")

	s.newVote()
	_, _, err = waitFor(t, s, h, time.Second)
	require.NoError(t, err)
	require.Equal(t, int32(2), l1.fetched.Load(), "a later vote fetches a non-final receipt again")
}

// A vote that hits a final receipt stored by the mempool prefetch takes it over: it is no longer
// evicted first as speculative.
func TestReceiptStore_VoteHitClearsSpeculative(t *testing.T) {
	l1 := &fakeL1{finalized: 100, block: 90}
	s := l1.store(t)
	h := hashN(62000)
	e := s.requestSpeculative(h, "valA")
	require.NotNil(t, e)
	<-e.done
	require.Same(t, e, s.request(h, laneVote))
	s.mu.Lock()
	defer s.mu.Unlock()
	require.False(t, e.speculative)
}

// bigReceipt has about n bytes of log data.
func bigReceipt(h common.Hash, n int) *ethTypes.Receipt {
	return &ethTypes.Receipt{TxHash: h, BlockNumber: big.NewInt(90), Logs: []*ethTypes.Log{{Data: make([]byte, n)}}}
}

// Final receipts kept by earlier votes must not lock the byte budget: a new vote result makes
// room by evicting the oldest finished entries, including a voted receipt larger than the speculative response limit.
func TestReceiptStore_VoteResultsCannotPinTheByteBudget(t *testing.T) {
	s := newReceiptStore(
		func(context.Context) (uint64, error) { return 100, nil },
		func(_ context.Context, h common.Hash) (*ethTypes.Receipt, error) {
			if h == hashN(63999) {
				return bigReceipt(h, receiptStoreMaxKeptBytes+1), nil
			}
			return bigReceipt(h, 1000), nil
		},
		time.Second,
	)
	t.Cleanup(s.close)
	s.refreshFinalized()
	s.mu.Lock()
	s.maxBytes = 8 * (1000 + 1024)
	s.mu.Unlock()
	for i := range 20 { // earlier votes fill the budget with final receipts
		s.newVote()
		_, final, err := waitFor(t, s, hashN(63000+i), time.Second)
		require.NoError(t, err)
		require.True(t, final)
	}
	s.mu.Lock()
	_, last := s.entries[hashN(63019)]
	_, first := s.entries[hashN(63000)]
	require.True(t, last, "the newest vote result was kept")
	require.False(t, first, "the oldest one made room")
	require.LessOrEqual(t, s.bytes, s.maxBytes)
	s.maxBytes = 1 << 30
	s.mu.Unlock()

	s.newVote()
	r, _, err := waitFor(t, s, hashN(63999), time.Second)
	require.NoError(t, err)
	require.NotNil(t, r)
	s.mu.Lock()
	e := s.entries[hashN(63999)]
	require.NotNil(t, e, "a huge receipt is kept for its own vote")
	require.True(t, e.final)
	require.LessOrEqual(t, s.bytes, s.maxBytes)
	s.mu.Unlock()
}

// A mempool request for a hash the current vote holds in memory does not remove it.
func TestReceiptStore_SpeculativeRequestKeepsTheVoteCopy(t *testing.T) {
	l1 := &fakeL1{finalized: 100, block: 101}
	s := l1.store(t)
	h := hashN(64000)
	s.newVote()
	e := s.requestVote(h, time.Now().Add(time.Second))
	<-e.done
	require.Same(t, e, s.requestSpeculative(h, "valA"))
	_, _, err := waitFor(t, s, h, time.Second)
	require.NoError(t, err)
	require.Equal(t, int32(1), l1.fetched.Load())
}

// With no work the refresher does not poll L1 every second; new work wakes it at once.
func TestReceiptStore_RefresherSleepsWhenIdle(t *testing.T) {
	l1 := &fakeL1{finalized: 100, block: 90}
	s := l1.store(t)
	s.idleAfter.Store(int64(500 * time.Millisecond))
	time.Sleep(time.Second) // past the idle time
	idle := l1.finCalls.Load()
	time.Sleep(2500 * time.Millisecond)
	require.Equal(t, idle, l1.finCalls.Load(), "no L1 polling while idle")
	require.NotNil(t, s.request(hashN(65000), laneVote))
	require.Eventually(t, func() bool { return l1.finCalls.Load() > idle }, 500*time.Millisecond, 10*time.Millisecond,
		"new work refreshes the finalized number right away")
}

// A vote that joins a fetch already in flight owns its result: a non-final receipt is kept for
// that vote, so its handlers do not fetch it again.
func TestReceiptStore_JoinedFetchIsKeptForTheVote(t *testing.T) {
	h := hashN(66000)
	l1 := &fakeL1{finalized: 100, block: 101, delays: map[common.Hash][]time.Duration{h: {150 * time.Millisecond}}}
	s := l1.store(t)
	require.NotNil(t, s.request(h, laneSpeculative))
	time.Sleep(20 * time.Millisecond) // in flight
	s.newVote()
	e := s.request(h, laneVote)
	require.NotNil(t, e)
	<-e.done
	_, _, err := waitFor(t, s, h, time.Second)
	require.NoError(t, err)
	require.Equal(t, int32(2), l1.fetched.Load(), "a receipt from an earlier generation needs a new observation")
}

// A copy kept only for the current vote uses free bytes: it never evicts final receipts that
// later votes may need.
func TestReceiptStore_VoteOnlyCopyDoesNotEvictFinals(t *testing.T) {
	l1 := &fakeL1{finalized: 100, block: 90}
	s := l1.store(t)
	for i := range 4 {
		s.newVote()
		_, final, err := waitFor(t, s, hashN(67000+i), time.Second)
		require.NoError(t, err)
		require.True(t, final)
	}
	s.mu.Lock()
	s.maxBytes = s.bytes // full
	s.mu.Unlock()
	l1.set(func(f *fakeL1) { f.block = 101 }) // the next receipt is not final
	s.newVote()
	_, final, err := waitFor(t, s, hashN(67100), time.Second)
	require.NoError(t, err)
	require.False(t, final)
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range 4 {
		require.Contains(t, s.entries, hashN(67000+i), "final receipt %d kept", i)
	}
}

// After an idle period the first fetch does not classify its receipt with the finalized number
// from before the idle period.
func TestReceiptStore_FirstFetchAfterIdleUsesAFreshFinalizedNumber(t *testing.T) {
	l1 := &fakeL1{finalized: 100, block: 150}
	s := l1.store(t)
	s.idleAfter.Store(int64(300 * time.Millisecond))
	time.Sleep(2*finalizedRefreshInterval + 500*time.Millisecond) // idle: the refresher stopped
	l1.set(func(f *fakeL1) { f.finalized = 200 })
	e := s.request(hashN(68000), laneSpeculative)
	require.NotNil(t, e)
	<-e.done
	s.mu.Lock()
	defer s.mu.Unlock()
	require.True(t, e.final, "classified with the number read after the idle period")
}

// A panic inside an L1 call (e.g. a malformed response) must not crash the node: the store's
// background goroutines finish the entry or the hedge with an error instead.
func TestReceiptStore_PanicInL1CallDoesNotCrash(t *testing.T) {
	s := newReceiptStore(
		func(context.Context) (uint64, error) { panic("bad finalized response") },
		func(context.Context, common.Hash) (*ethTypes.Receipt, error) { panic("bad receipt response") },
		time.Second,
	)
	t.Cleanup(s.close)
	s.refreshFinalized()
	e := s.request(hashN(69000), laneVote)
	require.NotNil(t, e)
	<-e.done
	require.ErrorIs(t, e.err, ErrRecoveredPanic)

	hc := &hedgeCall{done: make(chan struct{})}
	entry := &receiptEntry{done: make(chan struct{}), state: stateInFlight, fromSpeculative: true}
	s.runHedge(hashN(69001), entry, hc, time.Now().Add(time.Second))
	require.ErrorIs(t, hc.err, ErrRecoveredPanic)
}

// A fetch already in flight when the finalized number is corrected downward must not publish its
// receipt as final: it was judged with the wrong (too high) number, and its block may be replaced.
func TestReceiptStore_InFlightFetchLosesFinalityOnCorrection(t *testing.T) {
	h := hashN(71000)
	l1 := &fakeL1{finalized: 1_000, block: 150, delays: map[common.Hash][]time.Duration{h: {200 * time.Millisecond}}}
	s := l1.store(t)
	e := s.request(h, laneVote)
	require.NotNil(t, e)
	time.Sleep(50 * time.Millisecond) // in flight, judged against 1000
	l1.set(func(f *fakeL1) { f.finalized = 100 })
	s.refreshFinalized() // correction while the fetch runs
	l1.set(func(f *fakeL1) { f.finalized = 1_000 })
	s.refreshFinalized() // and recovery before it finishes
	<-e.done
	s.mu.Lock()
	require.False(t, e.final, "a result judged before the correction is not final")
	require.Nil(t, e.receipt, "and its receipt is not served at all: it may come from a replaced block")
	s.mu.Unlock()
	r, final, err := waitFor(t, s, h, time.Second)
	require.NoError(t, err)
	require.NotNil(t, r)
	require.True(t, final, "a vote fetches it again")
	require.GreaterOrEqual(t, l1.fetched.Load(), int32(2))
}

// The same for a vote hedge: its result, judged before a correction, is not used as final.
func TestReceiptStore_HedgeLosesFinalityOnCorrection(t *testing.T) {
	l1 := &fakeL1{finalized: 1_000, block: 150}
	s := l1.store(t)
	hc := &hedgeCall{done: make(chan struct{}), receipt: &ethTypes.Receipt{BlockNumber: big.NewInt(150)}, final: true, epoch: s.finEpoch.Load()}
	close(hc.done)
	l1.set(func(f *fakeL1) { f.finalized = 100 })
	s.refreshFinalized()
	l1.set(func(f *fakeL1) { f.finalized = 1_000 })
	s.refreshFinalized()
	entryDone := make(chan struct{})
	r, _, ok, again := s.useHedge(context.Background(), hc, entryDone)
	require.False(t, ok, "a hedge judged before the correction is not used")
	require.Nil(t, r)
	require.True(t, again, "the vote makes a new call instead")
}

// One failed finalized read (e.g. at startup) must not move a vote onto the weaker confirmations
// rule: only a failure streak of noFinalizedAfter does, and one success ends it.
func TestReceiptStore_ConfirmationsOnlyAfterAFailureStreak(t *testing.T) {
	old := noFinalizedAfter
	noFinalizedAfter = 300 * time.Millisecond
	t.Cleanup(func() { noFinalizedAfter = old })
	var fail atomic.Bool
	fail.Store(true)
	s := newReceiptStore(
		func(context.Context) (uint64, error) {
			if fail.Load() {
				return 0, &finalizedRPCError{"finalized not supported"}
			}
			return 50, nil
		},
		func(context.Context, common.Hash) (*ethTypes.Receipt, error) { return nil, errors.New("unused") },
		time.Second,
		func(s *receiptStore) { s.fetchLatest = func(context.Context) (uint64, error) { return 120, nil } },
	)
	t.Cleanup(s.close)
	s.refreshFinalized()
	done, _ := s.voteFinality(100, 6, true, nil)
	require.False(t, done, "one failure: the vote does its own lookups")

	time.Sleep(400 * time.Millisecond)
	s.refreshFinalized()
	done, err := s.voteFinality(100, 6, true, nil)
	require.True(t, done, "a failure streak: confirmations count")
	require.NoError(t, err)

	fail.Store(false)
	s.refreshFinalized()
	done, err = s.voteFinality(100, 6, true, nil)
	require.True(t, done)
	require.ErrorIs(t, err, errAheadOfFinalized, "a success ends the streak: finality decides again")
}

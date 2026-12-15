package helper

import (
	"context"
	"errors"
	"math/big"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ethereum/go-ethereum/common"
	ethTypes "github.com/ethereum/go-ethereum/core/types"
	"golang.org/x/sync/singleflight"

	"github.com/0xPolygon/heimdall-v2/metrics"
)

// Receipt store limits.
const (
	// receiptStoreWorkers is the number of concurrent single receipt calls. Each worker takes
	// one hash at a time, vote lane first, so a vote hash waits at most for one call already in
	// flight, and a huge receipt (thousands of logs) only holds its own worker.
	receiptStoreWorkers = 16
	// receiptStoreVoteWorkers of those serve only the vote lane, so speculative calls (mempool
	// topups and validator event records) can never occupy every worker.
	receiptStoreVoteWorkers = 4
	// receiptStoreVoteReserve entries are kept for vote requests: speculative requests are
	// refused once the store holds receiptStoreMaxEntries-receiptStoreVoteReserve entries.
	receiptStoreVoteReserve = 512
	receiptStoreVoteQueue   = 256
	receiptStoreSpecQueue   = 512
	receiptStoreMaxEntries  = 4096
	receiptStoreMaxBytes    = 128 << 20
	// Speculative receipts and unfinalized retry candidates use the speculative response bound.
	// Final receipts requested by a vote can use the full byte-accounted cache.
	receiptStoreMaxKeptBytes = receiptStoreSpecMaxResponseBytes
	// receiptStoreIdleAfter is how long after the last request the refresher keeps reading the
	// L1 finalized number every finalizedRefreshInterval; after that it waits for new work.
	receiptStoreIdleAfter = time.Minute
	receiptStoreTTL       = 10 * time.Minute
	// receiptStoreNegativeTTL is how long a failed or not-found result absorbs repeated
	// speculative requests for the same hash. Vote requests always fetch again. Results that are
	// not kept (not final yet, or too big for the byte budget) cool down for the same time.
	receiptStoreNegativeTTL = 30 * time.Second
	// receiptStoreSpecRate caps new speculative fetches per second, after a burst of
	// receiptStoreSpecQueue. A block holds at most 50 side txs, so honest traffic needs about
	// one block's worth per second; whatever enters the mempool, the speculative L1 load stays
	// bounded. Vote requests are not limited.
	receiptStoreSpecRate = 50
	// receiptStoreSenderRate and receiptStoreSenderBurst cap each sender (validator key) inside
	// the global budget, so one key cannot take it all. Honest side msgs come from many
	// validators' bridges (the same hash from any of them is one fetch).
	receiptStoreSenderRate  = 10
	receiptStoreSenderBurst = 128
	// receiptStoreMaxSenders bounds the per-sender bucket map (current validators are ~100).
	receiptStoreMaxSenders = 1024
	// receiptStoreSenderMaxEntries is the share of the speculative entries one sender may hold
	// (1/7 of them). Past it, the sender's own oldest finished entry is replaced, so one key
	// cannot fill the store and block the other senders' hashes.
	receiptStoreSenderMaxEntries = (receiptStoreMaxEntries - receiptStoreVoteReserve) / 7
	// finalizedRefreshInterval is how often the background refresher reads the L1 finalized
	// block number. Fetches only read the last known number, never wait for it.
	finalizedRefreshInterval = time.Second
	// finalizedTimeout bounds one finalized lookup.
	finalizedTimeout = 2 * time.Second
)

var (
	errReceiptNotFound = errors.New("ethereum tx receipt not found")
	errNoFinalized     = errors.New("no finalized block number yet")
	// errStaleVoteWork ends an entry queued by an older vote that was dropped because the
	// speculative queue had no room for it; a vote that still needs the hash requests it again.
	errStaleVoteWork = errors.New("stale vote work dropped")
	// errFinalityRevoked ends a fetch that read its finalized number before a downward correction:
	// its receipt may come from a replaced block, so it is dropped and a vote fetches it again.
	errFinalityRevoked = errors.New("finality corrected during the fetch")
)

// receiptLane orders work: vote requests (the block being voted on) are always served before
// speculative ones (mempool), and 4 workers serve only votes, so speculative work cannot hold
// every worker. A vote hash can still wait for calls already in flight.
type receiptLane int

const (
	laneVote receiptLane = iota
	laneSpeculative
)

func (l receiptLane) String() string {
	if l == laneVote {
		return "vote"
	}
	return "speculative"
}

type entryState int

const (
	stateQueued entryState = iota
	stateInFlight
	stateDone
)

type receiptEntry struct {
	// A previous generation's receipt can save a slow refetch only after its block hash
	// is checked on L1. Its bytes remain charged while that check is queued or running.
	logIndices map[uint64]struct{}
	partial    bool
	candidate  *ethTypes.Receipt
	done       chan struct{}
	state      entryState
	receipt    *ethTypes.Receipt
	err        error

	// final entries stay until receiptStoreTTL; negative entries (errors) until
	// receiptStoreNegativeTTL. A vote may also retain a receipt for revalidation.
	final      bool
	negative   bool
	size       int
	storedAt   time.Time
	voteQueued bool
	// voteGen is the newest vote generation that queued the entry on the vote lane.
	voteGen     uint64
	readGen     uint64
	readStarted bool
	// hedge is the votes' own call when the entry is a speculative fetch they joined in flight.
	hedge *hedgeCall
	// speculative is true while no vote has asked for the entry. Speculative entries use only
	// part of the byte budget and are the first evicted when a vote result needs room.
	speculative bool
	// fromSpeculative records that the fetch was started by a speculative request (it may have
	// run before the L1 node had the tx).
	fromSpeculative bool
	// sender is the canonical sender whose share the entry uses, while it is speculative.
	sender string
	// keptForVote marks a non-final receipt kept for the vote generation that queued it
	// (voteGen). Later votes must check its block hash or fetch it again.
	keptForVote bool
	// finEpoch is the finality epoch the fetch read its finalized number in.
	finEpoch uint64
}

// queueItem is one unit of queued work. It carries the entry it was queued for, so a stale queue
// slot (the entry was finished and replaced) never claims newer work; and, on the vote lane, the
// vote generation, so work from an older vote does not delay the current one.
type queueItem struct {
	h   common.Hash
	e   *receiptEntry
	gen uint64
}

// receiptStore fetches L1 receipts in the background and keeps the final ones across heights.
// A fetch is never cancelled by the vote that asked for it: when the vote's window closes the
// fetch keeps running and a later height (or the bridge's retry) finds the receipt ready.
//
// Finality: a receipt is marked final only if its block is at or below an L1 finalized number
// observed BEFORE the receipt was requested; with a single coherent L1 endpoint the node then
// looks the tx up on a canonical chain that already contained that finalized block, so the
// receipt cannot come from a block a reorg removes. The claim is checked again against the
// latest observed finalized number each time it is used, so a wrong (too high) number that is
// later corrected revokes it. A load balancer mixing backends at different heights breaks the
// single-endpoint assumption, as it already breaks the vote-time number-only check. Receipts
// that are not final can serve a later vote only after rechecking their block hash on L1.
// Each handler still applies its own confirmation requirement.
type receiptStore struct {
	mu           sync.Mutex
	entries      map[common.Hash]*receiptEntry
	bytes        int
	voteQ        chan queueItem
	specQ        chan queueItem
	voteGen      atomic.Uint64
	quit         chan struct{}
	lifetime     context.Context //nolint:containedctx // cancellation belongs to the store, not to any one vote
	cancel       context.CancelFunc
	shutdown     sync.Once
	workers      sync.WaitGroup
	refreshGroup singleflight.Group
	proofState   receiptProofState
	proofHorizon time.Duration

	fetchFinalized func(ctx context.Context) (uint64, error)
	fetchReceipt   func(ctx context.Context, h common.Hash) (*ethTypes.Receipt, error)
	// fetchSpeculative, when set, serves fetches no vote has asked for yet: its responses are
	// bounded in size (see receiptStoreSpecMaxResponseBytes).
	fetchSpeculative func(ctx context.Context, h common.Hash) (*ethTypes.Receipt, error)
	timeout          time.Duration
	now              func() time.Time
	maxBytes         int

	// idleAfter (receiptStoreIdleAfter), lastActive (unix ns of the last request) and wake
	// pace the refresher: it stops polling L1 when the store has no work.
	idleAfter  atomic.Int64
	lastActive atomic.Int64
	wake       chan struct{}

	// finEpoch changes (under mu) every time the finalized number is corrected downward: a fetch
	// or hedge judged with a number from an earlier epoch cannot claim finality.
	finEpoch atomic.Uint64

	finMu  sync.Mutex
	finNum uint64
	finOK  bool
	finAt  time.Time
	// For L1 endpoints without a finalized block: when the last finalized read failed, and the
	// latest head read right after it (fetchLatest), so a vote can count confirmations without
	// starting these lookups inside its short window.
	finErrAt     time.Time
	finFailSince time.Time // start of the current finalized failure streak (zero: none)
	latestNum    uint64
	latestOK     bool
	latestAt     time.Time

	fetchLatest   func(ctx context.Context) (uint64, error)
	canonicalHash func(context.Context, *big.Int) (common.Hash, error)

	// Speculative admission (under mu): a global token bucket, one bucket per sender, and hashes
	// whose last result was not kept, which speculative requests do not fetch again until the
	// cooldown ends. Tokens are charged only for admitted (queued) work.
	*speculativeBudget
	specDisabled bool
	cooldown     map[common.Hash]time.Time
	// senderEntries counts the speculative entries each sender holds; senderMaxEntries caps it.
	senderEntries    map[string]int
	senderMaxEntries int
}

func newReceiptStore(
	fetchFinalized func(ctx context.Context) (uint64, error),
	fetchReceipt func(ctx context.Context, h common.Hash) (*ethTypes.Receipt, error),
	timeout time.Duration,
	opts ...func(*receiptStore),
) *receiptStore {
	if timeout <= 0 {
		timeout = DefaultEthRPCTimeout
	}
	s := &receiptStore{
		entries:           make(map[common.Hash]*receiptEntry),
		voteQ:             make(chan queueItem, receiptStoreVoteQueue),
		specQ:             make(chan queueItem, receiptStoreSpecQueue),
		quit:              make(chan struct{}),
		fetchFinalized:    fetchFinalized,
		fetchReceipt:      fetchReceipt,
		timeout:           timeout,
		now:               time.Now,
		maxBytes:          receiptStoreMaxBytes,
		wake:              make(chan struct{}, 1),
		cooldown:          make(map[common.Hash]time.Time),
		speculativeBudget: newSpeculativeBudget(time.Now()),
		proofHorizon:      voteRetryHorizon(),
		senderEntries:     make(map[string]int),

		senderMaxEntries: receiptStoreSenderMaxEntries,
	}
	s.idleAfter.Store(int64(receiptStoreIdleAfter))
	s.lastActive.Store(time.Now().UnixNano())
	for _, opt := range opts { // before the goroutines start: they read these fields unlocked
		opt(s)
	}
	s.lifetime, s.cancel = context.WithCancel(context.Background()) //nolint:gosec // close cancels all store RPCs
	s.workers.Go(s.refresher)
	for i := range receiptStoreWorkers {
		s.workers.Go(func() { s.worker(i < receiptStoreVoteWorkers) })
	}
	return s
}

// newVote starts a new vote generation: vote work queued by earlier votes is served after the
// work of this one.
func (s *receiptStore) newVote() { s.voteGen.Add(1) }

// request returns the entry for h, queueing a fetch on lane when none is usable. It never
// blocks; it returns nil when the store or the lane's queue is full, or when a vote needs a
// hash still queued as speculative and the vote lane has no room to promote it.
func (s *receiptStore) request(h common.Hash, lane receiptLane) *receiptEntry {
	return s.requestFrom(h, lane, "")
}

// requestSpeculative is request on the speculative lane for a side msg signed by sender, which
// is charged to that sender's budget.
func (s *receiptStore) requestSpeculative(h common.Hash, sender string) *receiptEntry {
	return s.requestFrom(h, laneSpeculative, sender)
}

func (s *receiptStore) requestFrom(h common.Hash, lane receiptLane, sender string) *receiptEntry {
	s.markActive()
	sender = canonicalSender(sender)
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.rpcContext().Err() != nil {
		return nil
	}
	if e, ok := s.entries[h]; ok {
		if got, handled := s.existingLocked(h, e, lane); handled {
			return got
		}
	}
	var senderBucket *tokenBucket
	if lane == laneSpeculative {
		if s.specDisabled {
			return nil
		}
		s.speculativeBudget.mu.Lock()
		defer s.speculativeBudget.mu.Unlock()
		b, ok := s.admitWithShareLocked(h, sender)
		if !ok {
			return nil
		}
		senderBucket = b
	}
	if !s.roomLocked(lane) {
		metrics.RecordReceiptStoreRequest(lane.String(), "refused_full")
		return nil
	}
	return s.enqueueLocked(h, lane, sender, senderBucket)
}

// existingLocked serves a request for h from its current entry e. handled is false when e is
// stale (removed here) and a new fetch is needed; the returned entry is nil when a vote could
// not get a slot of the current vote.
func (s *receiptStore) existingLocked(h common.Hash, e *receiptEntry, lane receiptLane) (*receiptEntry, bool) {
	switch {
	case e.state != stateDone:
		if lane == laneVote && !s.claimForVoteLocked(h, e) {
			// No current slot: tell the vote to use its own path instead of waiting behind the
			// speculative queue or behind older vote work.
			metrics.RecordReceiptStoreRequest(lane.String(), "refused_promotion")
			return nil, true
		}
		metrics.RecordReceiptStoreRequest(lane.String(), "joined")
		return e, true
	case e.final && !s.expiredLocked(e):
		if lane == laneVote {
			// A vote takes it over: no longer evicted first as speculative.
			e.speculative = false
			s.releaseSenderLocked(e)
		}
		metrics.RecordReceiptStoreRequest(lane.String(), "hit")
		return e, true
	case e.negative && lane == laneSpeculative && !s.expiredLocked(e):
		metrics.RecordReceiptStoreRequest(lane.String(), "negative_hit")
		return e, true
	case e.keptForVote && !s.expiredLocked(e):
		// The current vote's copy: a mempool request for the same hash must not remove it.
		metrics.RecordReceiptStoreRequest(lane.String(), "hit_not_final")
		return e, true
	}
	return s.retryReceiptLocked(h, e, lane)
}

// claimForVoteLocked makes an entry still queued or in flight a vote entry. It promotes a hash
// the vote now needs, or gives it a slot of the current vote when it was queued by an older
// one; the first worker that claims the entry fetches it, its other queue slots are skipped.
// It reports false when the vote lane has no room for that slot.
func (s *receiptStore) claimForVoteLocked(h common.Hash, e *receiptEntry) bool {
	e.speculative = false
	s.releaseSenderLocked(e)
	gen := s.voteGen.Load()
	if e.state != stateQueued {
		// Record demand without changing the generation captured when the RPC began.
		e.voteGen = max(e.voteGen, gen)
		return true
	}
	if e.voteQueued && e.voteGen >= gen {
		return true
	}
	select {
	case s.voteQ <- queueItem{h: h, e: e, gen: gen}:
		e.voteQueued, e.voteGen = true, gen
		return true
	default:
		return false
	}
}

// roomLocked reports whether the store can take a new entry on lane. Speculative entries leave
// receiptStoreVoteReserve entries for votes. Live final receipts must not lock votes out until
// they expire: for a vote, the oldest finished entry (speculative first) makes room.
func (s *receiptStore) roomLocked(lane receiptLane) bool {
	limit := receiptStoreMaxEntries
	if lane == laneSpeculative {
		limit -= receiptStoreVoteReserve
	}
	if len(s.entries) < limit {
		return true
	}
	s.evictExpiredLocked()
	if len(s.entries) >= limit && lane == laneVote &&
		!s.evictOldestLocked(func(e *receiptEntry) bool { return e.speculative }) {
		s.evictOldestLocked(func(*receiptEntry) bool { return true })
	}
	return len(s.entries) < limit
}

// enqueueLocked creates the entry for h and queues its fetch on lane. A speculative request is
// charged to the global and the sender's budget only when the work is queued.
func (s *receiptStore) enqueueLocked(h common.Hash, lane receiptLane, sender string, senderBucket *tokenBucket) *receiptEntry {
	e := &receiptEntry{
		done:            make(chan struct{}),
		voteQueued:      lane == laneVote,
		speculative:     lane == laneSpeculative,
		fromSpeculative: lane == laneSpeculative,
	}
	item := queueItem{h: h, e: e}
	q := s.specQ
	if lane == laneVote {
		q, item.gen = s.voteQ, s.voteGen.Load()
		e.voteGen = item.gen
	}
	select {
	case q <- item:
	default:
		metrics.RecordReceiptStoreRequest(lane.String(), "refused_queue")
		return nil
	}
	s.entries[h] = e
	if lane == laneSpeculative {
		s.chargeLocked(e, sender, senderBucket)
	}
	metrics.RecordReceiptStoreRequest(lane.String(), "queued")
	return e
}

// requestVote is request on the vote lane for a vote whose side-tx work ends at deadline. When
// the hash joins a speculative fetch already in flight, the vote's hedge is scheduled now, so
// all hedges of a block run together instead of one after another as the handlers reach them.
func (s *receiptStore) requestVote(h common.Hash, deadline time.Time) *receiptEntry {
	e := s.request(h, laneVote)
	if e != nil {
		s.mu.Lock()
		s.hedgeLocked(h, e, deadline)
		s.mu.Unlock()
	}
	return e
}

// wait returns the receipt for h once fetched, or ctx's error when ctx ends first; the fetch
// keeps running after that. final is true when the receipt's block is at or below both the
// finalized number observed before the receipt and the latest one. ok is false when the store
// could not take the request.
func (s *receiptStore) wait(ctx context.Context, h common.Hash) (receipt *ethTypes.Receipt, final bool, err error, ok bool) {
	for attempt := 0; ; attempt++ {
		e := s.waitEntry(ctx, h)
		if e == nil {
			return nil, false, nil, false
		}
		if r, final, ok := s.waitHedge(ctx, h, e); ok {
			metrics.RecordReceiptStoreVoteWait("hedged")
			return r, final, nil, true
		}
		if !waitDone(ctx, e.done) {
			metrics.RecordReceiptStoreVoteWait("window_closed")
			return nil, false, ctx.Err(), true
		}

		s.mu.Lock()
		final, failed, retry := e.final, e.err != nil, retryAfterError(e, attempt)
		older := !final && !failed && e.voteGen != s.voteGen.Load()
		s.mu.Unlock()
		if older && ctx.Err() != nil {
			return nil, false, ctx.Err(), true
		}
		if older || (retry && ctx.Err() == nil) {
			continue
		}
		return s.readyReceipt(h, e, final)
	}
}

func (s *receiptStore) readyReceipt(h common.Hash, e *receiptEntry, final bool) (*ethTypes.Receipt, bool, error, bool) {
	if e.err != nil {
		metrics.RecordReceiptStoreVoteWait("error")
		return e.receipt, false, e.err, true
	}
	if final && !s.recheckFinal(h, e) {
		return nil, false, errFinalityRevoked, true
	}
	metrics.RecordReceiptStoreVoteWait("ready")
	return e.receipt, final, nil, true
}

// classifyFetch normalizes one L1 receipt call: a missing receipt is an error, a failed call
// keeps no receipt (a failed RPC can return a partly decoded one), and the receipt is final when
// its block is at or below fin, the finalized number observed before the call.
func classifyFetch(r *ethTypes.Receipt, err error, fin uint64, finErr error) (*ethTypes.Receipt, error, bool) {
	if err == nil && r == nil {
		err = errReceiptNotFound
	}
	if err != nil {
		return nil, err, false
	}
	return r, nil, finErr == nil && r.BlockNumber != nil && r.BlockNumber.Uint64() <= fin
}

// retryAfterError reports whether a vote whose wait on e ended with an error fetches again
// (attempt counts earlier tries). A speculative fetch may have run before the L1 node had the
// tx: a vote that joined it and got an error fetches once more for itself, while its window is
// open. Dropped stale vote work is requested again the same way.
func retryAfterError(e *receiptEntry, attempt int) bool {
	if e.err == nil || attempt >= 2 {
		return false
	}
	return (attempt == 0 && e.fromSpeculative) || errors.Is(e.err, errStaleVoteWork) || errors.Is(e.err, errFinalityRevoked)
}

// next blocks for the next queued item, vote lane first. A vote-only worker never takes
// speculative work. Vote work from an older vote generation is moved behind the speculative
// queue when it can be, so it does not delay the current vote.
func (s *receiptStore) next(voteOnly bool) (queueItem, bool) {
	for {
		var it queueItem
		if voteOnly {
			select {
			case it = <-s.voteQ:
			case <-s.quit:
				return queueItem{}, false
			}
		} else {
			select {
			case it = <-s.voteQ:
			default:
				select {
				case it = <-s.voteQ:
				case it = <-s.specQ:
				case <-s.quit:
					return queueItem{}, false
				}
			}
		}
		if it.gen != 0 && it.gen < s.voteGen.Load() && s.demote(it) {
			continue
		}
		return it, true
	}
}

// demote handles a vote item of an older vote so it never runs before the current vote's work.
// It always returns true (the caller skips the item): the item is skipped when the entry is gone
// or has a newer vote slot, moved behind the speculative queue when there is room, and dropped
// otherwise (a full speculative queue must not let old work run first); a vote that still needs
// a dropped hash requests it again.
func (s *receiptStore) demote(it queueItem) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := it.e
	if s.entries[it.h] != e || e.state != stateQueued || e.voteGen > it.gen {
		return true
	}
	select {
	case s.specQ <- queueItem{h: it.h, e: e}:
		e.voteQueued = false
		metrics.RecordReceiptStoreRequest("vote", "demoted")
	default:
		s.removeLocked(it.h, e)
		e.candidate = nil
		e.err, e.state = errStaleVoteWork, stateDone
		close(e.done)
		metrics.RecordReceiptStoreRequest("vote", "dropped_stale")
	}
	return true
}

func (s *receiptStore) worker(voteOnly bool) {
	for {
		it, ok := s.next(voteOnly)
		if !ok {
			return
		}
		s.fetchOne(it)
	}
}

func (s *receiptStore) fetchOne(it queueItem) {
	s.mu.Lock()
	if s.entries[it.h] != it.e || it.e.state != stateQueued {
		// Already claimed through its other lane, or finished and replaced.
		s.mu.Unlock()
		return
	}
	it.e.state = stateInFlight
	it.e.readGen, it.e.readStarted = s.voteGen.Load(), true
	it.e.finEpoch = s.finEpoch.Load() // before the finalized read: a later correction voids it
	s.mu.Unlock()

	// Finalized number first (last known, never waited for), receipt second: see the
	// finality note on receiptStore.
	s.mu.Lock()
	speculative := it.gen == 0 && it.e.speculative
	fetch := s.fetchReceipt
	if speculative && s.fetchSpeculative != nil {
		fetch = s.fetchSpeculative
	}
	s.mu.Unlock()
	fin, finErr := s.finalized()
	if speculative {
		// A speculative result that looks non-final is dropped and cooled down: do not judge it
		// with a number from before an idle period.
		fin, finErr = s.freshFinalized()
	}
	ctx, cancel := context.WithTimeout(s.rpcContext(), s.timeout)
	receipt, err := RunIsolated(func() (*ethTypes.Receipt, error) {
		if r := it.e.candidate; s.validateCandidate(ctx, r, fin, finErr) {
			return r, nil
		}
		return fetch(ctx, it.h)
	})
	cancel()
	s.finish(it.h, it.e, receipt, err, fin, finErr)
}

// finish records a fetch result and wakes the entry's waiters.
func (s *receiptStore) finish(h common.Hash, e *receiptEntry, receipt *ethTypes.Receipt, err error, fin uint64, finErr error) {
	receipt, err, isFinal := classifyFetch(receipt, err, fin, finErr)

	s.mu.Lock()
	epoch := s.finEpoch.Load()
	if err == nil && e.finEpoch != epoch {
		// Read with a finalized number from before a downward correction: drop the receipt.
		receipt, err, isFinal = nil, errFinalityRevoked, false
	}
	if err != nil {
		// The fetch failed but the vote's hedge for the same hash already answered: keep that
		// result, so a vote handler that reaches the hash later still finds it.
		// A non-final hedge result is kept only for the vote that fetched it.
		if r, f, ok := e.hedge.succeeded(); ok && e.hedge.epoch == epoch {
			if f || e.hedge.gen == e.voteGen {
				receipt, err, isFinal = r, nil, f
				e.readGen = e.hedge.gen
			}
		}
	}
	if e.candidate != nil {
		s.bytes -= e.size
		e.candidate, e.size = nil, 0
	}
	if e.readStarted && !isFinal {
		e.voteGen = e.readGen
	}
	s.publishReceiptLocked(h, e, receipt, err, isFinal)
	// Waiters keep their own reference; the entry must not keep a second receipt alive.
	e.hedge = nil
	if !e.final && !e.negative && !e.keptForVote && s.entries[h] == e {
		delete(s.entries, h)
		s.releaseSenderLocked(e)
		s.coolDownLocked(h)
	}
	s.mu.Unlock()
	close(e.done)
}

// recordLocked stores a classified result in e and marks it done. A final receipt is kept when
// the byte budget has room; e stays in flight until then, so eviction never removes it.
func (s *receiptStore) recordLocked(e *receiptEntry, receipt *ethTypes.Receipt, err error, isFinal bool) {
	e.receipt, e.err = receipt, err
	switch {
	case err != nil:
		e.negative, e.storedAt = true, s.now()
		metrics.RecordReceiptStoreFetch("error")
	case isFinal:
		if size := receiptSize(receipt); (size <= receiptStoreMaxKeptBytes || !e.speculative) && s.reserveBytesLocked(size, e.speculative) {
			e.final, e.size, e.storedAt = true, size, s.now()
			s.bytes += e.size
			metrics.RecordReceiptStoreFetch("final")
		} else {
			// Too big to keep across votes, or no room: the vote that asked still reads it.
			s.keepForVoteLocked(e, receipt)
			metrics.RecordReceiptStoreFetch("final_not_kept")
		}
	default:
		// Not final (yet, or the L1 endpoint has no finalized block): its block may still be
		// reorged out, so a later vote needs a canonical hash check or a new receipt.
		s.keepForVoteLocked(e, receipt)
		metrics.RecordReceiptStoreFetch("not_final")
	}
	e.state = stateDone
}

// keepForVoteLocked keeps a receipt that is not kept as final for the vote generation that
// queued e (e.voteGen), byte-accounted, so that vote's handlers read it from memory. They apply
// their own finality check. Speculative-only entries are not kept.
func (s *receiptStore) keepForVoteLocked(e *receiptEntry, receipt *ethTypes.Receipt) {
	if e.speculative {
		return
	}
	// Free bytes only: a copy kept until the next vote never evicts final receipts.
	size := receiptSize(receipt)
	if s.bytes+size > s.maxBytes {
		s.evictExpiredLocked()
	}
	if s.bytes+size <= s.maxBytes {
		e.keptForVote, e.size, e.storedAt = true, size, s.now()
		s.bytes += e.size
	}
}

// reserveBytesLocked makes room for size bytes. Speculative results may use only 7/8 of the byte
// budget; a vote result may also evict kept speculative receipts.
func (s *receiptStore) reserveBytesLocked(size int, speculative bool) bool {
	limit := s.maxBytes
	if speculative {
		limit -= s.maxBytes / 8
	}
	if size > limit {
		return false
	}
	if s.bytes+size <= limit {
		return true
	}
	s.evictExpiredLocked()
	if s.bytes+size <= limit {
		return true
	}
	if speculative {
		return false
	}
	// A vote result makes room: kept speculative receipts first, then the oldest final receipts
	// kept by earlier votes, so final receipts cannot hold the budget until they expire.
	for s.bytes+size > limit && s.evictOldestLocked(func(e *receiptEntry) bool { return e.final && e.speculative }) {
	}
	for s.bytes+size > limit && s.evictOldestLocked(func(e *receiptEntry) bool { return e.final }) {
	}
	return s.bytes+size <= limit
}

func (s *receiptStore) expiredLocked(e *receiptEntry) bool {
	if e.state != stateDone {
		return false
	}
	switch {
	case e.final:
		return s.now().Sub(e.storedAt) > receiptStoreTTL
	case e.negative:
		return s.now().Sub(e.storedAt) > receiptStoreNegativeTTL
	case e.keptForVote:
		return e.voteGen != s.voteGen.Load() || s.now().Sub(e.storedAt) > receiptStoreNegativeTTL
	default:
		return true
	}
}

func (s *receiptStore) removeLocked(h common.Hash, e *receiptEntry) {
	s.bytes -= e.size
	delete(s.entries, h)
	s.releaseSenderLocked(e)
}

func (s *receiptStore) evictExpiredLocked() {
	for h, e := range s.entries {
		if s.expiredLocked(e) {
			s.removeLocked(h, e)
		}
	}
}

// receiptSize is a rough in-memory size, enough to bound the store.
func receiptSize(r *ethTypes.Receipt) int {
	size := 512
	for _, l := range r.Logs {
		if l == nil {
			continue
		}
		size += 128 + len(l.Data) + 32*len(l.Topics)
	}
	return size
}

type voteReceiptsKey struct{}

// WithVoteReceipts marks ctx as the ExtendVote side-tx path: receipt lookups under it use the
// background store's vote lane. Other callers (queries, bridge) keep the direct fetch.
func WithVoteReceipts(ctx context.Context) context.Context {
	return context.WithValue(ctx, voteReceiptsKey{}, true)
}

func isVoteReceiptsCtx(ctx context.Context) bool {
	v, _ := ctx.Value(voteReceiptsKey{}).(bool)
	return v
}

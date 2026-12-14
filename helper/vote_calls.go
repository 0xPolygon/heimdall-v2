package helper

import (
	"context"
	"sync"
	"time"

	"github.com/0xPolygon/heimdall-v2/contracts/rootchain"
	"github.com/0xPolygon/heimdall-v2/contracts/stakemanager"
)

// Contract and Bor reads carried across vote windows. Side handlers make some external calls
// that the receipt store does not cover: the root chain checkpoint read of an ACK, the stake
// manager read of a validator join, and the Bor root hash and block existence reads of a new
// checkpoint. Under the short side-tx window a call slower than the window would start over at
// every try and its side tx would never be voted. Inside a vote such a call runs detached with
// its normal timeout; a try whose window closes leaves it running, and the next try (or the vote
// after the CheckTx prefetch) uses its result. Calls outside a vote are unchanged.
const (
	// carriedMax bounds the calls kept (a handful of side txs need them at a time).
	carriedMax = 64
	// carriedMaxPrefetch is the share CheckTx prefetches may use, so votes always keep room.
	carriedMaxPrefetch = carriedMax / 2
	// carriedMaxJoinPrefetch bounds prefetched join reads: one validator key could otherwise send
	// joins for arbitrary validator IDs.
	carriedMaxJoinPrefetch = 8
)

// carriedTTL is how long a successful result of kind is reused. These reads see mutable state
// at the latest block (the base branch reads it at vote time), so a result is reused only
// briefly: L1 contract state for about half an L1 block, Bor reads within the 10 s merkle cache
// of x/checkpoint. A result is reused only when the handler could accept it later too (a
// checkpoint on the root chain, Bor blocks that exist, a root hash); a not-found answer is read
// again.
func carriedTTL(kind carryKind) time.Duration {
	switch kind {
	case carryBorHead, carryMainHead:
		return time.Second
	case carryHeader, carryValidator:
		return 6 * time.Second
	default:
		return 5 * time.Second
	}
}

// carryKind names what a carried call reads.
type carryKind int

const (
	carryHeader carryKind = iota
	carryValidator
	carryRootHash
	carryBlocksExist
	carryBorHead
	carryMainHead
)

// carryKey identifies a carried call: its kind, the contract instance (nil for Bor) and the reads
// needed for the requested height or range.
type carryKey struct {
	kind          carryKind
	inst          any
	a, b, c       uint64
	confirmations uint64
}

// carriedCall is one call; its fields are written before done is closed.
type carriedCall struct {
	previous *carriedCall // fresh answer available during a refresh; protected by voteCarry.mu
	done     chan struct{}
	at       time.Time
	ttl      time.Duration
	val      any
	err      error
	reusable func(any) bool
}

// voteCarry holds the carried calls of one ContractCaller.
type voteCarry struct {
	mu        sync.Mutex
	workers   sync.WaitGroup
	ctx       context.Context //nolint:containedctx // node lifetime shared by detached reads and retry watches
	cancel    context.CancelFunc
	admission *speculativeBudget
	calls     map[carryKey]*carriedCall
	retries   map[carryKey]chan struct{}
}

func newVoteCarry() *voteCarry {
	ctx, cancel := context.WithCancel(context.Background()) //nolint:gosec // CloseVoteReads cancels this caller
	budget := newSpeculativeBudget(time.Now())
	return &voteCarry{admission: budget, ctx: ctx, cancel: cancel, calls: make(map[carryKey]*carriedCall), retries: make(map[carryKey]chan struct{})}
}

func (cc *carriedCall) finished() bool {
	select {
	case <-cc.done:
		return true
	default:
		return false
	}
}

// reusableNow reports whether a finished call can serve another try: it succeeded with a result
// the handler could accept later too, and it is recent.
func (cc *carriedCall) reusableNow() bool {
	return cc.finished() && cc.err == nil && cc.reusable(cc.val) && time.Since(cc.at) <= cc.ttl
}

// forRequest is called under voteCarry.mu. A vote can use the previous observation
// while its refresh is running, up to its original expiry.
func (cc *carriedCall) forRequest(refresh bool) *carriedCall {
	if cc == nil {
		return nil
	}
	if !cc.finished() {
		if cc.previous != nil && cc.previous.reusableNow() {
			return cc.previous
		}
		return cc
	}
	if refresh && (cc.err != nil || !cc.reusable(cc.val)) && time.Since(cc.at) < time.Second {
		return cc
	}
	if cc.reusableNow() && (!refresh || time.Since(cc.at) < cc.ttl/2) {
		return cc
	}
	return nil
}

// startCarried returns the call for k: the running one, a reusable finished one, or a new one
// started now with timeout. It is nil when the caller has no carry or no room: a CheckTx
// prefetch uses only carriedMaxPrefetch entries (joins carriedMaxJoinPrefetch), a vote all.
func startCarried[T any](c *ContractCaller, k carryKey, prefetch bool, timeout time.Duration, reusable func(T) bool, call func(context.Context) (T, error)) *carriedCall {
	vc := c.voteCarry
	if vc == nil {
		return nil
	}
	vc.mu.Lock()
	defer vc.mu.Unlock()
	if vc.ctx.Err() != nil {
		return nil
	}
	old := vc.calls[k]
	if usable := old.forRequest(prefetch); usable != nil {
		return usable
	}
	var previous *carriedCall
	if old != nil && old.reusableNow() {
		// Refresh while this observation is still usable. Keep at most one prior answer.
		old.previous = nil
		previous = old
	} else if !vc.roomLocked(k.kind, prefetch) {
		return nil
	}
	cc := &carriedCall{done: make(chan struct{}), ttl: carriedTTL(k.kind), previous: previous, reusable: func(v any) bool { t, _ := v.(T); return reusable(t) }}
	vc.calls[k] = cc
	vc.workers.Go(func() {
		runCarriedCall(vc.ctx, cc, timeout, call)
	})
	return cc
}

// runCarriedCall uses the node lifetime so a later vote can join the same read.
func runCarriedCall[T any](ctx context.Context, cc *carriedCall, timeout time.Duration, call func(context.Context) (T, error)) {
	defer close(cc.done)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// Isolate client panics before publishing the result to waiting votes.
	cc.val, cc.err = RunIsolated(func() (T, error) { return call(ctx) })
	cc.at = time.Now()
}

// roomLocked drops finished entries that cannot be reused and reports whether a new call of kind
// fits: a prefetch within its share, a vote within carriedMax.
func (vc *voteCarry) roomLocked(kind carryKind, prefetch bool) bool {
	limit := carriedMax
	if prefetch {
		limit = carriedMaxPrefetch
	}
	n, joins := 0, 0
	for key, cc := range vc.calls {
		if cc.finished() && cc.forRequest(prefetch) == nil && !cc.reusableNow() {
			delete(vc.calls, key)
			continue
		}
		n++
		if key.kind == carryValidator {
			joins++
		}
	}
	if prefetch && kind == carryValidator && joins >= carriedMaxJoinPrefetch {
		return false
	}
	return n < limit
}

// voteCall is call inside a vote: it waits for the carried call until ctx ends; the call keeps
// running after that for the next try. Outside a vote (or with no room to carry) it is call(ctx).
func voteCall[T any](ctx context.Context, c *ContractCaller, k carryKey, timeout time.Duration, reusable func(T) bool, call func(context.Context) (T, error)) (T, error) {
	if !isVoteReceiptsCtx(ctx) {
		return call(ctx)
	}
	checkpoint := checkpointForRead(ctx, k)
	if checkpoint != nil {
		k = checkpoint.key(k.kind)
	}
	cc := startCarried(c, k, false, timeout, reusable, call) // runs detached: outlives this vote window, bounded by timeout
	if cc == nil {
		return call(ctx)
	}
	select {
	case <-cc.done:
	case <-ctx.Done():
		// A result that is ready wins over a window that has just closed.
		select {
		case <-cc.done:
		default:
			trackVoteRetry(c, k, checkpoint, timeout, reusable, call)
			var zero T
			return zero, ctx.Err()
		}
	}
	if checkpoint != nil && cc.err == nil {
		recordCheckpointTime(ctx, k.kind, cc.at)
	}
	if cc.err == nil && (checkpoint != nil || k.kind == carryValidator) {
		trackVoteRetry(c, k, checkpoint, timeout, reusable, call)
	}
	v, _ := cc.val.(T)
	return v, cc.err
}

// rootHeader is one headerBlocks entry of the root chain contract.
type rootHeader struct {
	root                  [32]byte
	start, end, createdAt uint64
	proposer              string
}

func headerKeyOf(inst *rootchain.Rootchain, headerID, interval uint64) carryKey {
	return carryKey{kind: carryHeader, inst: inst, a: headerID, b: interval}
}

// A zero entry means the checkpoint is not on the root chain yet: read again.
func headerFound(h rootHeader) bool { return h.end > 0 }

// PrefetchHeaderInfo starts the carried root chain read for checkpoint headerID without waiting
// (CheckTx of a validator's checkpoint ACK), so the vote finds it ready.
func (c *ContractCaller) PrefetchHeaderInfo(headerID uint64, inst *rootchain.Rootchain, childBlockInterval uint64) {
	startCarried(c, headerKeyOf(inst, headerID, childBlockInterval), true, c.MainChainTimeout, headerFound,
		func(ctx context.Context) (rootHeader, error) {
			return c.readHeaderInfo(ctx, headerID, inst, childBlockInterval)
		})
}

func validatorKeyOf(inst *stakemanager.Stakemanager, valID uint64) carryKey {
	return carryKey{kind: carryValidator, inst: inst, a: valID}
}

func rootHashKeyOf(start, end, checkpointLength uint64) carryKey {
	return carryKey{kind: carryRootHash, a: start, b: end, c: checkpointLength}
}

func rootHashRead(h []byte) bool { return len(h) > 0 }

func blocksExistKeyOf(number uint64) carryKey { return carryKey{kind: carryBlocksExist, a: number} }

// Blocks that do not exist yet are checked again.
func blocksExist(ok bool) bool { return ok }

// PrefetchCheckpointRoot starts the carried Bor reads a new checkpoint needs (blocks up to
// end+confirmations exist, root hash of start..end) without waiting (CheckTx of the current
// proposer's checkpoint), so the vote finds them ready.
func (c *ContractCaller) PrefetchCheckpointRoot(start, end, checkpointLength, confirmations uint64) {
	if end+confirmations < end {
		return
	}
	cp := checkpointRead{start, end, checkpointLength, confirmations}
	startCarried(c, cp.key(carryBlocksExist), true, c.BorChainTimeout, blocksExist,
		func(ctx context.Context) (bool, error) {
			ok, err := c.checkIfBlocksExist(ctx, end+confirmations)
			if err == nil && ok {
				startCarried(c, cp.key(carryRootHash), true, c.BorChainTimeout, rootHashRead,
					func(ctx context.Context) ([]byte, error) { return c.readRootHash(ctx, start, end, checkpointLength) })
			}
			return ok, err
		})
}

// carriedCountForTest returns how many calls of kind c carries.
func (c *ContractCaller) carriedCountForTest(kind carryKind) int {
	if c.voteCarry == nil {
		return 0
	}
	c.voteCarry.mu.Lock()
	defer c.voteCarry.mu.Unlock()
	n := 0
	for k := range c.voteCarry.calls {
		if k.kind == kind {
			n++
		}
	}
	return n
}

package helper

import (
	"context"
	"sync/atomic"
	"time"
)

type checkpointRead struct {
	start, end, length, confirmations uint64
}

type (
	checkpointReadKey   struct{}
	checkpointReadScope struct {
		checkpointRead
		root, depth atomic.Int64
	}
)

// WithCheckpointRead binds a vote's Bor lookups to the same confirmation requirement on retry.
func WithCheckpointRead(ctx context.Context, start, end, length, confirmations uint64) context.Context {
	if !isVoteReceiptsCtx(ctx) {
		return ctx
	}
	return context.WithValue(ctx, checkpointReadKey{}, &checkpointReadScope{checkpointRead: checkpointRead{start, end, length, confirmations}})
}

func checkpointForRead(ctx context.Context, k carryKey) *checkpointRead {
	scope, _ := ctx.Value(checkpointReadKey{}).(*checkpointReadScope)
	if scope == nil {
		return nil
	}
	cp := &scope.checkpointRead
	if k == rootHashKeyOf(cp.start, cp.end, cp.length) || k == blocksExistKeyOf(cp.end+cp.confirmations) {
		return cp
	}
	return nil
}

func (cp checkpointRead) key(kind carryKind) carryKey {
	return carryKey{kind: kind, a: cp.start, b: cp.end, c: cp.length, confirmations: cp.confirmations}
}

func trackVoteRetry[T any](c *ContractCaller, k carryKey, cp *checkpointRead, timeout time.Duration, reusable func(T) bool, call func(context.Context) (T, error)) {
	if cp != nil {
		c.voteCarry.watchRetry(cp.key(carryRootHash), func() {
			c.PrefetchCheckpointRoot(cp.start, cp.end, cp.length, cp.confirmations)
		})
		return
	}
	if k.kind == carryValidator || k.kind == carryBorHead || k.kind == carryMainHead {
		c.voteCarry.watchRetry(k, func() { startCarried(c, k, true, timeout, reusable, call) })
	}
}

// Keep pending operations warm until committed state prunes them or the bridge retry horizon expires.
func (vc *voteCarry) watchRetry(k carryKey, refresh func()) {
	vc.mu.Lock()
	defer vc.mu.Unlock()
	// Checkpoint ranges and the latest Bor head must remain admissible during a burst of joins.
	if vc.ctx.Err() != nil || vc.retries[k] != nil || vc.retrySlotsFull(k.kind) {
		return
	}
	stop := make(chan struct{})
	vc.retries[k] = stop
	horizon := voteRetryHorizon()
	vc.workers.Go(func() { vc.refreshUntil(k, stop, horizon, refresh) })
}

func voteRetryHorizon() time.Duration {
	return max(GetConfig().SHStakeUpdateInterval, DefaultSHStakeUpdateInterval) + time.Hour
}

func (vc *voteCarry) refreshUntil(k carryKey, stop chan struct{}, horizon time.Duration, refresh func()) {
	ticker := time.NewTicker(carriedTTL(k.kind) / 3)
	defer ticker.Stop()
	expiry := time.NewTimer(horizon)
	defer expiry.Stop()
	for {
		select {
		case <-vc.ctx.Done():
			return
		case <-stop:
			return
		case <-expiry.C:
			vc.mu.Lock()
			if vc.retries[k] == stop {
				delete(vc.retries, k)
			}
			vc.mu.Unlock()
			return
		case <-ticker.C:
			refresh()
		}
	}
}

// PruneVoteReadRetries stops work once committed state has moved past the pending side message.
// The predicates read local state only. At most eight watches are visited per vote.
func (c *ContractCaller) PruneVoteReadRetries(joined, checkpointed func(uint64) bool) {
	vc := c.voteCarry
	if vc == nil {
		return
	}
	vc.mu.Lock()
	defer vc.mu.Unlock()
	for k, stop := range vc.retries {
		if (k.kind == carryValidator && joined(k.a)) || (k.kind == carryRootHash && checkpointed(k.a)) {
			delete(vc.retries, k)
			close(stop)
		}
	}
}

// CheckpointReadTime returns when the Bor observation was made. An untracked vote
// result has no known lifetime and cannot be promoted into the shared verifier cache.
func CheckpointReadTime(ctx context.Context, root bool) time.Time {
	if !isVoteReceiptsCtx(ctx) {
		return time.Now()
	}
	scope, _ := ctx.Value(checkpointReadKey{}).(*checkpointReadScope)
	if scope == nil {
		return time.Time{}
	}
	at := scope.depth.Load()
	if root {
		at = scope.root.Load()
	}
	if at == 0 {
		return time.Time{}
	}
	return time.Unix(0, at)
}

func recordCheckpointTime(ctx context.Context, kind carryKind, at time.Time) {
	scope := ctx.Value(checkpointReadKey{}).(*checkpointReadScope)
	if kind == carryRootHash {
		scope.root.Store(at.UnixNano())
		return
	}
	scope.depth.Store(at.UnixNano())
}

// Keep independent shares for joins, checkpoints and the single latest Bor head.
func (vc *voteCarry) retrySlotsFull(kind carryKind) bool {
	limit := 1
	if kind == carryValidator {
		limit = carriedMaxJoinPrefetch - 4
	}
	if kind == carryRootHash {
		limit = 2
	}
	n := 0
	for key := range vc.retries {
		if key.kind == kind {
			n++
		}
	}
	return n >= limit
}

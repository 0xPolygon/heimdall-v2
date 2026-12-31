package listener

import (
	"context"
	"fmt"
	"time"

	"github.com/0xPolygon/heimdall-v2/bridge/util"
	"github.com/0xPolygon/heimdall-v2/helper"
	"github.com/0xPolygon/heimdall-v2/metrics"
)

// resolveRecoverableStateSyncRange finds the portion of [gapStart, gapEnd]
// that's actually worth recovering and logs the outcome. ok is false only
// when none of the gap is old enough yet — the caller should return without
// looping. A boundary-discovery error does not make ok false: it falls back
// to the full gap instead, since one bad probe isn't proof the rest of the
// gap is unrecoverable.
func (rl *RootChainListener) resolveRecoverableStateSyncRange(ctx context.Context, gapStart, gapEnd int64) (start, end int64, ok bool) {
	// The gap between heimdall's stateId and the subgraph's latest is not
	// necessarily a real miss — it's what normal L1 finality lag looks like
	// every cycle too. Find the highest stateId actually old enough to be
	// worth recovering before touching anything else in the gap: a stateId
	// whose L1 event isn't past SHMaxDepthDuration yet would just be skipped
	// by processEvent anyway, but discovering that costs a subgraph lookup
	// plus an L1 receipt and block-time fetch per ID. Binary-searching the
	// boundary turns the common case (the whole gap is only finality lag,
	// nothing recoverable yet) into a single check instead of a pass over
	// every ID, and a genuine backlog into O(log gap) lookups instead of
	// O(gap).
	recoverableEnd, err := rl.findRecoverableStateSyncBoundary(ctx, gapStart, gapEnd)
	if err != nil {
		// A probe failure (a bad row, a transient subgraph/RPC blip) isn't
		// evidence the gap is unrecoverable — it's one lookup that didn't
		// resolve. Fall back to attempting every ID individually, exactly
		// like before this optimization existed: queueMissingStateSyncs already
		// tolerates and logs a per-ID failure without aborting the rest of
		// the gap, so a single permanently bad row can't block recovery of
		// unrelated missing state syncs.
		rl.Logger.Warn("Self-healing: failed to determine recoverable state-sync boundary; falling back to per-ID recovery", "gapStart", gapStart, "gapEnd", gapEnd, "error", err)
		return gapStart, gapEnd, true
	}
	if recoverableEnd < gapStart {
		rl.Logger.Info("Self-healing: entire state-sync gap is within the finality depth window; nothing to recover yet", "gapStart", gapStart, "gapEnd", gapEnd)
		return 0, 0, false
	}
	if recoverableEnd < gapEnd {
		rl.Logger.Info("Self-healing: part of the state-sync gap is still within the finality depth window; will retry next cycle", "recoverableEnd", recoverableEnd, "gapEnd", gapEnd)
	}
	return gapStart, recoverableEnd, true
}

// queueMissingStateSyncs queues one task per stateId in [start, end] that
// heimdall hasn't stored, in ID order, without waiting for the records: the
// clerk processor orders its tasks, retries them and checks that heimdall
// stored them. IDs that couldn't be queued get one more try after the rest,
// so a short outage doesn't leave them to the next cycle.
func (rl *RootChainListener) queueMissingStateSyncs(ctx context.Context, start, end int64) {
	var failed []int64
	for stateId := start; stateId <= end; stateId++ {
		if ctx.Err() != nil {
			return
		}
		if !rl.queueMissingStateSync(ctx, stateId) {
			failed = append(failed, stateId)
		}
	}

	for _, stateId := range failed {
		if ctx.Err() != nil {
			return
		}
		if !rl.queueMissingStateSync(ctx, stateId) {
			rl.Logger.Error("Self-healing: giving up on stateId until the next cycle", "stateId", stateId)
		}
	}
}

// queueMissingStateSync queues the task for stateId unless heimdall already
// stored it, and reports false when the event couldn't be resolved or queued.
func (rl *RootChainListener) queueMissingStateSync(ctx context.Context, stateId int64) bool {
	if _, err := util.GetClerkEventRecord(stateId, rl.cliCtx.Codec); err == nil {
		rl.Logger.Info("Self-healing: state ID already synced on Heimdall; skipping", "stateId", stateId)
		return true
	}

	rl.Logger.Info("Self-healing: missing state detected; processing StateSynced event", "stateId", stateId)

	// getStateSynced retries its lookups internally, each on its own backoff;
	// no outer retry here, so a deterministic content mismatch isn't retried
	// back to back.
	stateSynced, err := rl.getStateSynced(ctx, stateId)
	if err != nil {
		rl.Logger.Error("Self-healing: failed to retrieve StateSynced event for missing state", "stateId", stateId, "error", err)
		return false
	}

	var ignored bool
	if err = helper.ExponentialBackoff(func() error {
		ignored, err = rl.processEvent(ctx, stateSynced)
		return err
	}, 3, time.Second); err != nil {
		rl.Logger.Error("Self-healing: failed to process StateSynced event", "stateId", stateId, "error", err)
		return false
	}

	if !ignored {
		metrics.SelfHealStateSyncsProcessed.Inc()
	}
	return true
}

// findRecoverableStateSyncBoundary returns the highest stateId in [lo, hi]
// whose L1 event is old enough to be worth recovering (block time at least
// SHMaxDepthDuration in the past), or lo-1 if even the oldest stateId in the
// gap is too recent. StateSynced stateIds increase monotonically with L1
// block number, so "old enough" is monotonically non-increasing across the
// range (older stateId -> earlier block -> more time has passed): a standard
// binary search finds the boundary in O(log(hi-lo)) L1 lookups instead of
// checking every ID in the gap. The two ends are checked first so the common
// cases (the whole gap is too recent, or the whole gap is already old
// enough) resolve with a single lookup instead of a full search.
func (rl *RootChainListener) findRecoverableStateSyncBoundary(ctx context.Context, lo, hi int64) (int64, error) {
	boundary, done, err := rl.checkStateSyncBoundaryEndpoints(ctx, lo, hi)
	if err != nil || done {
		return boundary, err
	}

	for lo < hi {
		mid := lo + (hi-lo+1)/2

		midOldEnough, err := rl.stateSyncOldEnough(ctx, mid)
		if err != nil {
			return 0, err
		}

		if midOldEnough {
			lo = mid
		} else {
			hi = mid - 1
		}
	}

	return lo, nil
}

// checkStateSyncBoundaryEndpoints handles findRecoverableStateSyncBoundary's
// fast paths: lo not old enough (nothing in the gap is recoverable yet), a
// single-id gap (one probe already answers it), and hi already old enough
// (the whole gap is recoverable). done is true once boundary is fully
// resolved this way, without needing the binary search below.
func (rl *RootChainListener) checkStateSyncBoundaryEndpoints(ctx context.Context, lo, hi int64) (boundary int64, done bool, err error) {
	loOldEnough, err := rl.stateSyncOldEnough(ctx, lo)
	if err != nil {
		return 0, true, err
	}
	if !loOldEnough {
		return lo - 1, true, nil
	}
	if lo == hi {
		return lo, true, nil
	}

	hiOldEnough, err := rl.stateSyncOldEnough(ctx, hi)
	if err != nil {
		return 0, true, err
	}
	if hiOldEnough {
		return hi, true, nil
	}

	return 0, false, nil
}

// stateSyncOldEnough resolves stateId's L1 event and reports whether its
// block time is past the self-heal recovery depth. It reuses getStateSynced's
// full validation path — the same strictness self-heal always applies to a
// resolved event — purely to read the event's block timestamp; a probe ID
// that ends up inside the recoverable range gets resolved again by the
// caller's processing loop, which is a small, bounded amount of repeated
// work (at most a handful of probe IDs per cycle) traded for skipping the
// entire too-recent remainder of the gap.
func (rl *RootChainListener) stateSyncOldEnough(ctx context.Context, stateId int64) (bool, error) {
	vLog, err := rl.getStateSynced(ctx, stateId)
	if err != nil {
		return false, fmt.Errorf("resolving stateId %d for age check: %w", stateId, err)
	}

	blockTime, err := rl.contractCaller.GetMainChainBlockTime(ctx, vLog.BlockNumber)
	if err != nil {
		return false, fmt.Errorf("fetching block time for stateId %d: %w", stateId, err)
	}

	return time.Since(blockTime) >= helper.GetConfig().SHMaxDepthDuration, nil
}

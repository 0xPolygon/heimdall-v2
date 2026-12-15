package helper

import (
	"context"
	"errors"
	"time"

	"github.com/ethereum/go-ethereum/common"
	ethTypes "github.com/ethereum/go-ethereum/core/types"

	"github.com/0xPolygon/heimdall-v2/metrics"
)

// voteHedgeAfter is how long a vote waits on a speculative fetch already in flight before it
// starts its own call for the same hash (var so tests can change it).
var voteHedgeAfter = 100 * time.Millisecond

// hedgeCall is a vote's own L1 call for a hash whose speculative fetch was already in flight
// when the vote needed it: that call may be stuck (up to the RPC timeout) while the vote has a
// short window. Votes use its result; the entry keeps it only when the entry's own fetch failed
// after the hedge succeeded.
type hedgeCall struct {
	done    chan struct{}
	gen     uint64 // vote generation that scheduled it
	epoch   uint64 // finality epoch its finalized number was read in
	receipt *ethTypes.Receipt
	final   bool
	err     error
}

var errHedgeNotRun = errors.New("hedge not run")

// hedgeLocked returns the vote hedge for e, scheduling one when e is a speculative fetch in
// flight and it has no usable one. A hedge still running is shared. A finished one is reused
// only if it succeeded and either was final or belongs to the current vote: a non-final
// receipt may be reorged out, so a later vote fetches again. The hedge waits voteHedgeAfter,
// then calls L1 until deadline; it is skipped or cancelled as soon as the entry finishes.
func (s *receiptStore) hedgeLocked(h common.Hash, e *receiptEntry, deadline time.Time) *hedgeCall {
	if e.state != stateInFlight || !e.fromSpeculative || s.rpcContext().Err() != nil {
		return nil
	}
	gen := s.voteGen.Load()
	if hc := e.hedge; hc != nil {
		select {
		case <-hc.done:
			if hc.err == nil && hc.epoch == s.finEpoch.Load() && (hc.final || hc.gen == gen) {
				return hc
			}
		default:
			return hc
		}
	}
	hc := &hedgeCall{done: make(chan struct{}), gen: gen}
	e.hedge = hc
	s.workers.Go(func() { s.runHedge(h, e, hc, deadline) })
	return hc
}

func (s *receiptStore) runHedge(h common.Hash, e *receiptEntry, hc *hedgeCall, deadline time.Time) {
	defer close(hc.done)
	if limit := s.now().Add(s.timeout); limit.Before(deadline) {
		deadline = limit
	}
	ctx, cancel := context.WithDeadline(s.rpcContext(), deadline)
	defer cancel()

	if !hedgeDue(ctx, e.done) {
		hc.err = errHedgeNotRun
		return
	}
	// Cancel the call as soon as the entry has its own result.
	go func() {
		select {
		case <-e.done:
			cancel()
		case <-ctx.Done():
		}
	}()
	hc.epoch = s.finEpoch.Load() // before the finalized read: a later correction voids it
	fin, finErr := s.finalized()
	r, err := RunIsolated(func() (*ethTypes.Receipt, error) { return s.fetchReceipt(ctx, h) })
	hc.receipt, hc.err, hc.final = classifyFetch(r, err, fin, finErr)
	select {
	case <-e.done:
		metrics.RecordReceiptStoreFetch("hedge_cancelled")
	default:
		if hc.err != nil {
			metrics.RecordReceiptStoreFetch("hedge_error")
		} else {
			metrics.RecordReceiptStoreFetch("hedge_ok")
		}
	}
}

// hedgeDue waits voteHedgeAfter and reports whether the hedge should still run: false when the
// entry finished or ctx ended first.
func hedgeDue(ctx context.Context, entryDone <-chan struct{}) bool {
	t := time.NewTimer(voteHedgeAfter)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-entryDone:
		return false
	case <-ctx.Done():
		return false
	}
}

// succeeded returns the hedge's result when it already answered without error (non-blocking,
// nil-safe).
func (hc *hedgeCall) succeeded() (*ethTypes.Receipt, bool, bool) {
	if hc == nil {
		return nil, false, false
	}
	select {
	case <-hc.done:
		return hc.receipt, hc.final, hc.err == nil
	default:
		return nil, false, false
	}
}

// await returns the hedge's receipt when it answers first; ok is false when the entry finished
// first, ctx ended, or the hedge failed (failed is then true): the caller then reads the entry
// as usual. A hedge that already answered wins over an expired ctx, like a stored receipt.
func (hc *hedgeCall) await(ctx context.Context, entryDone <-chan struct{}) (receipt *ethTypes.Receipt, final, ok, failed bool) {
	select {
	case <-entryDone:
	case <-ctx.Done():
	case <-hc.done:
		if hc.err != nil {
			return nil, false, false, true
		}
		return hc.receipt, hc.final, true, false
	}
	// The entry finished or the window closed: a hedge that already succeeded still wins (the
	// original may have failed), like a receipt the store holds.
	select {
	case <-hc.done:
		if hc.err == nil {
			return hc.receipt, hc.final, true, false
		}
	default:
	}
	return nil, false, false, false
}

// waitDone reports whether done closed. A ready result wins over an expired ctx, also when both
// happen at the same moment: after the window the vote still uses what the store holds.
func waitDone(ctx context.Context, done <-chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
	}
	select {
	case <-done:
		return true
	case <-ctx.Done():
		select {
		case <-done:
			return true
		default:
			return false
		}
	}
}

// waitHedge uses the vote's hedge for e when it answers first. A hedge that failed (e.g. it
// inherited a shorter deadline) is replaced while the wait still has time, a bounded number of
// times. ok is false when the caller must read the entry instead.
func (s *receiptStore) waitHedge(ctx context.Context, h common.Hash, e *receiptEntry) (*ethTypes.Receipt, bool, bool) {
	deadline, has := ctx.Deadline()
	if !has {
		deadline = s.now().Add(s.timeout)
	}
	for range 3 {
		s.mu.Lock()
		hc := s.hedgeLocked(h, e, deadline) //nolint:contextcheck // a hedge is shared by the block's votes and bounded by deadline, not by this caller's ctx
		s.mu.Unlock()
		if hc == nil {
			return nil, false, false
		}
		r, final, ok, again := s.useHedge(ctx, hc, e.done)
		if ok {
			return r, final, true
		}
		if !again {
			return nil, false, false
		}
	}
	return nil, false, false
}

// useHedge waits on hc and returns its result when the vote can use it. again is true when the
// vote should try a new hedge: hc failed, or it is a non-final result from an older vote's hedge
// (its block may have been reorged out since), and the wait still has time.
func (s *receiptStore) useHedge(ctx context.Context, hc *hedgeCall, entryDone <-chan struct{}) (*ethTypes.Receipt, bool, bool, bool) {
	r, final, ok, failed := hc.await(ctx, entryDone)
	// A non-final result of an older vote, or any result read before a finality correction, may
	// come from a replaced block: make a new call instead.
	stale := ok && ((!final && hc.gen != s.voteGen.Load()) || hc.epoch != s.finEpoch.Load())
	if ok && final && !s.stillFinal(r) {
		return nil, false, false, ctx.Err() == nil
	}
	if ok && !stale {
		return r, final, true, false
	}
	return nil, false, false, (stale || failed) && ctx.Err() == nil
}

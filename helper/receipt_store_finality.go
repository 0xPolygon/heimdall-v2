package helper

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	ethTypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/rpc"

	"github.com/0xPolygon/heimdall-v2/metrics"
)

// refresher reads the L1 finalized number in the background. The latest successful answer is
// used as is (no "never lower" rule: a wrong high value must not survive its correction).
func (s *receiptStore) refresher() {
	t := time.NewTicker(finalizedRefreshInterval)
	defer t.Stop()
	for {
		if s.active() || (s.proofState.head != nil && len(s.proofHeights()) > 0) {
			s.refreshFinalized()
		}
		select {
		case <-t.C:
		case <-s.wake:
		case <-s.quit:
			return
		}
	}
}

// markActive records a request. The first one after an idle period wakes the refresher, so the
// finalized number is read again right away.
func (s *receiptStore) markActive() {
	now := time.Now().UnixNano() // wall clock, not s.now: read without s.mu
	if prev := s.lastActive.Swap(now); time.Duration(now-prev) > time.Duration(s.idleAfter.Load()) {
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
}

// active reports whether the store had a request within its idle time. While idle the refresher
// does not poll L1; the last known number is only more conservative.
func (s *receiptStore) active() bool {
	return time.Duration(time.Now().UnixNano()-s.lastActive.Load()) <= time.Duration(s.idleAfter.Load())
}

// Only an explicit RPC capability error permits votes to use confirmation depth.
// A missing finalized block can also mean that the node is still syncing.
func finalizedTagUnsupported(err error) bool {
	var rpcErr rpc.Error
	if !errors.As(err, &rpcErr) {
		return false
	}
	message := strings.ToLower(rpcErr.Error())
	message = strings.NewReplacer("'", "", "\"", "").Replace(message)
	for _, phrase := range []string{
		"finalized not supported", "finalized is not supported", "finalized block tag is not supported",
		"unsupported block tag: finalized", "unsupported block tag finalized", "unsupported finalized block tag",
		"finalized block is not supported", "does not support the finalized block tag",
	} {
		if strings.Contains(message, phrase) {
			return true
		}
	}
	return false
}

func (s *receiptStore) refreshFinalized() {
	_, _, _ = s.refreshGroup.Do("head", func() (any, error) { s.readFinalized(); return struct{}{}, nil })
}

func (s *receiptStore) readFinalized() {
	ctx, cancel := context.WithTimeout(s.rpcContext(), min(finalizedTimeout, s.timeout))
	defer cancel()
	// Isolated: a panic in the L1 client (e.g. a malformed response) must not kill the node.
	n, err := RunIsolated(func() (uint64, error) { return s.fetchFinalized(ctx) })
	if err != nil {
		// Keep the last known number: an older number is only more conservative.
		s.refreshLatest(err)
		return
	}
	s.finMu.Lock()
	dropped := s.finOK && n < s.finNum
	s.finNum, s.finOK, s.finAt = n, true, time.Now()
	s.finFailSince = time.Time{} // a success ends a failure streak
	s.finMu.Unlock()
	if dropped {
		s.revokeAbove(n)
	}
}

// refreshLatest records a failed finalized read and, when the store has a latest-head reader,
// the latest head number, for votes on endpoints without a finalized block (voteFinality).
func (s *receiptStore) refreshLatest(finalizedErr error) {
	s.finMu.Lock()
	s.finErrAt = time.Now()
	if !finalizedTagUnsupported(finalizedErr) {
		s.finFailSince = time.Time{}
		s.latestOK = false
		s.finMu.Unlock()
		return
	}
	if s.finFailSince.IsZero() {
		s.finFailSince = s.finErrAt
	}
	s.finMu.Unlock()
	if s.fetchLatest == nil {
		return
	}
	ctx, cancel := context.WithTimeout(s.rpcContext(), min(finalizedTimeout, s.timeout))
	defer cancel()
	var head *ethTypes.Header
	n, err := RunIsolated(func() (uint64, error) {
		if s.proofState.head == nil {
			return s.fetchLatest(ctx)
		}
		var err error
		head, err = s.proofState.head(ctx)
		return headerNumber(head, err)
	})
	if err != nil {
		return
	}
	s.finMu.Lock()
	s.latestNum, s.latestOK, s.latestAt = n, true, time.Now()
	s.finMu.Unlock()
	if head != nil {
		s.refreshProofs(s.rpcContext(), head)
	}
}

// noFinalizedAfter is how long finalized reads must keep failing, with no success, before a vote
// may count confirmations instead (var so tests can shorten it).
var noFinalizedAfter = 30 * time.Second

// voteFreshness is how old the refresher's numbers may be for voteFinality (it reads them every
// finalizedRefreshInterval while the store has work).
const voteFreshness = 3 * finalizedRefreshInterval

// voteFinality decides a vote's finality check for a receipt in block from the refresher's
// numbers, without a lookup inside the vote window. done is false when they are not fresh
// enough; the caller then does its usual lookups.
//   - A fresh finalized number decides as the finalized check does.
//   - With no round-finalized answer, confirmations can use a fresh latest head after
//     the endpoint has explicitly rejected the finalized tag for noFinalizedAfter.
func (s *receiptStore) voteFinality(block, required uint64, allowConfirmations bool, head *ethTypes.Header) (done bool, err error) {
	s.finMu.Lock()
	defer s.finMu.Unlock()
	now := time.Now()
	if s.finOK && now.Sub(s.finAt) <= voteFreshness && !s.finErrAt.After(s.finAt) {
		if block <= s.finNum {
			return true, nil
		}
		return true, errAheadOfFinalized
	}
	// The endpoint has no finalized block only after a failure streak of noFinalizedAfter with no
	// success: one failure (e.g. at startup) never moves a vote onto the weaker rule.
	noFinalized := !s.finFailSince.IsZero() && now.Sub(s.finFailSince) >= noFinalizedAfter &&
		now.Sub(s.finErrAt) <= voteFreshness
	if allowConfirmations && noFinalized && s.latestOK && now.Sub(s.latestAt) <= voteFreshness {
		latest := s.latestNum
		if head != nil && head.Number != nil {
			latest = head.Number.Uint64()
		}
		return true, checkConfirmations(latest, block, required)
	}
	return false, nil
}

// revokeAbove removes kept final receipts above the finalized number n: their final claim was
// made with a number that turned out too high, so the block they came from may not be canonical.
// A later request fetches them again instead of reusing them once the number recovers.
func (s *receiptStore) revokeAbove(n uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Fetches and hedges still running were judged with the old number: void their claims too.
	s.finEpoch.Add(1)
	for h, e := range s.entries {
		if e.state == stateDone && e.final && (e.receipt.BlockNumber == nil || e.receipt.BlockNumber.Uint64() > n) {
			s.removeLocked(h, e)
			metrics.RecordReceiptStoreVoteWait("final_revoked")
		}
	}
}

// freshFinalized is finalized, but first reads the number again when the last read is older than
// two refresh intervals (the refresher was idle), so the first fetches after an idle period are
// not classified with an old number. With no number yet (cold start) it does not wait.
func (s *receiptStore) freshFinalized() (uint64, error) {
	s.finMu.Lock()
	stale := s.finOK && time.Since(s.finAt) > 2*finalizedRefreshInterval
	s.finMu.Unlock()
	if stale {
		s.refreshFinalized()
	}
	return s.finalized()
}

// finalized returns the last known L1 finalized block number. It never waits on L1.
func (s *receiptStore) finalized() (uint64, error) {
	s.finMu.Lock()
	defer s.finMu.Unlock()
	if !s.finOK {
		return 0, errNoFinalized
	}
	return s.finNum, nil
}

// stillFinal re-checks a kept final receipt against the latest finalized number.
func (s *receiptStore) stillFinal(r *ethTypes.Receipt) bool {
	fin, err := s.finalized()
	return err == nil && r != nil && r.BlockNumber != nil && r.BlockNumber.Uint64() <= fin
}

// recheckFinal re-checks a kept final claim against the latest finalized number. A revoked
// entry is removed, so it is not served as final again once the number recovers: a later
// request fetches the receipt again.
func (s *receiptStore) recheckFinal(h common.Hash, e *receiptEntry) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	current := s.entries[h] == e
	// A waiter may still hold the old pointer after a correction and recovery.
	if (current || e.finEpoch == s.finEpoch.Load()) && s.stillFinal(e.receipt) {
		return true
	}
	if current && e.final {
		s.removeLocked(h, e)
	}
	metrics.RecordReceiptStoreVoteWait("final_revoked")
	return false
}

// retryReceiptLocked transfers a usable candidate and its byte charge to the new vote.
// A full queue leaves the old entry available for a later request.
func (s *receiptStore) retryReceiptLocked(h common.Hash, e *receiptEntry, lane receiptLane) (*receiptEntry, bool) {
	if e.keptForVote && s.canonicalHash != nil && e.size <= receiptStoreMaxKeptBytes &&
		e.receipt.TxHash == h && e.receipt.BlockHash != (common.Hash{}) && e.receipt.BlockNumber != nil {
		if lane == laneSpeculative {
			return e, true // the next vote will revalidate it
		}
		next := s.enqueueLocked(h, laneVote, "", nil)
		if next != nil {
			next.candidate, next.size = e.receipt, e.size
		}
		return next, true
	}

	s.removeLocked(h, e)
	return nil, false
}

func (s *receiptStore) isCanonical(ctx context.Context, r *ethTypes.Receipt) bool {
	if r == nil {
		return false
	}
	hash, err := s.canonicalHash(ctx, r.BlockNumber)
	return err == nil && hash == r.BlockHash
}

// Promotion to finalized requires a canonical observation made after the finalized height
// was read. A proof from the confirmation-depth path can predate that observation.
func (s *receiptStore) validateCandidate(ctx context.Context, r *ethTypes.Receipt, fin uint64, finErr error) bool {
	if r == nil || r.BlockNumber == nil {
		return false
	}
	if finErr != nil || r.BlockNumber.Uint64() > fin {
		if s.matchesProof(ctx, r) {
			return true
		}
	}
	return s.isCanonical(ctx, r)
}

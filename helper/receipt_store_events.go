package helper

import (
	"context"

	"github.com/ethereum/go-ethereum/common"
	ethTypes "github.com/ethereum/go-ethereum/core/types"

	"github.com/0xPolygon/heimdall-v2/metrics"
)

type receiptLogKey struct{}

// A partial entry is only visible to side handlers requesting a log covered by its
// original fetch. Other events and full-receipt consumers must get their own complete read.
func (s *receiptStore) waitEntry(ctx context.Context, h common.Hash) *receiptEntry {
	index, scoped := ctx.Value(receiptLogKey{}).(uint64)
	for {
		e := s.request(h, laneVote)
		if e == nil {
			return nil
		}
		s.mu.Lock()
		if e.coversLog(index, scoped) {
			s.mu.Unlock()
			return e
		}
		if s.entries[h] == e {
			s.removeLocked(h, e)
		}
		s.mu.Unlock()
	}
}

func (e *receiptEntry) coversLog(index uint64, scoped bool) bool {
	if e.partial {
		_, ok := e.logIndices[index]
		return scoped && ok
	}
	if scoped && e.state != stateDone {
		e.requestLog(index)
	}
	return true
}

func (e *receiptEntry) requestLog(index uint64) {
	const maxRequestedLogs = 64
	if len(e.logIndices) >= maxRequestedLogs {
		return
	}
	if e.logIndices == nil {
		e.logIndices = make(map[uint64]struct{})
	}
	e.logIndices[index] = struct{}{}
}

// Publish the complete result to current waiters. For a large finalized receipt keep
// just the requested events in the cache, so unrelated logs cannot displace other votes.
func (s *receiptStore) publishReceiptLocked(h common.Hash, e *receiptEntry, r *ethTypes.Receipt, err error, final bool) {
	if final && len(e.logIndices) > 0 && receiptSize(r) > receiptStoreMaxKeptBytes {
		compact := selectReceiptLogs(r, e.logIndices)
		size := receiptSize(compact) + 32*len(e.logIndices)
		if s.reserveBytesLocked(size, false) {
			s.entries[h] = &receiptEntry{
				receipt: compact, finEpoch: e.finEpoch, final: true, partial: true, logIndices: e.logIndices, done: e.done,
				state: stateDone, size: size, storedAt: s.now(),
			}
			s.bytes += size
			e.logIndices = nil
			e.receipt, e.final, e.state = r, true, stateDone
			metrics.RecordReceiptStoreFetch("final")
			return
		}
	}
	e.logIndices = nil // complete receipts need no index map
	s.recordLocked(e, r, err, final)
}

func selectReceiptLogs(r *ethTypes.Receipt, indices map[uint64]struct{}) *ethTypes.Receipt {
	compact := *r
	compact.Logs = nil
	for _, log := range r.Logs {
		if log == nil {
			// Every side handler rejects a receipt containing a malformed log, even at another index.
			compact.Logs = []*ethTypes.Log{nil}
			break
		}
		if _, ok := indices[uint64(log.Index)]; ok {
			compact.Logs = append(compact.Logs, log)
		}
	}
	return &compact
}

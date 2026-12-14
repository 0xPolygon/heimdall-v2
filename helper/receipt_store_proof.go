package helper

import (
	"context"
	"math/big"
	"slices"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	ethTypes "github.com/ethereum/go-ethereum/core/types"
)

// The confirmation-depth path needs both the numbered block and the tip against which it
// was checked. A head change, including a replacement at the same height, invalidates the proof.
type receiptProofState struct {
	head     func(context.Context) (*ethTypes.Header, error)
	voteHead func(context.Context) (*ethTypes.Header, error)
	mu       sync.Mutex
	tip      common.Hash
	hashes   map[uint64]common.Hash
	at       time.Time
	cursor   uint64
}

func (s *receiptStore) proofHeights() []uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	horizon := s.proofHorizon
	heights := make(map[uint64]struct{})
	for _, e := range s.entries {
		r := e.candidate
		if e.keptForVote && time.Since(e.storedAt) < horizon {
			r = e.receipt
		}
		if r != nil && r.BlockNumber != nil && r.BlockNumber.IsUint64() && r.BlockHash != (common.Hash{}) {
			heights[r.BlockNumber.Uint64()] = struct{}{}
		}
	}
	result := make([]uint64, 0, len(heights))
	for h := range heights {
		result = append(result, h)
	}
	slices.Sort(result)
	return result
}

// Select pending heights whose canonical hash is still unknown at this tip. One
// writer (the coalesced refresher) rotates the bounded batch between polling cycles.
func (p *receiptProofState) pending(tip common.Hash, heights []uint64) []uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.tip != tip {
		p.tip = tip
		p.hashes = make(map[uint64]common.Hash)
	}
	for h := range p.hashes {
		if _, found := slices.BinarySearch(heights, h); !found {
			delete(p.hashes, h)
		}
	}
	p.at = time.Now()
	unknown := slices.DeleteFunc(heights, func(h uint64) bool { return p.hashes[h] != (common.Hash{}) })
	if len(unknown) == 0 {
		return nil
	}
	index, _ := slices.BinarySearch(unknown, p.cursor)
	const width = 8
	batch := make([]uint64, min(width, len(unknown)))
	for i := range batch {
		batch[i] = unknown[(index+i)%len(unknown)]
	}
	p.cursor = batch[len(batch)-1] + 1
	return batch
}

func (s *receiptStore) refreshProofs(ctx context.Context, tip *ethTypes.Header) {
	p := &s.proofState
	batch := p.pending(tip.Hash(), s.proofHeights())
	if len(batch) == 0 {
		return
	}
	hashes := make([]common.Hash, len(batch))
	var workers sync.WaitGroup
	for i, h := range batch {
		workers.Go(func() {
			lookup, cancel := context.WithTimeout(ctx, min(finalizedTimeout, s.timeout))
			defer cancel()
			hash, err := RunIsolated(func() (common.Hash, error) { return s.canonicalHash(lookup, new(big.Int).SetUint64(h)) })
			if err == nil {
				hashes[i] = hash
			}
		})
	}
	workers.Wait()
	// Each RPC has its own timeout. A slow numbered read must not consume the next tip check's budget.
	lookup, cancel := context.WithTimeout(ctx, min(finalizedTimeout, s.timeout))
	defer cancel()
	end, err := RunIsolated(func() (*ethTypes.Header, error) { return p.head(lookup) })
	p.mu.Lock()
	defer p.mu.Unlock()
	if err != nil || end == nil || end.Hash() != p.tip {
		clear(p.hashes)
		return
	}
	for i, h := range batch {
		p.hashes[h] = hashes[i]
	}
}

// Verify the proof against the provider's current tip. A cheap latest-head lookup replaces
// the expensive numbered lookup. Failure or a changed tip falls back to numbered validation.
func (s *receiptStore) matchesProof(ctx context.Context, r *ethTypes.Receipt) bool {
	p := &s.proofState
	if p.head == nil || r.BlockNumber == nil || r.BlockHash == (common.Hash{}) {
		return false
	}
	p.mu.Lock()
	matches := time.Since(p.at) <= voteFreshness && p.hashes[r.BlockNumber.Uint64()] == r.BlockHash
	tip := p.tip
	p.mu.Unlock()
	if !matches {
		return false
	}
	head, err := p.voteHead(ctx)
	p.mu.Lock()
	defer p.mu.Unlock()
	return err == nil && head != nil && head.Hash() == tip && p.tip == tip && p.hashes[r.BlockNumber.Uint64()] == r.BlockHash
}

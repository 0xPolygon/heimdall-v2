package helper

import (
	"context"
	"time"

	ethTypes "github.com/ethereum/go-ethereum/core/types"
)

type voteHeadObservation struct {
	header  *ethTypes.Header
	elapsed time.Duration
}

// Fast endpoints supply a live tip. After a slow read, keep sampling the tip between votes
// so the numbered block or pinned eth_call can be verified against a recent vote head.
func (c *ContractCaller) voteMainHead(ctx context.Context) (*ethTypes.Header, error) {
	if c.prefetchMu == nil {
		return c.sampleVoteHead(ctx)
	}
	return c.latestHeaderForRound(WithVoteReceipts(ctx), c.snapshotPrefetchRound())
}

func (c *ContractCaller) sampleVoteHead(ctx context.Context) (*ethTypes.Header, error) {
	if c.voteCarry == nil {
		return c.GetMainChainBlock(ctx, nil)
	}
	key := carryKey{kind: carryMainHead}
	read := func(ctx context.Context) (voteHeadObservation, error) {
		start := time.Now()
		h, err := c.GetMainChainBlock(ctx, nil)
		return voteHeadObservation{header: h, elapsed: time.Since(start)}, err
	}
	reusable := func(o voteHeadObservation) bool { return o.header != nil && o.elapsed >= 100*time.Millisecond }
	obs, err := voteCall(WithVoteReceipts(ctx), c, key, c.MainChainTimeout, reusable, read)
	if err == nil && reusable(obs) {
		trackVoteRetry(c, key, nil, c.MainChainTimeout, reusable, read)
	}
	return obs.header, err
}

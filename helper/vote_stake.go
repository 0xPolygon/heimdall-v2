package helper

import (
	"context"
	"errors"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rpc"

	"github.com/0xPolygon/heimdall-v2/contracts/stakemanager"
	"github.com/0xPolygon/heimdall-v2/x/stake/types"
)

type stakeObservation struct {
	head      stakeHead
	validator types.Validator
}

// stakeHead names an L1 head twice: id is the decoded header's Hash(), comparable with the
// vote head; pin is the hash the endpoint reports, which eth_call needs (see l1HeaderWithHash).
type stakeHead struct {
	id, pin common.Hash
}

func (c *ContractCaller) latestStakeHead(ctx context.Context) (stakeHead, error) {
	if c.MainChainClient == nil {
		return stakeHead{}, errors.New("missing main chain client")
	}
	ctx, cancel := context.WithTimeout(ctx, c.MainChainTimeout)
	defer cancel()
	h, pin, err := c.l1HeaderWithHash(ctx, nil)
	if err != nil {
		return stakeHead{}, err
	}
	return stakeHead{id: h.Hash(), pin: pin}, nil
}

func (c *ContractCaller) observeStake(ctx context.Context, id uint64, inst *stakemanager.Stakemanager) (stakeObservation, error) {
	head, err := c.latestStakeHead(ctx)
	if err != nil {
		return stakeObservation{}, err
	}
	v, err := c.readStakeAtHead(ctx, id, inst, head)
	return stakeObservation{head: head, validator: v}, err
}

func stakeObserved(s stakeObservation) bool { return s.head != (stakeHead{}) }

func (c *ContractCaller) PrefetchValidatorInfo(id uint64, inst *stakemanager.Stakemanager) {
	startCarried(c, validatorKeyOf(inst, id), true, c.MainChainTimeout, stakeObserved, func(ctx context.Context) (stakeObservation, error) { return c.observeStake(ctx, id, inst) })
}

func (c *ContractCaller) voteValidatorInfo(ctx context.Context, id uint64, inst *stakemanager.Stakemanager) (types.Validator, error) {
	key := validatorKeyOf(inst, id)
	read := func(ctx context.Context) (stakeObservation, error) { return c.observeStake(ctx, id, inst) }
	obs, err := voteCall(ctx, c, key, c.MainChainTimeout, stakeObserved, read)
	if err != nil {
		return types.Validator{}, err
	}
	h, err := c.voteMainHead(ctx)
	if err != nil {
		return types.Validator{}, err
	}
	head := h.Hash()
	if obs.head.id == head {
		return obs.validator, nil
	}
	// The pinned answer belongs to an earlier head. Keep the background watch for rebroadcasts.
	trackVoteRetry(c, key, nil, c.MainChainTimeout, stakeObserved, read)
	// Independent background reads may have seen different tips. Resolve the disagreement
	// against the live endpoint before reading any validator state for this vote.
	current, err := c.latestStakeHead(ctx)
	if err != nil {
		return types.Validator{}, err
	}
	if current.id != head {
		return types.Validator{}, errStakeHeadChanged
	}
	return c.readStakeAtHead(ctx, id, inst, current)
}

var errStakeHeadChanged = errors.New("L1 head changed during validator lookup")

// Some providers accept a block number or tag for eth_call but reject an EIP-1898
// block selector. Bracket their ordinary call with matching live headers.
func (c *ContractCaller) readStakeAtHead(ctx context.Context, id uint64, inst *stakemanager.Stakemanager, head stakeHead) (types.Validator, error) {
	v, err := c.readValidatorInfo(ctx, id, inst, head.pin)
	var unsupported rpc.Error
	if !errors.As(err, &unsupported) || unsupported.ErrorCode() != -32602 {
		return v, err
	}
	before, err := c.latestStakeHead(ctx)
	if err != nil {
		return types.Validator{}, err
	}
	if before != head {
		return types.Validator{}, errStakeHeadChanged
	}
	v, err = c.readValidatorInfo(ctx, id, inst, common.Hash{})
	if err != nil {
		return types.Validator{}, err
	}
	after, err := c.latestStakeHead(ctx)
	if err != nil {
		return types.Validator{}, err
	}
	if after != head {
		return types.Validator{}, errStakeHeadChanged
	}
	return v, nil
}

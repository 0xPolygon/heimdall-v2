package types

import (
	"context"

	hmTypes "github.com/0xPolygon/heimdall-v2/types"
	cmTypes "github.com/0xPolygon/heimdall-v2/x/chainmanager/types"
	milestoneTypes "github.com/0xPolygon/heimdall-v2/x/milestone/types"
	stakeTypes "github.com/0xPolygon/heimdall-v2/x/stake/types"
)

type TopupKeeper interface {
	GetAllDividendAccounts(ctx context.Context) ([]hmTypes.DividendAccount, error)
}

type StakeKeeper interface {
	GetValidatorSet(ctx context.Context) (validatorSet stakeTypes.ValidatorSet, err error)
	GetCurrentProposer(ctx context.Context) *stakeTypes.Validator
	IncrementAccum(ctx context.Context, times int) error
	StakeListAt(ctx context.Context, height uint64) (stakeTypes.StakeList, error)
	CheckpointWeights(ctx context.Context, accepted *stakeTypes.StakeList) ([]stakeTypes.SignerWeight, error)
	ApplySignedStakeList(ctx context.Context, list stakeTypes.StakeList) error
	AcceptStakeList(ctx context.Context, list stakeTypes.StakeList) error
}

type ChainManagerKeeper interface {
	GetParams(ctx context.Context) (cmTypes.Params, error)
}

// MilestoneKeeper gives the checkpoint side handler read access to the last
// stored milestone. A checkpoint is signed over a [start, end] range of bor
// blocks; milestones are bor's finality. Reading the last milestone lets a
// signer refuse a checkpoint whose end block is above anything a milestone has
// finalized, so a checkpoint only covers blocks bor has finalized.
type MilestoneKeeper interface {
	GetLastMilestone(ctx context.Context) (*milestoneTypes.Milestone, error)
}

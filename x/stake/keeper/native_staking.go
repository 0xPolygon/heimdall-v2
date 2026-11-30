package keeper

import (
	"context"
	"errors"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"

	"github.com/0xPolygon/heimdall-v2/x/stake/types"
)

// GetValidatorStake returns the validator's stake record. A validator with no record has had
// nothing but Ethereum stake since before the native staking fork, so its record is derived from
// its voting power, which holds that stake in whole POL. An unknown validator has nothing staked.
func (k *Keeper) GetValidatorStake(ctx context.Context, valID uint64) (types.ValidatorStake, error) {
	stake, err := k.validatorStakes.Get(ctx, valID)
	if err == nil {
		return stake, nil
	}
	if !errors.Is(err, collections.ErrNotFound) {
		return types.ValidatorStake{}, err
	}

	signer, err := k.signer.Get(ctx, valID)
	if errors.Is(err, collections.ErrNotFound) {
		return types.NewValidatorStake(valID), nil
	}
	if err != nil {
		return types.ValidatorStake{}, err
	}

	validator, err := k.GetValidatorInfo(ctx, signer)
	if err != nil {
		return types.ValidatorStake{}, err
	}

	return types.ValidatorStakeFromVotingPower(valID, validator.VotingPower), nil
}

// SetValidatorStake stores a validator's stake record after validating it.
func (k *Keeper) SetValidatorStake(ctx context.Context, stake types.ValidatorStake) error {
	if err := stake.Validate(); err != nil {
		return err
	}

	return k.validatorStakes.Set(ctx, stake.ValId, stake)
}

// GetValidatorStakes returns every stored stake record in validator ID order.
func (k *Keeper) GetValidatorStakes(ctx context.Context) ([]types.ValidatorStake, error) {
	var stakes []types.ValidatorStake
	err := k.validatorStakes.Walk(ctx, nil, func(_ uint64, stake types.ValidatorStake) (bool, error) {
		stakes = append(stakes, stake)
		return false, nil
	})

	return stakes, err
}

// setEthereumStake records the validator's stake in Ethereum's ledger and returns the voting power
// its total stake gives.
func (k *Keeper) setEthereumStake(ctx context.Context, valID uint64, amount math.Int) (int64, error) {
	stake, err := k.GetValidatorStake(ctx, valID)
	if err != nil {
		return 0, err
	}

	stake.EthereumStake = amount
	if err := k.SetValidatorStake(ctx, stake); err != nil {
		return 0, err
	}

	return stake.VotingPower(), nil
}

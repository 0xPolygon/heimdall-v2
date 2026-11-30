package keeper

import (
	"context"
	"errors"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"

	"github.com/0xPolygon/heimdall-v2/helper"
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
	return allRecords(ctx, k.validatorStakes)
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

// checkEthereumStake checks the amount of an Ethereum stake update. It must be at least one POL
// before the native staking fork. From the fork a validator's Ethereum stake can be anything up
// to the maximum, zero included, while it has stake on Polygon.
func checkEthereumStake(height int64, amount math.Int) error {
	if !helper.IsNativeStaking(height) {
		_, err := helper.GetPowerFromAmount(amount.BigInt())
		return err
	}
	if amount.GT(types.MaxValidatorStake) {
		return errors.New("amount is above the maximum stake")
	}

	return nil
}

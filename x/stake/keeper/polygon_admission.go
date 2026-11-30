package keeper

import (
	"context"
	"errors"

	"github.com/0xPolygon/heimdall-v2/x/stake/types"
)

// GetPendingValidators returns the validators registered on Polygon that are waiting for
// admission, in ID order.
func (k *Keeper) GetPendingValidators(ctx context.Context) ([]types.PendingValidator, error) {
	return allRecords(ctx, k.pendingValidators)
}

// admitPendingValidators admits validators registered on Polygon while the set has a free slot,
// lowest ID first. A validator is admitted once it has at least one POL staked and its signer
// key is not in use.
func (k *Keeper) admitPendingValidators(ctx context.Context) error {
	pending, err := k.GetPendingValidators(ctx)
	if err != nil || len(pending) == 0 {
		return err
	}

	params, errParams := k.GetNativeStakingParams(ctx)
	ackCount, errAckCount := k.checkpointKeeper.GetAckCount(ctx)
	if err := errors.Join(errParams, errAckCount); err != nil {
		return err
	}

	free := int64(params.MaxValidators) - int64(len(k.GetCurrentValidators(ctx)))
	for _, validator := range pending {
		if free <= 0 {
			break
		}

		admitted, err := k.admit(ctx, validator, ackCount+1)
		if err != nil {
			return err
		}
		if admitted {
			free--
		}
	}

	return nil
}

// admit adds a pending validator to the validator store when it has voting power and a free
// signer key. The set takes it up in this block's update.
func (k *Keeper) admit(ctx context.Context, pending types.PendingValidator, epoch uint64) (bool, error) {
	signer := types.SignerAddress(pending.PubKey)

	stake, errStake := k.GetValidatorStake(ctx, pending.ValId)
	inUse, errInUse := k.validators.Has(ctx, signer)
	if err := errors.Join(errStake, errInUse); err != nil || stake.VotingPower() == 0 || inUse {
		return false, err
	}

	err := errors.Join(
		k.AddValidator(ctx, types.Validator{
			ValId:       pending.ValId,
			StartEpoch:  epoch,
			VotingPower: stake.VotingPower(),
			PubKey:      pending.PubKey,
			Signer:      signer,
		}),
		k.pendingValidators.Remove(ctx, pending.ValId),
	)
	if err != nil {
		return false, err
	}

	return true, nil
}

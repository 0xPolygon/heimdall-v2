package keeper

import (
	"context"
	"errors"
	"time"

	abci "github.com/cometbft/cometbft/abci/types"
	"github.com/cosmos/cosmos-sdk/telemetry"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/0xPolygon/heimdall-v2/helper"
	"github.com/0xPolygon/heimdall-v2/x/stake/types"
)

// EndBlocker called at the end of every block and returns the validator updates
func (k *Keeper) EndBlocker(ctx context.Context) ([]abci.ValidatorUpdate, error) {
	k.PanicIfSetupIsIncomplete()
	defer telemetry.ModuleMeasureSince(types.ModuleName, time.Now(), telemetry.MetricKeyEndBlocker)

	if !helper.IsNativeStaking(sdk.UnwrapSDKContext(ctx).BlockHeight()) {
		return k.ApplyAndReturnValidatorSetUpdates(ctx)
	}

	return k.updateValidatorSetAndRecordStatus(ctx)
}

// updateValidatorSetAndRecordStatus admits validators registered on Polygon, applies the validator
// set updates, records which validators entered or left the set in a validator status record,
// and snapshots the Polygon stake list. An error fails the block: skipping a record would leave
// the staking contract with a wrong set for good.
func (k *Keeper) updateValidatorSetAndRecordStatus(ctx context.Context) ([]abci.ValidatorUpdate, error) {
	errAdmit := k.admitPendingValidators(ctx)
	before, errBefore := k.GetValidatorSet(ctx)
	updates, errUpdate := k.ApplyAndReturnValidatorSetUpdates(ctx)
	after, errAfter := k.GetValidatorSet(ctx)
	if err := errors.Join(errAdmit, errBefore, errUpdate, errAfter); err != nil {
		return nil, err
	}

	return updates, errors.Join(k.recordValidatorStatus(ctx, before, after), k.snapshotStakeList(ctx))
}

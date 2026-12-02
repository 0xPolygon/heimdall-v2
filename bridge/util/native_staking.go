package util

import (
	"context"
	"fmt"

	"github.com/cosmos/cosmos-sdk/codec"

	"github.com/0xPolygon/heimdall-v2/helper"
	milestonetypes "github.com/0xPolygon/heimdall-v2/x/milestone/types"
	staketypes "github.com/0xPolygon/heimdall-v2/x/stake/types"
)

const (
	ValidatorStakeURL  = "/stake/validator-stake/%d"
	LatestMilestoneURL = "/milestones/latest"
)

// GetPolygonNonce fetches the Polygon nonce of the validator's last staking event that Heimdall
// applied. It is 0 for a validator with none, known to Heimdall or not.
func GetPolygonNonce(ctx context.Context, validatorID uint64, cdc codec.Codec) (uint64, error) {
	result, err := helper.FetchFromAPIWithContext(ctx, helper.GetHeimdallServerEndpoint(fmt.Sprintf(ValidatorStakeURL, validatorID)))
	if err != nil {
		return 0, err
	}

	var response staketypes.QueryValidatorStakeResponse
	if err := cdc.UnmarshalJSON(result, &response); err != nil {
		return 0, err
	}

	return response.Stake.PolygonNonce, nil
}

// GetLatestMilestoneEnd fetches the last Bor block that a milestone has made final.
func GetLatestMilestoneEnd(ctx context.Context, cdc codec.Codec) (uint64, error) {
	result, err := helper.FetchFromAPIWithContext(ctx, helper.GetHeimdallServerEndpoint(LatestMilestoneURL))
	if err != nil {
		return 0, err
	}

	var response milestonetypes.QueryLatestMilestoneResponse
	if err := cdc.UnmarshalJSON(result, &response); err != nil {
		return 0, err
	}

	return response.Milestone.EndBlock, nil
}

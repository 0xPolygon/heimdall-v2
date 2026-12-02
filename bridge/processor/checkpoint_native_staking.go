package processor

import (
	"bytes"
	"context"
	"slices"

	"github.com/ethereum/go-ethereum/common"

	"github.com/0xPolygon/heimdall-v2/bridge/util"
	"github.com/0xPolygon/heimdall-v2/helper"
	checkpointtypes "github.com/0xPolygon/heimdall-v2/x/checkpoint/types"
	stakeTypes "github.com/0xPolygon/heimdall-v2/x/stake/types"
)

// checkpointSubmission returns what validators signed for the checkpoint with the given fields,
// and the data to submit it to Ethereum with.
func (cp *CheckpointProcessor) checkpointSubmission(fields []byte) (signedData, calldata []byte, err error) {
	response, err := helper.FetchFromAPI(helper.GetHeimdallServerEndpoint(util.SignedCheckpointsURL))
	if err != nil {
		return nil, nil, err
	}

	var signed checkpointtypes.QuerySignedCheckpointsResponse
	if err := cp.cliCtx.Codec.UnmarshalJSON(response, &signed); err != nil {
		return nil, nil, err
	}

	signedData, calldata = checkpointData(fields, &signed, !helper.IsLegacyRootChain())

	return signedData, calldata, nil
}

// checkpointData picks out what validators signed for a checkpoint and builds its calldata: those
// bytes followed, when withList is set, by the Polygon stake list of the checkpoint Ethereum
// accepted last, which it weighs the signatures with. Until it has accepted one, that is the empty
// list. Heimdall holds no signed data for a checkpoint from before the native staking fork: its
// fields are what was signed and what is submitted.
func checkpointData(fields []byte, signed *checkpointtypes.QuerySignedCheckpointsResponse, withList bool) (signedData, calldata []byte) {
	for _, candidate := range signed.SignedCheckpoints {
		if !bytes.HasPrefix(candidate.SignData, fields) {
			continue
		}
		if !withList {
			return candidate.SignData, candidate.SignData
		}

		var previous stakeTypes.StakeList
		if signed.AcceptedStakeList != nil {
			previous = *signed.AcceptedStakeList
		}

		return candidate.SignData, slices.Concat(candidate.SignData, previous.Encode())
	}

	return fields, fields
}

// polygonRewardsBridger makes the StakeManager call that bridges the Polygon reward shares.
type polygonRewardsBridger interface {
	BridgePolygonRewards(ctx context.Context, stakeManagerAddress common.Address) error
}

// bridgePolygonRewards asks Ethereum to bridge the Polygon reward shares after a checkpoint this
// node proposed was accepted. A failure is logged and left: anyone can make the call, and the
// next accepted checkpoint makes it again.
func (cp *CheckpointProcessor) bridgePolygonRewards(ctx context.Context, caller polygonRewardsBridger, stakeManager string, proposer common.Address) {
	if helper.GetEventsHubAddress() == "" || helper.IsLegacyRootChain() || proposer != common.BytesToAddress(helper.GetAddress()) {
		return
	}

	if err := caller.BridgePolygonRewards(ctx, common.HexToAddress(stakeManager)); err != nil {
		cp.Logger.Info("CheckpointProcessor: Polygon rewards not bridged", "error", err)
	}
}

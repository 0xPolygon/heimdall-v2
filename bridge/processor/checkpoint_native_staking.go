package processor

import (
	"bytes"
	"context"
	"errors"
	"slices"

	"github.com/ethereum/go-ethereum/common"

	"github.com/0xPolygon/heimdall-v2/helper"
	checkpointtypes "github.com/0xPolygon/heimdall-v2/x/checkpoint/types"
	stakeTypes "github.com/0xPolygon/heimdall-v2/x/stake/types"
)

const infoMsgCpNotSubmittingShort = "CheckpointProcessor: not submitting a checkpoint that is short of what Ethereum counts, it is signed again first"

// errCheckpointShort says a signed checkpoint is not submitted: by Heimdall's count its signers
// hold too little of what Ethereum counts, and it is signed again first.
var errCheckpointShort = errors.New("checkpoint is short of what Ethereum counts")

// checkpointSubmission returns what validators signed for the checkpoint with the given fields,
// and the data to submit it to Ethereum with. It fails with errCheckpointShort for a checkpoint
// that Heimdall has marked short.
func (cp *CheckpointProcessor) checkpointSubmission(fields []byte) (signedData, calldata []byte, err error) {
	signed, err := cp.signedCheckpoints()
	if err != nil {
		return nil, nil, err
	}

	signedData, calldata = checkpointData(fields, signed, !helper.IsLegacyRootChain())
	if calldata == nil {
		return nil, nil, errCheckpointShort
	}

	return signedData, calldata, nil
}

// checkpointData picks out what validators signed for a checkpoint and builds its calldata: those
// bytes followed, when withList is set, by the Polygon stake list of the checkpoint Ethereum
// accepted last, which it weighs the signatures with. Until it has accepted one, that is the empty
// list. Heimdall holds no signed data for a checkpoint from before the native staking fork: its
// fields are what was signed and what is submitted. A checkpoint marked short gets no calldata.
func checkpointData(fields []byte, signed *checkpointtypes.QuerySignedCheckpointsResponse, withList bool) (signedData, calldata []byte) {
	for _, candidate := range signed.SignedCheckpoints {
		if !bytes.HasPrefix(candidate.SignData, fields) {
			continue
		}
		if candidate.Short {
			return candidate.SignData, nil
		}
		return candidate.SignData, submissionCalldata(candidate.SignData, signed.AcceptedStakeList, withList)
	}

	return fields, fields
}

// submissionCalldata returns what Ethereum is given for a checkpoint signed since the fork: the
// signed bytes and, when withList is set, the Polygon stake list it holds, empty until it has one.
func submissionCalldata(signData []byte, accepted *stakeTypes.StakeList, withList bool) []byte {
	if !withList {
		return signData
	}

	var previous stakeTypes.StakeList
	if accepted != nil {
		previous = *accepted
	}

	return slices.Concat(signData, previous.Encode())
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

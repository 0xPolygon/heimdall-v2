package processor

import (
	"context"
	"fmt"
	"math/big"
	"time"

	abci "github.com/cometbft/cometbft/abci/types"
	"github.com/ethereum/go-ethereum/common"

	"github.com/0xPolygon/heimdall-v2/bridge/util"
	"github.com/0xPolygon/heimdall-v2/contracts/rootchain"
	"github.com/0xPolygon/heimdall-v2/helper"
	checkpointtypes "github.com/0xPolygon/heimdall-v2/x/checkpoint/types"
)

const waitingCheckpointTask = "sendWaitingCheckpointToRootchain"

// rootChainClient is what submitting a waiting checkpoint needs from Ethereum.
type rootChainClient interface {
	GetRootChainInstance(rootChainAddress string) (*rootchain.Rootchain, error)
	GetLastChildBlock(rootChainInstance *rootchain.Rootchain) (uint64, error)
	SendCheckpoint(signedData []byte, sigs [][3]*big.Int, rootChainAddress common.Address, rootChainInstance *rootchain.Rootchain) error
}

func (cp *CheckpointProcessor) rootChainClient() rootChainClient {
	if cp.rootChain != nil {
		return cp.rootChain
	}

	return cp.contractCaller
}

// signedCheckpoints fetches the checkpoints Heimdall holds signed data for, and the Polygon stake
// list of the last one Ethereum accepted.
func (cp *CheckpointProcessor) signedCheckpoints() (*checkpointtypes.QuerySignedCheckpointsResponse, error) {
	response, err := helper.FetchFromAPI(helper.GetHeimdallServerEndpoint(util.SignedCheckpointsURL))
	if err != nil {
		return nil, err
	}

	var signed checkpointtypes.QuerySignedCheckpointsResponse
	if err := cp.cliCtx.Codec.UnmarshalJSON(response, &signed); err != nil {
		return nil, err
	}

	return &signed, nil
}

// waitingCheckpoints fetches the signed checkpoints that wait for Ethereum, in the order it
// accepts them. Heimdall signs ahead once Ethereum has accepted a checkpoint with a Polygon stake
// list. Until then at most one waits. None is replaced: one that Ethereum does not accept is
// signed again.
func (cp *CheckpointProcessor) waitingCheckpoints() (*checkpointtypes.QuerySignedCheckpointsResponse, []checkpointtypes.SignedCheckpoint, error) {
	signed, err := cp.signedCheckpoints()
	if err != nil {
		return nil, nil, err
	}

	return signed, signed.SignedCheckpoints, nil
}

// isOverdue reports whether Ethereum's time to accept the checkpoint has passed by this node's
// clock. Heimdall decides by block time: a request it finds early is refused and made again.
func isOverdue(checkpoint checkpointtypes.Checkpoint, now time.Time, bufferTime time.Duration) bool {
	return !now.Before(time.Unix(int64(checkpoint.Timestamp), 0).Add(bufferTime))
}

// aheadStart returns the first block of the next checkpoint to propose after the ones that wait
// for Ethereum, or false when none can be proposed now: checkpoints are not signed ahead yet, as
// many wait as may, the last one is short of Ethereum's count, or the oldest is overdue. Those
// are signed again first.
func aheadStart(waiting []checkpointtypes.SignedCheckpoint, ahead bool, now time.Time, bufferTime time.Duration) (uint64, bool) {
	newest := waiting[len(waiting)-1]
	if !ahead || len(waiting) >= checkpointtypes.MaxSignedCheckpoints || newest.Short || isOverdue(waiting[0].Checkpoint, now, bufferTime) {
		return 0, false
	}

	return newest.Checkpoint.EndBlock + 1, true
}

// resignNumber returns the number of the waiting checkpoint to have signed again now, or false
// when there is none: one short of Ethereum's count, with no wait, or else the oldest once
// Ethereum's time to accept it has passed.
func resignNumber(waiting []checkpointtypes.SignedCheckpoint, now time.Time, bufferTime time.Duration) (uint64, bool) {
	for _, checkpoint := range waiting {
		if checkpoint.Short {
			return checkpoint.Checkpoint.Id, true
		}
	}
	if len(waiting) == 0 || !isOverdue(waiting[0].Checkpoint, now, bufferTime) {
		return 0, false
	}

	return waiting[0].Checkpoint.Id, true
}

// proposeAhead proposes the checkpoint after the ones that wait for Ethereum, and reports whether
// any wait. When none does, or Heimdall cannot be asked, the caller derives the next checkpoint
// from what Ethereum holds, as before: Heimdall refuses a proposal that does not fit.
func (cp *CheckpointProcessor) proposeAhead(checkpointContext *CheckpointContext, latestChildBlock uint64) bool {
	signed, waiting, err := cp.waitingCheckpoints()
	if err != nil {
		cp.Logger.Error("CheckpointProcessor: error fetching the signed checkpoints", "error", err)
	}
	if len(waiting) == 0 {
		return false
	}

	params := checkpointContext.CheckpointParams
	start, ok := aheadStart(waiting, signed.AcceptedStakeList != nil, time.Now(), params.CheckpointBufferTime)
	if !ok {
		cp.Logger.Info("CheckpointProcessor: not proposing a checkpoint while the ones signed wait for Ethereum", "waiting", len(waiting))
		return true
	}

	end := nextCheckpointEnd(start, latestChildBlock, params.AvgCheckpointLength, params.MaxCheckpointLength)
	if err := cp.createAndSendCheckpointToHeimdall(checkpointContext, start, end); err != nil {
		cp.Logger.Error(errMsgCpSendingCheckpointToHeimdall, "error", err)
	}

	return true
}

// sendWaitingCheckpointToRootChain submits the oldest checkpoint that waits for Ethereum, if this
// node is the current proposer and the checkpoint is not short of Ethereum's count. It runs when
// Heimdall applies an ack, which makes the next checkpoint the oldest, and when a checkpoint has
// been signed again. A checkpoint is submitted when it is signed by the task for that event.
func (cp *CheckpointProcessor) sendWaitingCheckpointToRootChain(_ string, blockHeight int64) error {
	signed, waiting, err := cp.waitingCheckpoints()
	if err != nil || len(waiting) == 0 {
		return err
	}

	oldest := waiting[0]
	if oldest.Short {
		cp.Logger.Info(infoMsgCpNotSubmittingShort, "number", oldest.Checkpoint.Id)
		return nil
	}

	isCurrentProposer, err := util.IsCurrentProposer(cp.cliCtx.Codec)
	if err != nil || !isCurrentProposer {
		return err
	}
	chainmanagerParams, err := util.GetChainmanagerParams(cp.cliCtx.Codec)
	if err != nil {
		return err
	}

	cp.Logger.Info("CheckpointProcessor: the oldest waiting checkpoint is this node's to submit", "number", oldest.Checkpoint.Id, "blockHeight", blockHeight)
	calldata := submissionCalldata(oldest.SignData, signed.AcceptedStakeList, !helper.IsLegacyRootChain())

	return cp.submitWaiting(chainmanagerParams.ChainParams.RootChainAddress, oldest, calldata)
}

// submitWaiting sends a waiting checkpoint to the RootChain contract with the signatures Heimdall
// holds for it, if it is the checkpoint the contract takes next.
func (cp *CheckpointProcessor) submitWaiting(rootChainAddress string, waiting checkpointtypes.SignedCheckpoint, calldata []byte) error {
	client := cp.rootChainClient()
	instance, err := client.GetRootChainInstance(rootChainAddress)
	if err != nil {
		return err
	}
	lastChildBlock, err := client.GetLastChildBlock(instance)
	if err != nil {
		return err
	}
	if start := waiting.Checkpoint.StartBlock; lastChildBlock+1 != start && (lastChildBlock != 0 || start != 0) {
		cp.Logger.Info(infoMsgCpNoNeedToSendCheckpoint, "committedLastBlock", lastChildBlock, "startBlock", start)
		return nil
	}

	sigs, err := cp.parseCheckpointSignatures(waiting.Signatures, waiting.SignData)
	if err != nil {
		cp.Logger.Error(errMsgCpParsingCheckpointSignatures, "error", err)
		return err
	}

	return client.SendCheckpoint(calldata, sigs, common.HexToAddress(rootChainAddress), instance)
}

// resignOverdue asks Heimdall to have a waiting checkpoint signed again, if one is short of
// Ethereum's count or Ethereum's time to accept the oldest has passed, and this node is the
// current proposer. The signatures of the validators in the set now add to the ones it has. It
// runs on the no-ack poll, so a request Heimdall refuses is made again one poll later.
func (cp *CheckpointProcessor) resignOverdue(ctx context.Context, bufferTime time.Duration) {
	if err := cp.requestResign(ctx, bufferTime); err != nil {
		cp.Logger.Error("CheckpointProcessor: error having a waiting checkpoint signed again", "error", err)
	}
}

func (cp *CheckpointProcessor) requestResign(ctx context.Context, bufferTime time.Duration) error {
	_, waiting, err := cp.waitingCheckpoints()
	if err != nil {
		return err
	}
	number, ok := resignNumber(waiting, time.Now(), bufferTime)
	if !ok {
		return nil
	}

	isCurrentProposer, err := util.IsCurrentProposer(cp.cliCtx.Codec)
	if err != nil || !isCurrentProposer {
		return err
	}
	address, err := helper.GetAddressString()
	if err != nil {
		return err
	}

	txRes, err := cp.txBroadcaster.BroadcastToHeimdall(ctx, checkpointtypes.NewMsgCpResign(address, number), nil)
	if err != nil {
		return err
	}
	if txRes.Code != abci.CodeTypeOK {
		return fmt.Errorf("CheckpointProcessor: checkpoint-resign tx failed, tx response code: %d", txRes.Code)
	}
	cp.Logger.Info("CheckpointProcessor: asked to have a waiting checkpoint signed again", "number", number)

	return nil
}

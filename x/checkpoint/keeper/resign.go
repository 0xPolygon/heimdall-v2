package keeper

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	errorsmod "cosmossdk.io/errors"
	sdk "github.com/cosmos/cosmos-sdk/types"

	util "github.com/0xPolygon/heimdall-v2/common/hex"
	"github.com/0xPolygon/heimdall-v2/helper"
	"github.com/0xPolygon/heimdall-v2/metrics/api"
	"github.com/0xPolygon/heimdall-v2/sidetxs"
	hmTypes "github.com/0xPolygon/heimdall-v2/types"
	"github.com/0xPolygon/heimdall-v2/x/checkpoint/types"
)

// resignableHead returns the oldest checkpoint that waits for Ethereum, if the message names it
// and Ethereum's time to accept it has passed at the block's time.
//
// Ethereum counts a checkpoint's signatures with the stake it holds when the checkpoint arrives.
// If the signers no longer hold two thirds of that, the checkpoint cannot be accepted as signed,
// and it is not replaced either. It is signed again: the bytes are the same, so the signatures of
// the validators in the set now add to the ones it has.
func (k *Keeper) resignableHead(ctx context.Context, msg *types.MsgCpResign) (types.SignedCheckpoint, error) {
	head, errHead := k.oldestWaiting(ctx, msg.Number)
	params, errParams := k.GetParams(ctx)
	if err := errors.Join(errHead, errParams); err != nil {
		return types.SignedCheckpoint{}, err
	}
	if !k.isOverdue(ctx, head, params) {
		return types.SignedCheckpoint{}, fmt.Errorf("checkpoint %d still has time to be accepted by Ethereum", msg.Number)
	}

	return head, nil
}

// oldestWaiting returns the oldest checkpoint that waits for Ethereum, if it has the given number.
func (k *Keeper) oldestWaiting(ctx context.Context, number uint64) (types.SignedCheckpoint, error) {
	queue, err := k.waiting(ctx)
	if err != nil {
		return types.SignedCheckpoint{}, err
	}
	if len(queue) == 0 || queue[0].Checkpoint.Id != number {
		return types.SignedCheckpoint{}, fmt.Errorf("checkpoint %d is not the oldest that waits for Ethereum", number)
	}

	return queue[0], nil
}

// checkCurrentProposer fails unless the address is the current checkpoint proposer's.
func (k *Keeper) checkCurrentProposer(ctx context.Context, address string) error {
	validatorSet, err := k.stakeKeeper.GetValidatorSet(ctx)
	if err != nil {
		return err
	}
	if validatorSet.Proposer == nil || util.FormatAddress(validatorSet.Proposer.Signer) != util.FormatAddress(address) {
		return errors.New(hmTypes.ErrMsgInvalidProposerInMsg)
	}

	return nil
}

// ResignBytes returns the bytes validators sign for the message, if it asks to sign again the
// oldest checkpoint that waits for Ethereum: the bytes that were signed for it before. It returns
// nil for any other message.
func (k *Keeper) ResignBytes(ctx context.Context, sdkMsg sdk.Msg) []byte {
	msg, ok := sdkMsg.(*types.MsgCpResign)
	if !ok {
		return nil
	}

	head, err := k.oldestWaiting(ctx, msg.Number)
	if err != nil {
		return nil
	}

	return head.SignData
}

// CheckpointResign handles the message that has the oldest waiting checkpoint signed again.
func (srv msgServer) CheckpointResign(ctx context.Context, msg *types.MsgCpResign) (*types.MsgCpResignResponse, error) {
	var err error
	defer recordCheckpointTransactionMetric(api.CheckpointResignMethod, time.Now(), &err)

	_, errHead := srv.resignableHead(ctx, msg)
	if err = errors.Join(errHead, srv.checkCurrentProposer(ctx, msg.From)); err != nil {
		srv.Logger(ctx).Error("Checkpoint cannot be signed again", "number", msg.Number, hmTypes.LogKeyError, err)
		return nil, errorsmod.Wrap(types.ErrInvalidMsg, err.Error())
	}

	return &types.MsgCpResignResponse{}, nil
}

// SideHandleMsgCheckpointResign votes YES when the message names the oldest waiting checkpoint
// after its time has passed, comes from the current proposer, and this node's Bor still has the
// checkpoint's root.
func (srv *sideMsgServer) SideHandleMsgCheckpointResign(ctx sdk.Context, sdkMsg sdk.Msg) sidetxs.Vote {
	var err error
	defer recordCheckpointMetric(api.SideHandleMsgCheckpointResignMethod, api.SideType, time.Now(), &err)

	if err = srv.verifyResign(ctx, sdkMsg); err != nil {
		srv.Logger(ctx).Error("Not signing a checkpoint again", hmTypes.LogKeyError, err)
		return sidetxs.Vote_VOTE_NO
	}

	return sidetxs.Vote_VOTE_YES
}

func (srv *sideMsgServer) verifyResign(ctx sdk.Context, sdkMsg sdk.Msg) error {
	msg, ok := sdkMsg.(*types.MsgCpResign)
	if !ok {
		return errors.New(helper.ErrTypeMismatch("MsgCpResign"))
	}

	head, errHead := srv.resignableHead(ctx, msg)
	chainParams, errChain := srv.ck.GetParams(ctx)
	params, errParams := srv.GetParams(ctx)
	if err := errors.Join(errHead, errChain, errParams, srv.checkCurrentProposer(ctx, msg.From)); err != nil {
		return err
	}

	checkpoint := head.Checkpoint
	valid, err := types.IsValidCheckpoint(ctx, checkpoint.StartBlock, checkpoint.EndBlock, checkpoint.RootHash, params.MaxCheckpointLength, srv.IContractCaller, chainParams.BorChainTxConfirmations)
	if err != nil {
		return err
	}
	if !valid {
		return errors.New("the checkpoint's root is not the one this node's bor has")
	}

	return nil
}

// PostHandleMsgCheckpointResign adds the signatures of an approved message to the ones the
// checkpoint has, and restarts Ethereum's time to accept it. The checkpoint must still be the
// oldest that waits: an ack that arrived meanwhile wins.
func (srv *sideMsgServer) PostHandleMsgCheckpointResign(ctx sdk.Context, sdkMsg sdk.Msg, sideTxResult sidetxs.Vote) error {
	var err error
	defer recordCheckpointMetric(api.PostHandleMsgCheckpointResignMethod, api.PostType, time.Now(), &err)

	msg, ok := sdkMsg.(*types.MsgCpResign)
	if !ok {
		err = errors.New(helper.ErrTypeMismatch("MsgCpResign"))
		return err
	}
	if !helper.IsSideTxApproved(sideTxResult) {
		err = errors.New(hmTypes.ErrMsgSideTxRejected)
		return err
	}

	head, errHead := srv.resignableHead(ctx, msg)
	signatures, errSignatures := srv.GetCheckpointSignatures(ctx)
	if err = errors.Join(errHead, errSignatures); err != nil {
		return err
	}

	head.Signatures = mergeSignatures(head.Signatures, signatures.Signatures)
	if err = srv.restartHead(ctx, head); err != nil {
		return err
	}

	srv.Logger(ctx).Info("Checkpoint signed again", "number", msg.Number, "signatures", len(head.Signatures))
	ctx.EventManager().EmitEvent(sdk.NewEvent(
		types.EventTypeCheckpointResign,
		sdk.NewAttribute(sdk.AttributeKeyModule, types.AttributeValueCategory),
		sdk.NewAttribute(types.AttributeKeyHeaderIndex, strconv.FormatUint(msg.Number, 10)),
	))

	return nil
}

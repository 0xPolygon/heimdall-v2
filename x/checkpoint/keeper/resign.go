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
	stakeTypes "github.com/0xPolygon/heimdall-v2/x/stake/types"
)

// resignCandidate is a checkpoint that waits for Ethereum and can be signed again.
type resignCandidate struct {
	types.SignedCheckpoint
	// previous is the Polygon stake list Ethereum weighs its signatures with, the one of the
	// checkpoint before it. Nil while Ethereum counts its ledger alone.
	previous *stakeTypes.StakeList
	// oldest is set for the checkpoint Ethereum is to accept next, which the buffer holds.
	oldest bool
}

// resignable returns the checkpoint the message names, if it can be signed again at the block's
// time: it is short of Ethereum's count, or it is the oldest that waits and Ethereum's time to
// accept it has passed.
//
// Ethereum counts a checkpoint's signatures with the stake it holds when the checkpoint arrives.
// If the signers do not hold two thirds of that, the checkpoint cannot be accepted as signed, and
// it is not replaced either. It is signed again: the bytes are the same, so the signatures of
// the validators in the set now add to the ones it has.
func (k *Keeper) resignable(ctx context.Context, msg *types.MsgCpResign) (resignCandidate, error) {
	candidate, errCandidate := k.resignCandidate(ctx, msg.Number)
	params, errParams := k.GetParams(ctx)
	if err := errors.Join(errCandidate, errParams); err != nil {
		return resignCandidate{}, err
	}
	if !candidate.Short && !k.isOverdue(ctx, candidate.SignedCheckpoint, params) {
		return resignCandidate{}, fmt.Errorf("checkpoint %d still has time to be accepted by Ethereum", msg.Number)
	}

	return candidate, nil
}

// resignCandidate returns the checkpoint with the given number if it is one that can be signed
// again: the oldest that waits for Ethereum, or one short of its count.
func (k *Keeper) resignCandidate(ctx context.Context, number uint64) (resignCandidate, error) {
	queue, err := k.unaccepted(ctx)
	if err != nil {
		return resignCandidate{}, err
	}

	for i, signed := range queue {
		if signed.Checkpoint.Id != number || (i > 0 && !signed.Short) {
			continue
		}
		if i > 0 {
			return resignCandidate{SignedCheckpoint: signed, previous: &queue[i-1].StakeList}, nil
		}

		accepted, err := k.GetAcceptedStakeList(ctx)

		return resignCandidate{SignedCheckpoint: signed, previous: accepted, oldest: true}, err
	}

	return resignCandidate{}, fmt.Errorf("checkpoint %d is not the oldest that waits for Ethereum, nor short of what it counts", number)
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
// oldest checkpoint that waits for Ethereum or one short of its count: the bytes that were signed
// for it before. Whether it is time to sign the oldest again is for the handlers to say. It
// returns nil for any other message.
func (k *Keeper) ResignBytes(ctx context.Context, sdkMsg sdk.Msg) []byte {
	msg, ok := sdkMsg.(*types.MsgCpResign)
	if !ok {
		return nil
	}

	candidate, err := k.resignCandidate(ctx, msg.Number)
	if err != nil {
		return nil
	}

	return candidate.SignData
}

// CheckpointResign handles the message that has a waiting checkpoint signed again.
func (srv msgServer) CheckpointResign(ctx context.Context, msg *types.MsgCpResign) (*types.MsgCpResignResponse, error) {
	var err error
	defer recordCheckpointTransactionMetric(api.CheckpointResignMethod, time.Now(), &err)

	_, errCandidate := srv.resignable(ctx, msg)
	if err = errors.Join(errCandidate, srv.checkCurrentProposer(ctx, msg.From)); err != nil {
		srv.Logger(ctx).Error("Checkpoint cannot be signed again", "number", msg.Number, hmTypes.LogKeyError, err)
		return nil, errorsmod.Wrap(types.ErrInvalidMsg, err.Error())
	}

	return &types.MsgCpResignResponse{}, nil
}

// SideHandleMsgCheckpointResign votes YES when the message names a checkpoint that can be signed
// again now, comes from the current proposer, and this node's Bor still has the checkpoint's
// root.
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

	candidate, errCandidate := srv.resignable(ctx, msg)
	chainParams, errChain := srv.ck.GetParams(ctx)
	params, errParams := srv.GetParams(ctx)
	if err := errors.Join(errCandidate, errChain, errParams, srv.checkCurrentProposer(ctx, msg.From)); err != nil {
		return err
	}

	checkpoint := candidate.Checkpoint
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
// checkpoint has. The checkpoint must still be one that can be signed again: an ack that arrived
// meanwhile wins.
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

	candidate, errCandidate := srv.resignable(ctx, msg)
	signatures, errSignatures := srv.GetCheckpointSignatures(ctx)
	if err = errors.Join(errCandidate, errSignatures); err != nil {
		return err
	}
	if err = srv.signAgain(ctx, candidate, signatures.Signatures); err != nil {
		return err
	}

	srv.Logger(ctx).Info("Checkpoint signed again", "number", msg.Number)
	ctx.EventManager().EmitEvent(sdk.NewEvent(
		types.EventTypeCheckpointResign,
		sdk.NewAttribute(sdk.AttributeKeyModule, types.AttributeValueCategory),
		sdk.NewAttribute(types.AttributeKeyHeaderIndex, strconv.FormatUint(msg.Number, 10)),
	))

	return nil
}

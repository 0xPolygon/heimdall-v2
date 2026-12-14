package keeper

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/0xPolygon/heimdall-v2/helper"
	"github.com/0xPolygon/heimdall-v2/x/checkpoint/types"
	stakeTypes "github.com/0xPolygon/heimdall-v2/x/stake/types"
)

// isSignedAhead reports whether checkpoints are signed ahead of Ethereum.
//
// Until Ethereum has accepted a checkpoint signed since the native staking fork, Heimdall signs
// one checkpoint and waits for its ack, replacing it if the ack does not come. From then on a
// checkpoint is signed as soon as the one before it is signed, and none is replaced: each carries
// the Polygon stake list that Ethereum weighs the next one's signatures with, so the checkpoints
// that wait form a chain, and Ethereum accepts them in that order.
//
// Before the fork nothing is read: the message handler's reads are metered, and its gas must not
// differ from a binary without this code.
func (k *Keeper) isSignedAhead(ctx context.Context) (bool, error) {
	if !helper.IsNativeStaking(sdk.UnwrapSDKContext(ctx).BlockHeight()) {
		return false, nil
	}

	return k.acceptedStakeList.Has(ctx)
}

// waiting returns the signed checkpoints that wait for Ethereum, oldest first. There are none
// unless checkpoints are signed ahead.
func (k *Keeper) waiting(ctx context.Context) ([]types.SignedCheckpoint, error) {
	ahead, err := k.isSignedAhead(ctx)
	if err != nil || !ahead {
		return nil, err
	}

	return k.GetSignedCheckpoints(ctx)
}

// roomAhead reports whether checkpoints are signed ahead of Ethereum, and fails when they are
// and another cannot be signed now: as many wait as may, the last one signed is short of
// Ethereum's count, or Ethereum's time to accept the oldest has passed. That one is signed again
// first, so a block never asks validators to sign both a new checkpoint and an old one.
func (k *Keeper) roomAhead(ctx context.Context) (bool, error) {
	ahead, errAhead := k.isSignedAhead(ctx)
	if errAhead != nil || !ahead {
		return false, errAhead
	}

	queue, errQueue := k.GetSignedCheckpoints(ctx)
	params, errParams := k.GetParams(ctx)
	if err := errors.Join(errQueue, errParams); err != nil {
		return ahead, err
	}
	if len(queue) >= types.MaxSignedCheckpoints {
		return ahead, fmt.Errorf("%d signed checkpoints wait for Ethereum, no more are signed until it accepts one", len(queue))
	}
	if n := len(queue); n > 0 && queue[n-1].Short {
		return ahead, fmt.Errorf("checkpoint %d is short of what Ethereum counts, no more are signed until it is signed again", queue[n-1].Checkpoint.Id)
	}
	if len(queue) > 0 && k.isOverdue(ctx, queue[0], params) {
		return ahead, fmt.Errorf("checkpoint %d waits for Ethereum past its time, no more are signed until it is signed again", queue[0].Checkpoint.Id)
	}

	return ahead, nil
}

// isOverdue reports whether Ethereum's time to accept the checkpoint has passed at the block's time.
func (k *Keeper) isOverdue(ctx context.Context, signed types.SignedCheckpoint, params types.Params) bool {
	now := uint64(sdk.UnwrapSDKContext(ctx).BlockTime().Unix())

	return isCheckpointBufferExpired(signed.Checkpoint, now, uint64(params.CheckpointBufferTime.Seconds()))
}

// newestWaiting returns the last checkpoint signed of the ones that wait for Ethereum, or nil
// when none waits.
func (k *Keeper) newestWaiting(ctx context.Context) (*types.SignedCheckpoint, error) {
	queue, err := k.waiting(ctx)
	if err != nil || len(queue) == 0 {
		return nil, err
	}

	return &queue[len(queue)-1], nil
}

// checkpointTip returns the checkpoint that the next one continues: the last one signed when
// checkpoints wait for Ethereum, and otherwise the last one it accepted.
func (k *Keeper) checkpointTip(ctx context.Context) (types.Checkpoint, error) {
	newest, err := k.newestWaiting(ctx)
	if err != nil {
		return types.Checkpoint{}, err
	}
	if newest == nil {
		return k.GetLastCheckpoint(ctx)
	}

	return newest.Checkpoint, nil
}

// previousStakeList returns the Polygon stake list that Ethereum will weigh the next signed
// checkpoint with: the list of the checkpoint before it, signed or accepted. It is nil while
// Ethereum counts its ledger alone.
func (k *Keeper) previousStakeList(ctx context.Context) (*stakeTypes.StakeList, error) {
	newest, err := k.newestWaiting(ctx)
	if err != nil {
		return nil, err
	}
	if newest == nil {
		return k.GetAcceptedStakeList(ctx)
	}

	return &newest.StakeList, nil
}

// bufferSigned puts a newly signed checkpoint in the buffer, unless it waits behind others: the
// buffer holds the checkpoint Ethereum is to accept next.
func (k *Keeper) bufferSigned(ctx context.Context, checkpoint types.Checkpoint) error {
	queue, err := k.waiting(ctx)
	if err != nil || len(queue) > 0 {
		return err
	}

	return k.SetCheckpointBuffer(ctx, checkpoint)
}

// flushAcked empties the buffer after an ack, and moves in the oldest checkpoint that waits for
// Ethereum, if any. Ethereum's time to accept it starts now.
func (k *Keeper) flushAcked(ctx sdk.Context) error {
	if err := k.FlushCheckpointBuffer(ctx); err != nil {
		return err
	}

	queue, err := k.waiting(ctx)
	if err != nil || len(queue) == 0 {
		return err
	}

	return k.restartHead(ctx, queue[0])
}

// restartHead stores the oldest waiting checkpoint and buffers it, with the block's time as the
// start of Ethereum's time to accept it.
func (k *Keeper) restartHead(ctx sdk.Context, head types.SignedCheckpoint) error {
	head.Checkpoint.Timestamp = uint64(ctx.BlockTime().Unix())

	return errors.Join(
		k.signedCheckpoints.Set(ctx, signedCheckpointKey(head), head),
		k.SetCheckpointBuffer(ctx, head.Checkpoint),
	)
}

// rotateProposerIf selects the next checkpoint proposer if rotate is set. Signed ahead of
// Ethereum, the proposer changes when a checkpoint is signed, since the next one does not wait
// for its ack. Otherwise it changes at the ack.
func (k *Keeper) rotateProposerIf(ctx context.Context, rotate bool) error {
	if !rotate {
		return nil
	}

	return k.stakeKeeper.IncrementAccum(ctx, 1)
}

// sortSignedCheckpoints orders signed checkpoints by number, and same-numbered ones, which
// replaced each other before checkpoints were signed ahead, by what was signed.
func sortSignedCheckpoints(signed []types.SignedCheckpoint) {
	slices.SortFunc(signed, func(a, b types.SignedCheckpoint) int {
		return cmp.Or(cmp.Compare(a.Checkpoint.Id, b.Checkpoint.Id), bytes.Compare(a.SignData, b.SignData))
	})
}

// mergeSignatures adds the new signatures to the old ones, one per validator, in address order. A
// validator's new signature replaces its old one.
func mergeSignatures(old, added []types.CheckpointSignature) []types.CheckpointSignature {
	merged := slices.Clone(added)
	for _, signature := range old {
		if !slices.ContainsFunc(added, func(s types.CheckpointSignature) bool {
			return bytes.Equal(s.ValidatorAddress, signature.ValidatorAddress)
		}) {
			merged = append(merged, signature)
		}
	}
	slices.SortFunc(merged, func(a, b types.CheckpointSignature) int {
		return bytes.Compare(a.ValidatorAddress, b.ValidatorAddress)
	})

	return merged
}
